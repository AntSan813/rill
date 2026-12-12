package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type listeningSkipInput struct {
	SegmentID  string `json:"segment_id"`
	PositionMS int64  `json:"position_ms"`
	DurationMS int64  `json:"duration_ms"`
}

// Decode the wire shape so these regressions also exercise old-client compatibility.
func withListeningSkips(t *testing.T, heartbeat store.ListeningHeartbeat, skips []listeningSkipInput) store.ListeningHeartbeat {
	t.Helper()
	raw, err := json.Marshal(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["skips"], err = json.Marshal(skips)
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

func listeningSkipFixture(t *testing.T) (*store.Store, *sql.DB, []domain.Segment) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "skips.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	return db, raw, listeningFixture(t, db, now)
}

func TestListeningSkipPersistsFirstPositionAcrossRetryAndClosedSession(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	value := withListeningSkips(t, heartbeat("station-one", segment, 3000, false), []listeningSkipInput{{segment, 3200, 180000}})
	if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Retries and a final keepalive snapshot retain the first observation.
	value = withListeningSkips(t, heartbeat("station-one", segment, 4000, true), []listeningSkipInput{{segment, 6000, 200000}})
	for _, delay := range []time.Duration{4 * time.Second, 5 * time.Second} {
		if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(delay)); err != nil {
			t.Fatal(err)
		}
	}
	var count, position, duration int64
	var skippedAt string
	if err := raw.QueryRow(`SELECT COUNT(*),position_ms,duration_ms,skipped_at FROM listener_segment_skips WHERE listener_id='alice' AND session_id='run' AND segment_id=?`, segment).Scan(&count, &position, &duration, &skippedAt); err != nil {
		t.Fatal(err)
	}
	if count != 1 || position != 3200 || duration != 180000 || skippedAt != now.Add(3*time.Second).Format("2006-01-02T15:04:05.000000000Z07:00") {
		t.Fatalf("retry changed the first skip: count=%d position=%d duration=%d at=%q", count, position, duration, skippedAt)
	}
}

func TestListeningSkipValidationIsAtomic(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "run", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	many := make([]listeningSkipInput, 51)
	for i := range many {
		many[i] = listeningSkipInput{segment, 0, 1}
	}
	for _, tc := range []struct {
		name  string
		skips []listeningSkipInput
	}{
		{"segment outside snapshot", []listeningSkipInput{{segments[1].ID, 0, 1000}}},
		{"empty segment", []listeningSkipInput{{"", 0, 1000}}},
		{"negative position", []listeningSkipInput{{segment, -1, 1000}}},
		{"negative duration", []listeningSkipInput{{segment, 0, -1}}},
		{"past duration tolerance", []listeningSkipInput{{segment, 2501, 1000}}},
		{"over two hours", []listeningSkipInput{{segment, 0, 7200001}}},
		{"more than fifty", many},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := withListeningSkips(t, heartbeat("station-one", segment, 1000, false), tc.skips)
			if _, err := db.RecordListening(ctx, "alice", "run", value, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
				t.Fatalf("invalid skip accepted: %v", err)
			}
		})
	}
	var listened, skips int64
	if err := raw.QueryRow(`SELECT listened_ms FROM listener_sessions WHERE listener_id='alice' AND session_id='run'`).Scan(&listened); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_segment_skips`).Scan(&skips); err != nil {
		t.Fatal(err)
	}
	if listened != 0 || skips != 0 {
		t.Fatalf("invalid skip partially stored heartbeat: listened=%d skips=%d", listened, skips)
	}
}

func TestListeningSkipAllowsBoundsAndFinalKeepalive(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	for i, skip := range []listeningSkipInput{{segments[0].ID, 2500, 1000}, {segments[1].ID, 7201500, 7200000}, {segments[2].ID, 0, 0}} {
		session := segments[i].ID
		if _, err := db.RecordListening(ctx, "alice", session, heartbeat("station-one", skip.SegmentID, 0, false), now); err != nil {
			t.Fatal(err)
		}
		value := withListeningSkips(t, heartbeat("station-one", skip.SegmentID, 1000, true), []listeningSkipInput{skip})
		if _, err := db.RecordListening(ctx, "alice", session, value, now.Add(time.Second)); err != nil {
			t.Fatalf("boundary skip rejected: %+v %v", skip, err)
		}
	}
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_segment_skips`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("final keepalive lost skips: count=%d err=%v", count, err)
	}
}

