package feeds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	FullerEvidenceRequestsPerRefresh = 40
	FullerEvidenceRefreshTimeout     = 20 * time.Second
	FullerEvidenceHostInterval       = 3 * time.Second
	FullerEvidenceBodyLimit          = 1 << 20
	FullerEvidenceRequestTimeout     = 5 * time.Second
	InFeedArticleMinimumWords        = 150
)

type FullerEvidenceLimits struct {
	HostInterval   time.Duration
	RefreshTimeout time.Duration
	MaxRequests    int
}

func (limits FullerEvidenceLimits) normalized() FullerEvidenceLimits {
	if limits.HostInterval <= 0 {
		limits.HostInterval = FullerEvidenceHostInterval
	}
	if limits.RefreshTimeout <= 0 {
		limits.RefreshTimeout = FullerEvidenceRefreshTimeout
	}
	if limits.MaxRequests <= 0 {
		limits.MaxRequests = FullerEvidenceRequestsPerRefresh
	}
	return limits
}

type fullerBudgetKey struct{}
type fullerBudget struct {
	mu       sync.Mutex
	used     int
	limits   FullerEvidenceLimits
	deadline time.Time
	parent   *fullerBudget
}

func newFullerBudget(limits FullerEvidenceLimits) *fullerBudget {
	limits = limits.normalized()
	return &fullerBudget{limits: limits, deadline: time.Now().Add(limits.RefreshTimeout)}
}

// The capture deadline is separate from refresh cancellation, leaving time to
// persist feed results and honest budget misses after acquisition stops.
func WithFullerEvidenceBudget(ctx context.Context, limits ...FullerEvidenceLimits) context.Context {
	value := FullerEvidenceLimits{}
	if len(limits) > 0 {
		value = limits[0]
	}
	return context.WithValue(ctx, fullerBudgetKey{}, newFullerBudget(value))
}

func (budget *fullerBudget) check() error {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.checkLocked()
}

func (budget *fullerBudget) checkLocked() error {
	if budget.used >= budget.limits.MaxRequests {
		return errArticleRefreshLimit
	}
	if !time.Now().Before(budget.deadline) {
		return errArticleRefreshTime
	}
	if budget.parent != nil {
		return budget.parent.check()
	}
	return nil
}

func (budget *fullerBudget) admit() error {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if err := budget.checkLocked(); err != nil {
		return err
	}
	if budget.parent != nil {
		if err := budget.parent.admit(); err != nil {
			return err
		}
	}
	budget.used++
	return nil
}

var errArticleHost = errors.New("article_host_not_allowed")
var errArticleRefreshLimit = errors.New("refresh_request_limit")
var errArticleRefreshTime = errors.New("refresh_time_limit")
var errArticleRetryNotDue = errors.New("retry_not_due")
var errArticleRetryState = errors.New("retry_state_unavailable")

// Reuse includes failed attempts so backoff survives a refresh or restart.
// Captured reports drop out of admission, allowing the pending backlog to drain.
func (c Client) EnrichReports(ctx context.Context, source domain.Source, reports []domain.Article, reusable map[string]domain.Article) []domain.Article {
	return c.EnrichReportsWithRetryStates(ctx, source, reports, reusable, nil)
}

func (c Client) EnrichReportsWithRetryStates(ctx context.Context, source domain.Source, reports []domain.Article, reusable map[string]domain.Article, retries map[string]ArticleRetryState) []domain.Article {
	budget, ok := ctx.Value(fullerBudgetKey{}).(*fullerBudget)
	if !ok {
		budget = newFullerBudget(c.ArticleLimits)
	}
	result := append([]domain.Article{}, reports...)
	groups := map[string][]int{}
	for i, report := range result {
		if report.CaptureURL() == "" {
			continue
		}
		if report.FullerEvidence != nil && report.FullerEvidence.Status == "in_feed" {
			if cached, ok := reusable[report.URL]; ok && cached.FullerEvidence != nil && cached.FullerEvidence.Status == "in_feed" {
				copy := *cached.FullerEvidence
				result[i].FullerEvidence = &copy
			}
			continue
		}
		if source.FullerEvidence == nil || !source.FullerEvidence.Enabled {
			continue
		}
		if cached, ok := reusable[report.URL]; ok && cached.FullerEvidence != nil {
			copy := *cached.FullerEvidence
			result[i].FullerEvidence = &copy
		}
		if capture := result[i].FullerEvidence; capture != nil && !capture.RetryDue(c.evidenceNow()) {
			continue
		}
		canonical, _ := domain.CanonicalURL(report.CaptureURL())
		if retry, ok := retries[canonical]; ok && !retry.due(c.evidenceNow()) {
			continue
		}
		u, _ := url.Parse(report.CaptureURL())
		host := ""
		if u != nil {
			host = strings.ToLower(u.Hostname())
		}
		groups[host] = append(groups[host], i)
	}
	var wg sync.WaitGroup
	for _, group := range groups {
		sort.SliceStable(group, func(i, j int) bool { return result[group[i]].PublishedAt.After(result[group[j]].PublishedAt) })
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, i := range group {
				var retry *ArticleRetryState
				canonical, _ := domain.CanonicalURL(result[i].CaptureURL())
				if state, ok := retries[canonical]; ok {
					retry = &state
				}
				result[i].FullerEvidence = c.captureArticleWithRetry(ctx, source, result[i], budget, retry)
			}
		}()
	}
	wg.Wait()
	return result
}

