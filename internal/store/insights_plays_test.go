package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/usage"
)

func seedInsightPlays(t *testing.T) insightListeningFixture {
	t.Helper()
	f := seedInsightListening(t)
	ctx := context.Background()
	from := f.window.From
	if err := f.db.SetAccountTestTraffic(ctx, "account-qa", true); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		listener, account, station, segment, id, zone, client, style, control, reason string
		at, end                                                                       time.Time
		mask                                                                          int64
		wait                                                                          *int64
		guest                                                                         bool
	}{
		{"private-real-one", "account-real-one", "station-a", "segment-a", "p1", "America/New_York", "desktop_browser", "disc", "screen", "completed", from, from.Add(time.Minute), 3, int64ptr(1200), false},
		{"private-real-two", "account-real-two", "station-b", "segment-b", "p2", "Asia/Tokyo", "phone_browser", "lines", "lock_screen", "skipped", from.Add(time.Hour), from.Add(2 * time.Hour), 1, int64ptr(2400), false},
		{"private-real-one", "account-real-one", "station-a", "segment-a", "p10", "Asia/Tokyo", "desktop_browser", "disc", "screen", "", from.Add(24 * time.Hour), time.Time{}, 0, int64ptr(0), false},
		{"private-owner", "account-owner", "station-a", "segment-a", "owner", "UTC", "desktop_browser", "", "unknown", "completed", from, from.Add(time.Minute), 15, nil, false},
		{"private-qa", "account-qa", "station-a", "segment-a", "qa", "UTC", "desktop_browser", "", "unknown", "error", from, from.Add(time.Minute), 0, nil, false},
		{"private-unknown", "", "station-a", "segment-a", "unknown", "UTC", "unknown", "", "unknown", "", from, time.Time{}, 0, nil, false},
		{GuestListenerID("raw-device-one"), "", "station-a", "segment-a", "g1", "Europe/Lisbon", "phone_browser", "lines", "screen", "completed", from.Add(2 * time.Hour), from.Add(3 * time.Hour), 1, int64ptr(3600), true},
		{GuestListenerID("raw-device-two"), "", "station-b", "segment-b", "g2", "UTC", "installed_app", "lines", "car", "paused", from.Add(-time.Hour), from, 4, nil, true},
		{"private-hidden", "account-hidden", "station-hidden", "segment-hidden", "hidden", "UTC", "tablet_browser", "", "unknown", "completed", from, from, 1048575, nil, false},
		{"private-real-one", "account-real-one", "station-a", "segment-a", "upper", "UTC", "desktop_browser", "", "unknown", "completed", f.window.To, f.window.To, 1, nil, false},
	} {
		p := Play{PlayID: row.id, SessionID: "session", StationID: row.station, SegmentID: row.segment, Timezone: row.zone, Client: row.client, Control: row.control, PlayerStyle: row.style, FirstAudioMS: row.wait}
		if err := f.db.RecordPlay(ctx, row.listener, p, row.guest, row.account, row.at); err != nil {
			t.Fatal(row.id, err)
		}
		if row.reason != "" {
			p.End = &PlayEnd{Reason: row.reason, PositionMS: 30000, DurationMS: 60000, AudibleMS: 10000, CoveredMask: row.mask}
			if err := f.db.RecordPlay(ctx, row.listener, p, row.guest, row.account, row.end); err != nil {
				t.Fatal(row.id, err)
			}
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []struct {
		listener, segment string
		hours, minutes    int
	}{
		{"private-real-one", "segment-a", 0, 1}, {"private-real-one", "segment-a", 1, 2}, {"private-real-one", "segment-a", 24, 3},
		{"private-real-two", "segment-b", 0, 2}, {"private-real-two", "segment-b", 1, 4},
		{"private-owner", "segment-a", 0, 1}, {"private-qa", "segment-a", 0, 1}, {"private-unknown", "segment-a", 0, 1}, {"private-hidden", "segment-hidden", 0, 999},
		{"private-real-one", "segment-a", 48, 999},
	} {
		exec(`INSERT INTO listener_activity_hours(listener_id,session_id,segment_id,hour,listened_ms) VALUES(?,'session',?,?,?)`, h.listener, h.segment, from.Add(time.Duration(h.hours)*time.Hour).Format(time.RFC3339), h.minutes*60000)
	}
	policy, err := f.db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly = &usage.WeeklyLimits{Timezone: "Europe/Lisbon"}
	// Keep the fixture policy shape; the query needs only its timezone, not admission.
	raw, _ := json.Marshal(policy)
	exec(`UPDATE production_policy SET data=? WHERE id=1`, string(raw))
	for _, e := range []struct {
		at                                 time.Time
		kind, client, build, station, play string
	}{
		{from, "media_error", "phone_browser", "v1", "station-a", "p1"},
		{from.Add(time.Hour), "js_error", "desktop_browser", "v2", "station-b", "p2"},
		{from.Add(2 * time.Hour), "autoplay_blocked", "unknown", "v1", "", ""},
		{from, "js_error", "tablet_browser", "secret-build", "station-hidden", "hidden"},
		{f.window.To, "js_error", "desktop_browser", "upper", "station-a", "upper"},
	} {
		_, err := f.db.RecordClientErrors(ctx, ClientErrorListenerKey("private-real-one"), []ClientError{{Kind: e.kind, Client: e.client, Build: e.build, StationID: e.station, PlayID: e.play, Name: "TypeError", Frame: "index-ZX0OnBQj.js:10:20", Route: "/stations/:id"}}, e.at)
		if err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func int64ptr(v int64) *int64 { return &v }

func TestInsightPlayMetricsLiteralCountsCohortsAndRecords(t *testing.T) {
	f := seedInsightPlays(t)
	ctx := context.Background()
	for _, tc := range []struct {
		cohort, id     string
		n, d           float64
		count, records int
	}{
		{"real", "plays", 3, 0, 3, 3}, {"all", "plays", 7, 0, 7, 7}, {"guests", "plays", 1, 0, 1, 1},
		{"real", "play_completion", 1, 2, 2, 2}, {"all", "play_completion", 3, 6, 6, 6}, {"guests", "play_completion", 1, 2, 2, 2},
		{"real", "first_audio_wait", 3, 0, 3, 3}, {"all", "first_audio_wait", 7, 0, 7, 7}, {"guests", "first_audio_wait", 1, 0, 1, 1},
		{"real", "listening_by_local_time", 12, 0, 5, 5}, {"all", "listening_by_local_time", 15, 0, 8, 8}, {"guests", "listening_by_local_time", 0, 0, 0, 0},
		{"real", "client_errors", 3, 0, 3, 3}, {"all", "client_errors", 3, 0, 3, 3}, {"guests", "client_errors", 3, 0, 3, 3},
	} {
		t.Run(tc.cohort+"/"+tc.id, func(t *testing.T) {
			q := f.window
			q.Cohort = tc.cohort
			v, err := f.db.InsightMetrics(ctx, []string{tc.id}, q, true, q.To)
			if err != nil {
				t.Fatal(err)
			}
			got := v[0]
			if got.Numerator != tc.n || got.Denominator != tc.d || got.Count != int64(tc.count) || got.Previous == nil {
				t.Fatalf("got %+v want %+v", got, tc)
			}
			page, err := f.db.InsightRecords(ctx, tc.id, q, "", "", "", 100)
			if err != nil || len(page.Records) != tc.records {
				t.Fatalf("records %+v want %d: %v", page, tc.records, err)
			}
			for _, r := range page.Records {
				if r.At.Before(q.From) || !r.At.Before(q.To) {
					t.Fatal("clock", r)
				}
				if r.Kind == "play" {
					if len(r.Timeline) != 20 || r.ListenerLabel == "" {
						t.Fatal("play projection", r)
					}
					for i, bit := range r.Timeline {
						if bit != (r.CoveredMask&(1<<i) != 0) {
							t.Fatal("timeline", r)
						}
					}
				}
			}
			raw, _ := json.Marshal(page)
			for _, secret := range []string{"private-real", "private-owner", "private-qa", "private-unknown", "raw-device", "account-", "listener_key", "station-hidden", "secret-build", "secret.invalid", "secret@example"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("leak %s in %s", secret, raw)
				}
			}
		})
	}
	q := f.window
	q.Cohort = "guests"
	p, err := f.db.InsightRecords(ctx, "plays", q, "", "", "", 100)
	if err != nil || p.Records[0].ListenerLabel != "Guest 2" || p.Records[0].Cohort != "guests" {
		t.Fatal("guest ordinal by first play", p, err)
	}
	// Every legacy heartbeat metric has an empty guest cohort; guest telemetry
	// never silently reclassifies unknown legacy account attribution.
	for _, id := range []string{"listeners", "listening_minutes", "listened_segments", "completions", "skip_rate"} {
		v, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To)
		if err != nil || v[0].Count != 0 {
			t.Fatal(id, v, err)
		}
	}
}

func TestInsightPlayEveryBreakdownWithLiteralValues(t *testing.T) {
	f := seedInsightPlays(t)
	ctx := context.Background()
	expected := map[string]map[string]map[string][2]float64{
		"plays": {
			"station": {"station-a": {2, 0}, "station-b": {1, 0}}, "format": {"solo_reporter": {2, 0}, "interview": {1, 0}},
			"player_style": {"disc": {2, 0}, "lines": {1, 0}}, "client": {"desktop_browser": {2, 0}, "phone_browser": {1, 0}},
			"control": {"screen": {2, 0}, "lock_screen": {1, 0}}, "end_reason": {"completed": {1, 0}, "skipped": {1, 0}, "unknown": {1, 0}}, "guest": {"0": {3, 0}},
		},
		"play_completion":         {"station": {"station-a": {1, 1}, "station-b": {0, 1}}, "format": {"solo_reporter": {1, 1}, "interview": {0, 1}}, "client": {"desktop_browser": {1, 1}, "phone_browser": {0, 1}}, "end_reason": {"completed": {1, 1}, "skipped": {0, 1}}, "guest": {"0": {1, 2}}},
		"listening_by_local_time": {"local_band": {"evening": {3, 0}, "morning": {7, 0}, "night": {2, 0}}, "local_hour": {"20": {1, 0}, "21": {2, 0}, "9": {3, 0}, "1": {2, 0}, "10": {4, 0}}},
		"client_errors":           {"kind": {"media_error": {1, 0}, "js_error": {1, 0}, "autoplay_blocked": {1, 0}}, "client": {"phone_browser": {1, 0}, "desktop_browser": {1, 0}, "unknown": {1, 0}}, "build": {"v1": {2, 0}, "v2": {1, 0}}},
	}
	for id, dimensions := range expected {
		for by, want := range dimensions {
			t.Run(id+"/"+by, func(t *testing.T) {
				rows, err := f.db.InsightBreakdown(ctx, id, by, f.window)
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) != len(want) {
					t.Fatalf("%+v want %+v", rows, want)
				}
				for _, row := range rows {
					v, ok := want[row.Key]
					if !ok || math.Abs(row.Numerator-v[0]) > 1e-9 || row.Denominator != v[1] {
						t.Fatalf("%+v want %+v", row, want)
					}
					page, err := f.db.InsightRecords(ctx, id, f.window, by, row.Key, "", 100)
					if err != nil || len(page.Records) == 0 {
						t.Fatal("filtered records", page, err)
					}
				}
			})
		}
	}
	// Fingerprints are deterministic over sanitized fields, independent of counters.
	rows, err := f.db.InsightBreakdown(ctx, "client_errors", "fingerprint", f.window)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if len(row.Key) != 16 || row.Numerator != 1 {
			t.Fatal(row)
		}
	}
	for _, tc := range []struct {
		cohort string
		den    float64
		bits   map[int]float64
	}{
		{"real", 2, map[int]float64{0: 2, 1: 1}}, {"all", 6, map[int]float64{0: 4, 1: 2, 2: 2, 3: 1}}, {"guests", 2, map[int]float64{0: 1, 2: 1}},
	} {
		t.Run("coverage/"+tc.cohort, func(t *testing.T) {
			q := f.window
			q.Cohort = tc.cohort
			rows, err := f.db.InsightBreakdown(ctx, "listening_coverage", "band", q)
			if err != nil || len(rows) != 20 {
				t.Fatal(rows, err)
			}
			for _, row := range rows {
				var band int
				fmt.Sscan(row.Key, &band)
				if row.Numerator != tc.bits[band] || row.Denominator != tc.den || row.Count != int64(tc.den) {
					t.Fatal(row, tc)
				}
				p, err := f.db.InsightRecords(ctx, "listening_coverage", q, "band", row.Key, "", 100)
				if err != nil || len(p.Records) != int(tc.den) {
					t.Fatal(p, err)
				}
			}
			v, err := f.db.InsightMetrics(ctx, []string{"listening_coverage"}, q, true, q.To)
			if err != nil || v[0].Value != nil || v[0].Reason != "breakdown_only" || len(v[0].Series) != 0 {
				t.Fatal(v, err)
			}
		})
	}
}

