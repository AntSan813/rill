package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func actorRequest(t *testing.T, h http.Handler, actor, method, path string, body any, status int) *httptest.ResponseRecorder {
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
	r.Header.Set("X-FinalFM-Listener", actor)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("actor %s: %s %s got %d, want %d: %s", actor, method, path, w.Code, status, w.Body.String())
	}
	return w
}

func stationCatalog(t *testing.T, s *api.Server) ([]domain.Source, map[string]domain.Topic) {
	t.Helper()
	ctx := context.Background()
	if err := s.Store.EnsureCatalog(ctx, []feeds.Feed{{Name: "Research Wire", URL: "https://research.example/feed"}, {Name: "Industry Wire", URL: "https://industry.example/feed"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	channel, err := s.Store.Channel(ctx, "ai-tech")
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	s.DynamicSources = true
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]domain.Topic{}
	for _, topic := range topics {
		byName[topic.Name] = topic
	}
	return sources, byName
}

func newStation(t *testing.T, h http.Handler, owner, visibility, name string, sourceIDs, topicIDs []string) domain.Channel {
	t.Helper()
	w := actorRequest(t, h, owner, "POST", "/v1/channels", map[string]any{"name": name, "description": "Selected evidence, explained in conversation.", "visibility": visibility, "source_ids": sourceIDs, "topic_ids": topicIDs}, 201)
	var station domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &station); err != nil {
		t.Fatal(err)
	}
	if station.ID == "" || station.SettingsVersion != 1 || station.OwnerID != owner || station.Visibility != visibility || station.CreatedAt.IsZero() || w.Header().Get("Location") != "/v1/channels/"+station.ID {
		t.Fatalf("incomplete station creation: %+v", station)
	}
	return station
}

func importStationReports(t *testing.T, s *api.Server, source domain.Source, reports []domain.Article) {
	t.Helper()
	connections, err := s.Store.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	selected := []domain.Connection{}
	for _, conn := range connections {
		if conn.SourceID == source.ID {
			selected = append(selected, conn)
		}
	}
	if _, err := s.Store.ImportSource(context.Background(), source, selected, reports, 0, now); err != nil {
		t.Fatal(err)
	}
}

func decodeStation(t *testing.T, w *httptest.ResponseRecorder) domain.Channel {
	t.Helper()
	var station domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &station); err != nil {
		t.Fatal(err)
	}
	return station
}

