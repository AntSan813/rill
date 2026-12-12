package acquisition

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

const (
	// WebsiteCacheSaveTimeout retains observed retry state after a source deadline without unbounded cleanup.
	WebsiteCacheSaveTimeout = 2 * time.Second
)

type WebsiteLinkStore interface {
	WebsiteLinks(context.Context, string, string, []string) (map[string]domain.WebsiteLink, bool, error)
	SaveWebsiteLinks(context.Context, string, string, []domain.WebsiteLink) error
}

type Website struct {
	Client feeds.Client
	Links  WebsiteLinkStore
}

func (website Website) Fetch(ctx context.Context, source domain.Source, now time.Time) (feeds.FetchResult, error) {
	if website.Links == nil {
		return feeds.FetchResult{}, errors.New("website_cache_unavailable")
	}
	ctx = website.Client.WithWebsitePollBudget(ctx)
	document, err := website.Client.ReadWebsiteListing(ctx, source.URL)
	if err != nil {
		return feeds.FetchResult{}, err
	}
	links, _, err := feeds.ListingLinks(document.Body, document.URL, websitePattern(source))
	if err != nil {
		return feeds.FetchResult{}, err
	}
	listingURL, err := domain.CanonicalURL(source.URL)
	if err != nil {
		return feeds.FetchResult{}, err
	}
	currentURLs := make([]string, len(links))
	for i, link := range links {
		currentURLs[i] = link.URL
	}
	known, anyRows, err := website.Links.WebsiteLinks(ctx, source.ID, listingURL, currentURLs)
	if err != nil {
		return feeds.FetchResult{}, err
	}
	if known == nil {
		known = map[string]domain.WebsiteLink{}
	}
	changed := map[string]domain.WebsiteLink{}
	for _, link := range links {
		if _, exists := known[link.URL]; !exists {
			known[link.URL] = domain.WebsiteLink{URL: link.URL, FirstSeen: now.UTC(), Baseline: !anyRows, Status: "pending", Title: link.Title}
			changed[link.URL] = known[link.URL]
		}
	}
	pending := make([]domain.WebsiteLink, 0, len(links))
	for _, current := range links {
		link := known[current.URL]
		if link.Status == "pending" && !now.Before(link.NextAttempt) {
			pending = append(pending, link)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if !pending[i].FirstSeen.Equal(pending[j].FirstSeen) {
			return pending[i].FirstSeen.Before(pending[j].FirstSeen)
		}
		return pending[i].URL < pending[j].URL
	})
	for _, link := range pending[:min(len(pending), feeds.WebsitePagesPerPoll)] {
		page, pageErr := website.Client.ReadWebsitePage(ctx, link.URL, document.URL.String(), link.Title)
		if errors.Is(ctx.Err(), context.Canceled) {
			break
		}
		if pageErr == nil {
			link.Title, link.Excerpt, link.PublishedAt = page.Metadata.Title, page.Metadata.Description, page.Metadata.PublishedAt
			link.Status, link.Failure, link.NextAttempt = "item", "", time.Time{}
			if link.Title == "" {
				link.Status, link.Failure = "skipped", "no_title"
			}
		} else if isWebsiteBudgetFailure(pageErr.Error()) {
			// An exhausted shared refresh budget did not dispatch this page.
			break
		} else {
			link.Failure = pageErr.Error()
			if retryWebsiteFailure(link.Failure) {
				link.Attempts++
				link.NextAttempt = now.Add(feeds.WebsitePageRetryDelay(link.Attempts))
				if page.RetryAfter.After(link.NextAttempt) {
					link.NextAttempt = page.RetryAfter
				}
				if limit := now.Add(feeds.WebsiteRetryMaxDelay); link.NextAttempt.After(limit) {
					link.NextAttempt = limit
				}
			} else {
				link.Status, link.NextAttempt = "skipped", time.Time{}
			}
		}
		known[link.URL] = link
		changed[link.URL] = link
		if ctx.Err() != nil {
			break
		}
	}
	values := make([]domain.WebsiteLink, 0, len(changed))
	for _, link := range changed {
		values = append(values, link)
	}
	// Keep a timed-out request from erasing its observed baseline and backoff.
	persist := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		persist, cancel = context.WithTimeout(context.WithoutCancel(ctx), WebsiteCacheSaveTimeout)
		defer cancel()
	}
	if len(values) > 0 {
		if err := website.Links.SaveWebsiteLinks(persist, source.ID, listingURL, values); err != nil {
			return feeds.FetchResult{}, err
		}
	}
	if ctx.Err() != nil {
		return feeds.FetchResult{}, ctx.Err()
	}
	return websiteReports(source, links, known, now, website.Client.MaxItems), nil
}

