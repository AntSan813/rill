package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
)

// A connector need not be the RSS implementation to retain fetch diagnostics
// and receive the common, post-fetch article enrichment.
type fixtureSourceConnector struct{}

func (fixtureSourceConnector) Fetch(_ context.Context, source domain.Source, at time.Time) (feeds.FetchResult, error) {
	return feeds.FetchResult{DroppedDates: 3, Reports: []domain.Article{{URL: "https://connector.example/article", Publisher: source.Name, Title: "Fictional AI connector report", Excerpt: "A short fixture summary.", PublishedAt: at.Add(-time.Hour)}}}, nil
}

func (fixtureSourceConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, nil
}

func TestCatalogRefreshEnrichesEveryConnectorAndKeepsDroppedDates(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx := context.Background()
	if err := s.Store.EnsureCatalog(ctx, []feeds.Feed{{Name: "Connector diagnostics", URL: "https://connector.example/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil || len(sources) != 1 {
		t.Fatal(sources, err)
	}
	source := sources[0]
	source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"connector.example"}}
	if _, err := s.Store.SaveSource(ctx, source, source.Version, now); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.FeedClient = feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.String() != "https://connector.example/article" {
			t.Errorf("unexpected request %s", r.URL)
		}
		body := `<html><article>` + strings.Repeat("Fictional AI measurements describe the evidence and its limitations. ", 30) + `</article></html>`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	s.Connectors = acquisition.Registry{"rss": fixtureSourceConnector{}}
	result, err := s.RefreshSources(ctx)
	if err != nil || result.Import.Added != 1 || calls.Load() != 1 || len(result.Feeds) != 1 || result.Feeds[0].DroppedDates == nil || *result.Feeds[0].DroppedDates != 3 {
		t.Fatal("common fetch result or enrichment was lost", result, err, calls.Load())
	}
	runs, err := s.Store.Fetches(ctx)
	if err != nil || len(runs) != 1 || runs[0].DroppedDates == nil || *runs[0].DroppedDates != 3 {
		t.Fatal("fetch run lost connector diagnostics", runs, err)
	}
	report, err := s.Store.Report(ctx, domain.Hash("https://connector.example/article"))
	if err != nil || report.Report.FullerEvidence == nil || report.Report.FullerEvidence.Status != "acquired" || report.Report.FullerEvidence.Text == "" {
		t.Fatal("non-RSS implementation skipped article enrichment", report, err)
	}
}