func TestStationDirectoryOwnershipSharingAndVersionsWithoutProviders(t *testing.T) {
	speech := &catalogSpeech{}
	s, h := setup(t, speech)
	sources, topics := stationCatalog(t, s)
	s.Producer.Text = unusedMeteredText{} // Any accidental writer call panics.
	station := newStation(t, h, "alice", "private", "Research room", []string{sources[0].ID}, []string{topics["Research"].ID})
	actorRequest(t, h, "bob", "GET", "/v1/channels/"+station.ID, nil, 404)
	actorRequest(t, h, "", "GET", "/v1/channels/"+station.ID+"/show", nil, 404)
	other := actorRequest(t, h, "bob", "GET", "/v1/channels", nil, 200)
	if strings.Contains(other.Body.String(), station.ID) {
		t.Fatal("another listener can discover a private station")
	}
	mine := actorRequest(t, h, "alice", "GET", "/v1/channels", nil, 200)
	if !strings.Contains(mine.Body.String(), `"category":"my"`) || !strings.Contains(mine.Body.String(), `"owned":true`) || !strings.Contains(mine.Body.String(), `"can_edit":true`) {
		t.Fatal("owned station metadata missing")
	}
	public := actorRequest(t, h, "alice", "GET", "/v1/channels/ai-tech", nil, 200)
	if !strings.Contains(public.Body.String(), `"category":"public"`) || !strings.Contains(public.Body.String(), `"can_edit":false`) {
		t.Fatal("system station must appear public and read-only")
	}
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/ai-tech", map[string]any{"settings_version": 1, "name": "Changed public station"}, 403)
	actorRequest(t, h, "", "POST", "/v1/channels", map[string]any{}, 400)
	actorRequest(t, h, "alice", "GET", "/v1/channels/"+station.ID+"/options", nil, 200)
	actorRequest(t, h, "alice", "GET", "/v1/channels/"+station.ID+"/curation-preview", nil, 200)
	shareBody := map[string]any{"settings_version": station.SettingsVersion, "visibility": "community", "description": "Shared by its owner."}
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID, shareBody, 200))
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID, shareBody, 409)
	browsed := actorRequest(t, h, "bob", "GET", "/v1/channels/"+station.ID, nil, 200)
	if !strings.Contains(browsed.Body.String(), `"category":"community"`) || !strings.Contains(browsed.Body.String(), `"can_edit":false`) {
		t.Fatal("community ownership metadata missing")
	}
	actorRequest(t, h, "bob", "PATCH", "/v1/channels/"+station.ID, map[string]any{"settings_version": station.SettingsVersion, "name": "Not mine"}, 403)
	actorRequest(t, h, "bob", "PATCH", "/v1/channels/"+station.ID+"/hosts", map[string]any{}, 403)
	actorRequest(t, h, "bob", "PATCH", "/v1/channels/"+station.ID+"/curation", map[string]any{}, 403)
	actorRequest(t, h, "bob", "POST", "/v1/channels/"+station.ID+"/voice-auditions", map[string]any{}, 403)
	edits := []map[string]any{}
	for _, host := range station.Hosts {
		edits = append(edits, map[string]any{"id": host.ID, "name": host.Name + " edited", "personality": "Curious about the evidence and practical implications.", "role": host.Role, "voice": host.Voice, "delivery": host.Delivery})
	}
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/hosts", map[string]any{"settings_version": station.SettingsVersion, "hosts": edits}, 200))
	if station.Hosts[0].Name != edits[0]["name"] || station.Hosts[0].Personality != edits[0]["personality"] {
		t.Fatal("host character edits did not save")
	}
	policy := station.CurationSettings()
	curationBody := map[string]any{"settings_version": station.SettingsVersion, "topic_ids": []string{topics["Models"].ID}, "source_ids": []string{sources[1].ID}, "curation": policy}
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/curation", curationBody, 200))
	if len(station.Labels) != 1 || station.Labels[0] != "Models" || len(station.SourceIDs) != 1 || station.SourceIDs[0] != sources[1].ID {
		t.Fatal("selected reusable sources/topics did not persist")
	}
	curationBody["settings_version"] = station.SettingsVersion
	curationBody["source_ids"] = []string{"unknown"}
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/curation", curationBody, 400)
	curationBody["source_ids"] = []string{sources[1].ID}
	curationBody["topic_ids"] = []string{topics["Models"].ID, topics["Models"].ID}
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/curation", curationBody, 400)
	defaultChannel, _ := s.Store.Channel(context.Background(), "ai-tech")
	if defaultChannel.SettingsVersion != 1 || defaultChannel.Hosts[0].Name != "Mara" || speech.calls.Load() != 0 {
		t.Fatal("station reads/saves changed the public cast or called speech")
	}
	// The trusted Admin header is the explicit way to edit a system station.
	r := httptest.NewRequest("PATCH", "http://127.0.0.1:8768/v1/channels/ai-tech", strings.NewReader(`{"settings_version":1,"description":"Public station, revised by Admin."}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-FinalFM-Listener", "alice")
	r.Header.Set("X-FinalFM-Admin", "true")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("local Admin cannot edit the public station", w.Body.String())
	}
}

type stationSpeech struct {
	mu     sync.Mutex
	scopes []usage.Operation
	voices []string
}

func (p *stationSpeech) Info() providers.Info {
	return providers.Info{Name: "station-fixture", Mode: "generated"}
}
func (p *stationSpeech) Synthesize(ctx context.Context, r providers.SpeechRequest) (providers.Audio, error) {
	p.mu.Lock()
	p.scopes = append(p.scopes, usage.Scope(ctx))
	p.voices = append(p.voices, r.Voice)
	p.mu.Unlock()
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestPrivateStationsStayHiddenFromAdministrators(t *testing.T) {
	s, h := setup(t, &catalogSpeech{})
	sources, topics := stationCatalog(t, s)
	s.Producer.Text = unusedMeteredText{}
	station := newStation(t, h, "alice", "private", "Alice's notes", []string{sources[0].ID}, []string{topics["Research"].ID})
	operator := func(method, path string, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:8768"+path, bytes.NewReader(data))
		r.Header.Set("X-FinalFM-Listener", "operator")
		r.Header.Set("X-FinalFM-Admin", "true")
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("administrator %s %s got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	if strings.Contains(operator("GET", "/v1/channels", nil, 200).Body.String(), station.ID) {
		t.Fatal("the station list revealed another listener's private station to an administrator")
	}
	for _, path := range []string{"", "/options", "/curation-preview"} {
		operator("GET", "/v1/channels/"+station.ID+path, nil, 404)
	}
	operator("PATCH", "/v1/channels/"+station.ID, map[string]any{"settings_version": station.SettingsVersion, "name": "Renamed by an operator"}, 404)
	// The owner keeps full access, and sharing brings the station into view.
	actorRequest(t, h, "alice", "GET", "/v1/channels/"+station.ID+"/options", nil, 200)
	shared := decodeStation(t, actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID, map[string]any{"settings_version": station.SettingsVersion, "visibility": "community"}, 200))
	if !strings.Contains(operator("GET", "/v1/channels", nil, 200).Body.String(), shared.ID) {
		t.Fatal("a shared station is missing from the administrator's list")
	}
	operator("GET", "/v1/channels/"+shared.ID+"/options", nil, 200)
}

func TestStationProductionScopesEvidenceMemoryCoverageAndAudio(t *testing.T) {
	speech := &stationSpeech{}
	s, h := setup(t, speech)
	sources, topics := stationCatalog(t, s)
	selected, excluded := sources[0], sources[1]
	importStationReports(t, s, selected, []domain.Article{{URL: "https://example.com/selected", Publisher: selected.Name, Title: "Aurora AI research benchmark released", Excerpt: "The Aurora paper reports results on a documented evaluation dataset.", PublishedAt: now.Add(-time.Hour)}})
	importStationReports(t, s, excluded, []domain.Article{
		{URL: "https://example.com/unselected", Publisher: excluded.Name, Title: "Aurora AI research benchmark released", Excerpt: "The announcement also mentions an unselected private contract.", PublishedAt: now.Add(-time.Hour)},
		{URL: "https://example.com/unselected-context", Publisher: excluded.Name, Title: "A separate AI research dataset assessment", Excerpt: "This unselected context should never be cited by the selected station.", PublishedAt: now.Add(-2 * time.Hour)},
	})
	writer := &countingWriter{}
	s.Producer.Text = writer
	station := newStation(t, h, "alice", "community", "Only selected research", []string{selected.ID}, []string{topics["Research"].ID})
	path := "/v1/channels/" + station.ID
	before := writer.calls.Load()
	library := actorRequest(t, h, "bob", "GET", "/v1/stories?channel_id="+station.ID, nil, 200)
	var cards []struct {
		domain.Story
		LatestSegmentID string `json:"latest_segment_id"`
	}
	if err := json.Unmarshal(library.Body.Bytes(), &cards); err != nil || len(cards) != 1 || len(cards[0].Sources) != 1 || cards[0].Sources[0].Publisher != selected.Name || writer.calls.Load() != before {
		t.Fatalf("station library not scoped or invoked writer: %s", library.Body.String())
	}
	w := preparedActorRequest(t, s, h, "bob", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	var first domain.Show
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.ChannelID != station.ID || len(first.Items) != 1 {
		t.Fatal("show published under wrong station")
	}
	segment, err := s.Store.Segment(context.Background(), first.Items[0].SegmentID)
	if err != nil || segment.ChannelID != station.ID || len(segment.Sources) != 1 || segment.Sources[0].Publisher != selected.Name || len(segment.Memories) != 0 {
		t.Fatalf("deselected evidence/context entered dialogue: %+v %v", segment, err)
	}
	actorRequest(t, h, "bob", "GET", path+"/show", nil, 200)
	actorRequest(t, h, "bob", "GET", "/v1/usage?station="+station.ID, nil, 200)
	// A new corroborating report stays evidence-only and cannot refresh
	// coverage, even after an editorial breaking flag is applied.
	if _, err := s.Store.SetEditorial(context.Background(), segment.StoryID, 0.8, true); err != nil {
		t.Fatal(err)
	}
	before = writer.calls.Load()
	importStationReports(t, s, selected, []domain.Article{{URL: "https://example.com/selected-corroboration", Publisher: selected.Name, Title: "Aurora AI research benchmark released", Excerpt: "The Aurora paper reports results on a documented evaluation dataset.", PublishedAt: now.Add(-5 * time.Minute)}})
	repeated := preparedActorRequest(t, s, h, "bob", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	var replay domain.Show
	json.Unmarshal(repeated.Body.Bytes(), &replay)
	if replay.Items[0].SegmentID != segment.ID || replay.Items[0].Mode != "recap" || replay.Items[0].Breaking || replay.Items[0].Selection.AgeHours < 1 || writer.calls.Load() != before {
		t.Fatal("corroboration rewrote dialogue, manufactured an update or reset freshness")
	}
	importStationReports(t, s, excluded, []domain.Article{{URL: "https://example.com/unselected", Publisher: excluded.Name, Title: "Aurora AI research benchmark released", Excerpt: "Correction: an unselected contract was canceled after a separate investigation.", PublishedAt: now.Add(-time.Hour)}})
	repeated = preparedActorRequest(t, s, h, "bob", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	json.Unmarshal(repeated.Body.Bytes(), &replay)
	if replay.Items[0].SegmentID != segment.ID || replay.Items[0].Mode != "recap" || replay.Items[0].Breaking || writer.calls.Load() != before {
		t.Fatal("a development from a deselected source regenerated station coverage")
	}
	first = replay // Settings saves must retain whichever immutable queue is active.
	defaultShow := preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]any{"count": 1}, 200)
	var public domain.Show
	json.Unmarshal(defaultShow.Body.Bytes(), &public)
	if public.ChannelID != "ai-tech" || public.ID == first.ID || public.Items[0].SegmentID == first.Items[0].SegmentID {
		t.Fatal("stations reused the wrong show/cast identity")
	}
	library = actorRequest(t, h, "bob", "GET", "/v1/stories?channel_id="+station.ID, nil, 200)
	json.Unmarshal(library.Body.Bytes(), &cards)
	if cards[0].LatestSegmentID != segment.ID {
		t.Fatal("station library picked the public station's latest segment")
	}
	edits := []map[string]string{}
	for i, host := range station.Hosts {
		voice := "custom-anchor"
		if i == 1 {
			voice = "custom-cohost"
		}
		edits = append(edits, map[string]string{"id": host.ID, "name": host.Name + " New", "personality": "Explain the concrete evidence with curiosity.", "voice": voice, "delivery": "Unhurried and warm."})
	}
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", path+"/hosts", map[string]any{"settings_version": station.SettingsVersion, "hosts": edits}, 200))
	current, _ := s.Store.LatestShow(context.Background(), station.ID)
	if current.ID != first.ID {
		t.Fatal("host save interrupted current playback")
	}
	actorRequest(t, h, "bob", "POST", "/v1/segments/"+segment.ID+"/audio", map[string]any{}, 200)
	actorRequest(t, h, "bob", "HEAD", "/v1/segments/"+segment.ID+"/audio", nil, 200)
	speech.mu.Lock()
	for i, scope := range speech.scopes {
		if scope.StationID != station.ID || speech.voices[i] == "custom-anchor" || speech.voices[i] == "custom-cohost" {
			t.Fatal("historical recording used the selected/default station's usage or updated voices")
		}
	}
	speech.mu.Unlock()
	w = preparedActorRequest(t, s, h, "bob", "POST", path+"/produce", map[string]any{"count": 1}, 200)
	var next domain.Show
	json.Unmarshal(w.Body.Bytes(), &next)
	if next.ID == first.ID || next.Hosts[0].Name != station.Hosts[0].Name || next.Hosts[0].Voice != "custom-anchor" {
		t.Fatal("station's next conversation did not adopt edited character/cast")
	}
	persisted, _ := s.Store.Show(context.Background(), first.ID)
	if domain.JSONHash(persisted.Hosts) != domain.JSONHash(first.Hosts) {
		t.Fatal("old cast was rewritten")
	}
	policy := station.CurationSettings()
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", path+"/curation", map[string]any{"settings_version": station.SettingsVersion, "topic_ids": station.TopicIDs, "source_ids": []string{}, "curation": policy}, 200))
	if station.SourceIDs == nil || len(station.SourceIDs) != 0 {
		t.Fatal("empty source selection became unrestricted")
	}
	actorRequest(t, h, "bob", "POST", path+"/produce", map[string]any{"count": 1}, 422)
	empty := actorRequest(t, h, "bob", "GET", "/v1/stories?channel_id="+station.ID, nil, 200)
	if empty.Body.String() != "[]\n" {
		t.Fatal("empty source selection retained eligible stories")
	}
}

func TestAutomaticNewsLeavesActiveAndIdleStationsUnwritten(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	sources, topics := stationCatalog(t, s)
	connector := &reportConnector{}
	s.Connectors = acquisition.Registry{"rss": connector}
	writer := &countingWriter{}
	s.Producer.Text = writer
	station := newStation(t, h, "alice", "private", "Dormant models", []string{sources[0].ID}, []string{topics["Models"].ID})
	for _, path := range []string{"/v1/channels", "/v1/channels/" + station.ID, "/v1/channels/" + station.ID + "/curation-preview", "/v1/stories?channel_id=" + station.ID, "/v1/news/status?channel_id=" + station.ID} {
		actorRequest(t, h, "alice", "GET", path, nil, 200)
	}
	s.SyncNews(context.Background())
	if writer.calls.Load() != 0 || connector.calls.Load() != 2 {
		t.Fatalf("idle station triggered writer or duplicated catalog fetch: writer=%d fetch=%d", writer.calls.Load(), connector.calls.Load())
	}
	actorRequest(t, h, "alice", "GET", "/v1/channels/"+station.ID+"/show", nil, 404)
	preparedActorRequest(t, s, h, "alice", "POST", "/v1/channels/"+station.ID+"/produce", map[string]any{"count": 1}, 200)
	active, _ := s.Store.LatestShow(context.Background(), station.ID)
	clock := now.Add(2 * time.Minute)
	s.Now = func() time.Time { return clock }
	connector.correction.Store(true)
	s.SyncNews(context.Background())
	next, _ := s.Store.LatestShow(context.Background(), station.ID)
	if next.ID != active.ID || writer.calls.Load() != 1 {
		t.Fatal("worker rewrote an active station instead of leaving preparation to listening")
	}
	before := writer.calls.Load()
	clock = now.Add(20 * time.Minute)
	edits := []map[string]string{}
	station = decodeStation(t, actorRequest(t, h, "alice", "GET", "/v1/channels/"+station.ID, nil, 200))
	for _, host := range station.Hosts {
		edits = append(edits, map[string]string{"id": host.ID, "voice": host.Voice, "delivery": host.Delivery, "personality": "Changed while the station is dormant."})
	}
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/hosts", map[string]any{"settings_version": station.SettingsVersion, "hosts": edits}, 200)
	s.SyncNews(context.Background())
	if writer.calls.Load() != before {
		t.Fatal("dormant station configuration save activated its paid producer")
	}
}