func retryWebsiteFailure(code string) bool {
	switch code {
	case "timeout", "unreachable", "robots_unavailable":
		return true
	}
	if status, err := strconv.Atoi(strings.TrimPrefix(code, "http_")); err == nil && strings.HasPrefix(code, "http_") {
		return status == 429 || status >= 500
	}
	return false
}

func isWebsiteBudgetFailure(code string) bool {
	return code == "refresh_request_limit" || code == "refresh_time_limit"
}

func websiteReports(source domain.Source, links []feeds.Link, known map[string]domain.WebsiteLink, now time.Time, limit int) feeds.FetchResult {
	result := feeds.FetchResult{Reports: []domain.Article{}}
	for _, current := range links {
		link := known[current.URL]
		if link.Status != "item" {
			continue
		}
		published := link.PublishedAt
		if published.IsZero() {
			if link.Baseline {
				result.DroppedDates++
				continue
			}
			published = link.FirstSeen
		}
		report, err := domain.NormalizeArticle(domain.Article{URL: link.URL, Publisher: source.PublisherName(), Title: link.Title, Excerpt: link.Excerpt, PublishedAt: published, AcquisitionScope: source.OwnerID}, now)
		if err != nil {
			continue
		}
		// Page metadata and its observation time freeze together. Later polls
		// re-emit identical input while ImportSource records its own observation.
		report.RetrievedAt = link.FirstSeen
		result.Reports = append(result.Reports, report)
	}
	sort.SliceStable(result.Reports, func(i, j int) bool { return result.Reports[i].PublishedAt.After(result.Reports[j].PublishedAt) })
	if limit <= 0 {
		limit = feeds.DefaultMaxItems
	}
	result.Reports = result.Reports[:min(len(result.Reports), limit)]
	return result
}

func (website Website) Preview(ctx context.Context, source domain.Source, now time.Time) ([]feeds.PreviewItem, error) {
	result, err := website.Inspect(ctx, source, now)
	return result.Items, err
}

// Inspect supplies the same draft metadata as discovery while retaining an
// explicitly selected path pattern. It never reads or writes the item cache.
func (website Website) Inspect(ctx context.Context, source domain.Source, now time.Time) (Discovery, error) {
	ctx = website.Client.WithWebsitePreviewBudget(ctx)
	document, err := website.Client.ReadWebsiteListing(ctx, source.URL)
	if err != nil {
		return Discovery{}, err
	}
	return website.inspectDocument(ctx, source, document, now)
}

func (website Website) inspectDocument(ctx context.Context, source domain.Source, document feeds.Document, _ time.Time) (Discovery, error) {
	if err := website.Client.WebsiteAllowed(ctx, document.URL.String()); err != nil {
		return Discovery{}, err
	}
	links, derived, err := feeds.ListingLinks(document.Body, document.URL, websitePattern(source))
	if err != nil {
		return Discovery{}, err
	}
	source.Kind, source.Access = "website", "public"
	source.URL, _ = domain.CanonicalURL(document.URL.String())
	pattern := websitePattern(source)
	if source.Website == nil {
		pattern = derived
	}
	source.Website = &domain.WebsiteConfig{LinkPattern: pattern}
	if source.Name == "" {
		metadata := feeds.PageMetadata(document.Body)
		source.Name = metadata.SiteName
		if source.Name == "" {
			source.Name = metadata.Title
		}
		if source.Name == "" {
			source.Name = document.URL.Hostname()
		}
		for len(source.Name) > domain.SourceNameLimit {
			_, size := utf8.DecodeLastRuneInString(source.Name)
			source.Name = source.Name[:len(source.Name)-size]
		}
	}
	items := make([]feeds.PreviewItem, 0, min(len(links), feeds.PreviewItemLimit))
	for i, link := range links[:min(len(links), feeds.PreviewItemLimit)] {
		item := feeds.PreviewItem{URL: link.URL, Title: link.Title}
		if i < feeds.WebsitePagesPerPoll {
			page, err := website.Client.ReadWebsitePage(ctx, link.URL, document.URL.String(), link.Title)
			if ctx.Err() != nil {
				return Discovery{}, ctx.Err()
			}
			if err == nil {
				item.Title, item.Summary, item.PublishedAt = page.Metadata.Title, page.Metadata.Description, page.Metadata.PublishedAt
				item.SummaryWords = len(strings.Fields(item.Summary))
			}
		}
		items = append(items, item)
	}
	return Discovery{Source: source, Items: items, Alternatives: []Alternative{}}, nil
}

func websitePattern(source domain.Source) string {
	if source.Website != nil {
		return source.Website.LinkPattern
	}
	return ""
}
