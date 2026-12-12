package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

func seedInsightRatings(t *testing.T) insightListeningFixture {
	t.Helper()
	f := seedInsightListening(t)
	from := f.window.From
	if err := f.db.SetAccountTestTraffic(context.Background(), "account-qa", true); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		listener, publication, station, segment, rating, reasons string
		at                                                       time.Time
	}{
		{"private-real-one", "pub-a", "station-a", "segment-a", "up", `["clear_explanation","good_depth"]`, from},
		{"private-real-two", "pub-b", "station-b", "segment-b", "down", `["fact_wrong"]`, from.Add(time.Hour)},
		{"private-real-one", "pub-removed", "station-a", "segment-a", "none", `[]`, from},
		{"private-owner", "pub-owner", "station-a", "segment-a", "up", `["other"]`, from},
		{"private-qa", "pub-qa", "station-a", "segment-a", "down", `["audio_problem"]`, from},
		{"private-hidden", "pub-hidden", "station-hidden", "segment-hidden", "down", `["fact_wrong"]`, from},
		{"private-real-two", "pub-off", "station-b", "segment-b", "up", `["relevant_story"]`, from.Add(3 * time.Hour)},
		{"private-real-one", "pub-upper", "station-a", "segment-a", "up", `[]`, f.window.To},
		{"private-real-two", "pub-before", "station-b", "segment-b", "up", `[]`, from.Add(-time.Hour)},
	} {
		insightTestExec(t, f.db, `INSERT INTO segment_ratings(listener_id,publication_id,station_id,segment_id,rating,reasons,note,play_id,position_ms,created_at,updated_at,revision)VALUES(?,?,?,?,?,?,'PRIVATE-NOTE','play',900,?,?,1)`, row.listener, row.publication, row.station, row.segment, row.rating, row.reasons, row.at.Format(sqlTimeLayout), row.at.Format(sqlTimeLayout))
	}
	// A real old-binary save lacks the field, and must preserve the preceding on
	// value. Explicit false closes the first interval; a later true opens another.
	for i, row := range []struct {
		value string
		at    time.Time
	}{{`,"segment_ratings":true`, from}, {``, from.Add(2 * time.Hour)}, {`,"segment_ratings":false`, from.Add(3 * time.Hour)}, {`,"segment_ratings":true`, from.Add(24 * time.Hour)}} {
		data := fmt.Sprintf(`{"revision":%d,"updated_at":"%s"%s}`, i+2, row.at.Format(time.RFC3339Nano), row.value)
		insightTestExec(t, f.db, `INSERT INTO developer_settings_revisions(revision,data,actor_id,action,result)VALUES(?,?,'admin','update','success')`, i+2, data)
	}
	for _, row := range []struct {
		listener, account, publication, station, segment, play string
		at                                                     time.Time
		test, guest                                            bool
	}{
		{"private-real-one", "account-real-one", "pub-a", "station-a", "segment-a", "a1", from, false, false},
		{"private-real-one", "account-real-one", "pub-a", "station-a", "segment-a", "a2", from.Add(time.Hour), false, false},
		{"private-real-one", "account-real-one", "pub-a", "station-a", "segment-a", "a3", from.Add(25 * time.Hour), false, false},
		{"private-real-two", "account-real-two", "pub-b", "station-b", "segment-b", "b", from.Add(time.Hour), false, false},
		{"private-real-one", "account-real-one", "pub-c", "station-a", "segment-a", "c", from.Add(2 * time.Hour), false, false},
		{"private-real-one", "account-real-one", "pub-removed", "station-a", "segment-a", "removed", from.Add(2 * time.Hour), false, false},
		{"private-real-two", "account-real-two", "pub-off", "station-b", "segment-b", "off", from.Add(3 * time.Hour), false, false},
		{"private-real-two", "account-real-two", "pub-before", "station-b", "segment-b", "before", from.Add(-time.Hour), false, false},
		{"private-owner", "account-owner", "pub-owner", "station-a", "segment-a", "owner", from, false, false},
		{"private-qa", "account-qa", "pub-qa", "station-a", "segment-a", "qa", from, true, false},
		{"private-hidden", "account-hidden", "pub-hidden", "station-hidden", "segment-hidden", "hidden", from, false, false},
		{"private-unknown", "", "pub-unknown", "station-a", "segment-a", "unknown", from, false, false},
		{GuestListenerID("guest-device"), "", "pub-guest", "station-a", "segment-a", "guest", from, false, true},
		{"private-real-one", "account-real-one", "pub-upper", "station-a", "segment-a", "upper", f.window.To, false, false},
	} {
		var account any
		if row.account != "" {
			account = row.account
		}
		insightTestExec(t, f.db, `INSERT INTO listener_plays(listener_id,play_id,session_id,station_id,segment_id,publication_id,account_id,test_traffic,guest,started_at,timezone,client,control,player_style,lighter_visuals,updated_at)VALUES(?,?,'session',?,?,?,?,?,?,?,'UTC','desktop_browser','screen','disc',0,?)`, row.listener, row.play, row.station, row.segment, row.publication, account, row.test, row.guest, row.at.Format(sqlTimeLayout), row.at.Format(sqlTimeLayout))
	}
	for _, row := range []struct {
		id, kind, category, status, station, segment string
		at                                           time.Time
	}{
		{"problem", "problem", "playback", "new", "station-a", "segment-a", from},
		{"idea", "idea", "", "planned", "", "", from.Add(time.Hour)},
		{"content", "problem", "content", "fixed", "station-b", "segment-b", from.Add(time.Hour)},
		{"hidden", "problem", "audio", "triaged", "station-hidden", "segment-hidden", from},
		{"upper", "problem", "other", "new", "station-a", "segment-a", f.window.To},
	} {
		var station, segment, category any
		if row.station != "" {
			station, segment = row.station, row.segment
		}
		if row.category != "" {
			category = row.category
		}
		insightTestExec(t, f.db, `INSERT INTO listener_reports(id,kind,category,status,station_id,segment_id,submitter_key,account_id,request_id,payload_hash,created_at,revision,data)VALUES(?,?,?,?,?,?,'PRIVATE-SUBMITTER','account-real-one',?,'hash',?,1,'{"description":"PRIVATE-DESCRIPTION"}')`, row.id, row.kind, category, row.status, station, segment, row.id, row.at.Format(sqlTimeLayout))
	}
	return f
}

