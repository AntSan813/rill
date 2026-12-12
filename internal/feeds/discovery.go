package feeds

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	// PreviewItemLimit keeps draft inspection brief without using the acquisition batch size.
	PreviewItemLimit = 10
	// DiscoveryFeedLimit bounds alternate-feed requests within the shared preview deadline.
	DiscoveryFeedLimit = 3
	// DiscoveryPageLimit bounds HTML parsing work while retaining ordinary feed declarations.
	DiscoveryPageLimit = 2 << 20
)

// Document retains redirect, media-type and body-size information for discovery.
type Document struct {
	Body        []byte
	WireBytes   int // Bytes read before gzip decoding, independently of Content-Length.
	ContentType string
	StatusCode  int
	Headers     http.Header
	URL         *url.URL
}

func (c Client) ReadDocument(ctx context.Context, rawURL string) (Document, error) {
	return c.fetchData(ctx, Feed{URL: rawURL})
}

// ParsePreview uses the same item normalization as acquisition, without capture
// or persistence. A feed's own title supplies its suggested source name.
func ParsePreview(data []byte, feed Feed, now time.Time) (string, []PreviewItem, error) {
	document, err := decodeFeed(data)
	if err != nil {
		return "", nil, err
	}
	name := document.Channel.Title
	if document.XMLName.Local == "feed" {
		name = document.Title
	}
	name = Clean(name)
	if name == "" {
		name = Clean(feed.Name)
	}
	for len(name) > domain.SourceNameLimit {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if feed.Name == "" {
		feed.Name = name
	}
	items, _, err := parseFeedItems(document, feed, now, PreviewItemLimit)
	if err != nil {
		return name, nil, err
	}
	result := make([]PreviewItem, len(items))
	for i, item := range items {
		result[i] = item.preview
	}
	return name, result, nil
}

// FeedLinks returns bounded distinct public RSS/Atom alternates in page
// order. Resolve relative links against the final response URL, not the pasted
// address, so a redirect cannot silently change their meaning.
func FeedLinks(doc Document) []string {
	if doc.URL == nil {
		return nil
	}
	reader, err := charset.NewReader(bytes.NewReader(doc.Body[:min(len(doc.Body), DiscoveryPageLimit)]), doc.ContentType)
	if err != nil {
		return nil
	}
	tokens := html.NewTokenizer(io.LimitReader(reader, DiscoveryPageLimit))
	tokens.SetMaxBuf(DiscoveryPageLimit)
	links := []string{}
	seen := map[string]bool{}
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return links
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			if token.Data != "link" {
				continue
			}
			var rel, mediaType, href string
			for _, attr := range token.Attr {
				switch attr.Key {
				case "rel":
					rel = attr.Val
				case "type":
					mediaType = attr.Val
				case "href":
					href = strings.TrimSpace(attr.Val)
				}
			}
			alternate := false
			for _, value := range strings.Fields(rel) {
				alternate = alternate || strings.EqualFold(value, "alternate")
			}
			mediaType, _, err = mime.ParseMediaType(mediaType)
			if !alternate || err != nil || (mediaType != "application/rss+xml" && mediaType != "application/atom+xml") || href == "" {
				continue
			}
			link, err := url.Parse(href)
			if err != nil {
				continue
			}
			link = doc.URL.ResolveReference(link)
			link.Fragment = ""
			value := link.String()
			if acquisitionurl.Validate(value) != nil || seen[value] {
				continue
			}
			seen[value] = true
			links = append(links, value)
			if len(links) == DiscoveryFeedLimit {
				return links
			}
		}
	}
}