func extractFeedText(raw string) string {
	text, _ := extractFeedTextContext(context.Background(), raw)
	return text
}

type articleContextReader struct {
	ctx context.Context
	io.Reader
}

func (reader articleContextReader) Read(data []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.Reader.Read(data)
}

func extractFeedTextContext(ctx context.Context, raw string) (string, error) {
	document, err := html.Parse(articleContextReader{ctx, strings.NewReader(raw)})
	if err != nil {
		return "", err
	}
	var parts []string
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if ctx.Err() != nil || excludedArticleNode(node) {
			return
		}
		if node.Type == html.TextNode {
			parts = append(parts, node.Data)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(document)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " "), nil
}

func (c Client) evidenceNow() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func allowedArticleURL(raw string, policy *domain.FullerEvidencePolicy) error {
	if err := acquisitionurl.Validate(raw); err != nil {
		return err
	}
	u, _ := url.Parse(raw)
	if domain.ArticleHostAllowed(u.Hostname(), policy.AllowedHosts) {
		return nil
	}
	return errArticleHost
}

// Variants change only the requested path. Both the original and variant must
// retain the same permission checks; citation identity stays with the original.
func articleRequestURL(raw string, policy *domain.FullerEvidencePolicy) (string, error) {
	if err := allowedArticleURL(raw, policy); err != nil {
		return "", err
	}
	switch policy.ArticleVariant {
	case "":
		return raw, nil
	case "amp":
		u, _ := url.Parse(raw)
		// Preserve escaped path segments rather than interpreting them as
		// separators, and append before the existing query and fragment.
		u.RawPath = strings.TrimRight(u.EscapedPath(), "/") + "/amp/"
		// EscapedPath is valid URL encoding. Deriving Path from it retains an
		// escaped trailing slash as part of its original path segment.
		u.Path, _ = url.PathUnescape(u.RawPath)
		variant := u.String()
		if err := allowedArticleURL(variant, policy); err != nil {
			return "", err
		}
		return variant, nil
	default:
		return "", acquisitionurl.ErrInvalidURL
	}
}

func (c Client) captureArticle(ctx context.Context, source domain.Source, report domain.Article, budget *fullerBudget) *domain.FullerEvidence {
	return c.captureArticleWithRetry(ctx, source, report, budget, nil)
}

