package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/mattn/go-sqlite3"
)

type readyHealthFixture struct {
	raw         *sql.DB
	path, query string
	at          time.Time
}

func newReadyHealthFixture(t *testing.T) readyHealthFixture {
	t.Helper()
	query, err := os.ReadFile("../../scripts/queries/ready-to-play-health.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ready-health.sqlite")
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
	return readyHealthFixture{raw: raw, path: path, query: string(query), at: time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)}
}

func (f readyHealthFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.raw.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func healthJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (f readyHealthFixture) station(t *testing.T, id, owner, mode string, sources []string) {
	t.Helper()
	channel := domain.DefaultChannel()
	channel.ID, channel.Name, channel.OwnerID = id, "Station "+id, owner
	channel.SourceIDs, channel.TopicIDs = sources, []string{"selected-topic"}
	channel.Curation = &domain.CurationSettings{MaxAgeHours: 24}
	if mode == domain.PublicationManual {
		channel.PublicationMode = mode
	} else {
		channel.SourceMode = mode
	}
	f.exec(t, `INSERT INTO channels(id,version,data) VALUES(?,1,?)`, id, healthJSON(t, channel))
}

func (f readyHealthFixture) story(t *testing.T, id, owner string, firstSeen, published time.Time) {
	t.Helper()
	story := domain.Story{ID: id, AcquisitionScope: owner, FirstSeen: firstSeen, LatestPublishedAt: published}
	f.exec(t, `INSERT INTO stories(id,data) VALUES(?,?)`, id, healthJSON(t, story))
}

func (f readyHealthFixture) segment(t *testing.T, id, story string) {
	t.Helper()
	f.exec(t, `INSERT INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,?,1,?,?)`, id, story, id, healthJSON(t, domain.Segment{ID: id, StoryID: story, CreatedAt: f.at.Add(-time.Hour)}))
}

func (f readyHealthFixture) session(t *testing.T, id string, station *string, ms int64, at time.Time, test bool, segments ...string) {
	t.Helper()
	f.exec(t, `INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,test_traffic) VALUES(?,?,?,?,?,?,1,?)`, id, id, station, at.Format(time.RFC3339Nano), at.Add(time.Duration(ms)*time.Millisecond).Format(time.RFC3339Nano), ms, test)
	for i, segment := range segments {
		listened := int64(0)
		if i == 0 {
			listened = ms
		}
		f.exec(t, `INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms) VALUES(?,?,?,?)`, id, id, segment, listened)
		if listened > 0 {
			f.exec(t, `INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES(?,?,?,?,?)`, id, id, segment, at.Format("2006-01-02"), listened)
		}
	}
}

func (f readyHealthFixture) workflow(t *testing.T, id, station, story, segment, status, code string, ahead bool, created, updated time.Time) {
	t.Helper()
	result := map[string]string{}
	if segment != "" {
		result["segment_id"], result["audio_key"] = segment, "fixture-audio"
	}
	value := domain.WorkflowOperation{ID: id, Kind: "station_preparation", StationID: station, ResourceID: story, Background: ahead, Status: status, Code: code, CreatedAt: created, UpdatedAt: updated, Result: json.RawMessage(healthJSON(t, result))}
	f.exec(t, `INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) VALUES(?,?,?,?,?,?,?)`, id, value.Kind, station, story, status, created.Format(time.RFC3339Nano), healthJSON(t, value))
}

func (f readyHealthFixture) rows(t *testing.T) map[string]map[string]any {
	t.Helper()
	// Like the operator command, execute the complete file as one read-only
	// statement; a read-only connection also prevents accidental mutations.
	var uncommented []string
	for _, line := range strings.Split(f.query, "\n") {
		uncommented = append(uncommented, strings.SplitN(line, "--", 2)[0])
	}
	statement := strings.TrimSpace(strings.Join(uncommented, "\n"))
	if strings.Count(statement, ";") != 1 || !strings.HasSuffix(statement, ";") {
		t.Fatal("health query must be exactly one statement")
	}
	read, err := sql.Open("sqlite3", "file:"+f.path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	conn, err := read.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Raw(func(driverConn any) error {
		// SQLITE_RECURSIVE is 33 in SQLite's authorizer API; this driver does
		// not export it. Match deployment/db_query.py's read-only allowlist.
		const sqliteRecursive = 33
		driverConn.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(action int, _, function, _ string) int {
			switch action {
			case sqlite3.SQLITE_SELECT, sqlite3.SQLITE_READ, sqliteRecursive:
				return sqlite3.SQLITE_OK
			case sqlite3.SQLITE_FUNCTION:
				if !strings.EqualFold(function, "load_extension") {
					return sqlite3.SQLITE_OK
				}
			}
			return sqlite3.SQLITE_DENY
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.QueryContext(context.Background(), f.query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]map[string]any{}
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		row := map[string]any{}
		for i, column := range columns {
			row[column] = values[i]
		}
		key := row["station_id"].(string) + "/" + row["day"].(string)
		if result[key] != nil {
			t.Fatalf("more than one station/day row: %s", key)
		}
		result[key] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func healthNumbers(t *testing.T, row map[string]any, want map[string]any) {
	t.Helper()
	for column, expected := range want {
		actual, exists := row[column]
		if !exists {
			t.Errorf("missing health column %s in %v", column, row)
			continue
		}
		if expected == nil {
			if actual != nil {
				t.Errorf("%s = %v, want unknown", column, actual)
			}
			continue
		}
		var number float64
		switch value := actual.(type) {
		case int64:
			number = float64(value)
		case float64:
			number = value
		default:
			t.Errorf("%s = %v, want %v", column, actual, expected)
			continue
		}
		if math.Abs(number-expected.(float64)) > .000001 {
			t.Errorf("%s = %v, want %v", column, number, expected)
		}
	}
}

func TestReadyToPlayHealthQueryRunsOnMigratedEmptyDatabase(t *testing.T) {
	f := newReadyHealthFixture(t)
	if got := f.rows(t); len(got) != 0 {
		t.Fatalf("empty database fabricated metrics: %v", got)
	}
}

func TestReadyToPlayHealthQueryBaselineKeepsUnknownReadinessAndWaits(t *testing.T) {
	f := newReadyHealthFixture(t)
	station := "baseline"
	f.station(t, station, "alice", "", nil)
	f.story(t, "story", "", f.at, f.at)
	for _, id := range []string{"ready", "late", "script-only", "other"} {
		f.segment(t, id, "story")
	}
	for _, id := range []string{"ready", "late", "script-only"} {
		f.session(t, id, &station, 3600000, f.at, false, id)
	}
	f.session(t, "ambiguous", &station, 3600000, f.at, false, "ready", "other")
	f.session(t, "registered-only", &station, 0, f.at, false, "ready")
	f.session(t, "test", &station, 3600000, f.at, true, "ready")
	f.session(t, "library", nil, 3600000, f.at, false, "ready")
	f.workflow(t, "already-ready", station, "story", "ready", "ready", "", true, f.at.Add(-2*time.Hour), f.at.Add(-time.Hour))
	f.workflow(t, "ready-later", station, "story", "late", "ready", "", false, f.at, f.at.Add(time.Minute))
	got := f.rows(t)
	if len(got) != 1 {
		t.Fatalf("station/test attribution: %v", got)
	}
	healthNumbers(t, got[station+"/2026-10-23"], map[string]any{
		"visits": 5.0, "audible_visits": 4.0, "single_story_visits": 3.0,
		"first_story_ready_by_start_visits": 1.0, "first_story_readiness_unknown_visits": 4.0,
		"listened_hours": 4.0, "start_wait_samples": 0.0, "between_wait_samples": 0.0,
		"first_audio_p50_ms": nil, "first_audio_p90_ms": nil, "stalls": nil, "stalls_per_listened_hour": nil,
		"known_spend_usd": 0.0, "unknown_cost_attempts": 0.0, "spend_per_listened_hour_usd": 0.0,
	})
}

func TestReadyToPlayHealthQueryWaitPercentilesStallsAndReceiptDay(t *testing.T) {
	f := newReadyHealthFixture(t)
	station := "waits"
	f.station(t, station, "alice", "", nil)
	f.story(t, "story", "", f.at, f.at)
	f.segment(t, "segment", "story")
	for i, ms := range []int64{0, 1000, 4000, 8000, 20000} {
		id := string(rune('a' + i))
		f.session(t, id, &station, 720000, f.at, false, "segment")
		f.exec(t, `INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES(?,?,'segment','start',?,?)`, id, id, f.at.Format(time.RFC3339Nano), ms)
		if i < 3 {
			f.exec(t, `INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES(?,?,'segment','between',?,?)`, id, id, f.at.Format(time.RFC3339Nano), ms)
		}
	}
	f.session(t, "test", &station, 3600000, f.at, true, "segment")
	f.exec(t, `INSERT INTO listener_playback_waits VALUES('test','test','segment','start',?,7200000)`, f.at.Format(time.RFC3339Nano))
	f.session(t, "delayed", &station, 0, f.at, false, "segment")
	f.exec(t, `INSERT INTO listener_playback_waits VALUES('delayed','delayed','segment','start',?,9000)`, f.at.Add(24*time.Hour).Format(time.RFC3339Nano))
	got := f.rows(t)
	healthNumbers(t, got[station+"/2026-10-23"], map[string]any{
		"listened_hours": 1.0, "start_wait_samples": 5.0, "first_audio_p50_ms": 4000.0,
		"first_audio_p90_ms": 20000.0, "between_wait_samples": 3.0, "stalls": 2.0, "stalls_per_listened_hour": 2.0,
	})
	healthNumbers(t, got[station+"/2026-10-24"], map[string]any{
		"visits": 0.0, "listened_hours": 0.0, "start_wait_samples": 1.0,
		"first_audio_p50_ms": 9000.0, "first_audio_p90_ms": 9000.0, "stalls_per_listened_hour": nil,
	})
}

func TestReadyToPlayHealthQueryPreparationAdmissionCohortsAndRetainedPriority(t *testing.T) {
	f := newReadyHealthFixture(t)
	f.station(t, "preparations", "alice", "", nil)
	for _, tc := range []struct {
		id, status, code string
		ahead            bool
	}{
		{"ahead-ready", "ready", "", true}, {"ahead-rejected", "rejected", "", true},
		{"ahead-legacy-rejection", "failed", "review_rejected", true},
		{"ahead-failed", "failed", "workflow_attempts_exhausted", true}, {"ahead-waiting", "waiting", "", true},
		{"listener-ready", "ready", "", false}, {"promoted-ready", "ready", "", false},
		{"listener-rejected", "rejected", "", false}, {"listener-expired", "expired", "", false},
		{"listener-running", "running", "", false},
	} {
		f.workflow(t, tc.id, "preparations", "story", "", tc.status, tc.code, tc.ahead, f.at, f.at.Add(24*time.Hour))
	}
	got := f.rows(t)
	if len(got) != 1 {
		t.Fatalf("outcomes must use admission day: %v", got)
	}
	healthNumbers(t, got["preparations/2026-10-23"], map[string]any{
		"ahead_preparations": 5.0, "ahead_ready": 1.0, "ahead_rejected": 2.0, "ahead_failed": 1.0, "ahead_open": 1.0,
		"listener_preparations": 5.0, "listener_ready": 2.0, "listener_rejected": 1.0, "listener_failed": 1.0, "listener_open": 1.0,
	})
}

func TestReadyToPlayHealthQueryJudgeDenominatorIncludesUnpreparedStoriesAndScopesSources(t *testing.T) {
	f := newReadyHealthFixture(t)
	for _, tc := range []struct {
		id, owner, mode string
		sources         []string
	}{
		{"alice-station", "alice", "", []string{"selected", "alice-feed"}},
		{"bob-station", "bob", "", []string{"selected", "bob-feed"}},
		{"manual", "alice", domain.PublicationManual, nil},
		{"original", "alice", domain.SourcesOriginalOnly, nil},
		{"agent", "alice", domain.SourcesAgentSession, nil},
	} {
		f.station(t, tc.id, tc.owner, tc.mode, tc.sources)
		f.session(t, tc.id, &tc.id, 0, f.at, false)
	}
	// An idle station must still expose matching stories that never reached a
	// listener, workflow, usage event or judgment.
	f.station(t, "idle", "alice", "", []string{"selected"})
	// Null source selection must enforce ownership independently of source IDs.
	f.station(t, "all-sources", "alice", "", nil)
	f.exec(t, `UPDATE channels SET data=json_set(data,'$.topic_ids',json('["ownership-topic"]')) WHERE id='all-sources'`)
	for _, id := range []string{"selected-topic", "other-topic", "ownership-topic"} {
		f.exec(t, `INSERT INTO topics(id,version,data) VALUES(?,1,?)`, id, healthJSON(t, domain.Topic{ID: id, Name: id, Enabled: true}))
	}
	for _, tc := range []struct {
		id, owner string
		enabled   bool
	}{
		{"selected", "", true}, {"deselected", "", true}, {"alice-feed", "alice", true},
		{"bob-feed", "bob", true}, {"disabled", "", false},
	} {
		f.exec(t, `INSERT INTO sources(id,version,data) VALUES(?,1,?)`, tc.id, healthJSON(t, domain.Source{ID: tc.id, Name: tc.id, OwnerID: tc.owner, Enabled: tc.enabled}))
	}
	for _, tc := range []struct {
		id, source, owner, topic string
		firstSeen, published     time.Time
	}{
		{"judged", "selected", "", "selected-topic", f.at, f.at},
		{"never-prepared", "selected", "", "selected-topic", f.at, f.at},
		{"alice-private", "alice-feed", "alice", "selected-topic", f.at, f.at},
		{"bob-private", "bob-feed", "bob", "selected-topic", f.at, f.at},
		{"wrong-source", "deselected", "", "selected-topic", f.at, f.at},
		{"disabled-source", "disabled", "", "selected-topic", f.at, f.at},
		{"wrong-topic", "selected", "", "other-topic", f.at, f.at},
		{"old-first-seen", "selected", "", "selected-topic", f.at.Add(-37 * time.Hour), f.at},
		{"old-reporting", "selected", "", "selected-topic", f.at, f.at.Add(-25 * time.Hour)},
		{"future-reporting", "selected", "", "selected-topic", f.at, f.at.Add(24 * time.Hour)},
	} {
		f.story(t, tc.id, tc.owner, tc.firstSeen, tc.published)
		f.exec(t, `INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)`, tc.id, tc.owner, "https://example.invalid/"+tc.id, healthJSON(t, domain.Article{ID: tc.id, AcquisitionScope: tc.owner, PublishedAt: tc.published}))
		f.exec(t, `INSERT INTO source_reports(source_id,report_id) VALUES(?,?)`, tc.source, tc.id)
		f.exec(t, `INSERT INTO story_reports(report_id,story_id) VALUES(?,?)`, tc.id, tc.id)
		f.exec(t, `INSERT INTO report_topics(report_id,source_id,topic_id) VALUES(?,?,?)`, tc.id, tc.source, tc.topic)
	}
	for _, story := range []string{"judged", "never-prepared", "alice-private", "bob-private"} {
		f.exec(t, `INSERT INTO report_topics(report_id,source_id,topic_id) SELECT report_id,source_id,'ownership-topic' FROM source_reports WHERE report_id=?`, story)
	}
	for _, story := range []string{"judged", "alice-private"} {
		f.exec(t, `INSERT INTO story_judgments(cache_key,station_id,story_id,state,data) VALUES(?,'alice-station',?,'succeeded',?)`, story, story, healthJSON(t, domain.StoryJudgment{At: f.at}))
	}
	f.exec(t, `INSERT INTO story_judgments VALUES('repeat-key','alice-station','judged','succeeded',?)`, healthJSON(t, domain.StoryJudgment{At: f.at}))
	f.exec(t, `INSERT INTO story_judgments VALUES('attempted','alice-station','never-prepared','attempted','{}')`)
	f.exec(t, `INSERT INTO story_judgments VALUES('too-late','alice-station','never-prepared','succeeded',?)`, healthJSON(t, domain.StoryJudgment{At: f.at.Add(24 * time.Hour)}))
	got := f.rows(t)
	healthNumbers(t, got["alice-station/2026-10-23"], map[string]any{"source_in_window_stories": 3.0, "judged_source_in_window_stories": 2.0, "judge_coverage": .666667})
	healthNumbers(t, got["bob-station/2026-10-23"], map[string]any{"source_in_window_stories": 3.0, "judged_source_in_window_stories": 0.0, "judge_coverage": 0.0})
	healthNumbers(t, got["all-sources/2026-10-23"], map[string]any{"source_in_window_stories": 3.0, "judged_source_in_window_stories": 0.0, "judge_coverage": 0.0})
	healthNumbers(t, got["idle/2026-10-23"], map[string]any{"visits": 0.0, "source_in_window_stories": 2.0, "judged_source_in_window_stories": 0.0, "judge_coverage": 0.0})
	for _, station := range []string{"manual", "original", "agent"} {
		healthNumbers(t, got[station+"/2026-10-23"], map[string]any{"source_in_window_stories": nil, "judged_source_in_window_stories": nil, "judge_coverage": nil})
	}
}

func TestReadyToPlayHealthQuerySpendDistinguishesUnknownFromZeroAndReservations(t *testing.T) {
	f := newReadyHealthFixture(t)
	station := "spend"
	f.station(t, station, "alice", "", nil)
	f.story(t, "story", "", f.at, f.at)
	f.segment(t, "segment", "story")
	f.session(t, "first", &station, 3600000, f.at, false, "segment")
	f.session(t, "second", &station, 1800000, f.at.Add(24*time.Hour), false, "segment")
	for _, tc := range []struct {
		data              string
		admitted, settled int
		charge            any
		day               int
	}{
		{`{"estimated_usd":0.25}`, 0, 1, nil, 0},
		{`{"estimated_usd":99}`, 1, 0, 500000, 0},
		{`{"admission":{"charged_microusd":125000}}`, 1, 1, nil, 0},
		{`{"estimated_usd":null}`, 0, 1, nil, 0},
		{`{"estimated_usd":0}`, 0, 1, nil, 1},
		{`{"estimated_usd":null}`, 0, 1, nil, 2},
	} {
		f.exec(t, `INSERT INTO usage_events(at,station_id,data,admitted,settled,charged_microusd) VALUES(?,?,?,?,?,?)`, f.at.Add(time.Duration(tc.day)*24*time.Hour).Format(time.RFC3339Nano), station, tc.data, tc.admitted, tc.settled, tc.charge)
	}
	got := f.rows(t)
	healthNumbers(t, got[station+"/2026-10-23"], map[string]any{
		"provider_attempts": 4.0, "known_spend_usd": .875, "unknown_cost_attempts": 1.0,
		"unsettled_attempts": 1.0, "spend_per_listened_hour_usd": nil,
	})
	healthNumbers(t, got[station+"/2026-10-24"], map[string]any{
		"provider_attempts": 1.0, "known_spend_usd": 0.0, "unknown_cost_attempts": 0.0,
		"unsettled_attempts": 0.0, "spend_per_listened_hour_usd": 0.0,
	})
	healthNumbers(t, got[station+"/2026-10-25"], map[string]any{
		"visits": 0.0, "provider_attempts": 1.0, "known_spend_usd": nil, "unknown_cost_attempts": 1.0,
		"spend_per_listened_hour_usd": nil,
	})
}
