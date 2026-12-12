package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type countingWriter struct{ calls atomic.Int32 }

func (p *countingWriter) Info() providers.Info {
	return providers.Info{Name: "fixture-writer", Mode: "preview"}
}

func TestWorkerNeverWritesScriptsForActiveStations(t *testing.T) {
	s, h := setup(t, testSpeech{})
	writer := &countingWriter{}
	s.Producer.Text = writer
	old := importedShow(t, s, h)
	writer.calls.Store(0)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<rss><channel><item><title>Fictional AI research</title><link>https://example.com/background</link><description>Fresh evidence</description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`)
	}))
	defer feed.Close()
	s.Feeds, s.FeedClient = []feeds.Feed{{Name: "Fixture", URL: feed.URL}}, feeds.Client{HTTP: feed.Client()}
	for i := 0; i < 3; i++ {
		s.SyncNews(context.Background())
	}
	current, err := s.Store.LatestShow(context.Background(), "ai-tech")
	stories, readErr := s.Store.Stories(context.Background())
	if err != nil || readErr != nil || len(stories) != 2 || current.ID != old.ID || writer.calls.Load() != 0 || s.NewsStatus().LastSuccess.IsZero() || s.NewsStatus().Producing {
		t.Fatal("worker wrote dialogue or lost acquisition/history", current, stories, err, readErr)
	}
}

func (p *countingWriter) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	p.calls.Add(1)
	return (providers.Preview{}).GenerateJSON(ctx, r)
}

