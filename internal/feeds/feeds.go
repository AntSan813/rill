package feeds

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	DefaultPublicOrigin = "https://github.com/AntSan813/rill"
	UserAgent           = "Rill/1.0 (+" + DefaultPublicOrigin + ")"
	FeedRequestTimeout  = 20 * time.Second
	DefaultMaxItems     = 20 // Keep each configured acquisition batch to an ordinary feed's newest items.
	// The observed 3.8 MiB Vercel feed needs room to grow. Both the wire and
	// decoded body remain bounded, including publishers omitting gzip headers.
	FeedBodyLimit = 8 << 20
)

// PublicUserAgent derives the outbound User-Agent from FINALFM_PUBLIC_ORIGIN
// (or RILL_PUBLIC_ORIGIN), falling back to the public repository URL when unset.
func PublicUserAgent() string {
	for _, key := range []string{"RILL_PUBLIC_ORIGIN", "FINALFM_PUBLIC_ORIGIN"} {
		if origin := strings.TrimRight(strings.TrimSpace(os.Getenv(key)), "/"); origin != "" {
			return "Rill/1.0 (+" + origin + ")"
		}
	}
	return UserAgent
}

type Feed struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func Defaults() []Feed {
	return []Feed{{Name: "OpenAI", URL: "https://openai.com/news/rss.xml"}, {Name: "Google", URL: "https://blog.google/rss/"}, {Name: "TechCrunch", URL: "https://techcrunch.com/category/artificial-intelligence/feed/"}}
}

type Client struct {
	HTTP           *http.Client
	MaxItems       int
	Now            func() time.Time
	BlueskyAPI     string // Empty uses the public AppView; explicit clients can use a local fixture API.
	ArticleLimits  FullerEvidenceLimits
	ArticleRetries ArticleRetryStore
	Robots         *Robots
}

type PreviewItem struct {
	Title             string    `json:"title"`
	Summary           string    `json:"summary"`
	SummaryWords      int       `json:"summary_words"`
	URL               string    `json:"url"`
	LinkedURL         string    `json:"linked_url,omitempty"`
	FullArticleInFeed bool      `json:"full_article_in_feed"`
	FullArticleWords  int       `json:"full_article_words"`
	PublishedAt       time.Time `json:"published_at,omitzero"`
}

// FetchResult retains diagnostics even when no usable report can be imported.
type FetchResult struct {
	Reports []domain.Article
	// Count all missing/unparseable item dates before MaxItems; future dates
	// and other normalization failures do not count as date parsing failures.
	DroppedDates int
}

type parsedItem struct {
	report  domain.Article
	preview PreviewItem
	capture *domain.FullerEvidence
}

type feedText struct {
	rich string
	// The former XML string decoder saw only direct character data. Keep that
	// view until the exact old excerpt has been hashed for import-time migration.
	legacy string
}

func (value *feedText) UnmarshalXML(decoder *xml.Decoder, start xml.StartElement) error {
	var body strings.Builder
	var legacy strings.Builder
	depth := 1
	for depth > 0 {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.CharData:
			body.Write(token)
			if depth == 1 {
				legacy.Write(token)
			}
		case xml.StartElement:
			depth++
			body.WriteString("<" + token.Name.Local)
			for _, attr := range token.Attr {
				body.WriteString(" " + attr.Name.Local + `="` + html.EscapeString(attr.Value) + `"`)
			}
			body.WriteString(">")
		case xml.EndElement:
			depth--
			if depth > 0 {
				body.WriteString("</" + token.Name.Local + ">")
			}
		}
	}
	*value = feedText{rich: body.String(), legacy: legacy.String()}
	return nil
}

type item struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	Description feedText `xml:"description"`
	Content     feedText `xml:"encoded"`
	Date        string   `xml:"pubDate"`
	DCDate      string   `xml:"http://purl.org/dc/elements/1.1/ date"`
}
type atomEntry struct {
	Title string `xml:"title"`
	Links []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
	Summary   feedText `xml:"summary"`
	Content   feedText `xml:"content"`
	Published string   `xml:"published"`
	Updated   string   `xml:"updated"`
}

