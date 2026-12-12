package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

func telemetryPlay() Play {
	return Play{PlayID: "play-one", SessionID: "unregistered", StationID: "station-a", SegmentID: "segment-a", Timezone: "Europe/Lisbon", Client: "desktop_browser", Control: "screen", PlayerStyle: "disc"}
}

func TestPlayFirstReceiptAndMonotonicMerge(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	p := telemetryPlay()
	start := f.window.From
	record := func(at time.Time) {
		t.Helper()
		if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", at); err != nil {
			t.Fatal(err)
		}
	}
	record(start)
	var sessions int
	if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM listener_sessions WHERE session_id='unregistered'`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatal("play required or created a heartbeat session", sessions, err)
	}
	wait := int64(200)
	p.FirstAudioMS = &wait
	p.End = &PlayEnd{Reason: "skipped", PositionMS: 5000, DurationMS: 10000, AudibleMS: 3000, CoveredMask: 3}
	record(start.Add(10 * time.Second))
	// A duplicate observation must leave even updated_at unchanged.
	var before, after string
	if err := f.db.db.QueryRow(`SELECT updated_at FROM listener_plays`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	record(start.Add(20 * time.Second))
	if err := f.db.db.QueryRow(`SELECT updated_at FROM listener_plays`).Scan(&after); err != nil || before != after {
		t.Fatal("identical retry changed the play", before, after, err)
	}
	// A delayed start and competing later end cannot reopen or replace the end.
	p.End, p.FirstAudioMS, p.Timezone, p.Client = nil, nil, "UTC", "phone_browser"
	record(start.Add(30 * time.Second))
	wait = 999
	p.FirstAudioMS = &wait
	p.End = &PlayEnd{Reason: "completed", PositionMS: 10000, DurationMS: 20000, AudibleMS: 6000, CoveredMask: 4}
	record(start.Add(40 * time.Second))
	p.End.AudibleMS, p.End.CoveredMask = 1000, 1
	record(start.Add(5 * time.Second))
	var started, ended, reason, zone, client, control string
	var first, position, duration, audible, mask int64
	if err := f.db.db.QueryRow(`SELECT started_at,ended_at,end_reason,first_audio_ms,end_position_ms,duration_ms,audible_ms,covered_mask,timezone,client,control FROM listener_plays`).Scan(&started, &ended, &reason, &first, &position, &duration, &audible, &mask, &zone, &client, &control); err != nil {
		t.Fatal(err)
	}
	if started != start.Format(sqlTimeLayout) || ended != start.Add(10*time.Second).Format(sqlTimeLayout) || reason != "skipped" || first != 200 || position != 5000 || duration != 10000 || audible != 6000 || mask != 7 || zone != "Europe/Lisbon" || client != "desktop_browser" || control != "screen" {
		t.Fatalf("nonmonotonic play: %s %s %s %d %d %d %d %d %s %s %s", started, ended, reason, first, position, duration, audible, mask, zone, client, control)
	}
	for _, change := range []func(*Play){
		func(p *Play) { p.SessionID = "other" }, func(p *Play) { p.StationID = "station-b" },
		func(p *Play) { p.SegmentID = "segment-b" }, func(p *Play) { p.PublicationID = "other" },
	} {
		other := p
		change(&other)
		if err := f.db.RecordPlay(ctx, "private-real-one", other, false, "account-real-one", start); !errors.Is(err, ErrPlayChanged) {
			t.Fatal("changed identity accepted", other, err)
		}
	}
	if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-two", start); !errors.Is(err, ErrPlayChanged) {
		t.Fatal("account changed", err)
	}
	if err := f.db.RecordPlay(ctx, "private-real-one", p, true, "", start); !errors.Is(err, ErrPlayChanged) {
		t.Fatal("guest identity changed", err)
	}
	if err := f.db.SetAccountTestTraffic(ctx, "account-real-one", true); err != nil {
		t.Fatal(err)
	}
	record(start.Add(time.Minute))
	var testTraffic bool
	if err := f.db.db.QueryRow(`SELECT test_traffic FROM listener_plays`).Scan(&testTraffic); err != nil || testTraffic {
		t.Fatal("retry relabeled pinned test provenance", testTraffic, err)
	}
}

func TestPlayValidationBoundsAndGuestHashing(t *testing.T) {
	f := seedInsightListening(t)
	maximum := insights.PlayClockMaxMS
	valid := telemetryPlay()
	valid.FirstAudioMS = &maximum
	valid.End = &PlayEnd{Reason: "completed", PositionMS: maximum, DurationMS: maximum, AudibleMS: maximum, CoveredMask: insights.PlayCoveredMaskMax}
	if err := valid.Validate(); err != nil {
		t.Fatal("inclusive maximum rejected", err)
	}
	for _, change := range []func(*Play){
		func(p *Play) { p.PlayID = "" }, func(p *Play) { p.PlayID = strings.Repeat("a", insights.PlayIDMax+1) },
		func(p *Play) { p.PlayID = "bad.id" }, func(p *Play) { p.SessionID = "bad.session" },
		func(p *Play) { p.StationID = "" }, func(p *Play) { p.SegmentID = "" },
		func(p *Play) { p.Timezone = "Local" }, func(p *Play) { p.Timezone = "Mars/Olympus" },
		func(p *Play) { p.Timezone = "" }, func(p *Play) { p.Client = "bot" },
		func(p *Play) { p.Control = "headphones" }, func(p *Play) { p.PlayerStyle = "station" },
		func(p *Play) { ms := int64(-1); p.FirstAudioMS = &ms },
		func(p *Play) { p.End = &PlayEnd{Reason: "departed"} },
		func(p *Play) { p.End = &PlayEnd{Reason: "completed", DurationMS: insights.PlayClockMaxMS + 1} },
		func(p *Play) { p.End = &PlayEnd{Reason: "completed", CoveredMask: insights.PlayCoveredMaskMax + 1} },
	} {
		p := telemetryPlay()
		change(&p)
		if err := p.Validate(); !errors.Is(err, ErrInvalidPlay) {
			t.Fatalf("invalid play accepted: %+v %v", p, err)
		}
	}
	device := "private-random-device"
	listener := GuestListenerID(device)
	if len(listener) != len("guest:")+64 || strings.Contains(listener, device) || listener != GuestListenerID(device) || listener == GuestListenerID("another-device") {
		t.Fatal("guest hashing is not stable and private", listener)
	}
	if err := f.db.RecordPlay(context.Background(), listener, telemetryPlay(), true, "", f.window.From); err != nil {
		t.Fatal(err)
	}
	var stored string
	var account sql.NullString
	var guest, test bool
	if err := f.db.db.QueryRow(`SELECT listener_id,account_id,guest,test_traffic FROM listener_plays`).Scan(&stored, &account, &guest, &test); err != nil || stored != listener || account.Valid || !guest || test {
		t.Fatal("guest provenance changed or device persisted", stored, account, guest, test, err)
	}
}

func TestListeningHoursSplitExactlyLikeDays(t *testing.T) {
	for _, boundary := range []time.Time{time.Date(2026, 10, 1, 13, 0, 0, 0, time.UTC), time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)} {
		t.Run(boundary.Format(time.RFC3339), func(t *testing.T) {
			f := seedInsightListening(t)
			ctx := context.Background()
			station := "station-a"
			input := ListeningHeartbeat{StationID: &station, Segments: []ListeningSegment{{SegmentID: "segment-a"}}}
			if _, err := f.db.RecordListening(ctx, "hour-listener", "hour-session", input, boundary.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			input.ListenedMS, input.Segments[0].ListenedMS = 120000, 120000
			for range 2 {
				if _, err := f.db.RecordListening(ctx, "hour-listener", "hour-session", input, boundary.Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := f.db.db.Query(`SELECT hour,listened_ms FROM listener_activity_hours WHERE listener_id='hour-listener' ORDER BY hour`)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]int64{}
			for rows.Next() {
				var hour string
				var ms int64
				if err := rows.Scan(&hour, &ms); err != nil {
					t.Fatal(err)
				}
				got[hour] = ms
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]int64{boundary.Add(-time.Hour).Format(time.RFC3339): 60000, boundary.Format(time.RFC3339): 60000}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("hour split", got, want)
			}
			var mismatches int
			if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM (SELECT day,SUM(listened_ms) ms FROM listener_activity WHERE listener_id='hour-listener' GROUP BY day) d LEFT JOIN (SELECT substr(hour,1,10) day,SUM(listened_ms) ms FROM listener_activity_hours WHERE listener_id='hour-listener' GROUP BY substr(hour,1,10)) h USING(day) WHERE d.ms!=h.ms OR h.ms IS NULL`).Scan(&mismatches); err != nil || mismatches != 0 {
				t.Fatal("hour totals diverged from days", mismatches, err)
			}
		})
	}
}