func TestInsightPlayWindowsHiddenStationsAndPagination(t *testing.T) {
	f := seedInsightPlays(t)
	ctx := context.Background()
	for _, id := range []string{"plays", "play_completion", "listening_coverage", "listening_by_local_time", "client_errors", "first_audio_wait"} {
		t.Run(id, func(t *testing.T) {
			q := f.window
			q.Station = "station-hidden"
			if _, err := f.db.InsightMetrics(ctx, []string{id}, q, false, q.To); err != ErrNotFound {
				t.Fatal("hidden", err)
			}
			if _, err := f.db.InsightRecords(ctx, id, q, "", "", "", 1); err != ErrNotFound {
				t.Fatal("hidden records", err)
			}
			q = f.window
			seen := map[string]bool{}
			cursor := ""
			for {
				p, err := f.db.InsightRecords(ctx, id, q, "", "", cursor, 1)
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range p.Records {
					if seen[r.ID] {
						t.Fatal("duplicate", r)
					}
					seen[r.ID] = true
				}
				if p.NextCursor == "" {
					break
				}
				cursor = p.NextCursor
			}
			p, err := f.db.InsightRecords(ctx, id, q, "", "", "", 100)
			if err != nil || len(p.Records) != len(seen) {
				t.Fatal("page parity", p, seen, err)
			}
		})
	}
	q := f.window
	q.From = q.From.Add(time.Nanosecond)
	q.To = f.window.From.Add(time.Minute)
	for _, tc := range []struct {
		id string
		n  float64
	}{{"plays", 0}, {"play_completion", 0}, {"listening_by_local_time", 0}, {"client_errors", 0}, {"first_audio_wait", 0}} {
		v, err := f.db.InsightMetrics(ctx, []string{tc.id}, q, false, q.To)
		if err != nil || v[0].Numerator != tc.n {
			t.Fatal("nanosecond boundary", tc.id, v, err)
		}
	}
}

