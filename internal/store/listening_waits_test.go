package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

type listeningWaitInput struct {
	Kind      string `json:"kind"`
	MS        int64  `json:"ms"`
	SegmentID string `json:"segment_id"`
}

// Exercise the optional wire shape without requiring the next release's client.
func withListeningWaits(t *testing.T, heartbeat store.ListeningHeartbeat, waits []listeningWaitInput) store.ListeningHeartbeat {
	t.Helper()
	raw, err := json.Marshal(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["waits"], err = json.Marshal(waits)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &heartbeat); err != nil {
		t.Fatal(err)
	}
	return heartbeat
}

func TestListeningWaitPersistsFirstObservationAcrossRetriesAndClosedSession(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	value := withListeningWaits(t, heartbeat("station-one", segment, 3000, false), []listeningWaitInput{{"start", 85000, segment}})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Concurrent retries retain the first measurement, just as skip retries do.
	value = withListeningWaits(t, value, []listeningWaitInput{{"start", 99999, segment}})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.RecordListening(ctx, "alice", "run", value, now.Add(4*time.Second))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// A stale snapshot cannot append a wait or advance the listening total.
	stale := withListeningWaits(t, heartbeat("station-one", segment, 1000, false), []listeningWaitInput{{"between", 1000, segment}})
	if _, err := db.RecordListening(ctx, "alice", "run", stale, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	value = withListeningWaits(t, heartbeat("station-one", segment, 4000, true), []listeningWaitInput{{"start", 100000, segment}, {"between", 6000, segments[1].ID}})
	value.Segments[0].ListenedMS = 3000
	value.Segments = append(value.Segments, store.ListeningSegment{SegmentID: segments[1].ID, ListenedMS: 1000})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	// The final keepalive is idempotent, and closed-session callbacks add nothing.
	value = withListeningWaits(t, value, []listeningWaitInput{{"start", 100000, segment}, {"between", 9000, segments[1].ID}, {"start", 1000, segments[1].ID}})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(7*time.Second)); err != nil {
		t.Fatal(err)
	}
	var count, ms int64
	var at string
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_playback_waits`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("retry/stale/closed heartbeat changed wait count: %d %v", count, err)
	}
	if err := raw.QueryRow(`SELECT wait_ms,waited_at FROM listener_playback_waits WHERE listener_id='alice' AND session_id='run' AND kind='start' AND segment_id=?`, segment).Scan(&ms, &at); err != nil {
		t.Fatal(err)
	}
	if ms != 85000 || at != now.Add(3*time.Second).Format("2006-01-02T15:04:05.000000000Z07:00") {
		t.Fatalf("retry changed first wait: ms=%d at=%q", ms, at)
	}
	if err := raw.QueryRow(`SELECT wait_ms FROM listener_playback_waits WHERE kind='between'`).Scan(&ms); err != nil || ms != 6000 {
		t.Fatalf("final keepalive lost its wait: ms=%d err=%v", ms, err)
	}
}

func TestListeningWaitValidationIsAtomic(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	many := make([]listeningWaitInput, 51)
	for i := range many {
		many[i] = listeningWaitInput{"start", 0, segment}
	}
	for _, tc := range []struct {
		name  string
		waits []listeningWaitInput
	}{
		{"segment outside snapshot", []listeningWaitInput{{"start", 1000, segments[1].ID}}},
		{"empty segment", []listeningWaitInput{{"start", 1000, ""}}},
		{"empty kind", []listeningWaitInput{{"", 1000, segment}}},
		{"unknown kind", []listeningWaitInput{{"buffer", 1000, segment}}},
		{"negative ms", []listeningWaitInput{{"between", -1, segment}}},
		{"over two hours", []listeningWaitInput{{"between", 7200001, segment}}},
		{"more than fifty", many},
		{"valid then invalid", []listeningWaitInput{{"start", 1000, segment}, {"between", -1, segment}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := withListeningWaits(t, heartbeat("station-one", segment, 1000, false), tc.waits)
			if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
				t.Fatalf("invalid wait accepted: %v", err)
			}
		})
	}
	var listened, waits, activity int64
	if err := raw.QueryRow(`SELECT (SELECT listened_ms FROM listener_sessions WHERE listener_id='alice' AND session_id='run'),(SELECT COUNT(*) FROM listener_playback_waits),(SELECT COUNT(*) FROM listener_activity)`).Scan(&listened, &waits, &activity); err != nil {
		t.Fatal(err)
	}
	if listened != 0 || waits != 0 || activity != 0 {
		t.Fatalf("invalid wait partially stored heartbeat: listened=%d waits=%d activity=%d", listened, waits, activity)
	}
}

func TestListeningWaitAllowsBoundsAndKeepsSessionIdentity(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	waits := make([]listeningWaitInput, 50)
	for i := range waits {
		waits[i] = listeningWaitInput{"start", 0, segment}
	}
	waits[len(waits)-1] = listeningWaitInput{"between", 7200000, segment}
	for _, listener := range []string{"alice", "bob"} {
		for _, session := range []string{"one", "two"} {
			value := withListeningWaits(t, heartbeat("station-one", segment, 0, true), waits)
			if _, err := db.RecordListening(ctx, listener, session, value, now); err != nil {
				t.Fatalf("boundary wait rejected: %v", err)
			}
		}
	}
	var count, timeRows, activity, history int
	if err := raw.QueryRow(`SELECT (SELECT COUNT(*) FROM listener_playback_waits),(SELECT COUNT(*) FROM listener_segment_time WHERE listened_ms>0),(SELECT COUNT(*) FROM listener_activity),(SELECT COUNT(*) FROM listener_history)`).Scan(&count, &timeRows, &activity, &history); err != nil {
		t.Fatal(err)
	}
	if count != 8 || timeRows != 0 || activity != 0 || history != 0 {
		t.Fatalf("waits merged identities or fabricated listening/heard state: waits=%d time=%d activity=%d history=%d", count, timeRows, activity, history)
	}
}

func TestListeningWaitUnknownSegmentRetainsNotFoundContractAndRollsBack(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	value := heartbeat("station-one", segments[0].ID, 0, false)
	value.Segments = append(value.Segments, store.ListeningSegment{SegmentID: "missing"})
	value = withListeningWaits(t, value, []listeningWaitInput{{"start", 1000, segments[0].ID}, {"between", 1000, "missing"}})
	if _, err := db.RecordListening(ctx, "alice", "missing", value, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown segment contract changed: %v", err)
	}
	var count int
	if err := raw.QueryRow(`SELECT (SELECT COUNT(*) FROM listener_sessions WHERE session_id='missing')+(SELECT COUNT(*) FROM listener_playback_waits)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unknown segment left a partial session/wait: %d %v", count, err)
	}
}

