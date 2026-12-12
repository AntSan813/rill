package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

const FullerEvidenceTextLimit = 12000

// FullerEvidencePolicy explicitly authorizes anonymous article acquisition.
// Permission notes and allowed hosts remain private connector configuration.
type FullerEvidencePolicy struct {
	Enabled        bool     `json:"enabled"`
	AllowedHosts   []string `json:"allowed_hosts"`
	PermissionNote string   `json:"permission_note"`
	ArticleVariant string   `json:"article_variant,omitempty"`
}

// FullerEvidence freezes additional source text alongside the untouched RSS
// excerpt. It is evidence, never an independent development decision.
type FullerEvidence struct {
	Status             string    `json:"status"`
	SourceID           string    `json:"source_id,omitempty"`
	SourceVersion      int       `json:"source_version,omitempty"`
	PolicySHA256       string    `json:"policy_sha256,omitempty"`
	URL                string    `json:"url,omitempty"`
	CheckedAt          time.Time `json:"checked_at"`
	AcquiredAt         time.Time `json:"acquired_at,omitzero"`
	Extractor          string    `json:"extractor,omitempty"`
	Text               string    `json:"text,omitempty"`
	ContentSHA256      string    `json:"content_sha256,omitempty"`
	TextSHA256         string    `json:"text_sha256,omitempty"`
	FeedExcerptSHA256  string    `json:"feed_excerpt_sha256,omitempty"`
	Truncated          bool      `json:"truncated,omitempty"`
	FailureCode        string    `json:"failure_code,omitempty"`
	AttemptCount       int       `json:"attempt_count,omitempty"`
	NextAttemptAt      time.Time `json:"next_attempt_at,omitzero"`
	PermanentRechecked bool      `json:"permanent_rechecked,omitempty"`
}

var articleHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
var evidenceDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var articleIDNA = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(true), idna.VerifyDNSLength(true), idna.BidiRule())

// CanonicalArticleHost returns the validated ASCII DNS identity HTTP resolves.
// It validates ASCII A-labels that net/http otherwise sends unchecked. Unicode case
// folding before IDNA can change that identity (for example U+0130).
func CanonicalArticleHost(host string) (string, bool) {
	ascii, err := articleIDNA.ToASCII(host)
	if err != nil || len(ascii) > 253 || !articleHost.MatchString(ascii) || net.ParseIP(ascii) != nil {
		return "", false
	}
	unicode, err := articleIDNA.ToUnicode(ascii)
	if err != nil {
		return "", false
	}
	roundTrip, err := articleIDNA.ToASCII(unicode)
	if err != nil || roundTrip != ascii {
		return "", false
	}
	// A supplied ASCII host must itself be the canonical encoding. A malformed
	// A-label must not gain permission by being rewritten into another label.
	if strings.IndexFunc(host, func(r rune) bool { return r > 127 }) < 0 && !strings.EqualFold(host, ascii) {
		return "", false
	}
	return ascii, true
}

func NormalizeFullerEvidencePolicy(value FullerEvidencePolicy) (FullerEvidencePolicy, error) {
	value.PermissionNote = strings.TrimSpace(value.PermissionNote)
	value.ArticleVariant = strings.TrimSpace(value.ArticleVariant)
	if value.ArticleVariant != "" && value.ArticleVariant != "amp" {
		return value, fmt.Errorf("article variant must be empty or amp")
	}
	if len([]rune(value.PermissionNote)) > 500 || len(value.AllowedHosts) > 4 {
		return value, fmt.Errorf("article permission needs at most four sites and a note up to 500 characters")
	}
	hosts := make([]string, 0, len(value.AllowedHosts))
	for _, host := range value.AllowedHosts {
		host, ok := CanonicalArticleHost(strings.TrimSpace(host))
		if !ok {
			return value, fmt.Errorf("article sites must be DNS names without URLs, ports or wildcards")
		}
		hosts = append(hosts, host)
	}
	value.AllowedHosts = Unique(hosts)
	sort.Strings(value.AllowedHosts)
	if value.Enabled && len(value.AllowedHosts) == 0 {
		return value, fmt.Errorf("enable article evidence only with allowed hosts")
	}
	return value, nil
}

// Only an explicit site and its descendants are authorized. Removing www does
// not guess suffixes such as co.uk or broaden a tenant's configured domain.
func ArticleSite(host string) string {
	host, ok := CanonicalArticleHost(strings.TrimSuffix(host, "."))
	if !ok {
		return ""
	}
	if site, ok := strings.CutPrefix(host, "www."); ok && strings.Contains(site, ".") {
		return site
	}
	return host
}

func ArticleHostAllowed(host string, allowed []string) bool {
	host, ok := CanonicalArticleHost(strings.TrimSuffix(host, "."))
	if !ok {
		return false
	}
	for _, site := range allowed {
		site = ArticleSite(site)
		if site != "" && (host == site || strings.HasSuffix(host, "."+site)) {
			return true
		}
	}
	return false
}