var tags = regexp.MustCompile(`<[^>]*>`)

func Clean(value string) string {
	return clean(value, 1500)
}

func clean(value string, limit int) string {
	value = html.UnescapeString(tags.ReplaceAllString(value, " "))
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > limit {
		value = string(runes[:limit])
	}
	return value
}

func reportText(summary, content string) string {
	summary, content = clean(summary, 4000), clean(content, 4000)
	if len([]rune(content)) > len([]rune(summary)) {
		return content
	}
	return summary
}

func parseTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	// time.Parse fabricates a zero-offset location for unknown abbreviations,
	// and recognizes local ones differently depending on the machine's TZ.
	// These publisher-supplied US abbreviations have explicit fixed offsets.
	if parts := strings.Fields(raw); len(parts) > 0 {
		zone := parts[len(parts)-1]
		if offset, ok := map[string]string{"EDT": "-0400", "EST": "-0500", "CDT": "-0500", "CST": "-0600", "MDT": "-0600", "MST": "-0700", "PDT": "-0700", "PST": "-0800"}[zone]; ok {
			raw = raw[:len(raw)-len(zone)] + offset
		}
	}
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339Nano, "Mon, 2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04 -0700", "2 Jan 2006 15:04:05 -0700"} {
		if value, err := time.Parse(layout, raw); err == nil {
			return value.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported publication time")
}

func Parse(data []byte, feed Feed, now time.Time, maxItems int) ([]domain.Article, error) {
	items, _, err := parseItems(data, feed, now, maxItems)
	if err != nil {
		return nil, err
	}
	reports := make([]domain.Article, len(items))
	for i, item := range items {
		reports[i] = item.report
	}
	return reports, nil
}

type feedDocument struct {
	XMLName xml.Name
	Title   string `xml:"title"`
	Channel struct {
		Title string `xml:"title"`
		Items []item `xml:"item"`
	} `xml:"channel"`
	Entries []atomEntry `xml:"entry"`
}

type rawFeedTokens struct{ decoder *xml.Decoder }

func (tokens rawFeedTokens) Token() (xml.Token, error) { return tokens.decoder.RawToken() }

func decodeFeedDocument(decoder *xml.Decoder, document *feedDocument) error {
	if err := decoder.Decode(document); err != nil {
		return err
	}
	// Decode stops after the root element. A feed is one complete document;
	// do not accept a second root or an appended HTML/error response.
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(token)) != "" {
				return ErrNotFeed
			}
		case xml.Comment, xml.ProcInst:
		default:
			return ErrNotFeed
		}
	}
}

func decodeFeed(data []byte) (feedDocument, error) {
	var document feedDocument
	if err := decodeFeedDocument(xml.NewDecoder(bytes.NewReader(data)), &document); err != nil {
		var syntax *xml.SyntaxError
		if !errors.As(err, &syntax) || !strings.HasPrefix(syntax.Msg, "invalid character entity ") {
			return feedDocument{}, ErrNotFeed
		}
		// Some feeds leave '&' unescaped in media URLs. The standard library
		// can leave malformed entities literal without resolving external ones.
		// Its outer strict decoder still checks nesting and namespace identity;
		// using the non-strict decoder's Token would invent missing end tags.
		raw := xml.NewDecoder(bytes.NewReader(data))
		raw.Strict = false
		document = feedDocument{}
		if err := decodeFeedDocument(xml.NewTokenDecoder(rawFeedTokens{raw}), &document); err != nil {
			return feedDocument{}, ErrNotFeed
		}
	}
	return document, nil
}

func parseItems(data []byte, feed Feed, now time.Time, maxItems int) ([]parsedItem, int, error) {
	document, err := decodeFeed(data)
	if err != nil {
		return nil, 0, err
	}
	return parseFeedItems(document, feed, now, maxItems)
}