func TestAutomaticNewsKeepsChangedEvidenceUnwrittenUntilListening(t *testing.T) {
	s, h := setup(t, testSpeech{})
	writer := &countingWriter{}
	s.Producer.Text = writer
	var revision atomic.Int32
	revision.Store(1)
	var outage atomic.Bool
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if outage.Load() {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `<rss><channel><item><title>Fictional AI research announcement</title><link>https://example.com/automatic</link><description>Revision %d of the evidence.</description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`, revision.Load())
	}))
	defer feed.Close()
	s.Feeds, s.FeedClient = []feeds.Feed{{Name: "Fixture", URL: feed.URL}}, feeds.Client{HTTP: feed.Client()}
	ctx := context.Background()
	s.SyncNews(ctx)
	first := readSelection(t, request(t, h, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
	if first.Selected == nil || first.Selected.ScriptReady || writer.calls.Load() != 0 {
		t.Fatal("worker scripted initial reporting", first)
	}
	request(t, h, "POST", "/v1/listeners/alice/stations/ai-tech/prepare", map[string]any{"expected_coverage_id": first.Selected.CoverageID}, 200)
	s.SyncNews(ctx)
	if writer.calls.Load() != 1 {
		t.Fatal("unchanged reporting rewrote dialogue")
	}
	revision.Store(2)
	s.SyncNews(ctx)
	updated := readSelection(t, request(t, h, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
	if updated.Selected == nil || updated.Selected.ScriptReady || updated.Selected.CoverageID == first.Selected.CoverageID || writer.calls.Load() != 1 {
		t.Fatal("changed evidence wrote scripts or lost development", updated)
	}
	outage.Store(true)
	s.SyncNews(ctx)
	if s.NewsStatus().Error == "" || writer.calls.Load() != 1 {
		t.Fatal("outage generated dialogue or hid source failure")
	}
	request(t, h, "POST", "/v1/listeners/alice/stations/ai-tech/prepare", map[string]any{"expected_coverage_id": updated.Selected.CoverageID}, 200)
	if writer.calls.Load() != 2 {
		t.Fatal("explicit listening failed to write update")
	}
}

func TestPrimaryStationDoesNotPrewriteWithinOrAfterListeningLease(t *testing.T) {
	s, h := setup(t, testSpeech{})
	ctx := context.Background()
	clock := now
	s.Now = func() time.Time { return clock }
	writer := &countingWriter{}
	s.Producer.Text = writer
	var revision atomic.Int32
	revision.Store(1)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<rss><channel><item><title>Fictional AI research announcement</title><link>https://example.com/idle</link><description>Revision %d of the evidence.</description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`, revision.Load())
	}))
	defer feed.Close()
	s.Feeds = []feeds.Feed{{Name: "Fixture", URL: feed.URL}}
	s.FeedClient = feeds.Client{HTTP: feed.Client()}
	s.SyncNews(ctx)
	if _, err := s.Store.LatestShow(ctx, "ai-tech"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("idle primary station published an edition", err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) != 1 || writer.calls.Load() != 0 || s.NewsStatus().Producing || s.NewsStatus().LastSuccess.IsZero() {
		t.Fatal("idle production stopped reporting or called the writer", stories, err, s.NewsStatus())
	}
	path := "/v1/listeners/alice/stations/ai-tech/"
	var selection editorial.ListeningSelection
	response := request(t, h, "GET", path+"selection", nil, 200)
	if err = json.Unmarshal(response.Body.Bytes(), &selection); err != nil || selection.Selected == nil || selection.Selected.ScriptReady {
		t.Fatal("unscripted primary station became unavailable", response.Body.String(), err)
	}
	request(t, h, "GET", "/v1/channels/ai-tech/show", nil, 404)
	request(t, h, "GET", "/v1/channels/ai-tech/options", nil, 200)
	var pipeline struct {
		News struct {
			Producing bool `json:"producing"`
		} `json:"news"`
		ActiveShowID string `json:"active_show_id"`
	}
	response = request(t, h, "GET", "/v1/admin/pipeline", nil, 200)
	if err = json.Unmarshal(response.Body.Bytes(), &pipeline); err != nil || pipeline.News.Producing || pipeline.ActiveShowID != "" || writer.calls.Load() != 0 {
		t.Fatal("idle inspection claimed or activated production", response.Body.String(), err)
	}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 200)
	if writer.calls.Load() != 1 {
		t.Fatal("explicit listening did not prepare the first story")
	}
	clock = now.Add(14 * time.Minute)
	revision.Store(2)
	s.SyncNews(ctx)
	if writer.calls.Load() != 1 || s.NewsStatus().Producing {
		t.Fatal("recent listening activated background writing")
	}
	clock = now.Add(15 * time.Minute)
	revision.Store(3)
	s.SyncNews(ctx)
	stories, readErr := s.Store.Stories(ctx)
	if readErr != nil || writer.calls.Load() != 1 || stories[0].Development() != 3 || !s.NewsStatus().LastSuccess.Equal(clock) {
		t.Fatal("worker wrote scripts or stopped acquisition", stories, readErr)
	}
	response = request(t, h, "GET", path+"selection", nil, 200)
	if err = json.Unmarshal(response.Body.Bytes(), &selection); err != nil || selection.Selected == nil || selection.Selected.ScriptReady {
		t.Fatal("new idle reporting lost its on-demand selection", response.Body.String(), err)
	}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 200)
	if writer.calls.Load() != 2 {
		t.Fatal("returning listener needed an owner action to resume")
	}
}

func TestNewsWorkerHasOneLoopAndCancelsInFlightFeeds(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	started := make(chan struct{}, 1)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer feed.Close()
	s.Feeds = []feeds.Feed{{Name: "Slow fixture", URL: feed.URL}}
	s.FeedClient = feeds.Client{HTTP: feed.Client()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := s.StartNews(ctx, 10*time.Millisecond)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not check immediately")
	}
	duplicate := s.StartNews(ctx, time.Second)
	select {
	case <-duplicate:
	case <-time.After(time.Second):
		t.Fatal("duplicate worker was started")
	}
	if !s.NewsStatus().Enabled {
		t.Fatal("active worker status missing")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker failed to cancel its network request")
	}
	if status := s.NewsStatus(); status.Enabled || status.Refreshing || status.Producing {
		t.Fatal("stopped worker retained an active status")
	}
}

func TestDisabledNewsWorkerDoesNotIngestOrProduce(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	done := s.StartNews(context.Background(), 0)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disabled worker started")
	}
	stories, err := s.Store.Stories(context.Background())
	if err != nil || len(stories) != 0 || s.NewsStatus().Enabled {
		t.Fatal("disabled worker performed work")
	}
}
