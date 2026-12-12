package feeds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestFullArticleTransientRetryWaitsThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	clock := articleFixtureTime
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if calls.Load() == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<article>" + articleFixtureText + "</article>"))
	})
	client.Now = func() time.Time { return clock }
	source, report := permittedSource(), feedReport()
	first := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
	if first.FullerEvidence.Status != "fetch_failed" || first.FullerEvidence.FailureCode != "transient_http_503" {
		t.Fatalf("failure not classified as transient: %+v", first.FullerEvidence)
	}
	cached := map[string]domain.Article{report.URL: first}
	clock = clock.Add(time.Minute - time.Nanosecond)
	early := client.EnrichReports(context.Background(), source, []domain.Article{report}, cached)[0]
	if calls.Load() != 1 || domain.JSONHash(early.FullerEvidence) != domain.JSONHash(first.FullerEvidence) {
		t.Fatal("backoff allowed an early retry", calls.Load())
	}
	clock = clock.Add(time.Nanosecond)
	second := client.EnrichReports(context.Background(), source, []domain.Article{report}, cached)[0]
	if calls.Load() != 2 || second.FullerEvidence.Status != "acquired" {
		t.Fatal("transient failure never retried", calls.Load(), second.FullerEvidence)
	}
}

func TestFullArticlePermanentFailureRechecksOnlyOnce(t *testing.T) {
	var calls atomic.Int32
	clock := articleFixtureTime
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(http.StatusForbidden) })
	client.Now = func() time.Time { return clock }
	source, report := permittedSource(), feedReport()
	first := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
	if first.FullerEvidence.FailureCode != "permanent_http_403" {
		t.Fatalf("failure not classified as permanent: %+v", first.FullerEvidence)
	}
	cached := map[string]domain.Article{report.URL: first}
	clock = clock.Add(24*time.Hour - time.Nanosecond)
	client.EnrichReports(context.Background(), source, []domain.Article{report}, cached)
	if calls.Load() != 1 {
		t.Fatal("permanent failure retried early", calls.Load())
	}
	clock = clock.Add(time.Nanosecond)
	recheck := client.EnrichReports(context.Background(), source, []domain.Article{report}, cached)[0]
	if calls.Load() != 2 {
		t.Fatal("permanent failure missed its single recheck", calls.Load())
	}
	cached[report.URL] = recheck
	clock = clock.Add(48 * time.Hour)
	client.EnrichReports(context.Background(), source, []domain.Article{report}, cached)
	if calls.Load() != 2 {
		t.Fatal("permanent failure kept retrying", calls.Load())
	}
}

func TestFullArticleRetryAfterOverridesBackoff(t *testing.T) {
	for _, header := range []string{"120", articleFixtureTime.Add(3 * time.Hour).Format(http.TimeFormat)} {
		t.Run(header, func(t *testing.T) {
			var calls atomic.Int32
			client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if calls.Load() == 1 {
					w.Header().Set("Retry-After", header)
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<article>" + articleFixtureText + "</article>"))
			})
			clock := articleFixtureTime
			client.Now = func() time.Time { return clock }
			source, report := permittedSource(), feedReport()
			first := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
			expected := clock.Add(2 * time.Minute)
			if header != "120" {
				expected = clock.Add(3 * time.Hour)
			}
			if first.FullerEvidence.FailureCode != "transient_http_429" || !first.FullerEvidence.NextAttemptAt.Equal(expected) {
				t.Fatal("Retry-After was ignored", first.FullerEvidence)
			}
			cache := map[string]domain.Article{report.URL: first}
			clock = expected.Add(-time.Nanosecond)
			client.EnrichReports(context.Background(), source, []domain.Article{report}, cache)
			if calls.Load() != 1 {
				t.Fatal("rate-limited page retried before Retry-After", calls.Load())
			}
			clock = expected
			second := client.EnrichReports(context.Background(), source, []domain.Article{report}, cache)[0]
			if calls.Load() != 2 || second.FullerEvidence.Status != "acquired" {
				t.Fatal("rate-limited page never retried", calls.Load(), second.FullerEvidence)
			}
		})
	}
}

func TestFullArticleTransientBackoffIsPersistedAndCapped(t *testing.T) {
	client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	clock := articleFixtureTime
	client.Now = func() time.Time { return clock }
	source, report := permittedSource(), feedReport()
	cache := map[string]domain.Article{}
	for i, minutes := range []int{1, 2, 4, 8, 16, 32, 60, 60, 60} {
		value := client.EnrichReports(context.Background(), source, []domain.Article{report}, cache)[0]
		capture := value.FullerEvidence
		if capture.AttemptCount != i+1 || capture.NextAttemptAt.Sub(clock) != time.Duration(minutes)*time.Minute {
			t.Fatal("exponential backoff lost the persisted attempt count or cap", i, capture)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var persisted domain.Article
		if err = json.Unmarshal(raw, &persisted); err != nil {
			t.Fatal(err)
		}
		cache[report.URL] = persisted
		clock = capture.NextAttemptAt
	}
}

func TestFullArticlePermanentRefusalsAndUnsupportedType(t *testing.T) {
	for _, status := range []int{401, 403, 404, 410, 402, 451, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			client := localArticleClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"detail":"not HTML"}`))
			})
			source, report := permittedSource(), feedReport()
			captured := client.EnrichReports(context.Background(), source, []domain.Article{report}, nil)[0]
			if !strings.HasPrefix(captured.FullerEvidence.FailureCode, "permanent_") || captured.FullerEvidence.HasText() {
				t.Fatal("permanent refusal was not classified", captured.FullerEvidence)
			}
			client.EnrichReports(context.Background(), source, []domain.Article{report}, map[string]domain.Article{report.URL: captured})
			if calls.Load() != 1 {
				t.Fatal("permanent refusal was retried immediately", calls.Load())
			}
		})
	}
}
