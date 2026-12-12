package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

// The frozen fixture was created by HEAD's Store.Open and EnsureListenerSchema,
// before player styles, without providers. Preserve the exact sqlite_master SQL
// and rows, including SQLite's internal tables, as deployment/promote.py does.
func TestPlayerStyleSchemaPreservesMainDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "main.sqlite")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	fixture, err := os.ReadFile("testdata/player_styles_main.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(ctx, string(fixture)); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(ctx, `INSERT INTO listener_preferences(listener_id,version,favorite_stations,playback_rate,volume,transition_style) VALUES('alice',4,'["ai-tech"]',1.25,0.4,'host')`); err != nil {
		t.Fatal(err)
	}
	before := playerStyleDatabaseSnapshot(t, raw)
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertPlayerStyleSchemaAddition(t, before, playerStyleDatabaseSnapshot(t, raw), false)
	if err = db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	value, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || value.Version != 4 || value.PlayerStyle != "station" || value.TransitionStyle != "host" || value.PlaybackRate != 1.25 || value.Volume != .4 || !reflect.DeepEqual(value.FavoriteStationIDs, []string{"ai-tech"}) {
		t.Fatal("startup changed existing preferences or the default style", value, err)
	}
	assertPlayerStyleSchemaAddition(t, before, playerStyleDatabaseSnapshot(t, raw), true)
	t.Logf("preserved %d existing tables and %d schema objects; added only approved empty tables and indexes, including lineage lookups", len(before.rows), len(before.schema))
}

type playerStyleSchemaObject struct {
	kind string
	name string
}

type playerStyleDatabaseState struct {
	schema map[playerStyleSchemaObject]sql.NullString
	rows   map[string][][]any
}

