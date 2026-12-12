package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestNativePrivateStationRecordingReadsAndVisibleStoryHistory(t *testing.T) {
	s, h := setup(t, testSpeech{})
	sources, topics := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/private-recording", Publisher: sources[0].Name, Title: "A university AI research paper reports measurements", Excerpt: "The paper documents a bounded experiment and its limitations.", PublishedAt: now.Add(-time.Hour)}})
	station := newStation(t, h, "alice", "private", "Private research", []string{sources[0].ID}, []string{topics["Research"].ID})
	w := preparedActorRequest(t, s, h, "alice", "POST", "/v1/channels/"+station.ID+"/produce", map[string]any{"count": 1}, 200)
	var show domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	segmentID := show.Items[0].SegmentID
	segmentPath := "/v1/segments/" + segmentID + "/audio"
	showPath := "/v1/shows/" + show.ID + "/audio"
	actorRequest(t, h, "alice", "POST", segmentPath, map[string]any{}, 200)
	actorRequest(t, h, "alice", "POST", showPath, map[string]any{}, 200)
	// Historical private transitions follow the same native audio convention.
	bridge := show
	bridge.ID = domain.Hash(show.ID, "private-historical-bridge")
	bridge.Items[0].BridgeAfter = []domain.Turn{{HostID: show.Hosts[0].ID, Kind: "commentary", Text: "Let's turn to the next story."}}
	if err := s.Store.Publish(context.Background(), bridge, nil); err != nil {
		t.Fatal(err)
	}
	bridgePath := "/v1/shows/" + bridge.ID + "/bridges/0/audio"
	actorRequest(t, h, "alice", "POST", bridgePath, map[string]any{}, 200)
	server := httptest.NewServer(h)
	defer server.Close()
	for _, path := range []string{segmentPath, showPath, bridgePath} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for _, actor := range []string{"alice", "bob", ""} {
				url := server.URL + path
				if actor != "" {
					url += "?listener=" + actor
				}
				r, err := http.NewRequest(method, url, nil)
				if err != nil {
					t.Fatal(err)
				}
				// No X-FinalFM-Listener header: this models a native audio request.
				response, err := server.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				body, readErr := io.ReadAll(response.Body)
				response.Body.Close()
				if readErr != nil {
					t.Fatal(readErr)
				}
				want := 404
				if actor == "alice" {
					want = 200
				}
				if response.StatusCode != want {
					t.Fatalf("native %s %s actor %s got %d, want %d", method, path, actor, response.StatusCode, want)
				}
				if want == 200 && (response.Header.Get("Content-Type") != expectedRecordingContentType(24000) || method == http.MethodGet && !expectedRecordingContainer(body, 24000) || method == http.MethodHead && len(body) > 0) {
					t.Fatal("native recording response lost its cached media or HEAD semantics")
				}
			}
		}
	}
	// Recording query actors never grant station-detail access or mutations.
	request(t, h, "GET", "/v1/channels/"+station.ID+"?listener=alice", nil, 404)
	request(t, h, "POST", segmentPath+"?listener=alice", map[string]any{}, 404)
	storyPath := "/v1/stories/" + show.Items[0].StoryID
	for _, actor := range []string{"bob", ""} {
		detail := actorRequest(t, h, actor, "GET", storyPath, nil, 200)
		if strings.Contains(detail.Body.String(), segmentID) {
			t.Fatal("unscoped story detail exposed a private station's script")
		}
	}
	detail := actorRequest(t, h, "alice", "GET", storyPath, nil, 200)
	if !strings.Contains(detail.Body.String(), segmentID) {
		t.Fatal("owner cannot inspect private recording history")
	}
	actorRequest(t, h, "bob", "GET", storyPath+"?channel_id="+station.ID, nil, 404)
	actorRequest(t, h, "alice", "GET", storyPath+"?channel_id="+station.ID, nil, 200)
}

func TestLegacySegmentResponseIdentifiesOriginalStationWithoutChangingStoredSnapshot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-station.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	producer := &editorial.Producer{Store: db, Text: unusedMeteredText{}, Memory: editorial.LocalMemory{Reader: db}, Channel: channel, Now: func() time.Time { return now }}
	s := &api.Server{Store: db, Producer: producer, Audio: &audio.Manager{Dir: t.TempDir(), Speech: providers.DisabledSpeech{}}, Now: func() time.Time { return now }}
	h := s.Handler()
	sources, topics := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/legacy-origin", Publisher: sources[0].Name, Title: "An AI research evaluation reports measured results", Excerpt: "The researchers document a bounded evaluation.", PublishedAt: now.Add(-3 * time.Hour)}})
	original := newStation(t, h, "alice", "community", "Original research station", []string{sources[0].ID}, []string{topics["Research"].ID})
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("fixture story missing", err)
	}
	legacyKey := "legacy-station-segment-cache-key"
	legacy := domain.Segment{ID: domain.Hash("legacy-station-segment"), CacheKey: legacyKey, StoryID: stories[0].ID, StoryVersion: stories[0].Version, Title: stories[0].Title, Hosts: original.Hosts, Sources: stories[0].Sources, Turns: []domain.Turn{{HostID: original.Hosts[0].ID, Kind: "fact", Text: "The researchers document an evaluation.", SourceIDs: []string{stories[0].Sources[0].ID}}, {HostID: original.Hosts[1].ID, Kind: "question", Text: "What did they measure?"}}, CreatedAt: now.Add(-2 * time.Hour), Mode: "new", Writer: "fixture", Review: "source-excerpt-preview", Memories: []domain.Memory{}}
	first := domain.Show{ID: domain.Hash("original-legacy-show"), ChannelID: original.ID, CreatedAt: legacy.CreatedAt, Hosts: original.Hosts, Items: []domain.ShowItem{{Position: 0, SegmentID: legacy.ID, StoryID: legacy.StoryID, Title: legacy.Title, Mode: "new"}}}
	if err := db.Publish(ctx, first, []domain.Segment{legacy}); err != nil {
		t.Fatal(err)
	}
	// Another station later referenced the recording. Earliest publication,
	// rather than the active/default station or latest reuse, defines origin.
	later := first
	later.ID, later.ChannelID, later.CreatedAt = domain.Hash("later-legacy-show"), channel.ID, now.Add(-time.Hour)
	if err := db.Publish(ctx, later, nil); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	readSnapshot := func() (string, string) {
		var raw, key string
		if err := rawDB.QueryRowContext(ctx, "SELECT data,cache_key FROM segments WHERE id=?", legacy.ID).Scan(&raw, &key); err != nil {
			t.Fatal(err)
		}
		return raw, key
	}
	beforeRaw, beforeKey := readSnapshot()
	for i := 0; i < 2; i++ {
		response := actorRequest(t, h, "bob", "GET", "/v1/segments/"+legacy.ID, nil, 200)
		var rendered domain.Segment
		if err := json.Unmarshal(response.Body.Bytes(), &rendered); err != nil {
			t.Fatal(err)
		}
		if rendered.ChannelID != original.ID || rendered.ChannelID == channel.ID {
			t.Fatal("legacy response used the current/latest station instead of original history")
		}
	}
	afterRaw, afterKey := readSnapshot()
	if afterRaw != beforeRaw || afterKey != beforeKey || afterKey != legacyKey {
		t.Fatal("response decoration rewrote immutable storage or its cache identity")
	}
	cached, err := db.CachedSegment(ctx, legacyKey)
	if err != nil || cached.ChannelID != "" || domain.JSONHash(cached) != domain.JSONHash(legacy) {
		t.Fatal("legacy cached snapshot was changed")
	}
}