func TestInsightRatingsMetricsLiteralCountsLabelsAndPrivacy(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id, cohort string
		n, d       float64
		count      int64
	}{
		{"ratings", "real", 3, 0, 3}, {"ratings", "all", 5, 0, 5}, {"ratings", "guests", 0, 0, 0},
		{"rating_participation", "real", 2, 4, 4}, {"rating_participation", "all", 4, 6, 6}, {"rating_participation", "guests", 0, 0, 0},
		{"listener_reports_filed", "real", 3, 0, 3}, {"listener_reports_filed", "all", 3, 0, 3},
		{"reports_filed", "all", 0, 0, 0},
	} {
		t.Run(tc.id+"/"+tc.cohort, func(t *testing.T) {
			q := f.window
			q.Cohort = tc.cohort
			values, err := f.db.InsightMetrics(ctx, []string{tc.id}, q, true, q.To)
			if err != nil || values[0].Numerator != tc.n || values[0].Denominator != tc.d || values[0].Count != tc.count || values[0].Previous == nil {
				t.Fatal(values, err)
			}
			page, err := f.db.InsightRecords(ctx, tc.id, q, "", "", "", 100)
			if err != nil || len(page.Records) != int(tc.count) {
				t.Fatal(page, err)
			}
			for _, record := range page.Records {
				if tc.id == "ratings" || tc.id == "rating_participation" {
					if !strings.HasPrefix(record.ListenerLabel, "Listener ") || record.ListenerLabel == "Listener (unknown)" || record.PublicationID == "" || record.Format == "" {
						t.Fatal("missing safe rating evidence", record)
					}
					wantLabel := map[string]string{"pub-a": "Listener 5", "pub-b": "Listener 1", "pub-off": "Listener 1", "pub-c": "Listener 5", "pub-removed": "Listener 5", "pub-owner": "Listener 3", "pub-qa": "Listener 4"}[record.PublicationID]
					if record.ListenerLabel != wantLabel {
						t.Fatal("unexpected anonymous ordinal", record, wantLabel)
					}
				}
			}
			raw, _ := json.Marshal(page)
			for _, secret := range []string{"private-", "account-", "PRIVATE-", "station-hidden", "hidden_format", "guest-device", "pub-off\""} {
				if tc.id == "ratings" && secret == "pub-off\"" {
					continue
				}
				if strings.Contains(string(raw), secret) {
					t.Fatal("private evidence leaked", secret, string(raw))
				}
			}
		})
	}
}

