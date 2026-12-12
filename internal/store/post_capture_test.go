package store_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

func TestPostAndRSSShareCaptureRetryWithoutSharingText(t *testing.T) {
	for _, firstPost := range []bool{false, true} {
		name := "rss-first"
		if firstPost {
			name = "post-first"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db := database(t)
			rss, _ := enableFullerConnector(t, db, "alice", "retry-rss")
			postSource, _ := enableFullerConnector(t, db, "alice", "retry-post")
			postSource.Kind, postSource.URL = "bluesky", domain.BlueskyProfileURL("did:plc:abcdefghijklmnopqrstuvwx")
			var err error
			postSource, err = db.SaveSource(ctx, postSource, postSource.Version, now)
			if err != nil {
				t.Fatal(err)
			}
			rssReport := article("https://example.com/shared-article", "Fictional article with new evidence")
			post := rssReport
			post.Type, post.LinkedURL = "post", rssReport.URL
			post.URL = domain.BlueskyPostURL("did:plc:abcdefghijklmnopqrstuvwx", "post")
			source1, source2, report1, report2 := rss, postSource, rssReport, post
			if firstPost {
				source1, source2, report1, report2 = postSource, rss, post, rssReport
			}
			calls := 0
			client := feeds.Client{Now: func() time.Time { return now }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != rssReport.URL {
					t.Error("requested post instead of capture target", r.URL)
				}
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"300"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			})}}
			enricher := acquisition.Enricher{Client: client, EvidenceCache: db}
			first, err := enricher.EnrichReports(ctx, source1, []domain.Article{report1})
			if err != nil || calls != 1 || first[0].FullerEvidence.AttemptCount != 1 {
				t.Fatal("initial attempt was not persisted", first, err, calls)
			}
			second, err := enricher.EnrichReports(ctx, source2, []domain.Article{report2})
			if err != nil || calls != 1 || second[0].FullerEvidence != nil {
				t.Fatal("shared cooldown bypassed or copied another source capture", second, err, calls)
			}
			states, err := db.FullerEvidenceRetryStates(ctx, source2, []domain.Article{report2})
			state := states[rssReport.URL]
			if err != nil || len(states) != 1 || state.AttemptCount != 1 || !state.NextAttemptAt.Equal(now.Add(5*time.Minute)) {
				t.Fatal("retry not keyed by linked article", states, err)
			}
			other := source2
			other.OwnerID = "bob"
			states, err = db.FullerEvidenceRetryStates(ctx, other, []domain.Article{report2})
			if err != nil || len(states) != 0 {
				t.Fatal("retry crossed owner scope", states, err)
			}
			textPost := post
			textPost.LinkedURL = ""
			states, err = db.FullerEvidenceRetryStates(ctx, postSource, []domain.Article{textPost})
			if err != nil || len(states) != 0 {
				t.Fatal("text-only post gained a retry target", states, err)
			}
		})
	}
}