func playerStyleDatabaseSnapshot(t *testing.T, db *sql.DB) playerStyleDatabaseState {
	t.Helper()
	state := playerStyleDatabaseState{schema: map[playerStyleSchemaObject]sql.NullString{}, rows: map[string][][]any{}}
	objects, err := db.Query("SELECT type,name,sql FROM sqlite_master ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	defer objects.Close()
	tables := []string{}
	for objects.Next() {
		var object playerStyleSchemaObject
		var definition sql.NullString
		if err = objects.Scan(&object.kind, &object.name, &definition); err != nil {
			t.Fatal(err)
		}
		state.schema[object] = definition
		if object.kind == "table" {
			tables = append(tables, object.name)
		}
	}
	if err = objects.Err(); err != nil {
		t.Fatal(err)
	}
	objects.Close()
	sort.Strings(tables)
	for _, table := range tables {
		quoted := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		rows, err := db.Query("SELECT * FROM " + quoted)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		rows.Close()
		if err != nil {
			t.Fatal(err)
		}
		order := make([]string, len(columns))
		for i := range columns {
			order[i] = fmt.Sprint(i + 1)
		}
		rows, err = db.Query("SELECT * FROM " + quoted + " ORDER BY " + strings.Join(order, ","))
		if err != nil {
			t.Fatal(err)
		}
		state.rows[table] = [][]any{}
		for rows.Next() {
			values, targets := make([]any, len(columns)), make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err = rows.Scan(targets...); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			state.rows[table] = append(state.rows[table], values)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func assertPlayerStyleSchemaAddition(t *testing.T, before, after playerStyleDatabaseState, listenerInitialized bool) {
	t.Helper()
	for object, definition := range before.schema {
		if got, exists := after.schema[object]; !exists || got != definition {
			t.Fatalf("existing %s %s SQL changed: before %q, after %q", object.kind, object.name, definition.String, got.String)
		}
	}
	for table, rows := range before.rows {
		if !reflect.DeepEqual(after.rows[table], rows) {
			t.Fatalf("existing table %s rows changed: before %v, after %v", table, rows, after.rows[table])
		}
	}
	want := map[playerStyleSchemaObject]sql.NullString{
		{kind: "table", name: "sponsor_spots"}:                                         {String: "CREATE TABLE sponsor_spots(\nid TEXT PRIMARY KEY, data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)", Valid: true},
		{kind: "table", name: "sponsor_spot_plays"}:                                    {String: "CREATE TABLE sponsor_spot_plays(\nlistener_id TEXT NOT NULL, play_id TEXT NOT NULL, spot_id TEXT NOT NULL REFERENCES sponsor_spots(id),\naudio_key TEXT NOT NULL, account_id TEXT, guest INTEGER NOT NULL CHECK(guest IN (0,1)),\ntest_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), started_at TEXT NOT NULL,\nheard_ms INTEGER NOT NULL CHECK(heard_ms>=0), completed INTEGER NOT NULL CHECK(completed IN (0,1)),\nupdated_at TEXT NOT NULL, PRIMARY KEY(listener_id,play_id))", Valid: true},
		{kind: "table", name: "sponsor_spot_recordings"}:                               {String: "CREATE TABLE sponsor_spot_recordings(\nspot_id TEXT NOT NULL REFERENCES sponsor_spots(id), audio_key TEXT NOT NULL,\nduration_seconds REAL NOT NULL, PRIMARY KEY(spot_id,audio_key))", Valid: true},
		{kind: "index", name: "sponsor_spot_plays_spot_started"}:                       {String: "CREATE INDEX sponsor_spot_plays_spot_started ON sponsor_spot_plays(spot_id,started_at)", Valid: true},
		{kind: "index", name: "sqlite_autoindex_sponsor_spots_1"}:                      {},
		{kind: "index", name: "sqlite_autoindex_sponsor_spot_plays_1"}:                 {},
		{kind: "index", name: "sqlite_autoindex_sponsor_spot_recordings_1"}:            {},
		{kind: "table", name: "developer_settings"}:                                    {String: "CREATE TABLE developer_settings(\nid INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL CHECK(revision>=2), data TEXT NOT NULL)", Valid: true},
		{kind: "table", name: "developer_settings_revisions"}:                          {String: "CREATE TABLE developer_settings_revisions(\nrevision INTEGER PRIMARY KEY CHECK(revision>=2), data TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, result TEXT NOT NULL)", Valid: true},
		{kind: "table", name: "listener_player_styles"}:                                {String: "CREATE TABLE listener_player_styles(listener_id TEXT PRIMARY KEY, player_style TEXT NOT NULL)", Valid: true},
		{kind: "index", name: "sqlite_autoindex_listener_player_styles_1"}:             {},
		{kind: "table", name: "story_match_decisions"}:                                 {String: "CREATE TABLE story_match_decisions(article_id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL, data TEXT NOT NULL)", Valid: true},
		{kind: "index", name: "sqlite_autoindex_story_match_decisions_1"}:              {},
		{kind: "table", name: "workflow_operations"}:                                   {String: "CREATE TABLE workflow_operations(\nid TEXT PRIMARY KEY, kind TEXT NOT NULL, station_id TEXT NOT NULL,\nresource_id TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL, data TEXT NOT NULL)", Valid: true},
		{kind: "index", name: "sqlite_autoindex_workflow_operations_1"}:                {},
		{kind: "index", name: "workflow_pending"}:                                      {String: "CREATE INDEX workflow_pending ON workflow_operations(kind,status,created_at,id)", Valid: true},
		{kind: "index", name: "workflow_station_resource"}:                             {String: "CREATE INDEX workflow_station_resource ON workflow_operations(station_id,resource_id)", Valid: true},
		{kind: "index", name: "workflow_generations"}:                                  {String: "CREATE INDEX workflow_generations ON workflow_operations(\ncoalesce(json_extract(data,'$.base_id'),id),coalesce(json_extract(data,'$.generation'),1))", Valid: true},
		{kind: "table", name: "workflow_stages"}:                                       {String: "CREATE TABLE workflow_stages(\noperation_id TEXT NOT NULL REFERENCES workflow_operations(id), name TEXT NOT NULL,\nstatus TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(operation_id,name))", Valid: true},
		{kind: "index", name: "sqlite_autoindex_workflow_stages_1"}:                    {},
		{kind: "table", name: "fuller_evidence_settings"}:                              {String: "CREATE TABLE fuller_evidence_settings(\nid INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL CHECK(revision>=2),\npermission_note TEXT NOT NULL, updated_at TEXT NOT NULL)", Valid: true},
		{kind: "table", name: "fuller_evidence_settings_revisions"}:                    {String: "CREATE TABLE fuller_evidence_settings_revisions(\nid INTEGER NOT NULL REFERENCES fuller_evidence_settings(id), revision INTEGER NOT NULL CHECK(revision>=2),\npermission_note TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,\nPRIMARY KEY(id,revision))", Valid: true},
		{kind: "index", name: "sqlite_autoindex_fuller_evidence_settings_revisions_1"}: {},
		{kind: "table", name: "provider_entries"}:                                      {String: "CREATE TABLE provider_entries(\nid TEXT PRIMARY KEY, revision INTEGER NOT NULL CHECK(revision>=1), definition_json TEXT NOT NULL,\nciphertext BLOB, removed INTEGER NOT NULL CHECK(removed IN (0,1)), updated_at TEXT NOT NULL)", Valid: true},
		{kind: "index", name: "sqlite_autoindex_provider_entries_1"}:                   {},
		{kind: "table", name: "provider_entry_revisions"}:                              {String: "CREATE TABLE provider_entry_revisions(\nid TEXT NOT NULL REFERENCES provider_entries(id), revision INTEGER NOT NULL CHECK(revision>=1),\ndefinition_json TEXT NOT NULL, ciphertext BLOB, removed INTEGER NOT NULL CHECK(removed IN (0,1)),\nactor_id TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY(id,revision))", Valid: true},
		{kind: "index", name: "sqlite_autoindex_provider_entry_revisions_1"}:           {},
		{kind: "table", name: "provider_credentials"}:                                  {String: "CREATE TABLE provider_credentials(\nprovider TEXT PRIMARY KEY CHECK(provider IN ('gemini','anthropic','openai','openai-compatible')),\nrevision INTEGER NOT NULL CHECK(revision>=1), ciphertext BLOB, updated_at TEXT NOT NULL)", Valid: true},
		{kind: "table", name: "provider_credentials_revisions"}:                        {String: "CREATE TABLE provider_credentials_revisions(\nprovider TEXT NOT NULL REFERENCES provider_credentials(provider), revision INTEGER NOT NULL CHECK(revision>=1),\nciphertext BLOB, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,\nPRIMARY KEY(provider,revision))", Valid: true},
		{kind: "index", name: "sqlite_autoindex_provider_credentials_1"}:               {},
		{kind: "index", name: "sqlite_autoindex_provider_credentials_revisions_1"}:     {},
	}
	// Insights adds two empty tables, plain indexes and portable stored-JSON extraction.
	want[playerStyleSchemaObject{kind: "table", name: "insight_rollups"}] = sql.NullString{String: "CREATE TABLE insight_rollups(\nday TEXT NOT NULL, metric_id TEXT NOT NULL, breakdown TEXT NOT NULL, key TEXT NOT NULL,\ncohort TEXT NOT NULL, numerator REAL, denominator REAL, unknown REAL, computed_at TEXT NOT NULL,\nPRIMARY KEY(day,metric_id,breakdown,key,cohort))", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "insight_annotations"}] = sql.NullString{String: "CREATE TABLE insight_annotations(\nid TEXT PRIMARY KEY, at TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('deploy','note')),\nlabel TEXT NOT NULL, ref TEXT, created_by TEXT NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_insight_rollups_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_insight_annotations_1"}] = sql.NullString{}
	for name, ddl := range map[string]string{
		"insight_article_scope":          "CREATE INDEX insight_article_scope ON articles(id,acquisition_scope)",
		"insight_report_retrieved":       "CREATE INDEX insight_report_retrieved ON report_versions(json_extract(data,'$.retrieved_at'))",
		"insight_rollup_metric_day":      "CREATE INDEX insight_rollup_metric_day ON insight_rollups(metric_id,day,cohort)",
		"insight_usage_station_time":     "CREATE INDEX insight_usage_station_time ON usage_events(station_id,at)",
		"insight_operation_created":      "CREATE INDEX insight_operation_created ON workflow_operations(created_at,id)",
		"insight_coverage_time":          "CREATE INDEX insight_coverage_time ON station_segment_coverage(associated_at,station_id)",
		"insight_completion_time":        "CREATE INDEX insight_completion_time ON listener_completion_facts(completed_at,station_id)",
		"insight_completion_publication": "CREATE INDEX insight_completion_publication ON listener_completion_facts(station_id,publication_id)",
		"insight_recording_claim_time":   "CREATE INDEX insight_recording_claim_time ON work_claims(state,completed_at)",
		"insight_capture_time":           "CREATE INDEX insight_capture_time ON fuller_evidence_attempts(checked_at_unix,source_id)",
		"insight_feedback_time":          "CREATE INDEX insight_feedback_time ON feedback_reports(created_at,station_id)",
		"insight_annotation_at":          "CREATE INDEX insight_annotation_at ON insight_annotations(at)",
		"insight_annotation_deploy_ref":  "CREATE UNIQUE INDEX insight_annotation_deploy_ref ON insight_annotations(ref) WHERE kind='deploy' AND ref IS NOT NULL",
	} {
		want[playerStyleSchemaObject{kind: "index", name: name}] = sql.NullString{String: ddl, Valid: true}
	}
	// Listener telemetry is additive and its startup tables remain empty.
	want[playerStyleSchemaObject{kind: "table", name: "listener_plays"}] = sql.NullString{String: "CREATE TABLE listener_plays(\nlistener_id TEXT NOT NULL, play_id TEXT NOT NULL, session_id TEXT NOT NULL,\nstation_id TEXT NOT NULL REFERENCES channels(id), segment_id TEXT NOT NULL REFERENCES segments(id),\npublication_id TEXT, account_id TEXT REFERENCES accounts(id),\ntest_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), guest INTEGER NOT NULL CHECK(guest IN (0,1)),\nstarted_at TEXT NOT NULL, first_audio_ms INTEGER,\nended_at TEXT, end_reason TEXT, end_position_ms INTEGER, duration_ms INTEGER,\naudible_ms INTEGER NOT NULL DEFAULT 0, covered_mask INTEGER NOT NULL DEFAULT 0,\ntimezone TEXT NOT NULL, client TEXT NOT NULL, control TEXT NOT NULL,\nplayer_style TEXT NOT NULL, lighter_visuals INTEGER NOT NULL CHECK(lighter_visuals IN (0,1)),\nupdated_at TEXT NOT NULL, PRIMARY KEY(listener_id,play_id))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_listener_plays_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "listener_activity_hours"}] = sql.NullString{String: "CREATE TABLE listener_activity_hours(\nlistener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),\nhour TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>0),\nPRIMARY KEY(listener_id,session_id,segment_id,hour))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_listener_activity_hours_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "client_errors"}] = sql.NullString{String: "CREATE TABLE client_errors(\nid INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, fingerprint TEXT NOT NULL,\nkind TEXT NOT NULL, name TEXT NOT NULL, code TEXT NOT NULL, frame TEXT NOT NULL,\nbuild TEXT NOT NULL, route TEXT NOT NULL, client TEXT NOT NULL,\nplay_id TEXT NOT NULL, station_id TEXT NOT NULL, listener_key TEXT NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_plays_started"}] = sql.NullString{String: "CREATE INDEX listener_plays_started ON listener_plays(started_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_plays_station_started"}] = sql.NullString{String: "CREATE INDEX listener_plays_station_started ON listener_plays(station_id,started_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_plays_segment"}] = sql.NullString{String: "CREATE INDEX listener_plays_segment ON listener_plays(segment_id)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_plays_listener_started"}] = sql.NullString{String: "CREATE INDEX listener_plays_listener_started ON listener_plays(listener_id,started_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_plays_ended"}] = sql.NullString{String: "CREATE INDEX listener_plays_ended ON listener_plays(ended_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "listener_activity_hours_hour"}] = sql.NullString{String: "CREATE INDEX listener_activity_hours_hour ON listener_activity_hours(hour)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "client_errors_at"}] = sql.NullString{String: "CREATE INDEX client_errors_at ON client_errors(at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "client_errors_fingerprint_at"}] = sql.NullString{String: "CREATE INDEX client_errors_fingerprint_at ON client_errors(fingerprint,at)", Valid: true}
	// Exact approved overlap additions; existing schema and every old row stay pinned.
	for name, ddl := range map[string]string{
		"listener_reports": `CREATE TABLE listener_reports(
id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('problem','idea')),
category TEXT, status TEXT NOT NULL CHECK(status IN ('new','triaged','planned','fixed','wont_fix')),
station_id TEXT REFERENCES channels(id), segment_id TEXT REFERENCES segments(id), publication_id TEXT,
submitter_key TEXT NOT NULL, account_id TEXT REFERENCES accounts(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, created_at TEXT NOT NULL, revision INTEGER NOT NULL, data TEXT NOT NULL,
UNIQUE(submitter_key,request_id))`,
		"listener_report_revisions": `CREATE TABLE listener_report_revisions(
report_id TEXT NOT NULL, revision INTEGER NOT NULL, status TEXT NOT NULL,
actor_id TEXT NOT NULL, at TEXT NOT NULL, note TEXT NOT NULL,
PRIMARY KEY(report_id,revision))`,
		"segment_ratings": `CREATE TABLE segment_ratings(
listener_id TEXT NOT NULL, publication_id TEXT NOT NULL,
station_id TEXT NOT NULL REFERENCES channels(id), segment_id TEXT NOT NULL REFERENCES segments(id),
rating TEXT NOT NULL CHECK(rating IN ('up','down','none')), reasons TEXT NOT NULL,
note TEXT NOT NULL, play_id TEXT NOT NULL, position_ms INTEGER NOT NULL,
created_at TEXT NOT NULL, updated_at TEXT NOT NULL, revision INTEGER NOT NULL,
PRIMARY KEY(listener_id,publication_id))`,
		"segment_rating_revisions": `CREATE TABLE segment_rating_revisions(
listener_id TEXT NOT NULL, publication_id TEXT NOT NULL, revision INTEGER NOT NULL,
rating TEXT NOT NULL CHECK(rating IN ('up','down','none')), reasons TEXT NOT NULL, note TEXT NOT NULL,
at TEXT NOT NULL, PRIMARY KEY(listener_id,publication_id,revision))`,
		"listener_report_deliveries": `CREATE TABLE listener_report_deliveries(
 report_id TEXT PRIMARY KEY, address_hash TEXT NOT NULL,
 attempted_at TEXT NOT NULL, sent_at TEXT)`,
	} {
		want[playerStyleSchemaObject{kind: "table", name: name}] = sql.NullString{String: ddl, Valid: true}
	}
	for _, name := range []string{
		"sqlite_autoindex_listener_reports_1", "sqlite_autoindex_listener_reports_2",
		"sqlite_autoindex_listener_report_revisions_1", "sqlite_autoindex_segment_ratings_1",
		"sqlite_autoindex_segment_rating_revisions_1", "sqlite_autoindex_listener_report_deliveries_1",
	} {
		want[playerStyleSchemaObject{kind: "index", name: name}] = sql.NullString{}
	}
	for name, ddl := range map[string]string{
		"listener_reports_date":            "CREATE INDEX listener_reports_date ON listener_reports(created_at,id)",
		"listener_reports_status_date":     "CREATE INDEX listener_reports_status_date ON listener_reports(status,created_at,id)",
		"listener_reports_station_date":    "CREATE INDEX listener_reports_station_date ON listener_reports(station_id,created_at,id)",
		"segment_ratings_updated":          "CREATE INDEX segment_ratings_updated ON segment_ratings(updated_at)",
		"segment_ratings_station_updated":  "CREATE INDEX segment_ratings_station_updated ON segment_ratings(station_id,updated_at)",
		"listener_report_delivery_time":    "CREATE INDEX listener_report_delivery_time ON listener_report_deliveries(attempted_at)",
		"listener_report_delivery_pending": "CREATE INDEX listener_report_delivery_pending ON listener_report_deliveries(address_hash,sent_at)",
	} {
		want[playerStyleSchemaObject{kind: "index", name: name}] = sql.NullString{String: ddl, Valid: true}
	}
	want[playerStyleSchemaObject{kind: "table", name: "background_leases"}] = sql.NullString{String: "CREATE TABLE background_leases(\nname TEXT PRIMARY KEY, owner_id TEXT NOT NULL, expires_at_ns INTEGER NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "production_capacity"}] = sql.NullString{String: "CREATE TABLE production_capacity(\nid TEXT PRIMARY KEY, owner_id TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('job','attempt')),\npayer_id TEXT NOT NULL, station_id TEXT NOT NULL, resource_id TEXT NOT NULL, expires_at_ns INTEGER NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "production_capacity_live"}] = sql.NullString{String: "CREATE INDEX production_capacity_live ON production_capacity(kind,expires_at_ns,payer_id)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "production_capacity_resource"}] = sql.NullString{String: "CREATE INDEX production_capacity_resource ON production_capacity(station_id,resource_id,kind,expires_at_ns)", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "work_claims"}] = sql.NullString{String: "CREATE TABLE work_claims(\n\t\tkey TEXT NOT NULL,\n\t\ttoken TEXT NOT NULL,\n\t\towner TEXT NOT NULL,\n\t\tstate TEXT NOT NULL,\n\t\texpires_at INTEGER NOT NULL,\n\t\tcompleted_at INTEGER NOT NULL DEFAULT 0,\n\t\toutcome BLOB,\n\t\tPRIMARY KEY(key,token)\n\t)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "work_claim_running"}] = sql.NullString{String: "CREATE UNIQUE INDEX work_claim_running ON work_claims(key) WHERE state='running'", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "work_claim_completed"}] = sql.NullString{String: "CREATE INDEX work_claim_completed ON work_claims(key,completed_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_background_leases_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_work_claims_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_production_capacity_1"}] = sql.NullString{}
	if listenerInitialized {
		for name, ddl := range map[string]string{
			"insight_activity_day":    "CREATE INDEX insight_activity_day ON listener_activity(day,listener_id,session_id)",
			"insight_session_started": "CREATE INDEX insight_session_started ON listener_sessions(started_at,listener_id)",
			"insight_skip_time":       "CREATE INDEX insight_skip_time ON listener_segment_skips(skipped_at)",
			"insight_wait_time":       "CREATE INDEX insight_wait_time ON listener_playback_waits(kind,waited_at)",
		} {
			want[playerStyleSchemaObject{kind: "index", name: name}] = sql.NullString{String: ddl, Valid: true}
		}
		want[playerStyleSchemaObject{kind: "table", name: "listener_segment_skips"}] = sql.NullString{String: "CREATE TABLE listener_segment_skips(\n  listener_id TEXT NOT NULL, session_id TEXT NOT NULL,\n  segment_id TEXT NOT NULL REFERENCES segments(id),\n  skipped_at TEXT NOT NULL,\n  position_ms INTEGER NOT NULL CHECK(position_ms>=0),\n  duration_ms INTEGER NOT NULL CHECK(duration_ms>=0),\n  PRIMARY KEY(listener_id,session_id,segment_id),\n  FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id))", Valid: true}
		want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_listener_segment_skips_1"}] = sql.NullString{}
		want[playerStyleSchemaObject{kind: "table", name: "listener_playback_waits"}] = sql.NullString{String: "CREATE TABLE listener_playback_waits(\n  listener_id TEXT NOT NULL, session_id TEXT NOT NULL,\n  segment_id TEXT NOT NULL REFERENCES segments(id),\n  kind TEXT NOT NULL CHECK(kind IN ('start','between')),\n  waited_at TEXT NOT NULL,\n  wait_ms INTEGER NOT NULL CHECK(wait_ms>=0),\n  PRIMARY KEY(listener_id,session_id,kind,segment_id),\n  FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id))", Valid: true}
		want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_listener_playback_waits_1"}] = sql.NullString{}
	}
	for object := range before.schema {
		delete(want, object)
	}
	want[playerStyleSchemaObject{kind: "table", name: "story_judgments"}] = sql.NullString{String: "CREATE TABLE story_judgments(\ncache_key TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),\nstory_id TEXT NOT NULL REFERENCES stories(id), state TEXT NOT NULL, data TEXT NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_story_judgments_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "station_brief_revisions"}] = sql.NullString{String: "CREATE TABLE station_brief_revisions(\nstation_id TEXT NOT NULL REFERENCES channels(id), revision INTEGER NOT NULL,\nsettings_version INTEGER NOT NULL, saved_at TEXT NOT NULL, saved_by TEXT NOT NULL,\norigin TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,revision))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_station_brief_revisions_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "station_readiness_revisions"}] = sql.NullString{String: "CREATE TABLE station_readiness_revisions(\nstation_id TEXT NOT NULL REFERENCES channels(id), revision INTEGER NOT NULL,\nsettings_version INTEGER NOT NULL, saved_at TEXT NOT NULL, saved_by TEXT NOT NULL,\norigin TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,revision))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_station_readiness_revisions_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "readiness_preparations"}] = sql.NullString{String: "CREATE TABLE readiness_preparations(\noperation_id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),\nstory_id TEXT NOT NULL, coverage_id TEXT NOT NULL, stage TEXT NOT NULL,\ntarget INTEGER NOT NULL, started_at TEXT NOT NULL)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_readiness_preparations_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "index", name: "readiness_preparation_station_date"}] = sql.NullString{String: "CREATE INDEX readiness_preparation_station_date ON readiness_preparations(station_id,started_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "story_judgments_station_story"}] = sql.NullString{String: "CREATE INDEX story_judgments_station_story ON story_judgments(station_id,story_id)", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "access_requests"}] = sql.NullString{String: "CREATE TABLE access_requests(\n id TEXT PRIMARY KEY, email TEXT NOT NULL,\n status TEXT NOT NULL CHECK(status IN ('pending','invited','dismissed')),\n first_requested_at TEXT NOT NULL, last_requested_at TEXT NOT NULL,\n receipt_sent_at TEXT, decided_at TEXT, decided_by TEXT NOT NULL DEFAULT '', invitation_id TEXT NOT NULL DEFAULT '')", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "access_requests_pending_email"}] = sql.NullString{String: "CREATE UNIQUE INDEX access_requests_pending_email ON access_requests(email) WHERE status='pending'", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "access_requests_pending_order"}] = sql.NullString{String: "CREATE INDEX access_requests_pending_order ON access_requests(status,last_requested_at DESC,id)", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "access_request_deliveries"}] = sql.NullString{String: "CREATE TABLE access_request_deliveries(\n id INTEGER PRIMARY KEY AUTOINCREMENT,\n category TEXT NOT NULL CHECK(category IN ('submission','receipt','admin_notice')),\n address_hash TEXT NOT NULL, attempted_at TEXT NOT NULL, sent_at TEXT)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "access_request_delivery_category_time"}] = sql.NullString{String: "CREATE INDEX access_request_delivery_category_time ON access_request_deliveries(category,attempted_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "access_request_delivery_address_time"}] = sql.NullString{String: "CREATE INDEX access_request_delivery_address_time ON access_request_deliveries(address_hash,attempted_at)", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_access_requests_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "fuller_evidence_retries"}] = sql.NullString{String: "CREATE TABLE fuller_evidence_retries(acquisition_scope TEXT NOT NULL, url TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(acquisition_scope,url))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_fuller_evidence_retries_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "table", name: "fuller_evidence_attempts"}] = sql.NullString{String: "CREATE TABLE fuller_evidence_attempts(\nsource_id TEXT NOT NULL, report_id TEXT NOT NULL, checked_at_unix INTEGER NOT NULL,\nchecked_at TEXT NOT NULL, status TEXT NOT NULL, failure_code TEXT NOT NULL,\npolicy_sha256 TEXT NOT NULL, attempt_count INTEGER NOT NULL,\nPRIMARY KEY(source_id,report_id,policy_sha256,attempt_count,checked_at))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_fuller_evidence_attempts_1"}] = sql.NullString{}
	want[playerStyleSchemaObject{kind: "index", name: "fuller_evidence_attempt_source_time"}] = sql.NullString{String: "CREATE INDEX fuller_evidence_attempt_source_time ON fuller_evidence_attempts(source_id,checked_at_unix)", Valid: true}
	want[playerStyleSchemaObject{kind: "table", name: "website_links"}] = sql.NullString{String: "CREATE TABLE website_links(\nsource_id TEXT NOT NULL REFERENCES sources(id),\nlisting_url TEXT NOT NULL,\nurl TEXT NOT NULL,\ndata TEXT NOT NULL,\nPRIMARY KEY(source_id,listing_url,url))", Valid: true}
	want[playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_website_links_1"}] = sql.NullString{}
	approvedIndexes, err := os.ReadFile("testdata/pipeline_lineage_indexes.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range strings.Split(string(approvedIndexes), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		fields := strings.Fields(statement)
		if len(fields) < 5 || fields[0] != "CREATE" || fields[1] != "INDEX" {
			t.Fatalf("invalid approved index definition: %s", statement)
		}
		name := fields[2]
		if name == "lineage_time_segment" && !listenerInitialized {
			continue
		}
		want[playerStyleSchemaObject{kind: "index", name: name}] = sql.NullString{String: statement, Valid: true}
	}
	for object := range want {
		if _, exists := before.schema[object]; exists {
			delete(want, object)
		}
	}
	added := map[playerStyleSchemaObject]sql.NullString{}
	for object, definition := range after.schema {
		if _, exists := before.schema[object]; !exists {
			added[object] = definition
		}
	}
	if !reflect.DeepEqual(added, want) {
		t.Fatalf("unexpected schema additions: got %v, want %v", added, want)
	}
	emptyTables := []string{"listener_plays", "listener_activity_hours", "client_errors", "insight_rollups", "insight_annotations", "readiness_preparations", "station_readiness_revisions", "background_leases", "work_claims", "production_capacity", "access_requests", "access_request_deliveries", "listener_player_styles", "story_match_decisions", "story_judgments", "fuller_evidence_settings", "fuller_evidence_settings_revisions", "fuller_evidence_retries", "fuller_evidence_attempts", "website_links", "provider_credentials", "provider_credentials_revisions", "provider_entries", "provider_entry_revisions", "developer_settings", "developer_settings_revisions"}
	if listenerInitialized {
		emptyTables = append(emptyTables, "listener_segment_skips", "listener_playback_waits")
	}
	for _, table := range emptyTables {
		if _, existed := before.rows[table]; existed {
			continue
		}
		if rows, exists := after.rows[table]; !exists || len(rows) != 0 {
			t.Fatalf("new %s table must be empty at startup: %v", table, rows)
		}
	}
}

