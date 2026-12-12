package store

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

type insightListeningFixture struct {
	db       *Store
	window   insights.Query
	channels map[string]domain.Channel
	labels   map[string]string
	private  []string
}

func seedInsightListening(t *testing.T) insightListeningFixture {
	t.Helper()
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "listening-insights.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err = db.EnsureListenerSchema(ctx, from); err != nil {
		t.Fatal(err)
	}
	f := insightListeningFixture{db: db, window: insights.Query{From: from, To: from.AddDate(0, 0, 2), Actor: "administrator", Cohort: "real"}, channels: map[string]domain.Channel{}, labels: map[string]string{}}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct{ id, owner, visibility string }{{"station-a", "private-owner", "community"}, {"station-b", "other-owner", "community"}, {"station-hidden", "hidden-owner", "private"}} {
		c := domain.Channel{ID: s.id, Name: s.id, OwnerID: s.owner, Visibility: s.visibility}
		f.channels[c.ID] = c
		raw, _ := json.Marshal(c)
		exec("INSERT INTO channels(id,version,data) VALUES(?,1,?)", c.ID, string(raw))
	}
	exec("INSERT INTO stories(id,data) VALUES('story','{}')")
	for _, s := range []struct{ id, format string }{{"segment-a", "solo_reporter"}, {"segment-b", "interview"}, {"segment-hidden", "hidden_format"}} {
		raw, _ := json.Marshal(domain.Segment{ID: s.id, StoryID: "story", Format: s.format})
		exec("INSERT INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,'story',1,?,?)", s.id, s.id, string(raw))
	}
	for i, row := range []struct {
		listener, account, station, segment string
		ms                                  int64
		qa                                  bool
	}{
		{"private-real-one", "account-real-one", "station-a", "segment-a", 60000, false},
		{"private-real-two", "account-real-two", "station-b", "segment-b", 120000, false},
		{"private-owner", "account-owner", "station-a", "segment-a", 120000, false},
		{"private-qa", "account-qa", "station-a", "segment-a", 180000, true},
		{"private-unknown", "", "station-a", "segment-a", 240000, false},
		{"private-hidden", "account-hidden", "station-hidden", "segment-hidden", 300000, false},
	} {
		f.private = append(f.private, row.listener)
		var account any
		if row.account != "" {
			account = row.account
			f.private = append(f.private, row.account)
			exec("INSERT INTO accounts(id,listener_id,handle,role,active,created_at) VALUES(?,?,?,'listener',1,?)", row.account, row.listener, row.account, from.Format(sqlTimeLayout))
		}
		label := []string{"Listener 1", "Listener 2", "Listener 3", "Listener 4", "Listener 5", "Listener 6"}[i]
		f.labels[row.listener] = label
		exec("INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic) VALUES(?,'session',?,?,?,?,0,?,?)", row.listener, row.station, from.Format(sqlTimeLayout), from.Format(sqlTimeLayout), row.ms, account, row.qa)
		exec("INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES(?,'session',?,?,?)", row.listener, row.segment, from.Format(time.DateOnly), row.ms)
		skipAt, completionAt := from, from
		if i == 1 {
			skipAt, completionAt = f.window.To, f.window.To
		}
		exec("INSERT INTO listener_segment_skips(listener_id,session_id,segment_id,skipped_at,position_ms,duration_ms) VALUES(?,'session',?,?,100,1000)", row.listener, row.segment, skipAt.Format(sqlTimeLayout))
		exec("INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES(?,'session',?,'start',?,?)", row.listener, row.segment, from.Format(sqlTimeLayout), (i+1)*1000)
		exec("INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES(?,'session',?,'between',?,999999)", row.listener, row.segment, from.Format(sqlTimeLayout))
		exec("INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,account_id,test_traffic,data) VALUES(?,'completion',?,'publication',?,'coverage',?,?,?,'{}')", row.listener, row.station, row.segment, completionAt.Format(sqlTimeLayout), account, row.qa)
	}
	// One tuple spans UTC days; distinct segment counts must not add its days.
	for _, day := range []time.Time{from.AddDate(0, 0, -1), from.AddDate(0, 0, 1), f.window.To} {
		exec("INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES('private-real-one','session','segment-a',?,60000)", day.Format(time.DateOnly))
	}
	// End-boundary waits and usage are excluded, while rows at from are included.
	exec("INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES('private-real-one','session','segment-b','start',?,888888)", f.window.To.Format(sqlTimeLayout))
	for _, row := range []struct {
		station, provider, model, stage string
		reported, estimate              *float64
		at                              time.Time
	}{
		{"station-a", "alpha", "m1", "dialogue", insightFloat(1), insightFloat(99), from},
		{"station-a", "beta", "m2", "speech", nil, insightFloat(2), from.Add(time.Hour)},
		{"station-b", "alpha", "m2", "speech", nil, nil, from},
		{"", "alpha", "m1", "speech", insightFloat(0), nil, from},
		{"station-hidden", "private-provider", "private-model", "speech", insightFloat(999), nil, from},
		{"station-a", "alpha", "m1", "speech", insightFloat(333), nil, f.window.To},
	} {
		raw, _ := json.Marshal(map[string]any{"provider": row.provider, "model": row.model, "stage": row.stage, "outcome": "response", "provider_reported_usd": row.reported, "estimated_usd": row.estimate})
		exec("INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", row.at.Format(sqlTimeLayout), row.station, string(raw))
	}
	return f
}
func insightFloat(v float64) *float64 { return &v }

