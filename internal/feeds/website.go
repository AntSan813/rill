package feeds

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	WebsiteListingBodyLimit    = 2 << 20        // Bound listing downloads and decoded parsing while retaining ordinary card pages.
	WebsitePageBodyLimit       = 1 << 20        // Metadata needs at most the existing article-capture body allowance.
	WebsiteAnchorLimit         = 5000           // Bound work on large directories without losing normal listing pages.
	WebsiteAncestorDepth       = 2              // Compare two enclosing card levels without persisting fragile selectors.
	WebsiteLinkLimit           = 30             // Bound how many listing links can enter one poll.
	WebsiteMinimumLinks        = 3              // Require a repeated structure instead of guessing from a lone navigation link.
	WebsiteMinimumPathSegments = 2              // Exclude root-level category/navigation links from automatic discovery.
	WebsiteMinimumTitleLetters = 3              // Exclude icon, avatar and numeric star-count anchors.
	WebsiteTitleLimit          = 300            // Keep metadata concise and safely below report title validation.
	WebsiteDescriptionLimit    = 1500           // Match the ordinary short article evidence allowance.
	WebsitePagesPerPoll        = 3              // Bound actual page requests, including redirects, within the source deadline.
	WebsiteRetryInitialDelay   = time.Minute    // Retry transient failures gently using the existing capture backoff shape.
	WebsiteRetryMaxDelay       = 24 * time.Hour // A failing page cannot postpone itself beyond one day per attempt.
)

var (
	ErrNoItemsFound       = errors.New("no_items_found")
	ErrNotHTML            = errors.New("not_html")
	ErrRedirectNotAllowed = errors.New("redirect_not_allowed")
)

type Link struct{ URL, Title string }
type Metadata struct {
	Title, Description, SiteName string
	PublishedAt                  time.Time
}
type WebsitePage struct {
	Metadata   Metadata
	RetryAfter time.Time
}