func TestPlayerStylePreferenceTableAndConcurrentPatches(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name, column, savedTransition := "current-preferences", ", transition_style TEXT NOT NULL DEFAULT 'host'", "host"
		if legacy {
			name, column, savedTransition = "before-transitions", "", "station"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "preferences.sqlite")
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = raw.Exec(`CREATE TABLE listener_preferences(listener_id TEXT PRIMARY KEY, version INTEGER NOT NULL, favorite_stations TEXT NOT NULL, playback_rate REAL NOT NULL, volume REAL NOT NULL` + column + `); INSERT INTO listener_preferences(listener_id,version,favorite_stations,playback_rate,volume) VALUES('alice',4,'["ai-tech"]',1.25,0.4);`)
			raw.Close()
			if err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var callers sync.WaitGroup
			errs := make(chan error, 4)
			for range 4 {
				callers.Add(1)
				go func() {
					defer callers.Done()
					errs <- db.EnsureListenerSchema(ctx, now)
				}()
			}
			callers.Wait()
			for range 4 {
				if err = <-errs; err != nil {
					t.Fatal("concurrent listener initialization failed", err)
				}
			}
			initial, err := db.ListenerPreferences(ctx, "alice")
			if err != nil || initial.Version != 4 || initial.PlayerStyle != "station" || initial.TransitionStyle != savedTransition || initial.PlaybackRate != 1.25 || initial.Volume != .4 || !reflect.DeepEqual(initial.FavoriteStationIDs, []string{"ai-tech"}) {
				t.Fatal("initialization lost existing preferences or station default", initial, err)
			}
			style, volume := "disc", .65
			for _, patch := range []store.ListenerPreferencePatch{{PlayerStyle: &style}, {Volume: &volume}} {
				callers.Add(1)
				go func(patch store.ListenerPreferencePatch) {
					defer callers.Done()
					_, err := db.SaveListenerPreferences(ctx, "alice", patch)
					errs <- err
				}(patch)
			}
			callers.Wait()
			for range 2 {
				if err = <-errs; err != nil {
					t.Fatal(err)
				}
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err = db.EnsureListenerSchema(ctx, now); err != nil {
				t.Fatal(err)
			}
			value, err := db.ListenerPreferences(ctx, "alice")
			if err != nil || value.Version != 6 || value.PlayerStyle != style || value.Volume != volume || value.TransitionStyle != savedTransition || value.PlaybackRate != initial.PlaybackRate || !reflect.DeepEqual(value.FavoriteStationIDs, initial.FavoriteStationIDs) {
				t.Fatal("concurrent saves or reopening lost a preference", value, err)
			}
			other, err := db.ListenerPreferences(ctx, "bob")
			if err != nil || other.Version != 0 || other.PlayerStyle != "station" {
				t.Fatal("another listener inherited the override", other, err)
			}
			style = "station"
			value, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &style})
			if err != nil || value.Version != 7 || value.PlayerStyle != "station" || value.Volume != volume {
				t.Fatal("following station lost another preference", value, err)
			}
			invalid := "missing"
			if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &invalid}); err == nil {
				t.Fatal("direct preference save accepted an unsupported style")
			}
			unchanged, err := db.ListenerPreferences(ctx, "alice")
			if err != nil || !reflect.DeepEqual(unchanged, value) {
				t.Fatal("invalid preference changed saved state", unchanged, err)
			}
		})
	}
}

