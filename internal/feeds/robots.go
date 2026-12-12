package feeds

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
)

const (
	RobotsBodyLimit       = 500 << 10      // RFC 9309 requires accepting at least 500 KiB; do not parse unbounded site policy.
	RobotsCacheLifetime   = 24 * time.Hour // Cache successful and missing policy for one day to avoid repeated site traffic.
	RobotsFailureLifetime = time.Hour      // Fail closed temporarily while allowing a failed host's policy to recover.
	RobotsProductToken    = "rill"         // Match the stable product token independently of the User-Agent version and URL.
	// Together these limits budget 16 MiB of retained policies: 8 MiB of
	// normalized patterns and 4 MiB of rule records (32 bytes each on 64-bit),
	// plus 4 MiB for allocation rounding and cache entries. Parsing is transient.
	RobotsOriginLimit    = 128      // Bound cached and in-flight origins across saved sources and unsaved previews.
	RobotsRuleLimit      = 1024     // Bound rule records; oversized selected policies fail closed.
	RobotsRuleBytesLimit = 64 << 10 // Bound normalized pattern bytes in a selected policy.
)

var (
	ErrRobotsDisallowed  = errors.New("robots_disallowed")
	ErrRobotsUnavailable = errors.New("robots_unavailable")
)

type robotsRule struct {
	pattern string
	length  int
	allow   bool
}
type robotsPolicy struct {
	rules       []robotsRule
	unavailable bool
}
type robotsKey struct {
	origin string
	client *http.Client
}

type robotsEntry struct {
	policy  robotsPolicy
	expires time.Time
	created time.Time
	ready   chan struct{}
}

// Robots shares host policies across Website sources. A separately constructed
// value accepts an injected clock/client and keeps fixture caches independent.
// RSS and article capture never consult this cache.
type Robots struct {
	HTTP    *http.Client
	Now     func() time.Time
	mu      sync.Mutex
	entries map[robotsKey]*robotsEntry
}

var websiteRobots Robots

func (robots *Robots) Allowed(ctx context.Context, rawURL string) error {
	return robots.allowed(ctx, rawURL, nil, nil)
}

func (c Client) WebsiteAllowed(ctx context.Context, rawURL string) error {
	ctx, _ = c.websiteBudget(ctx)
	robots := c.Robots
	if robots == nil {
		robots = &websiteRobots
	}
	return robots.allowed(ctx, rawURL, c.HTTP, c.Now)
}

func (robots *Robots) allowed(ctx context.Context, rawURL string, injected *http.Client, clock func() time.Time) error {
	if err := acquisitionurl.Validate(rawURL); err != nil {
		return err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return acquisitionurl.ErrInvalidURL
	}
	client := robots.HTTP
	if client == nil {
		client = injected
	}
	if robots.Now != nil {
		clock = robots.Now
	}
	if clock == nil {
		clock = time.Now
	}
	// The transport identity is only relevant to injected fixtures; production
	// uses one nil identity and one process-wide policy per origin.
	key := robotsKey{client: client, origin: parsed.Scheme + "://" + strings.ToLower(parsed.Host)}
	for {
		if err := ctx.Err(); err != nil {
			return fetchError(err)
		}
		now := clock()
		robots.mu.Lock()
		if robots.entries == nil {
			robots.entries = map[robotsKey]*robotsEntry{}
		}
		for key, entry := range robots.entries {
			if entry.ready == nil && !now.Before(entry.expires) {
				delete(robots.entries, key)
			}
		}
		entry := robots.entries[key]
		if entry != nil && entry.ready != nil {
			ready := entry.ready
			robots.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return fetchError(ctx.Err())
			}
		}
		if entry != nil && now.Before(entry.expires) {
			policy := entry.policy
			robots.mu.Unlock()
			return policy.allows(parsed)
		}
		if len(robots.entries) >= RobotsOriginLimit {
			var oldest, pending *robotsEntry
			var oldestKey robotsKey
			for key, candidate := range robots.entries {
				if candidate.ready != nil {
					if pending == nil || candidate.created.Before(pending.created) {
						pending = candidate
					}
				} else if oldest == nil || candidate.created.Before(oldest.created) {
					oldest, oldestKey = candidate, key
				}
			}
			if oldest == nil {
				// Keep in-flight fetch sharing within the same capacity bound.
				ready := pending.ready
				robots.mu.Unlock()
				select {
				case <-ready:
					continue
				case <-ctx.Done():
					return fetchError(ctx.Err())
				}
			}
			delete(robots.entries, oldestKey)
		}
		entry = &robotsEntry{created: now, ready: make(chan struct{})}
		robots.entries[key] = entry
		robots.mu.Unlock()
		policy, err := fetchRobots(ctx, client, parsed)
		if ctx.Err() != nil {
			err = fetchError(ctx.Err())
		}
		lifetime := RobotsCacheLifetime
		if policy.unavailable {
			lifetime = RobotsFailureLifetime
		}
		robots.mu.Lock()
		if err != nil {
			// Cancellation and local admission failures say nothing about the
			// publisher. Wake waiters and let them fetch under their own context.
			delete(robots.entries, key)
		} else {
			entry.policy, entry.expires = policy, clock().Add(lifetime)
		}
		close(entry.ready)
		entry.ready = nil
		robots.mu.Unlock()
		if err != nil {
			return err
		}
		return policy.allows(parsed)
	}
}