func pathSegments(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

func matchesWebsitePattern(path, pattern string) bool {
	if pattern == "" {
		return true
	}
	parts, wanted := pathSegments(path), pathSegments(pattern)
	if len(parts) != len(wanted) {
		return false
	}
	for i, part := range wanted {
		if parts[i] == "" || (part != "*" && part != parts[i]) {
			return false
		}
	}
	return true
}

func nodeAttribute(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

func nodeText(node *html.Node) string {
	var parts []string
	pending := []*html.Node{node}
	for len(pending) > 0 {
		last := len(pending) - 1
		current := pending[last]
		pending = pending[:last]
		if excludedArticleNode(current) {
			continue
		}
		if current.Type == html.TextNode {
			parts = append(parts, current.Data)
		}
		for child := current.LastChild; child != nil; child = child.PrevSibling {
			pending = append(pending, child)
		}
	}
	return clean(strings.Join(parts, " "), WebsiteTitleLimit)
}

func ancestorSignature(node *html.Node) string {
	var values []string
	for ancestor, depth := node.Parent, 0; ancestor != nil && depth < WebsiteAncestorDepth; ancestor, depth = ancestor.Parent, depth+1 {
		classes := strings.Fields(nodeAttribute(ancestor, "class"))
		value := ancestor.Data
		if len(classes) > 0 {
			value += "." + classes[0]
		}
		values = append(values, value)
	}
	return strings.Join(values, ">")
}

// ListingLinks uses one repeated-card heuristic for both discovery and polls.
// Only the resulting path pattern survives a source save; DOM classes do not.
func ListingLinks(doc []byte, pageURL *url.URL, pattern string) ([]Link, string, error) {
	if pageURL == nil {
		return nil, "", ErrNoItemsFound
	}
	if err := domain.ValidateWebsiteLinkPattern(pattern); err != nil {
		return nil, "", err
	}
	reader, err := charset.NewReader(bytes.NewReader(doc[:min(len(doc), WebsiteListingBodyLimit)]), "")
	if err != nil {
		return nil, "", ErrNoItemsFound
	}
	document, err := html.Parse(io.LimitReader(reader, WebsiteListingBodyLimit))
	if err != nil {
		return nil, "", ErrNoItemsFound
	}
	type group struct {
		links []Link
		paths [][]string
		seen  map[string]bool
	}
	groups := map[string]*group{}
	var order []*group
	type listingNode struct {
		node     *html.Node
		excluded bool
	}
	pending := []listingNode{{node: document}}
	anchors := 0
	for len(pending) > 0 && anchors < WebsiteAnchorLimit {
		last := len(pending) - 1
		entry := pending[last]
		node := entry.node
		pending = pending[:last]
		excluded := entry.excluded || excludedArticleNode(node)
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			pending = append(pending, listingNode{node: child, excluded: excluded})
		}
		if node.Type != html.ElementNode || node.Data != "a" {
			continue
		}
		anchors++
		if excluded {
			continue
		}
		reference, err := url.Parse(strings.TrimSpace(nodeAttribute(node, "href")))
		if err != nil || reference.String() == "" {
			continue
		}
		resolved := pageURL.ResolveReference(reference)
		if acquisitionurl.Validate(resolved.String()) != nil || resolved.RawQuery != "" || resolved.ForceQuery || !domain.ArticleHostAllowed(resolved.Hostname(), []string{domain.ArticleSite(pageURL.Hostname())}) {
			continue
		}
		parts := pathSegments(resolved.EscapedPath())
		if len(parts) < WebsiteMinimumPathSegments || strings.TrimRight(resolved.EscapedPath(), "/") == strings.TrimRight(pageURL.EscapedPath(), "/") || !matchesWebsitePattern(resolved.EscapedPath(), pattern) {
			continue
		}
		title := nodeText(node)
		letters := 0
		for _, char := range title {
			if unicode.IsLetter(char) {
				letters++
			}
		}
		if letters < WebsiteMinimumTitleLetters {
			continue
		}
		canonical, err := domain.CanonicalURL(resolved.String())
		if err != nil {
			continue
		}
		key := fmt.Sprint(len(parts)) + ":" + ancestorSignature(node)
		value := groups[key]
		if value == nil {
			value = &group{seen: map[string]bool{}}
			groups[key] = value
			order = append(order, value)
		}
		if !value.seen[canonical] {
			value.seen[canonical] = true
			value.links = append(value.links, Link{URL: canonical, Title: title})
			value.paths = append(value.paths, parts)
		}
	}
	var best *group
	for _, value := range order {
		if best == nil || len(value.links) > len(best.links) {
			best = value
		}
	}
	if best == nil || len(best.links) < WebsiteMinimumLinks {
		return nil, "", ErrNoItemsFound
	}
	derived := append([]string(nil), best.paths[0]...)
	for _, path := range best.paths[1:] {
		for i := range derived {
			if derived[i] != path[i] {
				derived[i] = "*"
			}
		}
	}
	return best.links[:min(len(best.links), WebsiteLinkLimit)], "/" + strings.Join(derived, "/"), nil
}

// PageMetadata accepts an optional listing title hint, between publisher metadata
// and the HTML document title. No publication date is invented by this parser.
func PageMetadata(doc []byte, titleHint ...string) Metadata {
	reader, err := charset.NewReader(bytes.NewReader(doc[:min(len(doc), WebsitePageBodyLimit)]), "")
	if err != nil {
		return Metadata{}
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, WebsitePageBodyLimit))
	if err != nil {
		return Metadata{}
	}
	return parseDecodedPageMetadata(decoded, titleHint...)
}

