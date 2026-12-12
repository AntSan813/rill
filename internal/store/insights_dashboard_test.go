package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestInsightDashboardSessionLengthAndOccurrenceRatios(t *testing.T) {
	f := seedInsightPlays(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id    string
		n, d  float64
		count int64
	}{
		{"session_length", 2, 0, 2},
		{"play_skip_rate", 1, 2, 2},
		{"play_lighter_visuals", 0, 3, 3},
	} {
		results, err := f.db.InsightMetrics(ctx, []string{tc.id}, f.window, true, f.window.To)
		if err != nil || len(results) != 1 {
			t.Fatalf("%s: %+v %v", tc.id, results, err)
		}
		v := results[0]
		if v.Numerator != tc.n || v.Denominator != tc.d || v.Count != tc.count || !v.SmallSample || v.Previous == nil {
			t.Fatalf("%s: %+v", tc.id, v)
		}
		if tc.id == "session_length" && (v.Value != nil || v.Median != nil || v.Reason != "small_sample") {
			t.Fatal("tiny session sample cannot establish a percentile", v)
		}
		page, err := f.db.InsightRecords(ctx, tc.id, f.window, "", "", "", 100)
		if err != nil || int64(len(page.Records)) != tc.count {
			t.Fatal(tc.id, page, err)
		}
		for _, r := range page.Records {
			if !strings.HasPrefix(r.ListenerLabel, "Listener ") || r.StationID == "station-hidden" {
				t.Fatal("missing anonymous label or hidden station", r)
			}
			if r.Kind == "session" && (r.Value == nil || r.ListenedMS <= 0 || r.Terminal == nil || *r.Terminal) {
				t.Fatal("session duration or unfinished-state evidence missing", r)
			}
		}
	}
	bands, err := f.db.InsightBreakdown(ctx, "session_length", "length_band", f.window)
	if err != nil || len(bands) != 2 || bands[0].Numerator != 1 || bands[1].Numerator != 1 {
		t.Fatal("whole-session audible duration bands", bands, err)
	}
	formats, err := f.db.InsightBreakdown(ctx, "play_skip_rate", "format", f.window)
	if err != nil || len(formats) != 2 {
		t.Fatal(formats, err)
	}
	for _, r := range formats {
		if r.Denominator != 1 || (r.Key == "interview" && r.Numerator != 1) || (r.Key == "solo_reporter" && r.Numerator != 0) {
			t.Fatal(r)
		}
	}
	q := f.window
	q.Cohort = "guests"
	results, err := f.db.InsightMetrics(ctx, []string{"session_length"}, q, false, q.To)
	if err != nil || results[0].Count != 0 || results[0].Value != nil {
		t.Fatal("guest sessions lack heartbeat evidence", results, err)
	}
}

func TestInsightDashboardHelpfulRatingsByFormat(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	results, err := f.db.InsightMetrics(ctx, []string{"rating_helpful"}, f.window, false, f.window.To)
	if err != nil || results[0].Numerator != 2 || results[0].Denominator != 3 || !results[0].SmallSample {
		t.Fatal(results, err)
	}
	rows, err := f.db.InsightBreakdown(ctx, "rating_helpful", "format", f.window)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Key == "solo_reporter" && (r.Numerator != 1 || r.Denominator != 1) || r.Key == "interview" && (r.Numerator != 1 || r.Denominator != 2) {
			t.Fatal(r)
		}
	}
	for _, dimension := range []string{"station_reason", "format_reason"} {
		rows, err := f.db.InsightBreakdown(ctx, "ratings", dimension, f.window)
		if err != nil || len(rows) != 4 {
			t.Fatal("complete reason aggregates", dimension, rows, err)
		}
		for _, row := range rows {
			var key []string
			if err := json.Unmarshal([]byte(row.Key), &key); err != nil || len(key) != 2 || row.Numerator != 1 || !strings.Contains(row.Label, " · ") {
				t.Fatal(dimension, row, key, err)
			}
			page, err := f.db.InsightRecords(ctx, "ratings", f.window, dimension, row.Key, "", 1)
			if err != nil || len(page.Records) != 1 || !strings.Contains(strings.Join(page.Records[0].Reasons, ","), key[1]) {
				t.Fatal("composite reason drill-down", dimension, row, page, err)
			}
			if dimension == "station_reason" && page.Records[0].StationID != key[0] || dimension == "format_reason" && page.Records[0].Format != key[0] {
				t.Fatal("reason belongs to wrong group", dimension, row, page)
			}
		}
	}
}

