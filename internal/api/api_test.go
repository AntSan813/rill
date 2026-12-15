package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

var now = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

type testSpeech struct{}

func (testSpeech) Info() providers.Info { return providers.Info{Name: "fixture", Mode: "generated"} }
func (testSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}
func setup(t *testing.T, speech providers.SpeechProvider) (*api.Server, http.Handler) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "api.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	p := &editorial.Producer{Store: db, Text: providers.Preview{}, Memory: editorial.LocalMemory{Reader: db}, Channel: channel, Now: func() time.Time { return now }}
	s := &api.Server{Store: db, Producer: p, Audio: &audio.Manager{Dir: t.TempDir(), Speech: speech}, Feeds: feeds.Defaults(), AllowedOrigins: []string{"http://localhost:5173"}, Now: func() time.Time { return now }}
	return s, s.Handler()
}
func request(t *testing.T, h http.Handler, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:8768"+path, bytes.NewReader(data))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}
func importedShow(t *testing.T, s *api.Server, h http.Handler) domain.Show {
	t.Helper()
	article := domain.Article{URL: "https://example.com/story", Publisher: "Example", Title: "A fictional AI research story", Excerpt: "A bounded test excerpt.", PublishedAt: now.Add(-time.Hour)}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{article}}, 200)
	w := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	var show domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	return show
}

func TestSourceToShowStoryLibraryAndCompletedHistory(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	request(t, h, "GET", "/health", nil, 200)
	request(t, h, "GET", "/v1/channels/ai-tech/show", nil, 404)
	request(t, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 422)
	show := importedShow(t, s, h)
	id := show.Items[0].SegmentID
	w := request(t, h, "GET", "/v1/segments/"+id, nil, 200)
	var segment domain.Segment
	json.Unmarshal(w.Body.Bytes(), &segment)
	if len(segment.Sources) != 1 || segment.Review != "source-excerpt-preview" || segment.StoryVersion != 1 {
		t.Fatal("segment lacks source evidence and preview disclosure")
	}
	library := request(t, h, "GET", "/v1/stories", nil, 200)
	var cards []struct {
		LatestSegmentID string `json:"latest_segment_id"`
	}
	json.Unmarshal(library.Body.Bytes(), &cards)
	if len(cards) != 1 || cards[0].LatestSegmentID != id {
		t.Fatal("library hid available playback")
	}
	request(t, h, "GET", "/v1/stories/"+segment.StoryID, nil, 200)
	request(t, h, "GET", "/v1/shows/"+show.ID, nil, 200)
	history := request(t, h, "GET", "/v1/listeners/alice/history", nil, 200)
	if history.Body.String() != "[]\n" {
		t.Fatal("production was recorded as listening")
	}
	request(t, h, "POST", "/v1/listeners/alice/completed", map[string]string{"segment_id": id}, 200)
	request(t, h, "POST", "/v1/listeners/alice/completed", map[string]string{"segment_id": "missing"}, 404)
	w = request(t, h, "GET", "/v1/listeners/alice/history", nil, 200)
	var heard []domain.Heard
	json.Unmarshal(w.Body.Bytes(), &heard)
	if len(heard) != 1 || heard[0].SegmentID != id {
		t.Fatal("completion missing")
	}
	request(t, h, "GET", "/v1/listeners/bob/history", nil, 200)
	request(t, h, "POST", "/v1/segments/"+id+"/audio", map[string]any{}, 503)
	request(t, h, "GET", "/v1/segments/"+id+"/audio", nil, 409)
}

func TestTransitionRecordingIsSeparateFromStoryAudio(t *testing.T) {
	s, h := setup(t, testSpeech{})
	articles := []domain.Article{{URL: "https://example.com/a", Publisher: "Example", Title: "A fictional research announcement", PublishedAt: now.Add(-time.Hour)}, {URL: "https://example.com/b", Publisher: "Example", Title: "A separate technology event", PublishedAt: now.Add(-time.Hour)}}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": articles}, 200)
	w := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 2}, 200)
	var show domain.Show
	json.Unmarshal(w.Body.Bytes(), &show)
	// Old immutable manifests may contain a separate bridge. New queues do not.
	show.ID = domain.Hash(show.ID, "historical-bridge")
	show.Items[0].BridgeAfter = []domain.Turn{{HostID: show.Hosts[0].ID, Kind: "commentary", Text: "Let's move to another story."}}
	if err := s.Store.Publish(context.Background(), show, nil); err != nil {
		t.Fatal(err)
	}
	path := "/v1/shows/" + show.ID + "/bridges/0/audio"
	request(t, h, "GET", path, nil, 409)
	request(t, h, "POST", path, map[string]any{}, 200)
	request(t, h, "GET", path, nil, 200)
	request(t, h, "GET", "/v1/shows/"+show.ID+"/bridges/1/audio", nil, 404)
	segment, _ := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if len(segment.Turns) != 5 {
		t.Fatal("transition changed standalone dialogue")
	}
}

