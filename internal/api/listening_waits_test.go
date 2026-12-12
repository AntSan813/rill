package api_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func waitHeartbeat(station, segment string, waits any) map[string]any {
	return map[string]any{
		"station_id": station, "listened_ms": 0,
		"segments": []map[string]any{{"segment_id": segment, "listened_ms": 0}},
		"ended":    false, "waits": waits,
	}
}

func TestListeningHeartbeatAcceptsOptionalWaitsBeforeClientRelease(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	segment := show.Items[0].SegmentID
	path := "/v1/listeners/alice/sessions/waits"
	// The currently deployed browser omits waits entirely.
	station := "ai-tech"
	request(t, h, "POST", path, store.ListeningHeartbeat{StationID: &station, Segments: []store.ListeningSegment{{SegmentID: segment}}}, 200)
	for _, waits := range []any{nil, []any{}, []map[string]any{{"kind": "start", "ms": 85000, "segment_id": segment}, {"kind": "between", "ms": 0, "segment_id": segment}}} {
		body := waitHeartbeat(station, segment, waits)
		request(t, h, "POST", path, body, 200)
		request(t, h, "POST", path, body, 200)
	}
	insights, err := s.Store.ListenerInsights(context.Background(), "alice", 0, now)
	if err != nil || insights.Total.ListenedMS != 0 || insights.Total.FinishedStories != 0 {
		t.Fatalf("wait-only heartbeat fabricated listening/heard state: %+v %v", insights.Total, err)
	}
}

func TestListeningHeartbeatRejectsInvalidWaitsAndUnknownFields(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	segment := importedShow(t, s, h).Items[0].SegmentID
	path := "/v1/listeners/alice/sessions/invalid-waits"
	request(t, h, "POST", path, waitHeartbeat("ai-tech", segment, nil), 200)
	many := make([]map[string]any, 51)
	for i := range many {
		many[i] = map[string]any{"kind": "start", "ms": 0, "segment_id": segment}
	}
	for _, tc := range []struct {
		name, code string
		waits      any
	}{
		{"unknown kind", "invalid_listening", []map[string]any{{"kind": "buffer", "ms": 1, "segment_id": segment}}},
		{"negative ms", "invalid_listening", []map[string]any{{"kind": "start", "ms": -1, "segment_id": segment}}},
		{"above duration bound", "invalid_listening", []map[string]any{{"kind": "start", "ms": 7200001, "segment_id": segment}}},
		{"above entry bound", "invalid_listening", many},
		{"outside snapshot", "invalid_listening", []map[string]any{{"kind": "start", "ms": 1, "segment_id": "outside"}}},
		{"nested unknown field", "invalid_json", []map[string]any{{"kind": "start", "ms": 1, "segment_id": segment, "future_field": true}}},
		{"fractional ms", "invalid_json", []map[string]any{{"kind": "start", "ms": 1.5, "segment_id": segment}}},
		{"string ms", "invalid_json", []map[string]any{{"kind": "start", "ms": "1", "segment_id": segment}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := request(t, h, "POST", path, waitHeartbeat("ai-tech", segment, tc.waits), 400)
			var problem struct {
				Code string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || problem.Code != tc.code {
				t.Fatalf("unexpected validation response: %s %v", w.Body.String(), err)
			}
		})
	}
}

func TestListeningWaitUsesAuthenticatedStationAssociation(t *testing.T) {
	f := sharedListening(t)
	station := f.stations[1].ID
	waits := []map[string]any{{"kind": "start", "ms": 85000, "segment_id": f.segment.ID}}
	body := waitHeartbeat(station, f.segment.ID, waits)
	path := "/v1/listeners/" + f.listener.ListenerID + "/sessions/wait-at-b"
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	f.server.Now = func() time.Time { return now.Add(time.Second) }
	body["ended"] = true
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	// Unrelated/private station associations and forged listener identity remain denied.
	for _, target := range f.stations[2:] {
		secureRequest(t, f.handler, f.cookie, "POST", "/v1/listeners/"+f.listener.ListenerID+"/sessions/denied-wait-"+target.ID, waitHeartbeat(target.ID, f.segment.ID, waits), 404, map[string]string{"X-FinalFM-Admin": "true"})
	}
	secureRequest(t, f.handler, f.cookie, "POST", "/v1/listeners/forged/sessions/wait", body, 403, map[string]string{"X-FinalFM-Listener": "forged"})
	if f.speech.calls.Load() != 0 {
		t.Fatal("wait telemetry generated speech")
	}
}