func TestInsightSponsorSpendHasDistinctStationlessCategoryAndDrilldown(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	for _, data := range []string{
		`{"provider":"fixture","stage":"sponsor_spot","estimated_usd":0.75}`,
		`{"provider":"fixture","stage":"sponsor_spot"}`,
	} {
		if _, err := f.db.db.ExecContext(ctx, "INSERT INTO usage_events(at,station_id,data) VALUES(?,'',?)", f.window.From.Format(sqlTimeLayout), data); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.db.InsightBreakdown(ctx, "spend_usd", "station", f.window)
	if err != nil {
		t.Fatal(err)
	}
	foundSponsor, foundUnassigned := false, false
	for _, row := range rows {
		switch row.Key {
		case "scope:sponsor_spots":
			foundSponsor = row.Label == "Sponsor spots" && row.Numerator == .75 && row.Unknown == 1 && row.Count == 2
		case "":
			foundUnassigned = row.Label == "Standalone" && row.Count == 1
		}
	}
	if !foundSponsor || !foundUnassigned {
		t.Fatal("sponsor cost mixed with unrelated unassigned attempts", rows)
	}
	page, err := f.db.InsightRecords(ctx, "spend_usd", f.window, "station", "scope:sponsor_spots", "", 1)
	if err != nil || len(page.Records) != 1 || page.Records[0].StationID != "" || page.Records[0].Stage != "sponsor_spot" || page.NextCursor == "" {
		t.Fatal("sponsor drilldown changed scope or lost paging", page, err)
	}
	page, err = f.db.InsightRecords(ctx, "spend_usd", f.window, "station", "scope:sponsor_spots", page.NextCursor, 1)
	if err != nil || len(page.Records) != 1 || page.Records[0].Stage != "sponsor_spot" || page.NextCursor != "" {
		t.Fatal("sponsor drilldown leaked another category", page, err)
	}
}

func TestInsightListeningMetricsCohortsClocksCostAndPrivacy(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	for _, cohort := range []string{"real", "all"} {
		q := f.window
		q.Cohort = cohort
		for _, tc := range []struct {
			id                      string
			realN, allN, d, allD    float64
			realValue, allValue     float64
			realRecords, allRecords int
			realCount, allCount     int64
			unknown                 float64
		}{
			{"listeners", 2, 4, 0, 0, 2, 4, 2, 4, 2, 4, 0},
			{"listening_minutes", 4, 13, 0, 0, 4, 13, 3, 6, 3, 6, 0},
			{"listened_segments", 2, 5, 0, 0, 2, 5, 2, 5, 2, 5, 0},
			{"completions", 1, 4, 0, 0, 1, 4, 1, 4, 1, 4, 0},
			{"skip_rate", 1, 4, 2, 5, .5, .8, 3, 9, 3, 9, 0},
			{"first_audio_wait", 2, 5, 0, 0, 0, 0, 2, 5, 2, 5, 0},
			{"provider_attempts", 4, 4, 0, 0, 4, 4, 4, 4, 4, 4, 0},
			{"spend_usd", 3, 3, 0, 0, 3, 3, 4, 4, 4, 4, 1},
			{"cost_per_listened_hour", 3, 3, 4.0 / 60, 4.0 / 60, 45, 45, 7, 7, 4, 4, 1},
		} {
			t.Run(cohort+"/"+tc.id, func(t *testing.T) {
				metric, ok := insights.Lookup(tc.id)
				if !ok {
					t.Fatal(tc.id)
				}
				values, err := f.db.InsightMetrics(ctx, []string{metric.ID}, q, false, q.To)
				if err != nil {
					t.Fatal(err)
				}
				got := values[0].Snapshot
				n, d, count := tc.realN, tc.d, tc.realCount
				wantValue, wantRecords := tc.realValue, tc.realRecords
				if cohort == "all" {
					n, d, count = tc.allN, tc.allD, tc.allCount
					wantValue, wantRecords = tc.allValue, tc.allRecords
				}
				if math.Abs(got.Numerator-n) > 1e-9 || math.Abs(got.Denominator-d) > 1e-9 || got.Count != count || got.Unknown != tc.unknown {
					t.Fatalf("aggregate = %+v; want numerator %g denominator %g count %d unknown %g", got, n, d, count, tc.unknown)
				}
				if metric.Percentile {
					if got.Value != nil || got.Median != nil || got.P90 != nil || got.Reason != "small_sample" {
						t.Fatal("small percentile sample", got)
					}
				} else if got.Value == nil || math.Abs(*got.Value-wantValue) > 1e-9 {
					t.Fatal("value", got)
				}
				page, err := f.db.InsightRecords(ctx, metric.ID, q, "", "", "", 100)
				if err != nil {
					t.Fatal(err)
				}
				records := page.Records
				if len(records) != wantRecords || page.NextCursor != "" {
					t.Fatalf("records %+v, want %d", page, wantRecords)
				}
				for _, record := range records {
					if record.At.Before(q.From) || !record.At.Before(q.To) || record.ID == "" || record.Kind == "" {
						t.Fatal("record boundary/identity", record)
					}
					if record.ListenerLabel != "" && !strings.HasPrefix(record.ListenerLabel, "Listener ") {
						t.Fatal(record)
					}
				}
				raw, _ := json.Marshal(records)
				for _, secret := range append(f.private, "private-provider", "private-model", "station-hidden", "hidden_format") {
					if strings.Contains(string(raw), secret) {
						t.Fatalf("records leaked %s: %s", secret, raw)
					}
				}
				for _, by := range metric.Breakdowns {
					rows, err := f.db.InsightBreakdown(ctx, metric.ID, by, q)
					if err != nil {
						t.Fatal(err)
					}
					if len(rows) == 0 {
						t.Fatalf("empty %s breakdown", by)
					}
					for _, row := range rows {
						if strings.Contains(row.Key, "hidden") {
							t.Fatal("hidden breakdown", rows)
						}
					}
				}
			})
		}
	}
}

func TestInsightListeningEveryBreakdownAndStationFilter(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	// Breakdown expectations are numerator, denominator, unknown and count.
	expected := map[string]map[string]map[string][4]float64{
		"listening_minutes":      {"station": {"station-a": {2, 0, 0, 2}, "station-b": {2, 0, 0, 1}}, "format": {"solo_reporter": {2, 0, 0, 2}, "interview": {2, 0, 0, 1}}},
		"listened_segments":      {"station": {"station-a": {1, 0, 0, 1}, "station-b": {1, 0, 0, 1}}, "format": {"solo_reporter": {1, 0, 0, 1}, "interview": {1, 0, 0, 1}}},
		"completions":            {"station": {"station-a": {1, 0, 0, 1}}, "format": {"solo_reporter": {1, 0, 0, 1}}},
		"skip_rate":              {"station": {"station-a": {1, 1, 0, 2}, "station-b": {0, 1, 0, 1}}},
		"first_audio_wait":       {"station": {"station-a": {1, 0, 0, 1}, "station-b": {1, 0, 0, 1}}},
		"provider_attempts":      {"provider": {"alpha": {3, 0, 0, 3}, "beta": {1, 0, 0, 1}}, "model": {"m1": {2, 0, 0, 2}, "m2": {2, 0, 0, 2}}, "stage": {"dialogue": {1, 0, 0, 1}, "speech": {3, 0, 0, 3}}, "outcome": {"response": {4, 0, 0, 4}}},
		"spend_usd":              {"station": {"station-a": {3, 0, 0, 2}, "station-b": {0, 0, 1, 1}, "": {0, 0, 0, 1}}, "provider": {"alpha": {1, 0, 1, 3}, "beta": {2, 0, 0, 1}}, "model": {"m1": {1, 0, 0, 2}, "m2": {2, 0, 1, 2}}, "stage": {"dialogue": {1, 0, 0, 1}, "speech": {2, 0, 1, 3}}},
		"cost_per_listened_hour": {"station": {"station-a": {3, 2.0 / 60, 0, 2}, "station-b": {0, 2.0 / 60, 1, 1}, "": {0, 0, 0, 1}}},
	}
	for id, dimensions := range expected {
		for by, wanted := range dimensions {
			t.Run(id+"/"+by, func(t *testing.T) {
				rows, err := f.db.InsightBreakdown(ctx, id, by, f.window)
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) != len(wanted) {
					t.Fatalf("rows %+v want %+v", rows, wanted)
				}
				for _, row := range rows {
					v, ok := wanted[row.Key]
					if !ok || math.Abs(row.Numerator-v[0]) > 1e-9 || math.Abs(row.Denominator-v[1]) > 1e-9 || row.Unknown != v[2] || float64(row.Count) != v[3] {
						t.Fatalf("row %+v want %+v", row, v)
					}
				}
			})
		}
	}
	q := f.window
	q.Station = "station-a"
	for _, tc := range []struct {
		id   string
		n, d float64
	}{{"listeners", 1, 0}, {"listening_minutes", 2, 0}, {"listened_segments", 1, 0}, {"completions", 1, 0}, {"skip_rate", 1, 1}, {"first_audio_wait", 1, 0}, {"provider_attempts", 2, 0}, {"spend_usd", 3, 0}, {"cost_per_listened_hour", 3, 2.0 / 60}} {
		values, err := f.db.InsightMetrics(ctx, []string{tc.id}, q, false, q.To)
		if err != nil {
			t.Fatal(err)
		}
		got := values[0].Snapshot
		if math.Abs(got.Numerator-tc.n) > 1e-9 || math.Abs(got.Denominator-tc.d) > 1e-9 {
			t.Fatal(tc.id, got)
		}
	}
	q.Station = "station-hidden"
	for _, id := range []string{"listeners", "listening_minutes", "listened_segments", "completions", "skip_rate", "first_audio_wait", "provider_attempts", "spend_usd", "cost_per_listened_hour"} {
		if _, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To); err != ErrNotFound {
			t.Fatal("hidden station filter", id, err)
		}
	}
	q = f.window
	q.From = q.From.Add(time.Nanosecond)
	q.To = q.From.Add(time.Hour)
	values, err := f.db.InsightMetrics(ctx, []string{"listening_minutes"}, q, false, q.To)
	if err != nil || values[0].Count != 0 {
		t.Fatal("activity bucket manufactured intraday precision", values, err)
	}
	q = f.window
	q.From = q.To.AddDate(0, 0, 1)
	q.To = q.From.AddDate(0, 0, 1)
	values, err = f.db.InsightMetrics(ctx, []string{"cost_per_listened_hour"}, q, false, q.To)
	if err != nil || values[0].Value != nil || values[0].Reason != "no_listening" {
		t.Fatal("no listening", values, err)
	}
}