func TestAudioIsExplicitCachedAndSeekable(t *testing.T) {
	s, h := setup(t, testSpeech{})
	show := importedShow(t, s, h)
	id := show.Items[0].SegmentID
	path := "/v1/segments/" + id + "/audio"
	request(t, h, "GET", path, nil, 409)
	request(t, h, "POST", path, map[string]any{}, 200)
	w := request(t, h, "GET", path, nil, 200)
	if w.Header().Get("Content-Type") != expectedRecordingContentType(24000) || !expectedRecordingContainer(w.Body.Bytes(), 24000) {
		t.Fatal("audio endpoint has the wrong recording format")
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8768"+path, nil)
	r.Header.Set("Range", "bytes=0-43")
	partial := httptest.NewRecorder()
	h.ServeHTTP(partial, r)
	if partial.Code != 206 || partial.Body.Len() != 44 || partial.Header().Get("Content-Range") == "" {
		t.Fatal("audio seeking failed")
	}
	r = httptest.NewRequest("GET", "http://127.0.0.1:8768"+path, nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	cached := httptest.NewRecorder()
	h.ServeHTTP(cached, r)
	if cached.Code != 304 {
		t.Fatal("immutable recording cannot be conditionally cached")
	}
	request(t, h, "POST", "/v1/shows/"+show.ID+"/audio", map[string]any{}, 200)
	request(t, h, "GET", "/v1/shows/"+show.ID+"/audio", nil, 200)
}

func TestBadRequestsAndBrowserOrigins(t *testing.T) {
	_, h := setup(t, providers.DisabledSpeech{})
	request(t, h, "POST", "/v1/channels/missing/produce", map[string]any{}, 404)
	request(t, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 0}, 400)
	request(t, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"unknown": 1}, 400)
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []any{}}, 400)
	for _, body := range []string{`{`, `{} {}`, `{"count":"five"}`} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8768/v1/channels/ai-tech/produce", bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("malformed body accepted: %s", body)
		}
	}
	request(t, h, "POST", "/v1/sources/refresh", nil, 415)
	for _, origin := range []string{"http://localhost:5173", "https://untrusted.example"} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8768/v1/sources/refresh", bytes.NewBufferString(`{}`))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		if origin == "http://localhost:5173" {
			r.Method = "OPTIONS"
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if origin == "http://localhost:5173" {
			if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != origin {
				t.Fatal("local frontend origin rejected")
			}
		} else if w.Code != 403 {
			t.Fatal("untrusted origin could mutate the local server")
		}
	}
}

func TestBuiltFrontendAssetsAndSameOriginProduction(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	importedShow(t, s, h)
	s.WebDir = t.TempDir()
	for name, content := range map[string]string{"index.html": "<!doctype html><title>Rill</title>", "studio.js": "console.log('fixture')"} {
		if err := os.WriteFile(filepath.Join(s.WebDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h = s.Handler()
	w := request(t, h, "GET", "/", nil, 200)
	if !strings.Contains(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "Rill") {
		t.Fatal("built UI was not served at the local root")
	}
	request(t, h, "GET", "/studio.js", nil, 200)
	for _, route := range []string{"/stations/ai-tech", "/stations/ai-tech/studio/hosts", "/admin/production", "/you/preferences"} {
		w = request(t, h, "GET", route, nil, 200)
		if !strings.Contains(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "Rill") {
			t.Fatalf("client route %s did not load the app shell", route)
		}
	}
	if w = request(t, h, "GET", "/assets/missing.js", nil, 404); strings.Contains(w.Body.String(), "Rill") {
		t.Fatal("a missing asset returned the app shell")
	}
	w = request(t, h, "GET", "/v1/missing", nil, 404)
	if !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatal("static fallback hid a missing API resource")
	}
	for _, origin := range []string{"http://127.0.0.1:8768", "http://127.0.0.1:9999"} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8768/v1/channels/ai-tech/produce", strings.NewReader(`{"count":1}`))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 403
		if origin == "http://127.0.0.1:8768" {
			want = 200
		}
		if w.Code != want {
			t.Fatalf("origin %s got %d, want %d", origin, w.Code, want)
		}
	}
}

func TestPartialSourceFailureReportsAndRetainsSuccessfulEvidence(t *testing.T) {
	s, _ := setup(t, providers.DisabledSpeech{})
	rss := `<rss><channel><item><title>AI research report</title><link>https://example.com/rss</link><description>Test evidence.</description><pubDate>Thu, 01 Oct 2026 11:00:00 +0000</pubDate></item></channel></rss>`
	feedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good" {
			w.Write([]byte(rss))
		} else {
			w.WriteHeader(503)
		}
	}))
	defer feedServer.Close()
	s.Feeds = []feeds.Feed{{Name: "Good", URL: feedServer.URL + "/good"}, {Name: "Down", URL: feedServer.URL + "/down"}}
	s.FeedClient = feeds.Client{HTTP: feedServer.Client(), MaxItems: 20}
	h := s.Handler()
	w := request(t, h, "POST", "/v1/sources/refresh", map[string]any{}, 207)
	var result struct {
		Feeds  []api.FeedResult
		Import store.ImportResult
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	if result.Import.Added != 1 || result.Feeds[1].Error == "" {
		t.Fatal("partial failure hid evidence or error")
	}
	s.Feeds = s.Feeds[1:]
	request(t, s.Handler(), "POST", "/v1/sources/refresh", map[string]any{}, 502)
	stories, _ := s.Store.Stories(context.Background())
	if len(stories) != 1 {
		t.Fatal("source outage removed existing news")
	}
}