func TestInsightPlayRollupsKeepStartCountsAfterLateEnds(t *testing.T) {
	f := seedInsightPlays(t)
	ctx := context.Background()
	q := f.window
	q.To = q.From.Add(24 * time.Hour)
	now := q.To.Add(5 * 24 * time.Hour)
	for _, cohort := range []string{"real", "all", "guests"} {
		q.Cohort = cohort
		for _, id := range []string{"plays", "play_completion", "client_errors"} {
			m, _ := insights.Lookup(id)
			before := insightPastLive(t, f.db, m, q)
			if err := f.db.InsightRollupDay(ctx, q.From.Format(time.DateOnly), now); err != nil {
				t.Fatal(err)
			}
			p := Play{PlayID: "p1", SessionID: "session", StationID: "station-a", SegmentID: "segment-a", Timezone: "UTC", Client: "unknown", End: &PlayEnd{Reason: "stopped", AudibleMS: 50000, CoveredMask: 31}}
			if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", now); err != nil {
				t.Fatal(err)
			}
			p.PlayID = "p10"
			if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", now); err != nil {
				t.Fatal(err)
			}
			if after := insightPastLive(t, f.db, m, q); !reflect.DeepEqual(before, after) {
				t.Fatal("late end changed count", before, after)
			}
			v, err := f.db.InsightMetrics(ctx, []string{id}, q, true, now)
			if err != nil || !reflect.DeepEqual(v[0].Snapshot, before) {
				t.Fatal("saved count", v, before, err)
			}
		}
	}
}