func (value FullerEvidence) RetryDue(now time.Time) bool {
	switch value.Status {
	case "limit_reached":
		return true
	case "fetch_failed", "extraction_failed", "not_permitted":
		if value.PermanentRechecked && value.PermanentFailure() {
			return false
		}
		if !value.NextAttemptAt.IsZero() {
			return !now.Before(value.NextAttemptAt)
		}
		delay := time.Minute
		if value.PermanentFailure() {
			delay = 24 * time.Hour
		}
		return !value.CheckedAt.IsZero() && !now.Before(value.CheckedAt.Add(delay))
	}
	return false
}

// Existing outcomes predate classification prefixes. Keep their observed
// refusal or outage meaningful when they first enter the persisted retry path.
func (value FullerEvidence) PermanentFailure() bool {
	if strings.HasPrefix(value.FailureCode, "transient_") {
		return false
	}
	if strings.HasPrefix(value.FailureCode, "permanent_") {
		return true
	}
	if value.FailureCode == "timeout" || value.FailureCode == "unreachable" || value.FailureCode == context.Canceled.Error() {
		return false
	}
	if code, err := strconv.Atoi(strings.TrimPrefix(value.FailureCode, "http_")); err == nil {
		return code < 500 && code != 408 && code != 429
	}
	return value.Status != "limit_reached"
}

func SHA256Bytes(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func (source Source) FullerEvidencePolicyHash() string {
	raw, _ := json.Marshal(struct {
		Kind, URL string
		Policy    *FullerEvidencePolicy
	}{source.Kind, source.URL, source.FullerEvidence})
	return SHA256Bytes(raw)
}

// In-feed text requires no article request permission. Only its originating
// feed identity controls reuse and selection, even after a policy edit.
func (source Source) InFeedEvidenceHash() string {
	raw, _ := json.Marshal(struct{ Kind, URL, Origin string }{source.Kind, source.URL, "in_feed"})
	return SHA256Bytes(raw)
}

func (source Source) CapturesArticles() bool {
	return source.Access == "public" && (source.Kind == "rss" || source.Kind == "website" || source.Kind == "bluesky")
}

func (source Source) AcceptsFullerEvidence(value FullerEvidence) bool {
	if !source.CapturesArticles() || value.SourceID != source.ID || value.SourceVersion < 1 || value.SourceVersion > source.Version {
		return false
	}
	if value.Status == "in_feed" {
		return value.PolicySHA256 == source.InFeedEvidenceHash()
	}
	return source.FullerEvidence != nil && source.FullerEvidence.Enabled && value.PolicySHA256 == source.FullerEvidencePolicyHash()
}

func (value FullerEvidence) HasText() bool {
	return value.Status == "acquired" || value.Status == "in_feed"
}

// StableEvidence excludes observation clocks, while preserving source text,
// capture hashes, policy and outcomes. Rechecking cannot invent a revision.
func (article Article) StableEvidence() Article {
	article.RetrievedAt = time.Time{}
	if article.FullerEvidence != nil {
		copy := *article.FullerEvidence
		copy.CheckedAt, copy.AcquiredAt, copy.NextAttemptAt = time.Time{}, time.Time{}, time.Time{}
		article.FullerEvidence = &copy
	}
	return article
}

func (value FullerEvidence) Validate() error {
	if value.AttemptCount < 0 || !value.NextAttemptAt.IsZero() && value.NextAttemptAt.Before(value.CheckedAt) {
		return fmt.Errorf("article retry metadata must identify a future attempt")
	}
	if value.SourceID == "" || len(value.SourceID) > 160 || value.SourceVersion < 1 || !evidenceDigest.MatchString(value.PolicySHA256) || value.CheckedAt.IsZero() {
		return fmt.Errorf("fuller evidence needs exact source provenance and observation time")
	}
	if value.FeedExcerptSHA256 != "" && (value.Status != "in_feed" || !evidenceDigest.MatchString(value.FeedExcerptSHA256)) {
		return fmt.Errorf("in-feed excerpt hash must be a SHA-256 digest")
	}
	switch value.Status {
	case "acquired", "in_feed":
		extractor := "html-main-v1"
		if value.Status == "in_feed" {
			extractor = "feed-text-v1"
		}
		validExtractor := value.Extractor == extractor || value.Status == "acquired" && value.Extractor == "html-jsonld-v1"
		if value.Text == "" || value.URL == "" || value.FailureCode != "" || len([]rune(value.Text)) > FullerEvidenceTextLimit || value.AcquiredAt.IsZero() || !evidenceDigest.MatchString(value.ContentSHA256) || value.TextSHA256 != SHA256Bytes([]byte(value.Text)) || !validExtractor || !value.NextAttemptAt.IsZero() {
			return fmt.Errorf("fuller evidence needs bounded frozen text and capture hashes")
		}
	case "not_permitted", "fetch_failed", "extraction_failed", "limit_reached":
		if value.Text != "" || value.TextSHA256 != "" || !value.AcquiredAt.IsZero() || value.Truncated || value.FailureCode == "" || len(value.FailureCode) > 80 {
			return fmt.Errorf("article fallback must identify its outcome without additional text")
		}
	default:
		return fmt.Errorf("unknown fuller evidence outcome")
	}
	if value.URL != "" {
		if _, err := CanonicalURL(value.URL); err != nil {
			return err
		}
	}
	return nil
}