func fetchRobots(ctx context.Context, client *http.Client, page *url.URL) (robotsPolicy, error) {
	reader := Client{HTTP: client}
	ctx, budget := reader.websiteBudget(ctx)
	ctx, cancel := context.WithDeadline(ctx, budget.deadline)
	defer cancel()
	bounded := reader.hostClient(budget, nil, nil)
	reader.HTTP = &bounded
	address := *page
	address.Path, address.RawPath, address.RawQuery, address.Fragment = "/robots.txt", "", "", ""
	document, err := reader.fetchDocument(ctx, address.String(), documentOptions{bodyLimit: RobotsBodyLimit, truncate: true, allowStatus: true, checkRedirect: func(request *http.Request, _ []*http.Request) error {
		if err := acquisitionurl.Validate(request.URL.String()); err != nil {
			return ErrBlockedRedirect
		}
		return nil
	}})
	if ctx.Err() != nil {
		return robotsPolicy{}, fetchError(ctx.Err())
	}
	if errors.Is(err, errArticleRefreshLimit) || errors.Is(err, errArticleRefreshTime) {
		return robotsPolicy{}, err
	}
	if err != nil || document.StatusCode >= http.StatusInternalServerError {
		return robotsPolicy{unavailable: true}, nil
	}
	if document.StatusCode >= http.StatusBadRequest && document.StatusCode < http.StatusInternalServerError {
		return robotsPolicy{}, nil
	}
	if document.StatusCode < http.StatusOK || document.StatusCode >= http.StatusMultipleChoices {
		return robotsPolicy{unavailable: true}, nil
	}
	return parseRobots(document.Body), nil
}

