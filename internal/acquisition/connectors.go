// Package acquisition separates reusable source configurations from transports.
package acquisition

import (
	"context"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"fmt"
	"time"
)

type Connector interface {
	// Fetch runs inside the source deadline and retains import diagnostics.
	Fetch(context.Context, domain.Source, time.Time) (feeds.FetchResult, error)
	// Preview reads draft items without persistence.
	Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error)
}

// Inspector supplies discovery metadata using the same read-only preview path.
type Inspector interface {
	Inspect(context.Context, domain.Source, time.Time) (Discovery, error)
}

// Searcher optionally resolves a directory query into stable source identities.
type Searcher interface {
	Search(context.Context, string) ([]Candidate, error)
}

type Candidate struct {
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	Name        string `json:"name"`
	Handle      string `json:"handle"`
	Description string `json:"description"`
	Verified    bool   `json:"verified"`
	Bot         bool   `json:"bot"`
}

type Registry map[string]Connector

func (registry Registry) Fetch(ctx context.Context, source domain.Source, now time.Time) (feeds.FetchResult, error) {
	connector, ok := registry[source.Kind]
	if !ok {
		return feeds.FetchResult{}, fmt.Errorf("connector %q is not installed", source.Kind)
	}
	return connector.Fetch(ctx, source, now)
}

type FullerEvidenceReader interface {
	ReusableFullerEvidence(context.Context, domain.Source, []domain.Article) (map[string]domain.Article, error)
}

type FullerEvidenceRetryReader interface {
	FullerEvidenceRetryStates(context.Context, domain.Source, []domain.Article) (map[string]feeds.ArticleRetryState, error)
}

type RSS struct {
	Client feeds.Client
}

func (rss RSS) Fetch(ctx context.Context, source domain.Source, now time.Time) (feeds.FetchResult, error) {
	return rss.Client.FetchSourceResult(ctx, source, now)
}

func (rss RSS) Preview(ctx context.Context, source domain.Source, now time.Time) ([]feeds.PreviewItem, error) {
	return rss.Client.Preview(ctx, feeds.Feed{Name: source.Name, URL: source.URL}, now)
}

type Enricher struct {
	Client        feeds.Client
	EvidenceCache FullerEvidenceReader
}

func (enricher Enricher) EnrichReports(ctx context.Context, source domain.Source, reports []domain.Article) ([]domain.Article, error) {
	var reusable map[string]domain.Article
	var retries map[string]feeds.ArticleRetryState
	if enricher.EvidenceCache != nil {
		var err error
		reusable, err = enricher.EvidenceCache.ReusableFullerEvidence(ctx, source, reports)
		if err != nil {
			return nil, err
		}
		if reader, ok := enricher.EvidenceCache.(FullerEvidenceRetryReader); ok {
			retries, err = reader.FullerEvidenceRetryStates(ctx, source, reports)
			if err != nil {
				return nil, err
			}
		}
	}
	client := enricher.Client
	if retryStore, ok := enricher.EvidenceCache.(feeds.ArticleRetryStore); ok {
		client.ArticleRetries = retryStore
	}
	return client.EnrichReportsWithRetryStates(ctx, source, reports, reusable, retries), nil
}