func TestPlayerStylePreferenceAtomicSavesAndUnrelatedPatches(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "atomic-preferences.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	volume := .5
	value, err := db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume})
	if err != nil || value.PlayerStyle != "station" || value.Version != 1 {
		t.Fatal("unrelated save changed the default style", value, err)
	}
	var count int
	if err = raw.QueryRow("SELECT count(*) FROM listener_player_styles").Scan(&count); err != nil || count != 0 {
		t.Fatal("unrelated save created a style row", count, err)
	}
	style := "disc"
	value, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &style})
	if err != nil || value.PlayerStyle != style || value.Volume != volume || value.Version != 2 {
		t.Fatal("style-only save lost existing playback preferences", value, err)
	}
	// Refuse style writes at the storage boundary: unrelated patches must still
	// succeed, and a rejected combined save must roll back its preference row.
	if _, err = raw.Exec(`CREATE TRIGGER reject_player_style_insert BEFORE INSERT ON listener_player_styles BEGIN SELECT RAISE(ABORT, 'style write refused'); END;
CREATE TRIGGER reject_player_style_update BEFORE UPDATE ON listener_player_styles BEGIN SELECT RAISE(ABORT, 'style write refused'); END;`); err != nil {
		t.Fatal(err)
	}
	volume = .7
	value, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume})
	if err != nil || value.PlayerStyle != style || value.Volume != volume || value.Version != 3 {
		t.Fatal("unrelated patch rewrote or erased the override", value, err)
	}
	style, volume = "neon", .9
	if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &style, Volume: &volume}); err == nil {
		t.Fatal("style write failure was ignored")
	}
	unchanged, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || !reflect.DeepEqual(unchanged, value) {
		t.Fatal("failed style write committed a partial preference save", unchanged, err)
	}
}