func TestInsightStandalonePrivateOriginRemainsHiddenWithoutStationAttribution(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE segments SET data=json_set(data,'$.channel_id','station-hidden') WHERE id='segment-hidden'`)
	exec(`UPDATE segments SET data=json_set(data,'$.channel_id','station-a') WHERE id='segment-a'`)
	for _, row := range []struct{ session, segment string }{{"standalone-hidden", "segment-hidden"}, {"standalone-visible", "segment-a"}} {
		exec(`INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic) VALUES('private-real-one',?,NULL,?,?,60000,0,'account-real-one',0)`, row.session, f.window.From.Format(sqlTimeLayout), f.window.From.Format(sqlTimeLayout))
		exec(`INSERT INTO listener_activity(listener_id,session_id,segment_id,day,listened_ms) VALUES('private-real-one',?,?,?,60000)`, row.session, row.segment, f.window.From.Format(time.DateOnly))
		exec(`INSERT INTO listener_segment_skips(listener_id,session_id,segment_id,skipped_at,position_ms,duration_ms) VALUES('private-real-one',?,?,?,100,1000)`, row.session, row.segment, f.window.From.Format(sqlTimeLayout))
		exec(`INSERT INTO listener_playback_waits(listener_id,session_id,segment_id,kind,waited_at,wait_ms) VALUES('private-real-one',?,?,'start',?,100)`, row.session, row.segment, f.window.From.Format(sqlTimeLayout))
	}
	for _, id := range []string{"listening_minutes", "skip_rate", "first_audio_wait", "cost_per_listened_hour"} {
		page, err := f.db.InsightRecords(ctx, id, f.window, "", "", "", 100)
		if err != nil {
			t.Fatal(id, err)
		}
		visible := 0
		for _, record := range page.Records {
			if record.SegmentID == "segment-hidden" {
				t.Fatal("hidden standalone origin exposed", id, record)
			}
			if record.StationID == "" && record.SegmentID == "segment-a" {
				visible++
			}
		}
		if visible == 0 {
			t.Fatal("visible standalone playback lost", id)
		}
		q := f.window
		q.IncludeHidden = true
		m, _ := insights.Lookup(id)
		relation, err := insightListeningSQL(m, q, f.channels, insightSQLOptions{})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := f.db.db.QueryContext(ctx, "SELECT origin FROM ("+relation.Query+") WHERE station=''", relation.Args...)
		if err != nil {
			t.Fatal(err)
		}
		origins := map[string]bool{}
		for rows.Next() {
			var origin string
			if err := rows.Scan(&origin); err != nil {
				t.Fatal(err)
			}
			origins[origin] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if !origins["station-a"] || !origins["station-hidden"] {
			t.Fatal("rollup lost standalone origin visibility", id, origins)
		}
	}
}

func TestInsightUsageLinksOnlyExactAuthorizedResources(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO stories(id,data) VALUES('owned-story','{"acquisition_scope":"administrator","channel_id":"station-a"}'),('secret-story','{"acquisition_scope":"hidden-owner","channel_id":"station-hidden"}')`)
	exec(`UPDATE segments SET data=json_set(data,'$.channel_id','station-a') WHERE id='segment-a'`)
	exec(`UPDATE segments SET data=json_set(data,'$.channel_id','station-hidden') WHERE id='segment-hidden'`)
	exec(`INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) VALUES('visible-operation','dialogue','station-a','story','done',?,'{}'),('secret-operation','dialogue','station-hidden','story','done',?,'{}')`, f.window.From.Format(sqlTimeLayout), f.window.From.Format(sqlTimeLayout))
	cases := []struct{ outcome, resource, story, segment, operation string }{
		{"shared_story", "story", "story", "", ""},
		{"owned_story", "owned-story", "owned-story", "", ""},
		{"private_story", "secret-story", "", "", ""},
		{"segment", "segment-a", "", "segment-a", ""},
		{"private_segment", "segment-hidden", "", "", ""},
		{"operation", "visible-operation", "", "", "visible-operation"},
		{"private_operation", "secret-operation", "", "", ""},
		{"unknown_resource", "segment-private-looking", "", "", ""},
	}
	for _, tc := range cases {
		raw, _ := json.Marshal(map[string]any{"resource_id": tc.resource, "outcome": tc.outcome, "estimated_usd": 1})
		exec(`INSERT INTO usage_events(at,station_id,data) VALUES(?,'station-a',?)`, f.window.From.Format(sqlTimeLayout), string(raw))
	}
	page, err := f.db.InsightRecords(ctx, "spend_usd", f.window, "", "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]insights.Record{}
	for _, record := range page.Records {
		found[record.Outcome] = record
	}
	for _, tc := range cases {
		record, ok := found[tc.outcome]
		if !ok || record.StoryID != tc.story || record.SegmentID != tc.segment || record.OperationID != tc.operation {
			t.Fatalf("%s links: %+v", tc.outcome, record)
		}
	}
	for _, outcome := range []string{"private_story", "private_segment", "private_operation"} {
		raw, _ := json.Marshal(found[outcome])
		for _, secret := range []string{"secret-story", "segment-hidden", "secret-operation", "hidden-owner", "station-hidden"} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("private resource link leaked", outcome, string(raw))
			}
		}
	}
}

