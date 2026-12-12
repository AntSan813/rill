package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type formatListeningRow struct {
	StationID, StationName, Format, Week       string
	Started, Completed, Early, Later, Segments int
	CompletionRate, Minutes, Share             float64
}

type formatListeningFixture struct {
	db    *store.Store
	raw   *sql.DB
	query string
}

func newFormatListeningFixture(t *testing.T) formatListeningFixture {
	t.Helper()
	query, err := os.ReadFile("../../scripts/queries/format-listening.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "format-listening.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.EnsureListenerSchema(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	for _, id := range []string{"formats-a", "formats-b"} {
		channel := domain.DefaultChannel()
		channel.ID, channel.Name = id, "Station "+id
		if _, err := db.EnsureChannel(context.Background(), channel); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Import(context.Background(), []domain.Article{article("https://example.com/format-listening", "Fictional format measurement")}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(context.Background())
	if err != nil || len(stories) != 1 {
		t.Fatalf("fixture story: %v %v", stories, err)
	}
	show := domain.Show{ID: "format-listening-show", ChannelID: "formats-a", CreatedAt: now}
	var segments []domain.Segment
	for _, item := range []struct{ id, format string }{{"conversation", domain.FormatDiscussion}, {"explainer", domain.FormatSolo}, {"legacy", ""}} {
		segment := domain.Segment{ID: item.id, ChannelID: "formats-a", StoryID: stories[0].ID, StoryVersion: stories[0].Version, CacheKey: item.id, Format: item.format, EstimatedSeconds: 120}
		segments = append(segments, segment)
		show.Items = append(show.Items, domain.ShowItem{SegmentID: item.id, Position: len(show.Items)})
	}
	if err := db.Publish(context.Background(), show, segments); err != nil {
		t.Fatal(err)
	}
	// Shared recordings can belong to several immutable shows. Neither show
	// membership nor the recording's original station is listening provenance.
	show.ID, show.ChannelID = "format-listening-second-show", "formats-b"
	if err := db.Publish(context.Background(), show, nil); err != nil {
		t.Fatal(err)
	}
	return formatListeningFixture{db: db, raw: raw, query: string(query)}
}

func (f formatListeningFixture) listen(t *testing.T, listener, session, station, segment string, at time.Time, snapshots ...int64) {
	t.Helper()
	for _, ms := range append([]int64{0}, snapshots...) {
		if _, err := f.db.RecordListening(context.Background(), listener, session, heartbeat(station, segment, ms, false), at.Add(time.Duration(ms)*time.Millisecond)); err != nil {
			t.Fatalf("listening fixture %s/%s: %v", listener, session, err)
		}
	}
}

func (f formatListeningFixture) skip(t *testing.T, listener, session, segment string, position int64, at time.Time) {
	t.Helper()
	if _, err := f.raw.Exec(`INSERT INTO listener_segment_skips(listener_id,session_id,segment_id,skipped_at,position_ms,duration_ms) VALUES(?,?,?,?,?,120000) ON CONFLICT DO NOTHING`, listener, session, segment, at.Format(time.RFC3339Nano), position); err != nil {
		t.Fatal(err)
	}
}

func (f formatListeningFixture) complete(t *testing.T, listener, segment string, at time.Time) {
	t.Helper()
	if err := f.db.MarkHeard(context.Background(), listener, segment, at); err != nil {
		t.Fatal(err)
	}
}

func (f formatListeningFixture) exactCompletion(t *testing.T, listener, id, station, segment string, at time.Time, testTraffic bool) {
	t.Helper()
	if _, err := f.raw.Exec(`INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,test_traffic,data) VALUES(?,?,?,?,?,'fixture',?,?, '{}')`, listener, id, station, "fixture-"+station+"-"+segment, segment, at.Format(time.RFC3339Nano), testTraffic); err != nil {
		t.Fatal(err)
	}
}

func (f formatListeningFixture) rows(t *testing.T) []formatListeningRow {
	t.Helper()
	rows, err := f.raw.Query(f.query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []formatListeningRow
	for rows.Next() {
		var row formatListeningRow
		if err := rows.Scan(&row.StationID, &row.StationName, &row.Format, &row.Week, &row.Started, &row.Completed, &row.CompletionRate, &row.Early, &row.Later, &row.Minutes, &row.Segments, &row.Share); err != nil {
			t.Fatal(err)
		}
		if row.Completed > row.Started || row.CompletionRate < 0 || row.CompletionRate > 1 {
			t.Fatalf("unbounded completion rate: %+v", row)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestFormatListeningQueryCohortsIgnoreRetriesAndTestTraffic(t *testing.T) {
	f := newFormatListeningFixture(t)
	at := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	f.listen(t, "alice", "a", "formats-a", "conversation", at, 30000, 60000, 60000)
	f.complete(t, "alice", "conversation", at.Add(time.Minute))
	f.exactCompletion(t, "alice", "a-finish", "formats-a", "conversation", at.Add(time.Minute), false)
	f.exactCompletion(t, "alice", "a-replay-finish", "formats-a", "conversation", at.Add(2*time.Hour), false)
	f.listen(t, "bob", "b", "formats-a", "conversation", at, 60000)
	f.skip(t, "bob", "b", "conversation", 14999, at.Add(time.Minute))
	f.skip(t, "bob", "b", "conversation", 30000, at.Add(2*time.Minute))
	f.listen(t, "bob", "b-replay", "formats-a", "conversation", at.Add(time.Hour), 30000)
	f.skip(t, "bob", "b-replay", "conversation", 15000, at.Add(time.Hour+30*time.Second))
	f.listen(t, "carol", "c", "formats-a", "explainer", at, 60000)
	f.complete(t, "carol", "explainer", at.Add(time.Minute))
	f.listen(t, "dan", "d", "formats-a", "legacy", at, 30000)
	f.listen(t, "test", "test", "formats-a", "conversation", at, 60000)
	f.skip(t, "test", "test", "conversation", 0, at.Add(time.Minute))
	f.complete(t, "test", "conversation", at.Add(time.Minute))
	if _, err := f.raw.Exec(`UPDATE listener_sessions SET test_traffic=1 WHERE listener_id='test'`); err != nil {
		t.Fatal(err)
	}
	f.listen(t, "registered-only", "registered", "formats-a", "explainer", at)
	f.listen(t, "eve", "e", "formats-b", "conversation", at, 30000)
	f.complete(t, "eve", "conversation", at.Add(30*time.Second))
	want := []formatListeningRow{
		{"formats-a", "Station formats-a", "solo_reporter", "2026-W43", 1, 1, 0, 0, 1, 1, 1, .3333},
		{"formats-a", "Station formats-a", "two_host", "2026-W43", 2, 1, 1, 1, 1, .5, 2.5, .3333},
		{"formats-a", "Station formats-a", "unknown", "2026-W43", 1, 0, 0, 0, 1, 0, .5, .3333},
		{"formats-b", "Station formats-b", "two_host", "2026-W43", 1, 1, 0, 0, 1, 1, .5, 1},
	}
	if got := f.rows(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("format cohort totals:\n got %+v\nwant %+v", got, want)
	}
}

func TestFormatListeningQueryUsesFirstAudibleISOWeekAndIncludesZeroTimeSkips(t *testing.T) {
	f := newFormatListeningFixture(t)
	sunday := time.Date(2021, 1, 3, 23, 59, 55, 0, time.UTC)
	monday := time.Date(2021, 1, 4, 12, 0, 0, 0, time.UTC)
	f.listen(t, "sunday", "sun", "formats-a", "conversation", sunday, 10000)
	f.complete(t, "sunday", "conversation", sunday.Add(10*time.Second))
	f.listen(t, "monday", "mon", "formats-a", "conversation", monday, 60000)
	f.complete(t, "history-only", "explainer", sunday)
	f.complete(t, "before-start", "legacy", monday.Add(-time.Hour))
	f.listen(t, "before-start", "past", "formats-a", "legacy", monday, 60000)
	f.listen(t, "zero-time-skip", "skip", "formats-a", "legacy", monday)
	f.skip(t, "zero-time-skip", "skip", "legacy", 0, monday.Add(time.Second))
	want := []formatListeningRow{
		{"formats-a", "Station formats-a", "two_host", "2020-W53", 1, 1, 0, 0, 1, 1, .17, 1},
		{"formats-a", "Station formats-a", "two_host", "2021-W01", 1, 0, 0, 0, 1, 0, 1, .5},
		{"formats-a", "Station formats-a", "unknown", "2021-W01", 2, 0, 1, 0, 1, 0, 1, .5},
	}
	if got := f.rows(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("first-audible ISO week or historical evidence:\n got %+v\nwant %+v", got, want)
	}
}

func TestFormatListeningQueryRequiresStationCompletionEvidence(t *testing.T) {
	f := newFormatListeningFixture(t)
	at := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	for _, listener := range []string{"ambiguous", "exact"} {
		f.listen(t, listener, "a", "formats-a", "conversation", at, 60000)
		f.listen(t, listener, "b", "formats-b", "conversation", at.Add(24*time.Hour), 60000)
	}
	f.complete(t, "ambiguous", "conversation", at.Add(24*time.Hour+time.Minute))
	f.complete(t, "exact", "conversation", at.Add(time.Minute))
	f.exactCompletion(t, "exact", "finish-a", "formats-a", "conversation", at.Add(time.Minute), false)
	f.exactCompletion(t, "exact", "finish-b", "formats-b", "conversation", at.Add(24*time.Hour+time.Minute), false)
	for _, listener := range []string{"test-fact", "other-station-fact"} {
		f.listen(t, listener, "a", "formats-a", "conversation", at, 60000)
		f.complete(t, listener, "conversation", at.Add(time.Minute))
	}
	f.exactCompletion(t, "test-fact", "test", "formats-a", "conversation", at.Add(time.Minute), true)
	f.exactCompletion(t, "other-station-fact", "other-station", "formats-b", "conversation", at.Add(time.Minute), false)
	want := []formatListeningRow{
		{"formats-a", "Station formats-a", "two_host", "2026-W43", 4, 1, 0, 0, 1, .25, 4, 1},
		{"formats-b", "Station formats-b", "two_host", "2026-W43", 2, 1, 0, 0, 1, .5, 2, 1},
	}
	if got := f.rows(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("station completion attribution:\n got %+v\nwant %+v", got, want)
	}
}