func parseRobots(data []byte) robotsPolicy {
	type ruleKey struct {
		pattern string
		allow   bool
	}
	var rules []ruleKey
	seen := map[ruleKey]bool{}
	policy := robotsPolicy{}
	best, groupMatch, ruleBytes := -1, -1, 0
	hasRules := false
	for _, line := range strings.Split(strings.TrimPrefix(string(data[:min(len(data), RobotsBodyLimit)]), "\ufeff"), "\n") {
		line, _, _ = strings.Cut(line, "#")
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field, value = strings.ToLower(strings.TrimSpace(field)), strings.TrimSpace(value)
		if field == "user-agent" {
			if hasRules {
				groupMatch, hasRules = -1, false
			}
			agent := strings.ToLower(value)
			if agent == "*" {
				groupMatch = max(groupMatch, 0)
			} else if agent != "" && strings.Contains(RobotsProductToken, agent) {
				groupMatch = max(groupMatch, len(agent))
			}
			continue
		}
		if field != "allow" && field != "disallow" {
			continue
		}
		hasRules = true
		if groupMatch < 0 || groupMatch < best {
			continue
		}
		if groupMatch > best {
			best = groupMatch
			rules, seen, ruleBytes = nil, map[ruleKey]bool{}, 0
			policy.unavailable = false
		}
		if policy.unavailable || value == "" || !strings.HasPrefix(value, "/") {
			continue
		}
		key := ruleKey{pattern: robotsOctets(value), allow: field == "allow"}
		if seen[key] {
			continue
		}
		if len(rules) >= RobotsRuleLimit || ruleBytes+len(key.pattern) > RobotsRuleBytesLimit {
			// Parse the full RFC-sized input, but never ignore excess disallows.
			// A later, more specific group can still replace this whole policy.
			rules, seen = nil, nil
			policy.unavailable = true
			continue
		}
		seen[key] = true
		rules = append(rules, key)
		ruleBytes += len(key.pattern)
	}
	if groupMatch > best {
		// A final matching group with no directives still overrides a less
		// specific group, just as an explicit empty Disallow does.
		rules = nil
		policy.unavailable = false
	}
	policy.rules = make([]robotsRule, len(rules))
	for index, rule := range rules {
		// Keep only the normalized bytes, not the builder's spare capacity.
		pattern := strings.Clone(rule.pattern)
		policy.rules[index] = robotsRule{pattern: pattern, length: robotsSpecificity(strings.TrimSuffix(pattern, "$")), allow: rule.allow}
	}
	return policy
}

func (policy robotsPolicy) allows(address *url.URL) error {
	if policy.unavailable {
		return ErrRobotsUnavailable
	}
	path := address.EscapedPath()
	if path == "" {
		path = "/"
	}
	if address.RawQuery != "" {
		path += "?" + address.RawQuery
	}
	path = robotsOctets(path)
	best, allow := -1, true
	for _, rule := range policy.rules {
		if robotsMatch(rule.pattern, path) && (rule.length > best || rule.length == best && rule.allow) {
			best, allow = rule.length, rule.allow
		}
	}
	if !allow {
		return ErrRobotsDisallowed
	}
	return nil
}

// Match RFC 9309's literal segments greedily without backtracking or allocation.
// Rules match a prefix unless a trailing $ anchors the final segment at the end.
func robotsMatch(pattern, path string) bool {
	terminal := strings.HasSuffix(pattern, "$")
	if terminal {
		pattern = strings.TrimSuffix(pattern, "$")
	}
	prefix, pattern, wildcard := strings.Cut(pattern, "*")
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	path = path[len(prefix):]
	if !wildcard {
		return !terminal || path == ""
	}
	for {
		segment, remaining, more := strings.Cut(pattern, "*")
		if !more {
			if terminal {
				return strings.HasSuffix(path, segment)
			}
			return strings.Contains(path, segment)
		}
		index := strings.Index(path, segment)
		if index < 0 {
			return false
		}
		path = path[index+len(segment):]
		pattern = remaining
	}
}

// A percent escape represents one octet when comparing rule specificity.
func robotsSpecificity(pattern string) int {
	count := 0
	for index := 0; index < len(pattern); index++ {
		if pattern[index] == '*' {
			continue
		}
		count++
		if pattern[index] == '%' && index+2 < len(pattern) {
			index += 2
		}
	}
	return count
}

// Decode escaped unreserved ASCII only; reserved octets retain their encoding.
// Encode non-ASCII octets so a literal UTF-8 rule and its URI form match equally.
func robotsOctets(value string) string {
	const hex = "0123456789ABCDEF"
	var result strings.Builder
	for index := 0; index < len(value); index++ {
		char := value[index]
		if char == '%' && index+2 < len(value) {
			if decoded, err := url.PathUnescape(value[index : index+3]); err == nil {
				char = decoded[0]
				if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-._~", rune(char)) {
					result.WriteByte(char)
				} else {
					result.WriteByte('%')
					result.WriteByte(hex[char>>4])
					result.WriteByte(hex[char&15])
				}
				index += 2
				continue
			}
		}
		if char >= 128 {
			result.WriteByte('%')
			result.WriteByte(hex[char>>4])
			result.WriteByte(hex[char&15])
		} else {
			result.WriteByte(char)
		}
	}
	return result.String()
}
