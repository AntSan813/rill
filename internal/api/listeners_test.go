package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestListenerInsightsKeepLegacyHistoryUnknownAndReadsDoNotGenerate(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	segment := show.Items[0].SegmentID
	request(t, h, "POST", "/v1/listeners/alice/completed", map[string]string{"segment_id": segment}, 200)
	w := request(t, h, "GET", "/v1/listeners/alice/insights?days=0", nil, 200)
	var initial store.ListenerInsights
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Total.ListenedMS != 0 || initial.Total.Sessions != 0 || initial.Total.FinishedStories != 1 || initial.Recent[0].ListenedMS != nil {
		t.Fatalf("old history inferred time from media duration: %+v", initial)
	}
	station := "ai-tech"
	body := store.ListeningHeartbeat{StationID: &station, Segments: []store.ListeningSegment{{SegmentID: segment}}}
	request(t, h, "POST", "/v1/listeners/alice/sessions/local-run", body, 200)
	s.Now = func() time.Time { return now.Add(3 * time.Second) }
	body.ListenedMS, body.Segments[0].ListenedMS, body.Ended = 3000, 3000, true
	request(t, h, "POST", "/v1/listeners/alice/sessions/local-run", body, 200)
	request(t, h, "POST", "/v1/listeners/alice/sessions/local-run", body, 200)
	w = request(t, h, "GET", "/v1/listeners/alice/insights?days=7", nil, 200)
	var result store.ListenerInsights
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total.ListenedMS != 3000 || result.Total.Sessions != 1 || result.Total.FinishedStories != 1 || result.Recent[0].ListenedMS == nil || *result.Recent[0].ListenedMS != 3000 || len(result.Stations) != 1 {
		t.Fatalf("listener API lost persisted counters: %+v", result)
	}
	current, err := s.Store.LatestShow(httptest.NewRequest(http.MethodGet, "/", nil).Context(), station)
	if err != nil || current.ID != show.ID {
		t.Fatal("listening metadata replaced the edition")
	}
	request(t, h, "GET", "/v1/listeners/alice/insights?days=-1", nil, 400)
	request(t, h, "GET", "/v1/listeners/alice/insights?days=word", nil, 400)
	request(t, h, "GET", "/v1/listeners/invalid!/insights", nil, 400)
}

func TestListenerPreferencesPartialSavesAndActorMatching(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	w := request(t, h, "GET", "/v1/listeners/alice/preferences", nil, 200)
	var value store.ListenerPreferences
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.Version != 0 || value.PlaybackRate != 1 || len(value.FavoriteStationIDs) != 0 {
		t.Fatal("unexpected default preferences")
	}
	request(t, h, "PATCH", "/v1/listeners/alice/preferences", map[string]any{"favorite_station_ids": []string{"ai-tech"}}, 200)
	w = request(t, h, "PATCH", "/v1/listeners/alice/preferences", map[string]any{"playback_rate": 1.25}, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.PlaybackRate != 1.25 || len(value.FavoriteStationIDs) != 1 || value.Volume != .8 {
		t.Fatal("partial preference change overwrote favorites or volume")
	}
	for _, body := range []any{
		map[string]any{"favorite_station_ids": []string{"missing"}},
		map[string]any{"favorite_station_ids": []string{"ai-tech", "ai-tech"}},
		map[string]any{"playback_rate": 9}, map[string]any{"volume": -1}, map[string]any{},
	} {
		status := 400
		if ids, ok := body.(map[string]any)["favorite_station_ids"].([]string); ok && len(ids) == 1 {
			status = 404
		}
		request(t, h, "PATCH", "/v1/listeners/alice/preferences", body, status)
	}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8768/v1/listeners/alice/preferences", nil)
	r.Header.Set("X-FinalFM-Listener", "bob")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal("explicit browser actor read another listener's preferences")
	}
	show := importedShow(t, s, h)
	request(t, h, "POST", "/v1/listeners/alice/sessions/run", map[string]any{"listened_ms": 1000, "segments": []map[string]any{{"segment_id": show.Items[0].SegmentID, "listened_ms": 1000}}}, 409)
	request(t, h, "POST", "/v1/listeners/alice/sessions/invalid!", map[string]any{"listened_ms": 0, "segments": []any{}}, 400)
}

func TestTransitionStylePreferencesSaveWithoutGeneratingAndPreserveOtherControls(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"playback_rate": 1.25, "volume": .5, "favorite_station_ids": []string{"ai-tech"}}, 200)
	actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"transition_style": "host"}, 200)
	w := actorRequest(t, h, "alice", "GET", "/v1/listeners/alice/preferences", nil, 200)
	var value store.ListenerPreferences
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || value.TransitionStyle != "host" || value.PlaybackRate != 1.25 || value.Volume != .5 || len(value.FavoriteStationIDs) != 1 {
		t.Fatal("segue preference overwrote another control", value, err)
	}
	actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"transition_style": "cue"}, 200)
	for _, style := range []string{"", "anything", "HOST"} {
		actorRequest(t, h, "alice", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"transition_style": style}, 400)
	}
	actorRequest(t, h, "bob", "PATCH", "/v1/listeners/alice/preferences", map[string]any{"transition_style": "host"}, 403)
}
