package store_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

func TestFullArticleRetryStateSurvivesRestartAndFeedEdits(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "retry.sqlite")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { db.Close() }()
			source, _ := fullerConnector(t, db, "", "retry")
			source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}}
			source, err = db.SaveSource(ctx, source, source.Version, now)
			if err != nil {
				t.Fatal(err)
			}
			connections, err := db.Connections(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if calls.Load() == 1 || status == http.StatusForbidden {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<article>"+strings.Repeat("Additional fictional article evidence. ", 20)+"</article>")
			}))
			defer publisher.Close()
			local, _ := url.Parse(publisher.URL)
			clock := now
			client := feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, Now: func() time.Time { return clock }, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				mapped := r.Clone(r.Context())
				mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
				resp, err := publisher.Client().Transport.RoundTrip(mapped)
				if resp != nil {
					resp.Request = r
				}
				return resp, err
			})}}
			report := article("https://example.com/retry-report", "Atlas releases an open language model for developers")
			first := client.EnrichReports(ctx, source, []domain.Article{report}, nil)
			if _, err = db.ImportSource(ctx, source, connections, first, 0, clock); err != nil {
				t.Fatal(err)
			}
			before, readErr := db.Stories(ctx)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(before) != 1 {
				t.Fatal("fixture did not classify a story", before)
			}
			next := first[0].FullerEvidence.NextAttemptAt
			if calls.Load() != 1 || first[0].FullerEvidence.AttemptCount != 1 || next.IsZero() {
				t.Fatal("first attempt did not persist retry metadata", calls.Load(), first[0].FullerEvidence)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			report.Excerpt = "A revised feed summary must not erase the same page's cooldown."
			cache, err := db.ReusableFullerEvidence(ctx, source, []domain.Article{report})
			if err != nil {
				t.Fatal(err)
			}
			if len(cache) != 1 {
				t.Fatal("restart or feed edit lost the capture retry decision", cache)
			}
			clock = next.Add(-time.Nanosecond)
			early := client.EnrichReports(ctx, source, []domain.Article{report}, cache)
			if calls.Load() != 1 || early[0].FullerEvidence.AttemptCount != 1 || !early[0].FullerEvidence.NextAttemptAt.Equal(next) {
				t.Fatal("persisted cooldown allowed an early retry", calls.Load(), early)
			}
			if _, err = db.ImportSource(ctx, source, connections, early, 0, clock); err != nil {
				t.Fatal(err)
			}
			before, _ = db.Stories(ctx)
			clock = next
			retry := client.EnrichReports(ctx, source, []domain.Article{report}, cache)
			if calls.Load() != 2 || retry[0].FullerEvidence.AttemptCount != 2 {
				t.Fatal("persisted attempt did not become eligible", calls.Load(), retry[0].FullerEvidence)
			}
			if status == http.StatusServiceUnavailable && retry[0].FullerEvidence.Status != "acquired" {
				t.Fatal("transient retry did not succeed", retry[0].FullerEvidence)
			}
			if status == http.StatusForbidden && !retry[0].FullerEvidence.PermanentRechecked {
				t.Fatal("permanent recheck was not retained")
			}
			if _, err = db.ImportSource(ctx, source, connections, retry, 0, clock); err != nil {
				t.Fatal(err)
			}
			after, _ := db.Stories(ctx)
			if len(before) != 1 || len(after) != 1 || before[0].Development() != after[0].Development() || !before[0].LatestPublishedAt.Equal(after[0].LatestPublishedAt) {
				t.Fatal("capture retry advanced story freshness", before, after)
			}
			cache, err = db.ReusableFullerEvidence(ctx, source, []domain.Article{report})
			if err != nil {
				t.Fatal(err)
			}
			clock = clock.Add(48 * time.Hour)
			client.EnrichReports(ctx, source, []domain.Article{report}, cache)
			if calls.Load() != 2 {
				t.Fatal("successful or permanently refused capture kept polling", calls.Load())
			}
		})
	}
}