func TestInsightLocalTimeHourZonesAndDaylightSaving(t *testing.T) {
	for _, tc := range []struct {
		name, from string
		hours      []int
	}{
		{"spring", "2026-03-08T06:00:00Z", []int{1, 3, 4}},
		{"autumn", "2026-11-01T05:00:00Z", []int{1, 1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := seedInsightListening(t)
			ctx := context.Background()
			from, _ := time.Parse(time.RFC3339, tc.from)
			p := Play{PlayID: "zone", SessionID: "session", StationID: "station-a", SegmentID: "segment-a", Timezone: "America/New_York", Client: "unknown"}
			if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", from.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			for i := range tc.hours {
				if _, err := f.db.db.Exec(`INSERT INTO listener_activity_hours(listener_id,session_id,segment_id,hour,listened_ms) VALUES('private-real-one','session','segment-a',?,60000)`, from.Add(time.Duration(i)*time.Hour).Format(time.RFC3339)); err != nil {
					t.Fatal(err)
				}
			}
			q := f.window
			q.From = from
			q.To = from.Add(3 * time.Hour)
			page, err := f.db.InsightRecords(ctx, "listening_by_local_time", q, "", "", "", 100)
			if err != nil || len(page.Records) != 3 {
				t.Fatal(page, err)
			}
			for i, r := range page.Records {
				if r.LocalHour == nil || *r.LocalHour != tc.hours[i] || r.TimezoneInferred || r.Timezone != "America/New_York" {
					t.Fatal(r, tc)
				}
			}
			byHour, err := f.db.InsightBreakdown(ctx, "listening_by_local_time", "local_hour", q)
			if err != nil {
				t.Fatal(err)
			}
			counts := map[string]float64{}
			for _, h := range tc.hours {
				counts[fmt.Sprint(h)]++
			}
			for _, r := range byHour {
				if r.Numerator != counts[r.Key] {
					t.Fatal(r, counts)
				}
			}
		})
	}
	t.Run("latest at or before hour", func(t *testing.T) {
		f := seedInsightPlays(t)
		ctx := context.Background()
		page, err := f.db.InsightRecords(ctx, "listening_by_local_time", f.window, "", "", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		inferred := 0
		for _, r := range page.Records {
			if r.TimezoneInferred {
				inferred++
				if r.Timezone != "Europe/Lisbon" || r.LocalHour == nil || *r.LocalHour != 1 {
					t.Fatal("fallback", r)
				}
			}
		}
		if inferred != 1 {
			t.Fatal("inferred", page)
		}
		// No timezone from a future receipt can relabel the preceding hour.
		p := Play{PlayID: "future-zone", SessionID: "session", StationID: "station-b", SegmentID: "segment-b", Timezone: "Pacific/Honolulu", Client: "unknown"}
		if err := f.db.RecordPlay(ctx, "private-real-two", p, false, "account-real-two", f.window.From.Add(90*time.Minute)); err != nil {
			t.Fatal(err)
		}
		after, err := f.db.InsightRecords(ctx, "listening_by_local_time", f.window, "", "", "", 100)
		if err != nil || !reflect.DeepEqual(page, after) {
			t.Fatal("future zone relabeled earlier hour", page, after, err)
		}
	})
}