func parseFeedItems(document feedDocument, feed Feed, now time.Time, maxItems int) ([]parsedItem, int, error) {
	if document.XMLName.Local != "rss" && document.XMLName.Local != "feed" {
		return nil, 0, ErrNotFeed
	}
	result := []parsedItem{}
	droppedDates := 0
	add := func(title, link string, summary, content feedText, date string) {
		stamp, err := parseTime(date)
		if err != nil {
			droppedDates++
			return
		}
		summaryText, contentText := extractFeedText(summary.rich), extractFeedText(content.rich)
		body, raw := summaryText, summary.rich
		if len([]rune(contentText)) > len([]rune(summaryText)) {
			body, raw = contentText, content.rich
		}
		excerpt := clean(reportText(summary.legacy, content.legacy), 4000)
		if len(strings.Fields(body)) < InFeedArticleMinimumWords {
			if len(strings.Fields(summaryText)) >= InFeedArticleMinimumWords {
				body, raw = summaryText, summary.rich
			} else if len(strings.Fields(contentText)) >= InFeedArticleMinimumWords {
				body, raw = contentText, content.rich
			}
		}
		article := domain.Article{URL: strings.TrimSpace(link), Publisher: feed.Name, Title: Clean(title), Excerpt: excerpt, PublishedAt: stamp}
		article.Labels = curation.Labels(article.Title, article.Excerpt)
		article, err = domain.NormalizeArticle(article, now)
		if err == nil {
			if summaryText == "" {
				summaryText = contentText
			}
			words := len(strings.Fields(body))
			value := parsedItem{report: article, preview: PreviewItem{Title: article.Title, Summary: clean(summaryText, 4000), SummaryWords: len(strings.Fields(summaryText)), URL: article.URL, FullArticleInFeed: words >= InFeedArticleMinimumWords, FullArticleWords: words, PublishedAt: article.PublishedAt}}
			if value.preview.FullArticleInFeed {
				runes := []rune(body)
				text := string(runes[:min(len(runes), domain.FullerEvidenceTextLimit)])
				value.capture = &domain.FullerEvidence{Status: "in_feed", URL: article.URL, Extractor: "feed-text-v1", Text: text, ContentSHA256: domain.SHA256Bytes([]byte(raw)), TextSHA256: domain.SHA256Bytes([]byte(text)), FeedExcerptSHA256: domain.SHA256Bytes([]byte(article.Excerpt)), Truncated: len(runes) > domain.FullerEvidenceTextLimit}
			}
			result = append(result, value)
		}
	}
	for _, value := range document.Channel.Items {
		date := value.Date
		if strings.TrimSpace(date) == "" {
			date = value.DCDate
		}
		add(value.Title, value.Link, value.Description, value.Content, date)
	}
	for _, value := range document.Entries {
		link := ""
		for _, candidate := range value.Links {
			if candidate.Rel == "" || candidate.Rel == "alternate" {
				link = candidate.Href
				break
			}
		}
		date := value.Published
		if strings.TrimSpace(date) == "" {
			date = value.Updated
		}
		add(value.Title, link, value.Summary, value.Content, date)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].report.PublishedAt.After(result[j].report.PublishedAt) })
	if maxItems > 0 && len(result) > maxItems {
		result = result[:maxItems]
	}
	if len(result) == 0 && len(document.Channel.Items)+len(document.Entries) > 0 {
		return nil, droppedDates, ErrNoUsableItems
	}
	return result, droppedDates, nil
}

func (c Client) Fetch(ctx context.Context, feed Feed, now time.Time) ([]domain.Article, error) {
	data, err := c.fetchData(ctx, feed)
	if err != nil {
		return nil, err
	}
	return Parse(data.Body, feed, now, c.MaxItems)
}

func (c Client) Preview(ctx context.Context, feed Feed, now time.Time) ([]PreviewItem, error) {
	data, err := c.fetchData(ctx, feed)
	if err != nil {
		return nil, err
	}
	_, result, err := ParsePreview(data.Body, feed, now)
	return result, err
}

// FetchSource attaches provenance before the parsed capture enters the report
// model. Generic feed imports retain their existing bounded excerpt behavior.
func (c Client) FetchSource(ctx context.Context, source domain.Source, now time.Time) ([]domain.Article, error) {
	result, err := c.FetchSourceResult(ctx, source, now)
	return result.Reports, err
}