func parseDecodedPageMetadata(decoded []byte, titleHint ...string) Metadata {
	structured, _ := extractJSONLD(context.Background(), decoded)
	result := Metadata{Title: structured.Headline, Description: structured.Description}
	meta := map[string]string{}
	pageTitle := ""
	tokens := html.NewTokenizer(bytes.NewReader(decoded))
	inTitle := false
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			goto complete
		case html.StartTagToken, html.SelfClosingTagToken:
			node := tokens.Token()
			if node.Data == "title" {
				inTitle = true
			}
			if node.Data != "meta" {
				continue
			}
			key, value := "", ""
			for _, attribute := range node.Attr {
				switch attribute.Key {
				case "property", "name":
					key = strings.ToLower(strings.TrimSpace(attribute.Val))
				case "content":
					value = attribute.Val
				}
			}
			if meta[key] == "" {
				meta[key] = value
			}
		case html.TextToken:
			if inTitle {
				pageTitle += string(tokens.Text())
			}
		case html.EndTagToken:
			if tokens.Token().Data == "title" {
				inTitle = false
			}
		}
	}
complete:
	choose := func(values ...string) string {
		for _, value := range values {
			if cleaned := Clean(value); cleaned != "" {
				return cleaned
			}
		}
		return ""
	}
	hint := ""
	if len(titleHint) > 0 {
		hint = titleHint[0]
	}
	result.Title = clean(choose(result.Title, meta["og:title"], hint, pageTitle), WebsiteTitleLimit)
	result.Description = clean(choose(result.Description, meta["og:description"], meta["description"]), WebsiteDescriptionLimit)
	result.SiteName = Clean(meta["og:site_name"])
	for _, raw := range []string{structured.DatePublished, meta["article:published_time"]} {
		if value, err := parsePageTime(raw); err == nil {
			result.PublishedAt = value
			break
		}
	}
	return result
}

func parsePageTime(raw string) (time.Time, error) {
	if value, err := parseTime(raw); err == nil {
		return value, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02"} {
		if value, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
			return value.UTC(), nil
		}
	}
	return time.Time{}, errors.New("unsupported publication time")
}

func WebsitePageRetryDelay(attempts int) time.Duration {
	// Doubling at most this many times reaches the named cap without overflow.
	delay := WebsiteRetryInitialDelay
	for attempt := 1; attempt < attempts && delay < WebsiteRetryMaxDelay; attempt++ {
		delay = min(delay*2, WebsiteRetryMaxDelay)
	}
	return delay
}

type websitePageBudgetKey struct{}

func (c Client) WithWebsitePreviewBudget(ctx context.Context) context.Context {
	return c.WithWebsitePollBudget(ctx)
}

// WithWebsitePollBudget caps actual page HTTP attempts, including redirects,
// while charging each dispatch to the same refresh budget used by captures.
func (c Client) WithWebsitePollBudget(ctx context.Context) context.Context {
	ctx, refresh := c.websiteBudget(ctx)
	limits := c.ArticleLimits
	limits.MaxRequests = WebsitePagesPerPoll
	budget := newFullerBudget(limits)
	budget.parent = refresh
	if refresh.deadline.Before(budget.deadline) {
		budget.deadline = refresh.deadline
	}
	return context.WithValue(ctx, websitePageBudgetKey{}, budget)
}

func (c Client) websiteBudget(ctx context.Context) (context.Context, *fullerBudget) {
	budget, ok := ctx.Value(fullerBudgetKey{}).(*fullerBudget)
	if !ok {
		budget = newFullerBudget(c.ArticleLimits)
		ctx = context.WithValue(ctx, fullerBudgetKey{}, budget)
	}
	return ctx, budget
}