func TestStationPlayerStylePersistenceAndVersion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "stations.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	station, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil || station.PlayerStyle != nil {
		t.Fatal("station without a choice must stay unset", station, err)
	}
	other := domain.DefaultChannel()
	other.ID = "other"
	if _, err = db.EnsureChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	style := "neon"
	station.PlayerStyle = &style
	saved, err := db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil || saved.SettingsVersion != 2 {
		t.Fatal("style save lost version guard", saved, err)
	}
	if _, err = db.SaveChannel(ctx, station, station.SettingsVersion); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale station style save was accepted", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reloaded, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil || reloaded.SettingsVersion != saved.SettingsVersion || reloaded.PlayerStyle == nil || *reloaded.PlayerStyle != style {
		t.Fatal("restart replaced the saved station style", reloaded, err)
	}
	unaffected, err := db.Channel(ctx, other.ID)
	if err != nil || unaffected.PlayerStyle != nil || unaffected.SettingsVersion != 1 {
		t.Fatal("style save changed another station", unaffected, err)
	}
	reloaded.PlayerStyle = nil
	cleared, err := db.SaveChannel(ctx, reloaded, reloaded.SettingsVersion)
	if err != nil || cleared.PlayerStyle != nil || cleared.SettingsVersion != 3 {
		t.Fatal("station style could not be cleared", cleared, err)
	}
	reloaded, err = db.Channel(ctx, station.ID)
	if err != nil || reloaded.PlayerStyle != nil || reloaded.SettingsVersion != cleared.SettingsVersion {
		t.Fatal("cleared style was not persisted", reloaded, err)
	}
}