func (c Client) captureArticleWithRetry(ctx context.Context, source domain.Source, report domain.Article, budget *fullerBudget, retry *ArticleRetryState) (capture *domain.FullerEvidence) {
	if report.CaptureURL() == "" {
		return nil
	}
	previous := report.FullerEvidence
	value := &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), CheckedAt: c.evidenceNow()}
	if previous != nil {
		value.AttemptCount = previous.AttemptCount
		value.PermanentRechecked = previous.PermanentRechecked
	}
	previousPermanent := previous != nil && !previous.HasText() && previous.PermanentFailure()
	applyRetry := func(state *ArticleRetryState) {
		if state != nil {
			value.AttemptCount = max(value.AttemptCount, state.AttemptCount)
			value.PermanentRechecked = value.PermanentRechecked || state.PermanentRechecked
			previousPermanent = previousPermanent || state.PermanentFailure
		}
	}
	applyRetry(retry)
	attempted := false
	fallback := func(status, code string, retryAfter time.Time) *domain.FullerEvidence {
		if !attempted && previous != nil {
			copy := *previous
			return &copy
		}
		if !attempted {
			value.AttemptCount, value.PermanentRechecked = 0, false
		}
		value.Status, value.FailureCode = status, code
		if strings.HasPrefix(code, "transient_") {
			delay := min(time.Minute*time.Duration(1<<min(max(value.AttemptCount-1, 0), 6)), time.Hour)
			value.NextAttemptAt = maxTime(c.evidenceNow().Add(delay), retryAfter)
		} else if strings.HasPrefix(code, "permanent_") && attempted {
			if previousPermanent {
				value.PermanentRechecked = true
			}
			if !value.PermanentRechecked {
				value.NextAttemptAt = c.evidenceNow().Add(24 * time.Hour)
			}
		}
		return value
	}
	fail := func(status, code string) *domain.FullerEvidence { return fallback(status, code, time.Time{}) }
	requestURL, err := articleRequestURL(report.CaptureURL(), source.FullerEvidence)
	if err != nil {
		return fail("not_permitted", "permanent_article_url_not_allowed")
	}
	value.URL, err = domain.CanonicalURL(report.CaptureURL())
	if err != nil {
		return fail("not_permitted", "permanent_article_url_not_allowed")
	}
	ctx, cancel := context.WithDeadline(ctx, budget.deadline)
	defer cancel()
	if c.ArticleRetries != nil {
		release, err := reserveArticleRetry(ctx, source, report)
		if err != nil {
			if errors.Is(err, errArticleRetryState) {
				return fail("limit_reached", errArticleRetryState.Error())
			}
			return fail("limit_reached", "capture_deadline")
		}
		var persistErr error
		defer func() { release(persistErr) }()
		defer func() {
			if attempted {
				persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				result := report
				result.FullerEvidence = capture
				persistErr = c.ArticleRetries.SaveFullerEvidenceRetry(persist, source, result)
			}
		}()
	}
	bounded := c.pageClient(budget, source.FullerEvidence.AllowedHosts, func() error {
		if attempted || c.ArticleRetries == nil {
			return nil
		}
		states, err := c.ArticleRetries.FullerEvidenceRetryStates(ctx, source, []domain.Article{report})
		if err != nil {
			return errArticleRetryState
		}
		canonical, _ := domain.CanonicalURL(report.CaptureURL())
		if state, ok := states[canonical]; ok {
			if !state.due(c.evidenceNow()) {
				return errArticleRetryNotDue
			}
			applyRetry(&state)
		}
		return nil
	}, func() {
		if !attempted {
			attempted = true
			if previousPermanent {
				value.PermanentRechecked = true
			}
			value.AttemptCount++
			value.CheckedAt = c.evidenceNow()
		}
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return fail("not_permitted", "permanent_article_url_not_allowed")
	}
	req.Header.Set("User-Agent", PublicUserAgent())
	req.Header.Set("Accept", "text/html, application/xhtml+xml")
	response, err := bounded.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, errArticleRetryNotDue), errors.Is(err, errArticleRetryState):
			code := errArticleRetryNotDue.Error()
			if errors.Is(err, errArticleRetryState) {
				code = errArticleRetryState.Error()
			}
			return fail("limit_reached", code)
		case errors.Is(err, errArticleRefreshLimit), errors.Is(err, errArticleRefreshTime):
			code := errArticleRefreshLimit.Error()
			if errors.Is(err, errArticleRefreshTime) {
				code = errArticleRefreshTime.Error()
			}
			return fail("limit_reached", code)
		case !attempted && !time.Now().Before(budget.deadline):
			return fail("limit_reached", errArticleRefreshTime.Error())
		case !attempted:
			return fail("limit_reached", "capture_deadline")
		case errors.Is(err, acquisitionurl.ErrNotPublic):
			return fail("not_permitted", "permanent_article_address_not_public")
		case errors.Is(err, errArticleHost), errors.Is(err, acquisitionurl.ErrInvalidURL), errors.Is(err, ErrBlockedRedirect), errors.Is(err, ErrTooManyRedirects):
			return fail("not_permitted", "permanent_article_redirect_not_allowed")
		default:
			return fail("fetch_failed", "transient_"+fetchError(err).Error())
		}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		classification := "permanent_"
		if response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusRequestTimeout {
			classification = "transient_"
		}
		return fallback("fetch_failed", fmt.Sprintf("%shttp_%d", classification, response.StatusCode), parseRetryAfter(response.Header.Get("Retry-After"), c.evidenceNow()))
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || (contentType != "text/html" && contentType != "application/xhtml+xml") {
		return fail("extraction_failed", "permanent_not_html")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, FullerEvidenceBodyLimit+1))
	if err != nil {
		return fail("fetch_failed", "transient_"+fetchError(err).Error())
	}
	bodyTruncated := len(data) > FullerEvidenceBodyLimit
	if bodyTruncated {
		data = data[:FullerEvidenceBodyLimit]
	}
	value.ContentSHA256 = domain.SHA256Bytes(data)
	reader, err := charset.NewReader(bytes.NewReader(data), response.Header.Get("Content-Type"))
	if err != nil {
		return fail("extraction_failed", "permanent_unsupported_charset")
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return fail("extraction_failed", "permanent_unsupported_charset")
	}
	if err := ctx.Err(); err != nil {
		return fail("fetch_failed", "transient_"+fetchError(err).Error())
	}
	value.Extractor = "html-main-v1"
	text, truncated := extractArticleText(decoded)
	structured, err := extractJSONLD(ctx, decoded)
	if err != nil {
		return fail("fetch_failed", "transient_"+fetchError(err).Error())
	}
	if structured.Paywall {
		return fail("extraction_failed", "permanent_paywall")
	}
	if utf8.RuneCountInString(text) < 500 || utf8.RuneCountInString(text) <= utf8.RuneCountInString(report.Excerpt) {
		if utf8.RuneCountInString(structured.Body) > utf8.RuneCountInString(text) {
			text, truncated, value.Extractor = structured.Body, structured.Truncated, "html-jsonld-v1"
		}
	}
	if utf8.RuneCountInString(text) < 160 || utf8.RuneCountInString(text) <= utf8.RuneCountInString(report.Excerpt) {
		return fail("extraction_failed", "permanent_no_fuller_article_text")
	}
	finalURL := value.URL
	if source.FullerEvidence.ArticleVariant == "" {
		finalURL, err = domain.CanonicalURL(response.Request.URL.String())
		if err != nil {
			return fail("not_permitted", "permanent_article_url_not_allowed")
		}
	}
	value.Status, value.URL, value.Text, value.Truncated = "acquired", finalURL, text, truncated || bodyTruncated
	value.TextSHA256 = domain.SHA256Bytes([]byte(text))
	value.AcquiredAt = c.evidenceNow()
	return value
}