func TestInsightRatingOnlyIdentityReceivesAnonymousOrdinal(t *testing.T) {
	f := seedInsightRatings(t)
	at := f.window.From.Add(2 * time.Hour).Format(sqlTimeLayout)
	insightTestExec(t, f.db, `INSERT INTO accounts(id,listener_id,handle,role,active,created_at)VALUES('private-rating-only-account','private-rating-only','private-rating-handle','listener',1,?)`, at)
	insightTestExec(t, f.db, `INSERT INTO segment_ratings(listener_id,publication_id,station_id,segment_id,rating,reasons,note,play_id,position_ms,created_at,updated_at,revision)VALUES('private-rating-only','pub-only','station-a','segment-a','up','[]','','',0,?,?,1)`, at, at)
	page, err := f.db.InsightRecords(context.Background(), "ratings", f.window, "", "", "", 100)
	if err != nil || len(page.Records) != 4 {
		t.Fatal(page, err)
	}
	found := false
	for _, record := range page.Records {
		if record.PublicationID == "pub-only" {
			found = true
			if record.ListenerLabel != "Listener 6" {
				t.Fatal("rating without telemetry lost its anonymous label", record)
			}
		}
	}
	if !found {
		t.Fatal("missing rating-only listener")
	}
}

func TestInsightRatingsEveryBreakdownHasLiteralCounts(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id, by string
		want   map[string][2]float64
	}{
		{"ratings", "rating", map[string][2]float64{"up": {2, 0}, "down": {1, 0}}},
		{"ratings", "reason", map[string][2]float64{"clear_explanation": {1, 0}, "good_depth": {1, 0}, "fact_wrong": {1, 0}, "relevant_story": {1, 0}}},
		{"ratings", "station", map[string][2]float64{"station-a": {1, 0}, "station-b": {2, 0}}},
		{"ratings", "format", map[string][2]float64{"solo_reporter": {1, 0}, "interview": {2, 0}}},
		{"rating_participation", "station", map[string][2]float64{"station-a": {1, 3}, "station-b": {1, 1}}},
		{"rating_participation", "format", map[string][2]float64{"solo_reporter": {1, 3}, "interview": {1, 1}}},
		{"listener_reports_filed", "kind", map[string][2]float64{"problem": {2, 0}, "idea": {1, 0}}},
		{"listener_reports_filed", "category", map[string][2]float64{"playback": {1, 0}, "content": {1, 0}, "unknown": {1, 0}}},
		{"listener_reports_filed", "status", map[string][2]float64{"new": {1, 0}, "planned": {1, 0}, "fixed": {1, 0}}},
		{"listener_reports_filed", "station", map[string][2]float64{"station-a": {1, 0}, "station-b": {1, 0}, "": {1, 0}}},
	} {
		t.Run(tc.id+"/"+tc.by, func(t *testing.T) {
			rows, err := f.db.InsightBreakdown(ctx, tc.id, tc.by, f.window)
			if err != nil || len(rows) != len(tc.want) {
				t.Fatal(rows, err)
			}
			for _, row := range rows {
				want, ok := tc.want[row.Key]
				if !ok || row.Numerator != want[0] || row.Denominator != want[1] || row.Label == "" {
					t.Fatal(row, tc.want)
				}
				page, err := f.db.InsightRecords(ctx, tc.id, f.window, tc.by, row.Key, "", 100)
				if err != nil || int64(len(page.Records)) != row.Count {
					t.Fatal("breakdown records disagree", row, page, err)
				}
			}
		})
	}
}