func TestInsightDashboardPublicationCohortAndCost(t *testing.T) {
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	at := q.From.Format(sqlTimeLayout)
	// Two receipts for one publication are still one prepared publication.
	for _, id := range []string{"record-one", "record-two"} {
		insightTestExec(t, db, `INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data)VALUES(?,'station_preparation','a','s1','ready',?,?)`, id, at, `{"result":{"segment_id":"g1","audio_key":"exact-recording"}}`)
	}
	insightTestExec(t, db, `INSERT INTO accounts(id,listener_id,handle,role,active,created_at)VALUES('real-account','private-dashboard-listener','Private name','listener',1,?)`, at)
	insightTestExec(t, db, `INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic)VALUES('private-dashboard-listener','session','a',?,?,60000,1,'real-account',0)`, at, at)
	insightTestExec(t, db, `INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms)VALUES('private-dashboard-listener','session','g1',60000)`)
	// The play and completion arrive after the cohort window. Throughput excludes
	// them; the publication cohort follows those exact publications forward.
	later := q.To.Add(time.Hour).Format(sqlTimeLayout)
	insightTestExec(t, db, `INSERT INTO listener_plays(listener_id,play_id,session_id,station_id,segment_id,publication_id,account_id,test_traffic,guest,started_at,first_audio_ms,timezone,client,control,player_style,lighter_visuals,updated_at)VALUES('private-dashboard-listener','first','session','a','g1','p1','real-account',0,0,?,100,'UTC','desktop_browser','screen','disc',0,?)`, later, later)
	insightTestExec(t, db, `INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,account_id,test_traffic,data)VALUES('private-dashboard-listener','complete','a','p1','g1','coverage',?,'real-account',0,'{}')`, later)
	insightTestExec(t, db, `INSERT INTO usage_events(at,station_id,data)VALUES(?,'a','{"estimated_usd":2,"stage":"speech"}')`, at)
	insightTestExec(t, db, `INSERT INTO usage_events(at,station_id,data)VALUES(?,'a','{"stage":"speech"}')`, at)
	for _, tc := range []struct {
		id      string
		n, d, u float64
		count   int64
	}{
		{"recorded_publications", 1, 0, 2, 3},
		{"publication_played", 1, 3, 0, 3},
		{"publication_completed", 1, 3, 0, 3},
		{"publication_unheard", 0, 1, 2, 3},
		{"cost_per_prepared_story", 2, 1, 1, 2},
		{"time_to_first_play", 1, 0, 2, 1},
	} {
		v, err := db.InsightMetrics(ctx, []string{tc.id}, q, false, q.To.Add(2*time.Hour))
		if err != nil || len(v) != 1 || v[0].Numerator != tc.n || v[0].Denominator != tc.d || v[0].Unknown != tc.u || v[0].Count != tc.count {
			t.Fatalf("%s: %+v want %+v: %v", tc.id, v, tc, err)
		}
		page, err := db.InsightRecords(ctx, tc.id, q, "", "", "", 100)
		if err != nil || len(page.Records) == 0 {
			t.Fatal(tc.id, page, err)
		}
		body, _ := json.Marshal(page)
		if strings.Contains(string(body), "private-dashboard") || strings.Contains(string(body), "Hidden station") || strings.Contains(string(body), "station-hidden") {
			t.Fatal("private cohort evidence leaked", string(body))
		}
		if tc.id == "time_to_first_play" {
			var known int
			for _, record := range page.Records {
				if record.Value != nil {
					known++
					if math.Abs(*record.Value-90001000) > 1e-6 || record.RetrievedAt == nil || record.FirstPlayAt == nil {
						t.Fatal("exact first report to first play timing", record)
					}
				}
			}
			if known != 1 {
				t.Fatal("missing or invented first play timing", page)
			}
		}
	}
	for _, id := range []string{"segments_published", "recorded_publications", "publication_played", "publication_completed", "time_to_publish", "time_to_first_play"} {
		rows, err := db.InsightBreakdown(ctx, id, "source", q)
		if err != nil || len(rows) != 2 {
			t.Fatal(id, rows, err)
		}
		// Frozen g1/g2 report IDs both point at source one; gc has no evidence.
		for _, row := range rows {
			if row.Key != "one" && row.Key != "unknown" {
				t.Fatal("invented or private source attribution", row)
			}
			page, err := db.InsightRecords(ctx, id, q, "source", row.Key, "", 1)
			if err != nil || len(page.Records) != 1 {
				t.Fatal(id, row, page, err)
			}
		}
	}
	q.Station = "hidden"
	if _, err := db.InsightMetrics(ctx, []string{"recorded_publications", "publication_played", "cost_per_prepared_story"}, q, false, q.To); err != ErrNotFound {
		t.Fatal("hidden station cannot be queried", err)
	}
}