func TestListeningSkipBeforeAudiblePlaybackDoesNotManufactureTime(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	value := withListeningSkips(t, heartbeat("station-one", segments[0].ID, 0, true), []listeningSkipInput{{segments[0].ID, 0, 180000}})
	if _, err := db.RecordListening(ctx, "alice", "paused", value, now); err != nil {
		t.Fatal(err)
	}
	var skips, timeRows, activity int
	if err := raw.QueryRow(`SELECT (SELECT COUNT(*) FROM listener_segment_skips), (SELECT COUNT(*) FROM listener_segment_time WHERE listened_ms>0), (SELECT COUNT(*) FROM listener_activity)`).Scan(&skips, &timeRows, &activity); err != nil {
		t.Fatal(err)
	}
	if skips != 1 || timeRows != 0 || activity != 0 {
		t.Fatalf("paused skip fabricated listening: skips=%d time=%d activity=%d", skips, timeRows, activity)
	}
}

func TestListeningSkipUnknownSegmentRetainsNotFoundContractAndRollsBack(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	value := heartbeat("station-one", segments[0].ID, 0, false)
	value.Segments = append(value.Segments, store.ListeningSegment{SegmentID: "missing"})
	value = withListeningSkips(t, value, []listeningSkipInput{{segments[0].ID, 0, 1000}, {"missing", 0, 1000}})
	if _, err := db.RecordListening(ctx, "alice", "missing", value, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown segment contract changed: %v", err)
	}
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_sessions WHERE session_id='missing'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unknown skip left a partial session: count=%d err=%v", count, err)
	}
}

func TestListeningSkipPreservesSessionAccountBoundary(t *testing.T) {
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
	value = withListeningSkips(t, heartbeat("station-one", segments[0].ID, 1000, true), []listeningSkipInput{{segments[0].ID, 1000, 180000}})
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now.Add(time.Second)); !errors.Is(err, store.ErrInvalidListening) {
		t.Fatalf("account mismatch recorded a skip: %v", err)
	}
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_segment_skips`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("account mismatch partially stored a skip: count=%d err=%v", count, err)
	}
	value.AuthenticatedAccountID = "owner"
	if _, err := db.RecordListening(ctx, "alice", "owned", value, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM listener_segment_skips WHERE listener_id='alice' AND session_id='owned'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("authorized account lost its skip: count=%d err=%v", count, err)
	}
}

func TestListeningHeartbeatWithoutSkipsPreservesExistingRows(t *testing.T) {
	ctx := context.Background()
	db, raw, segments := listeningSkipFixture(t)
	segment := segments[0].ID
	if _, err := db.RecordListening(ctx, "alice", "legacy", heartbeat("station-one", segment, 0, false), now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "alice", "legacy", heartbeat("station-one", segment, 3000, true), now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	snapshot := playerStyleDatabaseSnapshot(t, raw)
	stamp := func(at time.Time) string { return at.Format("2006-01-02T15:04:05.000000000Z07:00") }
	want := map[string][][]any{
		"listener_sessions":     {{"alice", "legacy", "station-one", stamp(now), stamp(now.Add(3 * time.Second)), int64(3000), int64(1), nil, int64(0)}},
		"listener_segment_time": {{"alice", "legacy", segment, int64(3000)}},
		"listener_activity":     {{"alice", "legacy", segment, now.Format("2006-01-02"), int64(3000)}},
	}
	for table, rows := range want {
		if !reflect.DeepEqual(snapshot.rows[table], rows) {
			t.Errorf("legacy %s rows changed: got %v want %v", table, snapshot.rows[table], rows)
		}
	}
	if rows, exists := snapshot.rows["listener_segment_skips"]; !exists || len(rows) != 0 {
		t.Fatalf("legacy heartbeat created a skip or table missing: %v", rows)
	}
}