// hostClient shares publisher pacing and request admission for captures and all
// Website reads. Callers add their existing redirect policy to the copied client.
func (c Client) hostClient(budget *fullerBudget, admit func() error, dispatched func()) http.Client {
	client := c.HTTP
	if client == nil {
		client = publicHTTPClient
	}
	bounded := *client
	bounded.Jar, bounded.Timeout = nil, 0
	base := bounded.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if dispatched == nil {
		dispatched = func() {}
	}
	bounded.Transport = articleHostTransport{base: base, budget: budget, admit: admit, dispatched: dispatched}
	return bounded
}

// pageClient keeps item/capture redirects within the originating site's allowlist.
func (c Client) pageClient(budget *fullerBudget, allowed []string, admit func() error, dispatched func()) http.Client {
	bounded := c.hostClient(budget, admit, dispatched)
	checkRedirect := bounded.CheckRedirect
	bounded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > HTTPRedirectLimit {
			return ErrTooManyRedirects
		}
		if err := allowedArticleURL(req.URL.String(), &domain.FullerEvidencePolicy{AllowedHosts: allowed}); err != nil {
			return err
		}
		if checkRedirect != nil {
			if err := checkRedirect(req, via); err != nil {
				return err
			}
		}
		req.Header.Del("Referer")
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		return nil
	}
	return bounded
}

func maxTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}

func parseRetryAfter(raw string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32); err == nil && seconds >= 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(raw); err == nil && at.After(now) {
		return at
	}
	return time.Time{}
}

func excludedArticleNode(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	switch node.Data {
	case "script", "style", "nav", "header", "footer", "aside", "form", "noscript", "template", "iframe", "button", "svg":
		return true
	}
	for _, attr := range node.Attr {
		if attr.Key == "hidden" || attr.Key == "aria-hidden" && strings.EqualFold(attr.Val, "true") {
			return true
		}
	}
	return false
}

// Only explicit article/main containers qualify. No body-wide extraction,
// rendering or navigation follows; DOM order breaks equally sized candidates.
func extractArticleText(data []byte) (string, bool) {
	document, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", false
	}
	containers := func(tag string) []*html.Node {
		var nodes []*html.Node
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			if excludedArticleNode(node) {
				return
			}
			if node.Type == html.ElementNode && node.Data == tag {
				nodes = append(nodes, node)
				return
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(document)
		return nodes
	}
	nodes := containers("article")
	if len(nodes) == 0 {
		nodes = containers("main")
	}
	article := ""
	for _, node := range nodes {
		var parts []string
		var text func(*html.Node)
		text = func(child *html.Node) {
			if excludedArticleNode(child) {
				return
			}
			if child.Type == html.TextNode {
				parts = append(parts, child.Data)
			}
			for next := child.FirstChild; next != nil; next = next.NextSibling {
				text(next)
			}
		}
		text(node)
		value := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
		if utf8.RuneCountInString(value) > utf8.RuneCountInString(article) {
			article = value
		}
	}
	runes := []rune(article)
	if len(runes) > domain.FullerEvidenceTextLimit {
		return string(runes[:domain.FullerEvidenceTextLimit]), true
	}
	return article, false
}

