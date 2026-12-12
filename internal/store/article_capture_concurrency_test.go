package store_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

type retryAdmissionReader struct {
	*store.Store
	sourceID string
	admitted chan struct{}
	once     sync.Once
}

func (reader *retryAdmissionReader) FullerEvidenceRetryStates(ctx context.Context, source domain.Source, reports []domain.Article) (map[string]feeds.ArticleRetryState, error) {
	states, err := reader.Store.FullerEvidenceRetryStates(ctx, source, reports)
	if source.ID == reader.sourceID {
		// Signal only after the second caller has read its admission snapshot.
		// The first HTTP response cannot finish (or persist) before this read.
		reader.once.Do(func() { close(reader.admitted) })
	}
	return states, err
}

func TestArticleCaptureConcurrentRetryAdmission(t *testing.T) {
	for _, fixture := range []struct {
		status      int
		preparation bool
	}{
		{http.StatusForbidden, false}, {http.StatusServiceUnavailable, false},
		{http.StatusForbidden, true}, {http.StatusServiceUnavailable, true},
	} {
		firstPath := "refresh"
		if fixture.preparation {
			firstPath = "preparation"
		}
		t.Run(firstPath+"/"+http.StatusText(fixture.status), func(t *testing.T) {
			status := fixture.status
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			db := database(t)
			var sources []domain.Source
			var connections []domain.Connection
			for _, name := range []string{"first", "second"} {
				source, connection := enableFullerConnector(t, db, "alice", name)
				sources, connections = append(sources, source), append(connections, connection)
			}
			report := article("https://example.com/concurrent-retry", "Atlas releases an open language model for developers")
			delay, classification := time.Minute, "transient_"
			if status == http.StatusForbidden {
				delay, classification = 24*time.Hour, "permanent_"
			}
			clock := now.Add(delay)
			seed := report
			seed.FullerEvidence = &domain.FullerEvidence{
				SourceID: sources[0].ID, SourceVersion: sources[0].Version, PolicySHA256: sources[0].FullerEvidencePolicyHash(),
				URL: report.URL, Status: "fetch_failed", FailureCode: fmt.Sprintf("%shttp_%d", classification, status),
				AttemptCount: 1, CheckedAt: now, NextAttemptAt: clock,
			}
			if _, err := db.ImportSource(ctx, sources[0], connections[:1], []domain.Article{seed}, 0, now); err != nil {
				t.Fatal(err)
			}
			reader := &retryAdmissionReader{Store: db, sourceID: sources[1].ID, admitted: make(chan struct{})}
			firstStarted := make(chan struct{})
			var calls atomic.Int32
			publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					close(firstStarted)
					select {
					case <-reader.admitted:
					case <-r.Context().Done():
						return
					}
				}
				w.WriteHeader(status)
			}))
			defer publisher.Close()
			local, _ := url.Parse(publisher.URL)
			client := feeds.Client{Now: func() time.Time { return clock }, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: fullerRoundTrip(func(r *http.Request) (*http.Response, error) {
				mapped := r.Clone(r.Context())
				mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
				response, err := publisher.Client().Transport.RoundTrip(mapped)
				if response != nil {
					response.Request = r
				}
				return response, err
			})}}
			enricher := acquisition.Enricher{Client: client, EvidenceCache: reader}
			var requests []feeds.ArticleCaptureRequest
			if fixture.preparation {
				stories, err := db.Stories(ctx)
				if err != nil || len(stories) != 1 {
					t.Fatal(stories, err)
				}
				channel := domain.DefaultChannel()
				channel.OwnerID, channel.SourceIDs = sources[0].OwnerID, []string{sources[0].ID}
				requests, err = db.FullerEvidenceCandidates(ctx, channel, stories[0], clock)
				if err != nil || len(requests) != 1 {
					t.Fatal("missing preparation candidate", requests, err)
				}
			}
			done := make(chan error, 2)
			run := func(i int) {
				if i == 0 && fixture.preparation {
					preparationClient := client
					preparationClient.ArticleRetries = reader
					preparation := feeds.ArticlePreparation{Client: preparationClient}
					preparation.CaptureMissing(ctx, requests, db.SaveFullerEvidence)
					done <- nil
					return
				}
				incoming := report
				if i == 1 {
					// Both callers must reserve the same canonical identity.
					incoming.URL += "?utm_source=other#fragment"
				}
				values, err := enricher.EnrichReports(ctx, sources[i], []domain.Article{incoming})
				if err == nil {
					_, err = db.ImportSource(ctx, sources[i], connections[i:i+1], values, 0, clock)
				}
				done <- err
			}
			go run(0)
			select {
			case <-firstStarted:
			case <-ctx.Done():
				t.Fatal("first retry did not reach the publisher")
			}
			go run(1)
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("concurrent callers dispatched the same due retry %d times; want 1", got)
			}
			states, err := db.FullerEvidenceRetryStates(ctx, sources[0], []domain.Article{report})
			if err != nil {
				t.Fatal(err)
			}
			state := states[report.URL]
			if state.AttemptCount != 2 || status == http.StatusForbidden && (!state.Terminal || !state.PermanentRechecked) || status == http.StatusServiceUnavailable && (state.Terminal || !state.NextAttemptAt.After(clock)) {
				t.Fatalf("retry result was not persisted before releasing admission: %+v", state)
			}
		})
	}
}
