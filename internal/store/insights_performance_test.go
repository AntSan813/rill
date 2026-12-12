//go:build perf

package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

// This fixture is local SQLite data, not production sampling or provider work.
// The race suite omits this volume test; -short also skips it explicitly.
func TestInsightProductionScalePerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("production-scale local fixture")
	}
	ctx := context.Background()
	path := os.Getenv("RILL_INSIGHT_PERFORMANCE_DB")
	if path == "" {
		path = filepath.Join(t.TempDir(), "insights-volume.sqlite")
	}
	_, statErr := os.Stat(path)
	reuse := statErr == nil
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	if err = db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	if !reuse {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// Existing tables use JSON clocks where no plain timestamp column exists.
		// Generate a deterministic year plus a small buffer, evenly spread by day.
		// Append time-bearing streams chronologically as production does; retain
		// every logical ID, observation clock, link and per-day row count.
		first := now.AddDate(0, 0, -400).Format(time.DateOnly)
		series := func(n int) string {
			return fmt.Sprintf("WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<%d) ", n)
		}
		clock := func(day string) string {
			return "strftime('%Y-%m-%dT00:00:00.000000000Z', '" + first + "', printf('+%d days'," + day + "))"
		}
		exec := func(query string) {
			t.Helper()
			if _, err := tx.ExecContext(ctx, query); err != nil {
				t.Fatal(err)
			}
		}
		exec(`INSERT INTO channels(id,version,data) VALUES('volume-station',1,'{"id":"volume-station","name":"Volume station","owner_id":"system","visibility":"public"}')`)
		exec(series(10) + `INSERT INTO sources(id,version,data) SELECT 'source-'||n,1,json_object('id','source-'||n,'name','Source '||n) FROM seq`)
		exec(series(5) + `INSERT INTO topics(id,version,data) SELECT 'topic-'||n,1,json_object('id','topic-'||n,'name','Topic '||n) FROM seq`)
		exec(series(20000) + `INSERT INTO stories(id,data) SELECT 'story-'||n,json_object('id','story-'||n,'title','Fixture story '||n,'first_seen',` + clock("(n-1)%400") + `) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(400000) + `INSERT INTO articles(id,acquisition_scope,url,data) SELECT 'report-'||n,'','https://fixture.invalid/report/'||n,json_object('id','report-'||n,'title','Fixture report '||n,'publisher','Fixture publisher','retrieved_at',` + clock("(n-1)%400") + `) FROM seq ORDER BY (n-1)%400,n`)
		exec(`INSERT INTO report_versions(report_id,version,data) SELECT id,1,data FROM articles ORDER BY rowid`)
		exec(series(400000) + `INSERT INTO source_reports(source_id,report_id) SELECT 'source-'||((n-1)%10+1),'report-'||n FROM seq`)
		exec(series(400000) + `INSERT INTO report_topics(report_id,source_id,topic_id) SELECT 'report-'||n,'source-'||((n-1)%10+1),'topic-'||((n-1)%5+1) FROM seq`)
		exec(series(400000) + `INSERT INTO story_reports(report_id,story_id) SELECT 'report-'||n,'story-'||((n-1)%20000+1) FROM seq`)
		exec(series(20000) + `INSERT INTO story_topics(story_id,topic_id) SELECT 'story-'||n,'topic-'||((n-1)%5+1) FROM seq`)
		exec(series(20000) + `INSERT INTO segments(id,story_id,story_version,cache_key,data) SELECT 'segment-'||n,'story-'||n,1,'segment-'||n,json_object('id','segment-'||n,'story_id','story-'||n,'channel_id','volume-station','format',CASE n%4 WHEN 0 THEN 'solo_reporter' WHEN 1 THEN 'interview' WHEN 2 THEN 'roundtable' ELSE 'debate' END,'report_ids',json_array('report-'||n),'created_at',` + clock("(n-1)%400") + `) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(20000) + `INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data) SELECT 'volume-station','segment-'||n,'publication-'||n,` + clock("(n-1)%400") + `,json_object('station_id','volume-station','segment_id','segment-'||n,'publication_id','publication-'||n,'provenance','automatic','associated_at',` + clock("(n-1)%400") + `) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(20000) + `INSERT INTO story_judgments(cache_key,station_id,story_id,state,data) SELECT 'judgment-'||n,'volume-station','story-'||n,'succeeded',json_object('at',` + clock("(n-1)%400") + `,'fit',json('true'),'weight','segment','kind','new','model','fixture') FROM seq ORDER BY (n-1)%400,n`)
		exec(series(20000) + `INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) SELECT 'operation-'||n,CASE n%10 WHEN 0 THEN 'station_preparation' ELSE 'dialogue' END,'volume-station','story-'||n,CASE n%10 WHEN 0 THEN 'failed' ELSE 'ready' END,` + clock("(n-1)%400") + `,json_object('id','operation-'||n,'kind',CASE n%10 WHEN 0 THEN 'station_preparation' ELSE 'dialogue' END,'station_id','volume-station','resource_id','story-'||n,'status',CASE n%10 WHEN 0 THEN 'failed' ELSE 'ready' END,'created_at',` + clock("(n-1)%400") + `,'updated_at',` + clock("(n-1)%400") + `,'result',json_object('segment_id','segment-'||n)) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(1000) + `INSERT INTO accounts(id,listener_id,handle,role,active,created_at) SELECT 'account-'||n,'listener-'||n,'handle-'||n,'listener',1,` + clock("0") + ` FROM seq`)
		exec(series(20000) + `INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic) SELECT 'listener-'||((n-1)%1000+1),'session-'||n,'volume-station',` + clock("(n-1)%400") + `,` + clock("(n-1)%400") + `,600000,1,'account-'||((n-1)%1000+1),0 FROM seq ORDER BY (n-1)%400,n`)
		exec(series(200000) + `INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) SELECT 'listener-'||(((n-1)/10)%1000+1),'session-'||((n-1)/10+1),'segment-'||((n-1)%20000+1),substr(` + clock("((n-1)/10)%400") + `,1,10),60000 FROM seq ORDER BY ((n-1)/10)%400,n`)
		exec(series(20000) + `INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,account_id,test_traffic,data) SELECT 'listener-'||((n-1)%1000+1),'completion-'||n,'volume-station','publication-'||n,'segment-'||n,'coverage-'||n,` + clock("(n-1)%400") + `,'account-'||((n-1)%1000+1),0,'{}' FROM seq ORDER BY (n-1)%400,n`)
		exec(series(300000) + `INSERT INTO usage_events(at,station_id,data) SELECT ` + clock("(n-1)%400") + `,'volume-station',json_object('provider','fixture','model','local','stage',CASE n%3 WHEN 0 THEN 'dialogue' WHEN 1 THEN 'review' ELSE 'speech' END,'resource_id',CASE n%3 WHEN 0 THEN 'story-'||((n-1)%20000+1) WHEN 1 THEN 'segment-'||((n-1)%20000+1) ELSE 'operation-'||((n-1)%20000+1) END,'outcome',CASE n%10 WHEN 0 THEN 'http_error' ELSE 'response' END,'estimated_usd',CASE n%20 WHEN 0 THEN NULL ELSE 0.001 END) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(10000) + `INSERT INTO fetch_runs(source_id,data) SELECT 'source-'||((n-1)%10+1),json_object('source_id','source-'||((n-1)%10+1),'started_at',` + clock("(n-1)%400") + `,'finished_at',` + clock("(n-1)%400") + `,'status',CASE n%10 WHEN 0 THEN 'error' ELSE 'success' END) FROM seq ORDER BY (n-1)%400,n`)
		exec(series(10000) + `INSERT INTO fuller_evidence_attempts(source_id,report_id,checked_at_unix,checked_at,status,failure_code,policy_sha256,attempt_count) SELECT 'source-'||((n-1)%10+1),'report-'||n,unixepoch(` + clock("(n-1)%400") + `),` + clock("(n-1)%400") + `,CASE n%10 WHEN 0 THEN 'fetch_failed' ELSE 'acquired' END,CASE n%10 WHEN 0 THEN 'transient_http_503' ELSE '' END,'fixture',1 FROM seq ORDER BY (n-1)%400,n`)
		exec(series(300000) + `INSERT INTO listener_plays(listener_id,play_id,session_id,station_id,segment_id,publication_id,account_id,test_traffic,guest,started_at,first_audio_ms,ended_at,end_reason,end_position_ms,duration_ms,audible_ms,covered_mask,timezone,client,control,player_style,lighter_visuals,updated_at) SELECT 'listener-'||((n-1)%1000+1),'play-'||n,'session-'||((n-1)%20000+1),'volume-station','segment-'||((n-1)%20000+1),'publication-'||((n-1)%20000+1),'account-'||((n-1)%1000+1),0,0,` + clock("(n-1)%400") + `,n%10000,` + clock("(n-1)%400") + `,CASE n%4 WHEN 0 THEN 'skipped' ELSE 'completed' END,60000,60000,45000,n%1048576,'UTC','desktop_browser','screen','disc',0,` + clock("(n-1)%400") + ` FROM seq ORDER BY (n-1)%400,n`)
		exec(series(200000) + `INSERT INTO listener_activity_hours(listener_id,session_id,segment_id,hour,listened_ms) SELECT 'listener-'||(((n-1)/10)%1000+1),'session-'||((n-1)/10+1),'segment-'||((n-1)%20000+1),strftime('%Y-%m-%dT00:00:00Z',` + clock("((n-1)/10)%400") + `),60000 FROM seq ORDER BY ((n-1)/10)%400,n`)
		exec(series(30000) + `INSERT INTO client_errors(at,fingerprint,kind,name,code,frame,build,route,client,play_id,station_id,listener_key) SELECT ` + clock("(n-1)%400") + `,'0123456789abcdef','media_error','MediaError','3','index-ZX0OnBQj.js:10:20','v1','/stations/:id','desktop_browser','play-'||n,'volume-station','0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' FROM seq ORDER BY (n-1)%400,n`)
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []struct {
		table string
		rows  int
	}{{"articles", 400000}, {"segments", 20000}, {"listener_activity", 200000}, {"usage_events", 300000}, {"listener_plays", 300000}, {"listener_activity_hours", 200000}, {"client_errors", 30000}} {
		var rows int
		if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM "+fixture.table).Scan(&rows); err != nil || rows != fixture.rows {
			t.Fatalf("performance fixture %s has %d rows, expected %d: %v", fixture.table, rows, fixture.rows, err)
		}
	}
	// Completed-day totals and equal-length comparisons must be served from
	// the same durable rollups, with no warm process-local clock/value cache.
	for days := 56; days > 1; days-- {
		day := now.AddDate(0, 0, -days).Format(time.DateOnly)
		if err = db.InsightRollupDay(ctx, day, now); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	if err = db.InsightRollupDay(ctx, now.AddDate(0, 0, -1).Format(time.DateOnly), now); err != nil {
		t.Fatal(err)
	}
	rollupElapsed := time.Since(started)
	ids := insightIDs()
	q := insights.Query{From: now.AddDate(0, 0, -28).Truncate(24 * time.Hour), To: now, Actor: "administrator", Cohort: "real"}
	started = time.Now()
	values, err := db.InsightMetrics(ctx, ids, q, true, now)
	comparisonElapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != len(ids) {
		t.Fatalf("returned %d metrics, expected %d", len(values), len(ids))
	}
	for _, v := range values {
		if v.Previous == nil {
			t.Fatal("comparison missing", v.ID)
		}
	}
	t.Logf("10× year fixture: one-day rollup %s; 28-day all-%d-metric request including comparison %s", rollupElapsed, len(ids), comparisonElapsed)
	if rollupElapsed >= 2*time.Second {
		t.Errorf("one-day rollup %s exceeds 2s", rollupElapsed)
	}
	if comparisonElapsed >= 500*time.Millisecond {
		t.Errorf("28-day metrics request with comparison %s exceeds 500ms", comparisonElapsed)
	}
	q.From = now.AddDate(0, 0, -56).Truncate(24 * time.Hour)
	for _, m := range insights.Catalog() {
		started = time.Now()
		page, err := db.InsightRecords(ctx, m.ID, q, "", "", "", 1)
		elapsed := time.Since(started)
		if err != nil {
			t.Fatal(m.ID, err)
		}
		if len(page.Records) > 1 {
			t.Fatal("page limit exceeded", m.ID)
		}
		t.Logf("56-day %s limit=1 page: %s", m.ID, elapsed)
		if elapsed >= 200*time.Millisecond {
			t.Errorf("%s limit=1 page %s exceeds 200ms", m.ID, elapsed)
		}
	}
}