func TestInsightFirstAudioFallbackUsesOccurrenceSamplesWithoutDuplicates(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	q := f.window
	// A play that has no first-audio measurement leaves the old client sample.
	p := Play{PlayID: "no-wait", SessionID: "session", StationID: "station-a", SegmentID: "segment-a", Timezone: "UTC", Client: "unknown"}
	if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", q.From); err != nil {
		t.Fatal(err)
	}
	v, err := f.db.InsightMetrics(ctx, []string{"first_audio_wait"}, q, false, q.To)
	if err != nil || v[0].Count != 2 {
		t.Fatal(v, err)
	}
	// Presence, including zero, supersedes the old tuple's wait even if the play
	// start falls outside this window. It cannot move an old wait to a new clock.
	p.PlayID = "older-wait"
	p.FirstAudioMS = int64ptr(0)
	if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", q.From.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	v, err = f.db.InsightMetrics(ctx, []string{"first_audio_wait"}, q, false, q.To)
	if err != nil || v[0].Count != 1 {
		t.Fatal(v, err)
	}
	// Replays are separate occurrence measurements, even within one session.
	for i := 1; i <= 20; i++ {
		p.PlayID = fmt.Sprint("sample-", i)
		p.FirstAudioMS = int64ptr(int64(i))
		if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", q.From.Add(time.Duration(i)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	v, err = f.db.InsightMetrics(ctx, []string{"first_audio_wait"}, q, false, q.To)
	if err != nil || v[0].Count != 21 || v[0].Median == nil || *v[0].Median != 11 || v[0].P90 == nil || *v[0].P90 != 19 {
		t.Fatal("nearest-rank plays plus one legacy 2000ms", v, err)
	}
}