func TestStoredPlayerStylesReadWithoutRewriting(t *testing.T) {
	for _, style := range []string{"track", "scope", "wire", "atlas", "unknown", "station", "cover", "neon", "disc", "lines"} {
		t.Run(style, func(t *testing.T) {
			supported := style == "cover" || style == "neon" || style == "disc" || style == "lines"
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "stored-styles.sqlite")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			station, err := db.EnsureChannel(ctx, domain.DefaultChannel())
			if err != nil {
				t.Fatal(err)
			}
			if err = db.EnsureListenerSchema(ctx, now); err != nil {
				t.Fatal(err)
			}
			volume := .4
			if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume}); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err = raw.Exec("UPDATE channels SET data=json_set(data,'$.player_style',?) WHERE id=?", style, station.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = raw.Exec("INSERT INTO listener_player_styles(listener_id,player_style) VALUES('alice',?)", style); err != nil {
				t.Fatal(err)
			}
			before := playerStyleDatabaseSnapshot(t, raw)
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err = db.EnsureListenerSchema(ctx, now); err != nil {
				t.Fatal(err)
			}
			read, err := db.EnsureChannel(ctx, domain.DefaultChannel())
			if err != nil {
				t.Fatal(err)
			}
			listed, err := db.Channels(ctx)
			if err != nil || len(listed) != 1 {
				t.Fatal(listed, err)
			}
			for _, value := range []domain.Channel{read, listed[0]} {
				if supported {
					if value.PlayerStyle == nil || *value.PlayerStyle != style {
						t.Fatal("read discarded a supported station style", value)
					}
				} else if value.PlayerStyle != nil {
					t.Fatal("unsupported station style must read as unchosen", value)
				}
				if value.SettingsVersion != station.SettingsVersion || !value.UpdatedAt.Equal(station.UpdatedAt) {
					t.Fatal("read changed station version or timestamp", value)
				}
			}
			preferences, err := db.ListenerPreferences(ctx, "alice")
			want := style
			if !supported {
				want = "station"
			}
			if err != nil || preferences.PlayerStyle != want || preferences.Version != 1 || preferences.Volume != volume {
				t.Fatal("stored listener style did not resolve without changing preferences", preferences, err)
			}
			if after := playerStyleDatabaseSnapshot(t, raw); !reflect.DeepEqual(before, after) {
				t.Fatal("restart or reads changed existing schema or rows")
			}

			// An unrelated listener save leaves the original override row alone.
			volume = .6
			preferences, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume})
			if err != nil || preferences.PlayerStyle != want || preferences.Version != 2 || preferences.Volume != volume {
				t.Fatal("unrelated listener save failed or changed style/version", preferences, err)
			}
			var stored string
			if err = raw.QueryRow("SELECT player_style FROM listener_player_styles WHERE listener_id='alice'").Scan(&stored); err != nil || stored != style {
				t.Fatal("unrelated listener save rewrote the stored override", stored, err)
			}
			replacement := "neon"
			preferences, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &replacement})
			if err != nil || preferences.PlayerStyle != replacement || preferences.Version != 3 || preferences.Volume != volume {
				t.Fatal("explicit listener style save failed", preferences, err)
			}
			if err = raw.QueryRow("SELECT player_style FROM listener_player_styles WHERE listener_id='alice'").Scan(&stored); err != nil || stored != replacement {
				t.Fatal("explicit listener save did not replace stored style", stored, err)
			}
			if style != "station" && !supported {
				if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{PlayerStyle: &style}); err == nil {
					t.Fatal("new listener save accepted an unsupported style")
				}
			}
			unchanged, err := db.ListenerPreferences(ctx, "alice")
			if err != nil || !reflect.DeepEqual(unchanged, preferences) {
				t.Fatal("rejected save changed listener state", unchanged, err)
			}
		})
	}
}
