package acquisition

import (
	"context"
	"errors"
	"mime"
	"net/url"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

type Discovery struct {
	Source       domain.Source       `json:"source"`
	Items        []feeds.PreviewItem `json:"items"`
	Alternatives []Alternative       `json:"alternatives"`
}

type Alternative struct {
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// Discover finds a feed first, then falls back to following a Website listing.
// Network access uses the same guarded, bounded path as scheduled acquisition.
func Discover(ctx context.Context, client feeds.Client, rawURL string, now time.Time) (Discovery, error) {
	if err := acquisitionurl.Validate(rawURL); err != nil {
		return Discovery{}, err
	}
	address, _ := url.Parse(rawURL)
	if strings.EqualFold(address.Hostname(), "bsky.app") {
		if _, explicit := feeds.BlueskyActor(rawURL); explicit {
			return (Bluesky{Client: client}).Inspect(ctx, domain.Source{URL: rawURL}, now)
		}
	}
	document, err := client.ReadDocument(ctx, rawURL)
	if err != nil {
		return Discovery{}, err
	}
	result, err := discoverFeed(document, now)
	if ctx.Err() != nil {
		return Discovery{}, ctx.Err()
	}
	if !errors.Is(err, feeds.ErrNotFeed) {
		return result, err
	}
	mediaType, _, _ := mime.ParseMediaType(document.ContentType)
	if mediaType != "text/html" && mediaType != "application/xhtml+xml" {
		return Discovery{}, feeds.ErrNotHTML
	}
	links := feeds.FeedLinks(document)
	for i, link := range links {
		if err := ctx.Err(); err != nil {
			return Discovery{}, err
		}
		candidate, err := client.ReadDocument(ctx, link)
		if err != nil {
			if ctx.Err() != nil {
				return Discovery{}, err
			}
			continue
		}
		result, err := discoverFeed(candidate, now)
		if ctx.Err() != nil {
			return Discovery{}, ctx.Err()
		}
		if err != nil {
			continue
		}
		for j, other := range links {
			if j != i {
				result.Alternatives = append(result.Alternatives, Alternative{Kind: "rss", URL: other})
			}
		}
		result.Alternatives = append(result.Alternatives, Alternative{Kind: "website", URL: rawURL, Title: "Follow the page instead"})
		return result, nil
	}
	if ctx.Err() != nil {
		return Discovery{}, ctx.Err()
	}
	if document.WireBytes > feeds.WebsiteListingBodyLimit || len(document.Body) > feeds.WebsiteListingBodyLimit {
		return Discovery{}, feeds.ErrTooLarge
	}
	return (Website{Client: client}).inspectDocument(client.WithWebsitePreviewBudget(ctx), domain.Source{}, document, now)
}

// Inspect preserves feed-only semantics for an explicitly selected RSS draft.
func (rss RSS) Inspect(ctx context.Context, source domain.Source, now time.Time) (Discovery, error) {
	document, err := rss.Client.ReadDocument(ctx, source.URL)
	if err != nil {
		return Discovery{}, err
	}
	return discoverFeed(document, now)
}

func discoverFeed(document feeds.Document, now time.Time) (Discovery, error) {
	name, items, err := feeds.ParsePreview(document.Body, feeds.Feed{Name: document.URL.Hostname()}, now)
	if err != nil {
		return Discovery{}, err
	}
	address := *document.URL
	address.Host = strings.ToLower(address.Host)
	address.Fragment = ""
	return Discovery{
		Source:       domain.Source{Kind: "rss", URL: address.String(), Name: name},
		Items:        items,
		Alternatives: []Alternative{},
	}, nil
}