func TestInsightListeningSummariesMatchRawClocksCohortsAndUnknownAmounts(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	for _, row := range []struct {
		at                  time.Time
		reported, estimated *float64
	}{
		{f.window.From, insightFloat(-1), insightFloat(.75)},
		{f.window.From, nil, nil},
		{f.window.From, insightFloat(0), nil},
		{f.window.From.Add(time.Nanosecond), insightFloat(.5), nil},
		{f.window.From.Add(-time.Nanosecond), insightFloat(100), nil},
		{f.window.To, insightFloat(200), nil},
	} {
		raw, _ := json.Marshal(map[string]any{"provider_reported_usd": row.reported, "estimated_usd": row.estimated})
		if _, err := f.db.db.ExecContext(ctx, `INSERT INTO usage_events(at,station_id,data) VALUES(?,'station-a',?)`, row.at.Format(sqlTimeLayout), string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	// Expected SQL totals are numerator, denominator, unknown, count and records.
	// These literal totals also cover known zero, missing costs and exact bounds.
	expected := map[string]map[string][5]float64{
		"real/": {
			"listeners": {2, 0, 0, 2, 2}, "listening_minutes": {4, 0, 0, 3, 3}, "listened_segments": {2, 0, 0, 2, 2},
			"provider_attempts": {8, 0, 0, 8, 8}, "spend_usd": {4.25, 0, 2, 8, 8}, "cost_per_listened_hour": {4.25, 4.0 / 60, 2, 8, 11},
		},
		"all/": {
			"listeners": {4, 0, 0, 4, 4}, "listening_minutes": {13, 0, 0, 6, 6}, "listened_segments": {5, 0, 0, 5, 5},
			"provider_attempts": {8, 0, 0, 8, 8}, "spend_usd": {4.25, 0, 2, 8, 8}, "cost_per_listened_hour": {4.25, 4.0 / 60, 2, 8, 11},
		},
		"real/station-a": {
			"listeners": {1, 0, 0, 1, 1}, "listening_minutes": {2, 0, 0, 2, 2}, "listened_segments": {1, 0, 0, 1, 1},
			"provider_attempts": {6, 0, 0, 6, 6}, "spend_usd": {4.25, 0, 1, 6, 6}, "cost_per_listened_hour": {4.25, 2.0 / 60, 1, 6, 8},
		},
		"all/station-a": {
			"listeners": {3, 0, 0, 3, 3}, "listening_minutes": {11, 0, 0, 5, 5}, "listened_segments": {4, 0, 0, 4, 4},
			"provider_attempts": {6, 0, 0, 6, 6}, "spend_usd": {4.25, 0, 1, 6, 6}, "cost_per_listened_hour": {4.25, 2.0 / 60, 1, 6, 8},
		},
	}
	preciseExpected := map[string][5]float64{
		"listeners": {0, 0, 0, 0, 0}, "listening_minutes": {0, 0, 0, 0, 0}, "listened_segments": {0, 0, 0, 0, 0},
		"provider_attempts": {1, 0, 0, 1, 1}, "spend_usd": {.5, 0, 0, 1, 1}, "cost_per_listened_hour": {.5, 0, 0, 1, 1},
	}
	for _, cohort := range []string{"real", "all"} {
		for _, station := range []string{"", "station-a"} {
			for _, precise := range []bool{false, true} {
				q := f.window
				q.Cohort = cohort
				q.Station = station
				if precise {
					q.From = q.From.Add(time.Nanosecond)
					q.To = q.From.Add(time.Nanosecond)
				}
				for _, id := range []string{"listeners", "listening_minutes", "listened_segments", "provider_attempts", "spend_usd", "cost_per_listened_hour"} {
					values, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To)
					if err != nil {
						t.Fatal(err)
					}
					page, err := f.db.InsightRecords(ctx, id, q, "", "", "", 100)
					if err != nil {
						t.Fatal(err)
					}
					want := expected[cohort+"/"+station][id]
					if precise {
						want = preciseExpected[id]
					}
					got := values[0]
					if math.Abs(got.Numerator-want[0]) > 1e-9 || math.Abs(got.Denominator-want[1]) > 1e-9 || got.Unknown != want[2] || float64(got.Count) != want[3] || float64(len(page.Records)) != want[4] {
						t.Fatalf("%s cohort=%s station=%s precise=%t summary %+v records %+v want %v", id, cohort, station, precise, got, page, want)
					}
					m, _ := insights.Lookup(id)
					sql, err := insightListeningSQL(m, q, f.channels, insightSQLOptions{})
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(sql.Query, "json_object(") || strings.Contains(sql.Query, "listener_label") {
						t.Fatal("summary materialized unused public projection", id, sql.Query)
					}
				}
			}
		}
	}
}

func TestInsightListenerLabelsUseOnlySessionBackedOrdinals(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A completion-only legacy identity has no first-session provenance.
	exec(`INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,account_id,test_traffic,data) VALUES('completion-only','legacy','station-a','publication','segment-a','coverage',?,'account-real-one',0,'{}')`, f.window.From.Format(sqlTimeLayout))
	get := func() map[string]string {
		t.Helper()
		q := f.window
		q.Cohort = "all"
		page, err := f.db.InsightRecords(ctx, "completions", q, "", "", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{}
		for _, record := range page.Records {
			labels[record.ID] = record.ListenerLabel
		}
		return labels
	}
	before := get()
	var unknown int
	for _, label := range before {
		if label == "Listener (unknown)" {
			unknown++
		}
	}
	// The fixture also has a completion with absent pinned account attribution.
	if unknown != 2 {
		t.Fatalf("missing-session and unknown-account completions need unknown labels: %+v", before)
	}
	exec(`INSERT INTO accounts(id,listener_id,handle,role,active,created_at)VALUES('late-account','late-listener','late','listener',1,?)`, f.window.From.Add(time.Hour).Format(sqlTimeLayout))
	exec(`INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic)VALUES('late-listener','first','station-a',?,?,1,0,'late-account',0)`, f.window.From.Add(time.Hour).Format(sqlTimeLayout), f.window.From.Add(time.Hour).Format(sqlTimeLayout))
	// Unknown session provenance never joins the numbered sequence, including
	// a retained session whose clock predates known listeners.
	exec(`INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended,account_id,test_traffic)VALUES('unknown-earlier','first','station-a',?,?,1,0,NULL,0)`, f.window.From.Add(-time.Hour).Format(sqlTimeLayout), f.window.From.Add(-time.Hour).Format(sqlTimeLayout))
	after := get()
	for id, label := range before {
		if after[id] != label {
			t.Fatalf("unrelated first session changed existing label %s: %q -> %q", id, label, after[id])
		}
	}
}

func TestInsightListeningKeysetPagesPreserveDistinctSelection(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	for _, id := range []string{"listeners", "listening_minutes", "listened_segments", "completions", "skip_rate", "first_audio_wait", "provider_attempts", "spend_usd", "cost_per_listened_hour"} {
		t.Run(id, func(t *testing.T) {
			all, err := f.db.InsightRecords(ctx, id, f.window, "", "", "", 100)
			if err != nil {
				t.Fatal(err)
			}
			paged := []insights.Record{}
			cursor := ""
			seen := map[string]bool{}
			for {
				page, err := f.db.InsightRecords(ctx, id, f.window, "", "", cursor, 1)
				if err != nil {
					t.Fatal(err)
				}
				for _, record := range page.Records {
					if seen[record.ID] {
						t.Fatal("repeated occurrence", record)
					}
					seen[record.ID] = true
					paged = append(paged, record)
				}
				if page.NextCursor == "" {
					break
				}
				if cursor == page.NextCursor {
					t.Fatal("stuck cursor")
				}
				cursor = page.NextCursor
			}
			a, _ := json.Marshal(all.Records)
			b, _ := json.Marshal(paged)
			if string(a) != string(b) {
				t.Fatalf("paged distinct selection differs: all=%s paged=%s", a, b)
			}
		})
	}
}
