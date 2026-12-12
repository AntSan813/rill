package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

func TestInsightSQLNearestRankAndSmallSamples(t *testing.T) {
	for _, id := range []string{"first_audio_wait", "time_to_publish"} {
		t.Run(id, func(t *testing.T) {
			ctx := context.Background()
			var db *Store
			var q insights.Query
			if id == "first_audio_wait" {
				f := seedInsightListening(t)
				db, q = f.db, f.window
				q.From = q.To.AddDate(0, 0, 1)
			} else {
				db, q = seedInsightPipeline(t)
				q.From = q.From.Add(4 * time.Hour)
			}
			q.To = q.From.Add(time.Hour)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			if id == "time_to_publish" {
				exec(`INSERT INTO articles(id,url,data) VALUES('rank-report','https://fixture.invalid/rank','{}')`)
				exec(`INSERT INTO report_versions(report_id,version,data) VALUES('rank-report',1,json_object('retrieved_at',?))`, q.From.Format(sqlTimeLayout))
			}
			for i := 1; i <= 20; i++ {
				key := fmt.Sprint("rank-", i)
				at := q.From.Add(time.Duration(i) * time.Millisecond).Format(sqlTimeLayout)
				if id == "first_audio_wait" {
					exec(`INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic) VALUES('private-real-one',?,'station-a',?,?,0,0,'account-real-one',0)`, key, at, at)
					exec(`INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES('private-real-one',?,'segment-a','start',?,?)`, key, at, i)
				} else {
					exec(`INSERT INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,'s1',1,?,json_object('report_ids',json_array('rank-report')))`, key, key)
					exec(`INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data) VALUES('a',?,?,?,'{}')`, key, key, at)
				}
			}
			values, err := db.InsightMetrics(ctx, []string{id}, q, false, q.To)
			if err != nil {
				t.Fatal(err)
			}
			got := values[0]
			if got.Count != 20 || got.Numerator != 20 || got.Denominator != 0 || got.Unknown != 0 || got.Value == nil || *got.Value != 10 || got.Median == nil || *got.Median != 10 || got.P90 == nil || *got.P90 != 18 || got.SmallSample || got.Reason != "" {
				t.Fatalf("nearest rank from persisted timings: %+v", got)
			}
			// The upper bound excludes the twentieth observation, crossing the
			// sample threshold without changing the persisted fixture.
			q.To = q.From.Add(20 * time.Millisecond)
			values, err = db.InsightMetrics(ctx, []string{id}, q, false, q.To)
			if err != nil {
				t.Fatal(err)
			}
			got = values[0]
			if got.Count != 19 || got.Numerator != 19 || got.Value != nil || got.Median != nil || got.P90 != nil || !got.SmallSample || got.Reason != "small_sample" {
				t.Fatalf("nineteen timings must remain a small sample: %+v", got)
			}
			page, err := db.InsightRecords(ctx, id, q, "", "", "", 100)
			if err != nil || len(page.Records) != 19 {
				t.Fatal("timing records", page, err)
			}
			// Counts alone cannot establish a distribution. Exercise the actual
			// SQL aggregate boundary with a count-only relation.
			r, err := db.insightReader(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			m, _ := insights.Lookup(id)
			counts, err := r.aggregateSource(ctx, m, insightSQL{Query: `SELECT 20 AS n,0 AS d,0 AS u,20 AS c,NULL AS sample`}, "")
			if err != nil {
				t.Fatal(err)
			}
			if v := counts[""]; v.Count != 20 || v.Value != nil || v.Median != nil || v.P90 != nil || v.Reason != "percentiles_require_records" {
				t.Fatal("count-only percentiles", v)
			}
		})
	}
}

func TestInsightSQLNullRatiosAndUnknownAmounts(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	noActivity := f.window.To.AddDate(0, 0, 1)
	for _, row := range []struct {
		at   time.Time
		data string
	}{
		{f.window.From.Add(time.Nanosecond), `{}`},
		{noActivity, `{"estimated_usd":3}`},
		{noActivity, `{}`},
	} {
		if _, err := f.db.db.ExecContext(ctx, `INSERT INTO usage_events(at,station_id,data) VALUES(?,'station-b',?)`, row.at.Format(sqlTimeLayout), row.data); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		id         string
		noActivity bool
		n, d, u    float64
		count      int64
		records    int
		reason     string
	}{
		{"spend_usd", false, 0, 0, 2, 2, 2, "unknown_cost"},
		{"cost_per_listened_hour", false, 0, 2.0 / 60, 2, 2, 3, "unknown_cost"},
		{"cost_per_listened_hour", true, 3, 0, 1, 2, 2, "no_listening"},
	} {
		t.Run(fmt.Sprintf("%s/no_activity=%t", tc.id, tc.noActivity), func(t *testing.T) {
			q := f.window
			q.Station = "station-b"
			if tc.noActivity {
				q.From, q.To = noActivity, noActivity.AddDate(0, 0, 1)
			}
			values, err := f.db.InsightMetrics(ctx, []string{tc.id}, q, false, q.To)
			if err != nil {
				t.Fatal(err)
			}
			v := values[0]
			if v.Value != nil || v.Reason != tc.reason || v.Numerator != tc.n || v.Denominator != tc.d || v.Unknown != tc.u || v.Count != tc.count {
				t.Fatalf("null amount %+v, want %+v", v, tc)
			}
			page, err := f.db.InsightRecords(ctx, tc.id, q, "", "", "", 100)
			if err != nil || len(page.Records) != tc.records {
				t.Fatal("null amount records", page, err)
			}
		})
	}
}

func TestInsightSQLPendingPublicationDoesNotPass(t *testing.T) {
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	q.From = q.From.Add(4 * time.Hour)
	q.To = q.From.Add(time.Hour)
	if _, err := db.db.ExecContext(ctx, `INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) VALUES
('pending-published','dialogue','a','s1','running',?,'{}'),
('pending-parent','station_preparation','a','s1','ready',?,'{"result":{"composition_id":"pending-published","segment_id":"g1"}}')`, q.From.Format(sqlTimeLayout), q.From.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	values, err := db.InsightMetrics(ctx, []string{"scripts_passed"}, q, false, q.To)
	if err != nil {
		t.Fatal(err)
	}
	if v := values[0]; v.Numerator != 0 || v.Denominator != 0 || v.Unknown != 0 || v.Count != 1 || v.Value != nil || v.Reason != "no_denominator" {
		t.Fatal("pending publication counted as passed", v)
	}
	page, err := db.InsightRecords(ctx, "scripts_passed", q, "", "", "", 100)
	if err != nil || len(page.Records) != 1 {
		t.Fatal(page, err)
	}
	r := page.Records[0]
	if r.ID != "pending-published" || r.Published == nil || !*r.Published || r.Terminal == nil || *r.Terminal || r.Numerator != 0 || r.Denominator != 0 {
		t.Fatal("pending publication record", r)
	}
}

func TestInsightSQLWindowBounds(t *testing.T) {
	db, q := seedInsightPipeline(t)
	q.To = q.From.Add(400 * 24 * time.Hour)
	page, err := db.InsightRecords(context.Background(), "reports_imported", q, "", "", "", 100)
	if err != nil || len(page.Records) != 3 {
		t.Fatal("400-day window", page, err)
	}
	for _, to := range []time.Time{q.To.Add(time.Nanosecond), q.From} {
		q.To = to
		if _, err := db.InsightRecords(context.Background(), "reports_imported", q, "", "", "", 100); err != insights.ErrQuery {
			t.Fatal("invalid window accepted", q, err)
		}
	}
}