func TestListenerTelemetryRetentionStrictBoundariesAndBatches(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	now := f.window.From.AddDate(1, 1, 0)
	cutoff := now.Add(-insights.PlaysRetentionDays * 24 * time.Hour)
	errorCutoff := now.Add(-insights.ClientErrorsRetentionDays * 24 * time.Hour)
	for i, at := range []time.Time{cutoff.Add(-time.Nanosecond), cutoff, cutoff.Add(time.Nanosecond)} {
		p := telemetryPlay()
		p.PlayID = fmt.Sprint("play-", i)
		if err := f.db.RecordPlay(ctx, "private-real-one", p, false, "account-real-one", at); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.db.Exec(`INSERT INTO listener_activity_hours VALUES('private-real-one','session','segment-a',?,1000)`, at.Truncate(time.Hour).Add(time.Duration(i-1)*time.Hour).Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		e := ClientError{Kind: "media_error", Build: "release"}
		if _, err := f.db.RecordClientErrors(ctx, ClientErrorListenerKey("private-real-one"), []ClientError{e}, errorCutoff.Add(time.Duration(i-1)*time.Nanosecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.PruneListenerTelemetry(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"listener_plays", "listener_activity_hours", "client_errors"} {
		var count int
		if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 2 {
			t.Fatal(table, count, err)
		}
	}
	// A backlog larger than one pass is deliberately retained for the next pass.
	if _, err := f.db.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?) INSERT INTO client_errors(at,fingerprint,kind,name,code,frame,build,route,client,play_id,station_id,listener_key) SELECT ?,'fingerprint','js_error','Other','','','release','','unknown','','','key' FROM seq`, insights.InsightPruneBatchSize+2, errorCutoff.Add(-time.Hour).Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PruneListenerTelemetry(ctx, now); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM client_errors WHERE at<?`, errorCutoff.Format(sqlTimeLayout)).Scan(&remaining); err != nil || remaining != 2 {
		t.Fatal("prune exceeded batch", remaining, err)
	}
}