func TestInsightPlayOnlyListenersReceiveAnonymousLabels(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	from := f.window.From
	if _, err := f.db.db.Exec(`INSERT INTO accounts(id,listener_id,handle,role,active,created_at) VALUES('cold-account','cold-listener','private-handle','listener',1,?)`, from.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	p := Play{PlayID: "unknown-first", SessionID: "never-registered", StationID: "station-a", SegmentID: "segment-a", Timezone: "UTC", Client: "unknown"}
	if err := f.db.RecordPlay(ctx, "cold-listener", p, false, "", from); err != nil {
		t.Fatal(err)
	}
	p.PlayID = "known-next"
	if err := f.db.RecordPlay(ctx, "cold-listener", p, false, "cold-account", from.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	p.PlayID = "guest-only"
	if err := f.db.RecordPlay(ctx, GuestListenerID("guest-cold"), p, true, "", from); err != nil {
		t.Fatal(err)
	}
	q := f.window
	q.Cohort = "all"
	page, err := f.db.InsightRecords(ctx, "plays", q, "", "", "", 100)
	if err != nil || len(page.Records) != 3 {
		t.Fatal(page, err)
	}
	expected := map[string]string{"unknown-first": "Listener (unknown)", "known-next": "Listener 6", "guest-only": "Guest 1"}
	for _, r := range page.Records {
		if r.ListenerLabel != expected[r.PlayID] {
			t.Fatal(r, expected)
		}
	}
	raw, _ := json.Marshal(page)
	for _, secret := range []string{"cold-listener", "cold-account", "private-handle", "guest-cold"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("identity leak", string(raw))
		}
	}
}