func TestInsightDashboardSessionPercentilesAndPrivateStandaloneHistory(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	q := f.window
	q.From = q.To.Add(time.Hour)
	q.To = q.From.Add(time.Hour)
	for i := 1; i <= 20; i++ {
		key := fmt.Sprintf("rank-session-%d", i)
		insightTestExec(t, f.db, `INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic)VALUES('private-real-one',?,'station-a',?,?,?,1,'account-real-one',0)`, key, q.From.Format(sqlTimeLayout), q.From.Format(sqlTimeLayout), i*60000)
	}
	v, err := f.db.InsightMetrics(ctx, []string{"session_length"}, q, false, q.To)
	if err != nil || v[0].Median == nil || *v[0].Median != 600000 || v[0].P90 == nil || *v[0].P90 != 1080000 || v[0].SmallSample {
		t.Fatal("exact nearest-rank audible session percentiles", v, err)
	}
	// A library session that includes another owner's private recording must
	// not reveal even its aggregate duration to the administrator.
	insightTestExec(t, f.db, `INSERT INTO segments(id,story_id,story_version,cache_key,data)VALUES('private-owned-segment','story',1,'private-owned-segment','{"id":"private-owned-segment","story_id":"story","channel_id":"station-hidden"}')`)
	insightTestExec(t, f.db, `INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic)VALUES('private-real-one','mixed',NULL,?,?,99999999,1,'account-real-one',0)`, q.From.Format(sqlTimeLayout), q.From.Format(sqlTimeLayout))
	insightTestExec(t, f.db, `INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms)VALUES('private-real-one','mixed','private-owned-segment',99999999)`)
	v, err = f.db.InsightMetrics(ctx, []string{"session_length"}, q, false, q.To)
	if err != nil || v[0].Count != 20 || *v[0].Median != 600000 {
		t.Fatal("private standalone duration leaked into session cohort", v, err)
	}
	page, err := f.db.InsightRecords(ctx, "session_length", q, "", "", "", 100)
	if err != nil || len(page.Records) != 20 {
		t.Fatal("private standalone session leaked in drill-down", page, err)
	}
}