const (
	articleJSONLDInputLimit     = 1 << 20
	articleJSONLDNodeLimit      = 512
	articleJSONLDDepthLimit     = 16
	articleJSONLDCandidateLimit = 4
)

type jsonLDArticle struct {
	Body, Headline, Description, DatePublished string
	Paywall, Truncated                         bool
}

func extractJSONLD(ctx context.Context, data []byte) (jsonLDArticle, error) {
	// Charset expansion cannot increase the amount of markup or JSON considered.
	data = data[:min(len(data), articleJSONLDInputLimit)]
	tokens := html.NewTokenizer(articleContextReader{ctx, bytes.NewReader(data)})
	result := jsonLDArticle{}
	nodes, candidates, inputBytes := 0, 0, 0
	var inspect func(any, int)
	inspect = func(value any, depth int) {
		if ctx.Err() != nil || nodes >= articleJSONLDNodeLimit {
			return
		}
		nodes++
		if depth > articleJSONLDDepthLimit {
			return
		}
		switch value := value.(type) {
		case []any:
			for _, child := range value {
				if nodes >= articleJSONLDNodeLimit || ctx.Err() != nil {
					break
				}
				inspect(child, depth+1)
			}
		case map[string]any:
			types, ok := value["@type"].([]any)
			if !ok {
				types = []any{value["@type"]}
			}
			article := false
			for _, kind := range types {
				if nodes >= articleJSONLDNodeLimit || ctx.Err() != nil {
					break
				}
				nodes++
				name, _ := kind.(string)
				name = strings.TrimPrefix(strings.TrimPrefix(name, "https://schema.org/"), "http://schema.org/")
				if name == "NewsArticle" || name == "Article" {
					article = true
					break
				}
			}
			if article {
				for key, target := range map[string]*string{"headline": &result.Headline, "description": &result.Description, "datePublished": &result.DatePublished} {
					if text, ok := value[key].(string); ok && *target == "" {
						*target = Clean(text)
					}
				}
				if free, ok := value["isAccessibleForFree"]; ok && (free == false || free == "false" || free == "False") {
					result.Paywall = true
				} else if body, ok := value["articleBody"].(string); ok && candidates < articleJSONLDCandidateLimit {
					candidates++
					body, err := extractFeedTextContext(ctx, body)
					if err == nil && utf8.RuneCountInString(body) > utf8.RuneCountInString(result.Body) {
						result.Body = body
					}
				}
			}
			if graph, ok := value["@graph"]; ok {
				inspect(graph, depth+1)
			}
			if entity, ok := value["mainEntity"]; ok {
				inspect(entity, depth+1)
			}
		}
	}
	jsonScript := false
	for ctx.Err() == nil && nodes < articleJSONLDNodeLimit && inputBytes < articleJSONLDInputLimit {
		switch tokens.Next() {
		case html.ErrorToken:
			goto complete
		case html.StartTagToken:
			token := tokens.Token()
			jsonScript = false
			if token.Data != "script" {
				continue
			}
			for _, attr := range token.Attr {
				if attr.Key == "type" && strings.EqualFold(strings.TrimSpace(attr.Val), "application/ld+json") {
					jsonScript = true
					break
				}
			}
		case html.TextToken:
			if !jsonScript {
				continue
			}
			// Script content is a single raw-text token. Duplicate type
			// attributes and repeated @types never reparse this entity/body.
			jsonScript = false
			raw := tokens.Text()
			inputBytes += len(raw)
			if inputBytes > articleJSONLDInputLimit {
				break
			}
			var value any
			if json.Unmarshal(raw, &value) == nil {
				inspect(value, 0)
			}
		case html.EndTagToken:
			jsonScript = false
		}
	}

complete:
	if err := ctx.Err(); err != nil {
		return jsonLDArticle{}, err
	}
	runes := []rune(result.Body)
	result.Body, result.Truncated = string(runes[:min(len(runes), domain.FullerEvidenceTextLimit)]), len(runes) > domain.FullerEvidenceTextLimit
	return result, nil
}