func (c Client) ReadWebsiteListing(ctx context.Context, rawURL string) (Document, error) {
	ctx, budget := c.websiteBudget(ctx)
	ctx, cancel := context.WithDeadline(ctx, budget.deadline)
	defer cancel()
	if err := c.WebsiteAllowed(ctx, rawURL); err != nil {
		return Document{}, err
	}
	bounded := c.hostClient(budget, nil, nil)
	reader := c
	reader.HTTP = &bounded
	document, err := reader.fetchDocument(ctx, rawURL, documentOptions{accept: "text/html, application/xhtml+xml", bodyLimit: WebsiteListingBodyLimit, checkRedirect: func(req *http.Request, _ []*http.Request) error {
		if err := acquisitionurl.Validate(req.URL.String()); err != nil {
			return ErrBlockedRedirect
		}
		return c.websiteRedirectAllowed(ctx, req)
	}})
	if err != nil {
		return Document{}, err
	}
	if !htmlContentType(document.ContentType) {
		return Document{}, ErrNotHTML
	}
	return document, nil
}

func (c Client) websiteRedirectAllowed(ctx context.Context, request *http.Request) error {
	// net/http calls CheckRedirect before closing the preceding response. Free
	// its host gate before fetching a cold policy, including HTTP→HTTPS upgrades.
	if request.Response != nil && request.Response.Body != nil {
		_ = request.Response.Body.Close()
	}
	return c.WebsiteAllowed(ctx, request.URL.String())
}

func htmlContentType(raw string) bool {
	value, _, err := mime.ParseMediaType(raw)
	return err == nil && (value == "text/html" || value == "application/xhtml+xml")
}

func (c Client) ReadWebsitePage(ctx context.Context, rawURL, listingURL string, titleHint ...string) (WebsitePage, error) {
	ctx, refresh := c.websiteBudget(ctx)
	budget, ok := ctx.Value(websitePageBudgetKey{}).(*fullerBudget)
	if !ok {
		budget = refresh
	}
	ctx, cancel := context.WithDeadline(ctx, budget.deadline)
	defer cancel()
	listing, err := url.Parse(listingURL)
	if err != nil || listing == nil {
		return WebsitePage{}, acquisitionurl.ErrInvalidURL
	}
	allowed := []string{domain.ArticleSite(listing.Hostname())}
	if err := allowedArticleURL(rawURL, &domain.FullerEvidencePolicy{AllowedHosts: allowed}); err != nil {
		return WebsitePage{}, ErrRedirectNotAllowed
	}
	if err := c.WebsiteAllowed(ctx, rawURL); err != nil {
		return WebsitePage{}, err
	}
	dispatched := 0
	client := c.pageClient(budget, allowed, nil, func() { dispatched++ })
	checkRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return ErrRedirectNotAllowed
		}
		return c.websiteRedirectAllowed(ctx, req)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return WebsitePage{}, acquisitionurl.ErrInvalidURL
	}
	request.Header.Set("User-Agent", PublicUserAgent())
	request.Header.Set("Accept", "text/html, application/xhtml+xml")
	request.Header.Set("Accept-Encoding", "gzip")
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, errArticleRefreshLimit) && dispatched >= WebsitePagesPerPoll {
			return WebsitePage{}, ErrTooManyRedirects
		}
		for _, known := range []error{ErrRedirectNotAllowed, ErrRobotsDisallowed, ErrRobotsUnavailable, errArticleRefreshLimit, errArticleRefreshTime} {
			if errors.Is(err, known) {
				return WebsitePage{}, known
			}
		}
		return WebsitePage{}, fetchError(err)
	}
	defer response.Body.Close()
	result := WebsitePage{RetryAfter: parseRetryAfter(response.Header.Get("Retry-After"), c.evidenceNow())}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("http_%d", response.StatusCode)
	}
	if !htmlContentType(response.Header.Get("Content-Type")) {
		return result, ErrNotHTML
	}
	body, _, err := readDocumentBody(response.Body, WebsitePageBodyLimit, false)
	if err != nil {
		return result, err
	}
	reader, err := charset.NewReader(bytes.NewReader(body), response.Header.Get("Content-Type"))
	if err != nil {
		return result, ErrNotHTML
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, WebsitePageBodyLimit))
	if err != nil {
		return result, fetchError(err)
	}
	result.Metadata = parseDecodedPageMetadata(decoded, titleHint...)
	return result, nil
}