func TestInsightDashboardUnknownRecordingAndPrivateSource(t *testing.T) {
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	v, err := db.InsightMetrics(ctx, []string{"recorded_publications", "publication_unheard", "cost_per_prepared_story"}, q, false, q.To)
	if err != nil || v[0].Value != nil || v[0].Reason != "recording_unknown" || v[0].Unknown != 3 || v[1].Value != nil || v[1].Reason != "no_confirmed_recordings" || v[2].Value != nil {
		t.Fatal("missing receipt was treated as zero or a preparation", v, err)
	}
	// The frozen segment can reference intentionally published evidence while
	// the originating connector configuration remains private to its owner.
	insightTestExec(t, db, `INSERT INTO source_reports(source_id,report_id)VALUES('owned','r-old')`)
	rows, err := db.InsightBreakdown(ctx, "segments_published", "source", q)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Key == "owned" || strings.Contains(row.Label, "Private") {
			t.Fatal("private connector leaked through shared evidence", row)
		}
	}
	var index string
	if err := db.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name='insight_completion_publication'`).Scan(&index); err != nil || index != "CREATE INDEX insight_completion_publication ON listener_completion_facts(station_id,publication_id)" {
		t.Fatal("cohort lookup needs a plain-column index", index, err)
	}
}

func TestInsightDashboardFiniteRecordingReceipts(t *testing.T) {
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	for _, show := range []struct{ id, station, segment string }{{"finite-show", "a", "g2"}, {"private-show", "hidden", "g1"}} {
		insightTestExec(t, db, `INSERT INTO shows(id,channel_id,created_at,data)VALUES(?,?,?,'{}')`, show.id, show.station, q.From.Format(sqlTimeLayout))
		insightTestExec(t, db, `INSERT INTO show_segments(show_id,position,segment_id)VALUES(?,0,?)`, show.id, show.segment)
	}
	insightTestExec(t, db, `INSERT INTO show_segments(show_id,position,segment_id)VALUES('finite-show',1,'g1')`)
	for i, row := range []struct{ state, outcome string }{
		{"completed", `{"show_id":"finite-show","segment_id":"g2","station_asset":"saved-exact-audio"}`},
		{"completed", `{"show_id":"finite-show","segment_id":"g2","station_asset":"saved-exact-audio","error":null,"recording_error":null}`},
		{"expired", `{"show_id":"finite-show","segment_id":"g1","station_asset":"uncommitted"}`},
		{"running", `{"show_id":"finite-show","segment_id":"g1","station_asset":"uncommitted"}`},
		{"completed", `{"show_id":"private-show","segment_id":"g1","station_asset":"other-station-audio"}`},
		{"completed", `{"show_id":"finite-show","segment_id":"gc","station_asset":"not-a-member"}`},
		{"completed", `{"show_id":"finite-show","segment_id":"g1","station_asset":"","asset_key":"speech-only"}`},
		{"completed", `{"show_id":"finite-show","segment_id":"g1","station_asset":"failed","error":{}}`},
		{"completed", `{"show_id":"finite-show","segment_id":"g1","station_asset":"failed","recording_error":{"codes":["not_ready"]}}`},
		// ProductionLock shares this table and writes these non-JSON outcomes.
		{"completed", `ok`}, {"completed", `failed`},
	} {
		insightTestExec(t, db, `INSERT INTO work_claims(key,token,owner,state,expires_at,completed_at,outcome)VALUES(?,'token','fixture',?,0,?,?)`, fmt.Sprintf("finite-claim-%d", i), row.state, q.From.Add(3*time.Hour).UnixNano(), []byte(row.outcome))
	}
	// An older cache receipt cannot become a new publication preparation merely
	// because the comparison query widens the raw time range.
	insightTestExec(t, db, `INSERT INTO work_claims(key,token,owner,state,expires_at,completed_at,outcome)VALUES('before-publication','token','fixture','completed',0,?,?)`, q.From.Add(-time.Minute).UnixNano(), []byte(`{"show_id":"finite-show","segment_id":"g1","station_asset":"older-cache"}`))
	for _, compare := range []bool{false, true} {
		metrics, err := db.InsightMetrics(ctx, []string{"cost_per_prepared_story"}, q, compare, q.To)
		if err != nil || metrics[0].Denominator != 1 {
			t.Fatal("comparison changed current prepared count", compare, metrics, err)
		}
	}
	v, err := db.InsightMetrics(ctx, []string{"recorded_publications", "publication_unheard"}, q, false, q.To)
	if err != nil || v[0].Numerator != 1 || v[0].Unknown != 2 || v[1].Numerator != 1 || v[1].Denominator != 1 {
		t.Fatal("finite claim proof duplicated, lost or misattributed", v, err)
	}
	page, err := db.InsightRecords(ctx, "recorded_publications", q, "", "", "", 100)
	if err != nil || len(page.Records) != 3 {
		t.Fatal(page, err)
	}
	for _, record := range page.Records {
		if record.PublicationID == "p2" && (record.Recorded == nil || !*record.Recorded || record.Numerator != 1) {
			t.Fatal("real finite receipt not projected", record)
		}
		if record.PublicationID != "p2" && record.Recorded != nil {
			t.Fatal("unconfirmed recording treated as known", record)
		}
	}
}