func TestListeningWaitPreservesSessionAccountAndStationBoundaries(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	if err := db.CreateAccount(ctx, auth.Account{Principal: auth.Principal{AccountID: "owner", ListenerID: "alice", Handle: "Alice", Role: "listener"}, Active: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	value := heartbeat("station-one", segments[0].ID, 0, false)
	value.AuthenticatedAccountID = "owner"
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now); err != nil {
		t.Fatal(err)
	}
	value = withListeningWaits(t, heartbeat("station-one", segments[0].ID, 1000, false), []listeningWaitInput{{"start", 1000, segments[0].ID}})
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
		t.Fatalf("account mismatch recorded a wait: %v", err)
	}
	value.AuthenticatedAccountID = "owner"
	other := "station-two"
	value.StationID = &other
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
		t.Fatalf("station mismatch recorded a wait: %v", err)
	}
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_playback_waits`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("identity mismatch partially stored a wait: %d %v", count, err)
	}
	station := "station-one"
	value.StationID = &station
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_playback_waits WHERE listener_id='alice' AND session_id='owned'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("authorized account lost its wait: %d %v", count, err)
	}
}

func TestListeningHeartbeatWithoutWaitsPreservesWaitRows(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	value := withListeningWaits(t, heartbeat("station-one", segment, 0, false), []listeningWaitInput{{"start", 85000, segment}})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now); err != nil {
		t.Fatal(err)
	}
	// Schema initialization and an old client's heartbeat retain observed waits.
	if err := db.EnsureListenerSchema(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segment, 3000, true), now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	var count, ms int64
	if err := raw.QueryRow(`SELECT COUNT(*),wait_ms FROM listener_playback_waits`).Scan(&count, &ms); err != nil || count != 1 || ms != 85000 {
		t.Fatalf("legacy heartbeat or startup changed a wait: count=%d ms=%d err=%v", count, ms, err)
	}
	insights, err := db.ListenerInsights(ctx, "alice", 0, now.Add(time.Minute))
	if err != nil || insights.Total.ListenedMS != 3000 || insights.Total.FinishedStories != 0 {
		t.Fatalf("waits changed listening counters or completion: %+v %v", insights.Total, err)
	}
}