func (c Client) FetchSourceResult(ctx context.Context, source domain.Source, now time.Time) (FetchResult, error) {
	feed := Feed{Name: source.PublisherName(), URL: source.URL}
	data, err := c.fetchData(ctx, feed)
	if err != nil {
		return FetchResult{}, err
	}
	items, droppedDates, err := parseItems(data.Body, feed, now, c.MaxItems)
	if err != nil {
		return FetchResult{DroppedDates: droppedDates}, err
	}
	result := make([]domain.Article, len(items))
	for i, item := range items {
		report := item.report
		if capture := item.capture; capture != nil && source.Kind == "rss" && source.Access == "public" && source.ID != "" && source.Version > 0 {
			capture.SourceID, capture.SourceVersion, capture.PolicySHA256 = source.ID, source.Version, source.InFeedEvidenceHash()
			capture.CheckedAt, capture.AcquiredAt = c.evidenceNow(), c.evidenceNow()
			report.FullerEvidence = capture
			report.Excerpt = item.preview.Summary
			report.Labels = curation.Labels("", curation.ClassificationText(report))
		}
		result[i] = report
	}
	return FetchResult{Reports: result, DroppedDates: droppedDates}, nil
}

type documentOptions struct {
	accept        string
	bodyLimit     int
	truncate      bool
	allowStatus   bool
	checkRedirect func(*http.Request, []*http.Request) error
}

func (c Client) fetchData(ctx context.Context, feed Feed) (Document, error) {
	return c.fetchDocument(ctx, feed.URL, documentOptions{bodyLimit: FeedBodyLimit})
}

// fetchDocument keeps feeds, discovery, Website listings and robots on the
// same guarded transport and bounded gzip reader. Explicit HTTP clients are
// the existing local-fixture seam; runtime always uses publicHTTPClient.
func (c Client) fetchDocument(ctx context.Context, rawURL string, options documentOptions) (Document, error) {
	client := c.HTTP
	if client == nil {
		if err := acquisitionurl.Validate(rawURL); err != nil {
			return Document{}, err
		}
		client = publicHTTPClient
	}
	bounded := *client
	if bounded.Timeout <= 0 || bounded.Timeout > FeedRequestTimeout {
		bounded.Timeout = FeedRequestTimeout
	}
	if options.checkRedirect != nil {
		bounded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) > HTTPRedirectLimit {
				return ErrTooManyRedirects
			}
			if client.CheckRedirect != nil {
				if err := client.CheckRedirect(req, via); err != nil {
					return err
				}
			}
			req.Header.Del("Referer")
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			return options.checkRedirect(req, via)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Document{}, acquisitionurl.ErrInvalidURL
	}
	req.Header.Set("User-Agent", PublicUserAgent())
	req.Header.Set("Accept-Encoding", "gzip")
	if options.accept != "" {
		req.Header.Set("Accept", options.accept)
	}
	response, err := bounded.Do(req)
	if err != nil {
		return Document{}, fetchError(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && !options.allowStatus {
		return Document{}, fmt.Errorf("http_%d", response.StatusCode)
	}
	data, wireBytes, err := readDocumentBody(response.Body, options.bodyLimit, options.truncate)
	if err != nil {
		return Document{}, err
	}
	finalURL := req.URL
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL
	}
	return Document{Body: data, WireBytes: wireBytes, ContentType: response.Header.Get("Content-Type"), URL: finalURL, StatusCode: response.StatusCode, Headers: response.Header.Clone()}, nil
}

func readDocumentBody(body io.Reader, limit int, truncate bool) ([]byte, int, error) {
	data, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	wireBytes := len(data)
	if err != nil {
		return nil, wireBytes, fetchError(err)
	}
	if len(data) > limit {
		if !truncate {
			return nil, wireBytes, ErrTooLarge
		}
		data = data[:limit]
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, wireBytes, ErrNotFeed
		}
		defer reader.Close()
		data, err = io.ReadAll(io.LimitReader(reader, int64(limit)+1))
		if len(data) > limit {
			if !truncate {
				return nil, wireBytes, ErrTooLarge
			}
			return data[:limit], wireBytes, nil
		}
		if err != nil {
			return nil, wireBytes, ErrNotFeed
		}
	}
	return data, wireBytes, nil
}