func TestInsightRatingsVisibilityPaginationAndSeries(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	for _, id := range []string{"ratings", "rating_participation", "listener_reports_filed"} {
		t.Run(id, func(t *testing.T) {
			q := f.window
			q.Station = "station-hidden"
			if _, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To); !errors.Is(err, ErrNotFound) {
				t.Fatal("hidden station accepted", err)
			}
			q.Station = "station-a"
			values, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To)
			if err != nil || len(values) != 1 {
				t.Fatal(values, err)
			}
			for _, point := range values[0].Series {
				day, _ := time.Parse(time.DateOnly, point.Day)
				dayQuery := q
				dayQuery.From, dayQuery.To = day, day.AddDate(0, 0, 1)
				reader, err := f.db.insightReader(ctx, dayQuery)
				if err != nil {
					t.Fatal(err)
				}
				m, _ := insights.Lookup(id)
				live, err := reader.live(ctx, m, dayQuery)
				if err != nil || !reflect.DeepEqual(point.Snapshot, live) {
					t.Fatal("daily distinctness or clock mismatch", point, live, err)
				}
			}
			all, err := f.db.InsightRecords(ctx, id, f.window, "", "", "", 100)
			if err != nil {
				t.Fatal(err)
			}
			var got []insights.Record
			cursor := ""
			for range 10 {
				page, err := f.db.InsightRecords(ctx, id, f.window, "", "", cursor, 1)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, page.Records...)
				cursor = page.NextCursor
				if cursor == "" {
					break
				}
			}
			if !reflect.DeepEqual(got, all.Records) {
				t.Fatal("keyset pagination changed records", got, all)
			}
		})
	}
	values, err := f.db.InsightMetrics(ctx, []string{"rating_participation"}, f.window, false, f.window.To)
	if err != nil || values[0].Numerator != 2 || values[0].Denominator != 4 || values[0].Series[0].Numerator != 2 || values[0].Series[0].Denominator != 4 || values[0].Series[1].Numerator != 1 || values[0].Series[1].Denominator != 1 {
		t.Fatal("repeat plays must deduplicate per window and independently per day", values, err)
	}
}

func TestInsightRatingRemovalUpdatesLiveHistoryAndParticipation(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	// Changing a current rating moves it out of its old updated_at cohort, even
	// beyond the rollup recomputation horizon; participation also loses its vote.
	insightTestExec(t, f.db, `UPDATE segment_ratings SET rating='none',reasons='[]',updated_at=?,revision=revision+1 WHERE listener_id='private-real-one' AND publication_id='pub-a'`, f.window.To.AddDate(0, 0, 7).Format(sqlTimeLayout))
	values, err := f.db.InsightMetrics(ctx, []string{"ratings", "rating_participation"}, f.window, false, f.window.To.AddDate(0, 0, 8))
	if err != nil || values[0].Numerator != 2 || values[0].Series[0].Numerator != 2 || values[1].Numerator != 1 || values[1].Denominator != 4 || values[1].Series[0].Numerator != 1 || values[1].Series[1].Numerator != 0 || values[1].Series[1].Denominator != 1 {
		t.Fatal(values, err)
	}
	var saved int
	if err = f.db.db.QueryRow(`SELECT COUNT(*) FROM insight_rollups WHERE metric_id IN ('ratings','rating_participation')`).Scan(&saved); err != nil || saved != 0 {
		t.Fatal("live metrics persisted", saved, err)
	}
}

func TestInsightRatingParticipationUsesHistoricalSwitchIntervals(t *testing.T) {
	f := seedInsightRatings(t)
	ctx := context.Background()
	for _, tc := range []struct {
		from, to time.Time
		n, d     float64
	}{
		// The in-window play before the first on revision remains ineligible.
		{f.window.From.Add(-2 * time.Hour), f.window.To, 2, 4},
		// The revision that opens this interval is outside the query window.
		{f.window.From.Add(time.Hour), f.window.From.Add(3 * time.Hour), 2, 4},
		// An off boundary excludes the play exactly at that instant.
		{f.window.From.Add(3 * time.Hour), f.window.From.Add(24 * time.Hour), 0, 0},
		// Ratings need not be updated during the play cohort's query window.
		{f.window.From.Add(24 * time.Hour), f.window.To, 1, 1},
	} {
		q := f.window
		q.From, q.To = tc.from, tc.to
		values, err := f.db.InsightMetrics(ctx, []string{"rating_participation"}, q, false, q.To)
		if err != nil || values[0].Numerator != tc.n || values[0].Denominator != tc.d {
			t.Fatal("historical switch interval mismatch", values, tc, err)
		}
	}
}
