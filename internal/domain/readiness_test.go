package domain

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestReadinessSettingsDefaultsAndOverrides(t *testing.T) {
	if got := DefaultReadinessSettings(); got.Preset != ReadinessWhenListening || got.Customize != nil {
		t.Fatalf("default settings = %+v", got)
	}
	for _, tc := range []struct {
		preset ReadinessPreset
		target int
	}{
		{ReadinessAlwaysReady, 5},
		{ReadinessWhenListening, 3},
		{ReadinessOnPlay, 0},
		{"", 3},
		{"future_preset", 3},
	} {
		t.Run(string(tc.preset), func(t *testing.T) {
			policy := EffectiveReadinessPolicy(ReadinessSettings{Preset: tc.preset})
			if policy.StoriesKeptReady != tc.target || policy.KeepReadyFor != 24*time.Hour || policy.KeepOneReadyFor != 7*24*time.Hour || policy.UpdateWhen != ReadinessUpdateWhenListening || policy.AheadShare != .5 {
				t.Fatalf("effective policy = %+v", policy)
			}
		})
	}
	settings := ReadinessSettings{Preset: ReadinessWhenListening, Customize: &ReadinessCustomize{
		StoriesKeptReady: readinessInt(2),
		KeepReadyHours:   readinessInt(72),
		KeepOneReadyDays: readinessInt(30),
		UpdateWhen:       ReadinessUpdateImmediately,
		AheadShare:       readinessFloat(.75),
	}}
	policy := EffectiveReadinessPolicy(settings)
	if policy.StoriesKeptReady != 2 || policy.KeepReadyFor != 72*time.Hour || policy.KeepOneReadyFor != 30*24*time.Hour || policy.UpdateWhen != ReadinessUpdateImmediately || policy.AheadShare != .75 {
		t.Fatalf("customized policy = %+v", policy)
	}
	policy.StoriesKeptReady = 4
	if *settings.Customize.StoriesKeptReady != 2 {
		t.Fatal("effective policy changed saved customization")
	}
	settings.Preset = ReadinessOnPlay
	if got := EffectiveReadinessPolicy(settings).StoriesKeptReady; got != 0 {
		t.Fatalf("on-play customization enabled preparation: %d", got)
	}
	settings.Preset = ReadinessWhenListening
	settings.Customize.KeepOneReadyDays = readinessInt(0)
	settings.Customize.AheadShare = readinessFloat(0)
	policy = EffectiveReadinessPolicy(settings)
	if policy.KeepOneReadyFor != 0 || policy.AheadShare != 0 {
		t.Fatalf("explicit zero overrides were lost: %+v", policy)
	}
}

func TestReadinessSettingsValidate(t *testing.T) {
	for _, preset := range []ReadinessPreset{ReadinessAlwaysReady, ReadinessWhenListening, ReadinessOnPlay} {
		if err := (ReadinessSettings{Preset: preset}).Validate(); err != nil {
			t.Fatalf("preset %q: %v", preset, err)
		}
	}
	for _, stories := range []int{1, 3, 5} {
		settings := DefaultReadinessSettings()
		settings.Customize = &ReadinessCustomize{StoriesKeptReady: readinessInt(stories)}
		if err := settings.Validate(); err != nil {
			t.Fatalf("stories %d: %v", stories, err)
		}
	}
	for _, hours := range []int{3, 24, 72} {
		settings := DefaultReadinessSettings()
		settings.Customize = &ReadinessCustomize{KeepReadyHours: readinessInt(hours)}
		if err := settings.Validate(); err != nil {
			t.Fatalf("hours %d: %v", hours, err)
		}
	}
	for _, days := range []int{0, 7, 30} {
		settings := DefaultReadinessSettings()
		settings.Customize = &ReadinessCustomize{KeepOneReadyDays: readinessInt(days)}
		if err := settings.Validate(); err != nil {
			t.Fatalf("days %d: %v", days, err)
		}
	}
	for _, share := range []float64{0, .5, 1} {
		settings := DefaultReadinessSettings()
		settings.Customize = &ReadinessCustomize{AheadShare: readinessFloat(share)}
		if err := settings.Validate(); err != nil {
			t.Fatalf("share %g: %v", share, err)
		}
	}
	for _, update := range []string{"", ReadinessUpdateWhenListening, ReadinessUpdateImmediately} {
		settings := DefaultReadinessSettings()
		settings.Customize = &ReadinessCustomize{UpdateWhen: update}
		if err := settings.Validate(); err != nil {
			t.Fatalf("update %q: %v", update, err)
		}
	}
	cases := []struct {
		name   string
		field  string
		change func(*ReadinessSettings)
	}{
		{"missing preset", "preset", func(s *ReadinessSettings) { s.Preset = "" }},
		{"unknown preset", "preset", func(s *ReadinessSettings) { s.Preset = "sometimes" }},
		{"zero stories", "customize.stories_kept_ready", func(s *ReadinessSettings) { s.Customize.StoriesKeptReady = readinessInt(0) }},
		{"negative stories", "customize.stories_kept_ready", func(s *ReadinessSettings) { s.Customize.StoriesKeptReady = readinessInt(-1) }},
		{"too many stories", "customize.stories_kept_ready", func(s *ReadinessSettings) { s.Customize.StoriesKeptReady = readinessInt(6) }},
		{"unsupported hours", "customize.keep_ready_hours", func(s *ReadinessSettings) { s.Customize.KeepReadyHours = readinessInt(25) }},
		{"zero hours", "customize.keep_ready_hours", func(s *ReadinessSettings) { s.Customize.KeepReadyHours = readinessInt(0) }},
		{"negative hours", "customize.keep_ready_hours", func(s *ReadinessSettings) { s.Customize.KeepReadyHours = readinessInt(-3) }},
		{"unsupported days", "customize.keep_one_ready_days", func(s *ReadinessSettings) { s.Customize.KeepOneReadyDays = readinessInt(8) }},
		{"negative days", "customize.keep_one_ready_days", func(s *ReadinessSettings) { s.Customize.KeepOneReadyDays = readinessInt(-1) }},
		{"unknown update", "customize.update_when", func(s *ReadinessSettings) { s.Customize.UpdateWhen = "nightly" }},
		{"negative share", "customize.ahead_share", func(s *ReadinessSettings) { s.Customize.AheadShare = readinessFloat(-.01) }},
		{"excess share", "customize.ahead_share", func(s *ReadinessSettings) { s.Customize.AheadShare = readinessFloat(1.01) }},
		{"nan share", "customize.ahead_share", func(s *ReadinessSettings) { s.Customize.AheadShare = readinessFloat(math.NaN()) }},
		{"positive infinity share", "customize.ahead_share", func(s *ReadinessSettings) { s.Customize.AheadShare = readinessFloat(math.Inf(1)) }},
		{"negative infinity share", "customize.ahead_share", func(s *ReadinessSettings) { s.Customize.AheadShare = readinessFloat(math.Inf(-1)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := DefaultReadinessSettings()
			settings.Customize = &ReadinessCustomize{}
			tc.change(&settings)
			var validation *ReadinessValidationError
			if err := settings.Validate(); !errors.As(err, &validation) || validation.Field != tc.field || validation.Message == "" {
				t.Fatalf("wanted field %q, got %v", tc.field, err)
			}
		})
	}
}

func TestReadinessStageFor(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	custom := func(hours, days int) *ReadinessCustomize {
		return &ReadinessCustomize{KeepReadyHours: readinessInt(hours), KeepOneReadyDays: readinessInt(days)}
	}
	cases := []struct {
		name      string
		preset    ReadinessPreset
		customize *ReadinessCustomize
		sessions  []ReadinessSession
		want      ReadinessStage
	}{
		{"no history", ReadinessWhenListening, nil, nil, ReadinessAsleep},
		{"always ready needs history", ReadinessAlwaysReady, nil, nil, ReadinessAsleep},
		{"listening now", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, time.Minute)}, ReadinessListeningNow},
		{"now window inclusive", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 2*time.Minute)}, ReadinessListeningNow},
		{"now window passed", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 2*time.Minute+time.Nanosecond)}, ReadinessIdle},
		{"ended recently", ReadinessWhenListening, nil, []ReadinessSession{readinessEnded(readinessSessionAt(now, time.Minute))}, ReadinessIdle},
		{"one day inclusive", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 24*time.Hour)}, ReadinessIdle},
		{"after one day", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 24*time.Hour+time.Nanosecond)}, ReadinessQuiet},
		{"one week inclusive", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 7*24*time.Hour)}, ReadinessQuiet},
		{"after one week", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 7*24*time.Hour+time.Nanosecond)}, ReadinessAsleep},
		{"always ready beyond week", ReadinessAlwaysReady, nil, []ReadinessSession{readinessSessionAt(now, 20*24*time.Hour)}, ReadinessQuiet},
		{"always ready before stop", ReadinessAlwaysReady, nil, []ReadinessSession{readinessSessionAt(now, 30*24*time.Hour-time.Nanosecond)}, ReadinessQuiet},
		{"always ready stops at thirty days", ReadinessAlwaysReady, nil, []ReadinessSession{readinessSessionAt(now, 30*24*time.Hour)}, ReadinessAsleep},
		{"on play reports current listening", ReadinessOnPlay, nil, []ReadinessSession{readinessSessionAt(now, time.Minute)}, ReadinessListeningNow},
		{"zero audible ignored", ReadinessWhenListening, nil, []ReadinessSession{{StartedAt: now.Add(-time.Minute), UpdatedAt: now}}, ReadinessAsleep},
		{"negative audible ignored", ReadinessWhenListening, nil, []ReadinessSession{{StartedAt: now.Add(-time.Minute), UpdatedAt: now, ListenedMS: -1}}, ReadinessAsleep},
		{"zero update ignored", ReadinessWhenListening, nil, []ReadinessSession{{StartedAt: now.Add(-time.Minute), ListenedMS: 1}}, ReadinessAsleep},
		{"future update ignored", ReadinessWhenListening, nil, []ReadinessSession{{StartedAt: now.Add(-time.Minute), UpdatedAt: now.Add(time.Nanosecond), ListenedMS: 1}}, ReadinessAsleep},
		{"future start ignored", ReadinessWhenListening, nil, []ReadinessSession{{StartedAt: now.Add(time.Nanosecond), UpdatedAt: now, ListenedMS: 1}}, ReadinessAsleep},
		{"latest audible wins unsorted", ReadinessWhenListening, nil, []ReadinessSession{readinessSessionAt(now, 8*24*time.Hour), readinessSessionAt(now, 3*time.Hour), readinessSessionAt(now, 2*24*time.Hour)}, ReadinessIdle},
		{"active session survives newer ended", ReadinessWhenListening, nil, []ReadinessSession{readinessEnded(readinessSessionAt(now, 0)), readinessSessionAt(now, time.Minute)}, ReadinessListeningNow},
		{"short window inclusive", ReadinessWhenListening, custom(3, 7), []ReadinessSession{readinessSessionAt(now, 3*time.Hour)}, ReadinessIdle},
		{"short window passed", ReadinessWhenListening, custom(3, 7), []ReadinessSession{readinessSessionAt(now, 3*time.Hour+time.Nanosecond)}, ReadinessQuiet},
		{"long full window", ReadinessWhenListening, custom(72, 7), []ReadinessSession{readinessSessionAt(now, 72*time.Hour)}, ReadinessIdle},
		{"no quiet period", ReadinessWhenListening, custom(24, 0), []ReadinessSession{readinessSessionAt(now, 24*time.Hour+time.Nanosecond)}, ReadinessAsleep},
		{"quiet cutoff measured since listener", ReadinessWhenListening, custom(72, 7), []ReadinessSession{readinessSessionAt(now, 8*24*time.Hour)}, ReadinessAsleep},
		{"month quiet before hard stop", ReadinessWhenListening, custom(24, 30), []ReadinessSession{readinessSessionAt(now, 30*24*time.Hour-time.Nanosecond)}, ReadinessQuiet},
		{"month quiet obeys hard stop", ReadinessWhenListening, custom(24, 30), []ReadinessSession{readinessSessionAt(now, 30*24*time.Hour)}, ReadinessAsleep},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := ReadinessSettings{Preset: tc.preset, Customize: tc.customize}
			if got := ReadinessStageFor(settings, tc.sessions, now); got != tc.want {
				t.Fatalf("stage = %q, want %q", got, tc.want)
			}
		})
	}
	zone := time.FixedZone("weekly-limit", -8*60*60)
	sessions := []ReadinessSession{readinessSessionAt(now, 24*time.Hour+time.Nanosecond)}
	sessions[0].StartedAt = sessions[0].StartedAt.In(zone)
	sessions[0].UpdatedAt = sessions[0].UpdatedAt.In(zone)
	if got := ReadinessStageFor(DefaultReadinessSettings(), sessions, now.In(zone)); got != ReadinessQuiet {
		t.Fatalf("stage changed with timestamp timezone: %q", got)
	}
}

func TestReadinessTargetPresets(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	stages := []ReadinessStage{ReadinessListeningNow, ReadinessIdle, ReadinessQuiet, ReadinessAsleep}
	for _, tc := range []struct {
		preset ReadinessPreset
		want   []int
	}{
		{ReadinessAlwaysReady, []int{5, 5, 5, 0}},
		{ReadinessWhenListening, []int{3, 3, 1, 0}},
		{ReadinessOnPlay, []int{0, 0, 0, 0}},
	} {
		for i, stage := range stages {
			t.Run(string(tc.preset)+"/"+string(stage), func(t *testing.T) {
				if got := ReadinessTarget(ReadinessSettings{Preset: tc.preset}, stage, now, nil, nil); got != tc.want[i] {
					t.Fatalf("target = %d, want %d", got, tc.want[i])
				}
			})
		}
	}
	custom := ReadinessSettings{Preset: ReadinessWhenListening, Customize: &ReadinessCustomize{StoriesKeptReady: readinessInt(2)}}
	if got := ReadinessTarget(custom, ReadinessIdle, now, nil, nil); got != 2 {
		t.Fatalf("custom full target = %d", got)
	}
	if got := ReadinessTarget(custom, ReadinessQuiet, now, nil, nil); got != 1 {
		t.Fatalf("custom quiet target = %d", got)
	}
	custom.Preset = ReadinessAlwaysReady
	if got := ReadinessTarget(custom, ReadinessQuiet, now, nil, nil); got != 2 {
		t.Fatalf("always-ready custom target = %d", got)
	}
	custom.Preset = ReadinessOnPlay
	if got := ReadinessTarget(custom, ReadinessListeningNow, now, nil, nil); got != 0 {
		t.Fatalf("on-play custom target = %d", got)
	}
	if got := ReadinessTarget(DefaultReadinessSettings(), "future_stage", now, nil, nil); got != 0 {
		t.Fatalf("unknown stage enabled preparation: %d", got)
	}
}

func TestReadinessTargetUsualHour(t *testing.T) {
	newYork := readinessZone(t, "America/New_York")
	cases := []struct {
		name string
		now  string
		hour *int
		zone *time.Location
		want int
	}{
		{"before lead", "2026-10-24T06:59:59Z", readinessInt(8), nil, 1},
		{"lead begins", "2026-10-24T07:00:00Z", readinessInt(8), nil, 3},
		{"lead ends", "2026-10-24T07:59:59Z", readinessInt(8), nil, 3},
		{"usual hour reached", "2026-10-24T08:00:00Z", readinessInt(8), nil, 1},
		{"midnight wrap", "2026-10-24T23:30:00Z", readinessInt(0), nil, 3},
		{"weekly limit timezone", "2026-10-24T11:30:00Z", readinessInt(8), newYork, 3},
		{"utc does not use local hour", "2026-10-24T11:30:00Z", readinessInt(8), nil, 1},
		{"dst spring lead is elapsed hour", "2026-03-08T06:30:00Z", readinessInt(3), newYork, 3},
		{"missing usual hour", "2026-10-24T07:30:00Z", nil, nil, 1},
		{"negative hour", "2026-10-24T07:30:00Z", readinessInt(-1), nil, 1},
		{"invalid hour", "2026-10-24T23:30:00Z", readinessInt(24), nil, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			if got := ReadinessTarget(DefaultReadinessSettings(), ReadinessQuiet, now, tc.hour, tc.zone); got != tc.want {
				t.Fatalf("target = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestUsualTuneInHour(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	starts := func(hour int, days ...int) []ReadinessSession {
		var sessions []ReadinessSession
		for _, day := range days {
			start := time.Date(2026, 10, day, hour, 30, 0, 0, time.UTC)
			sessions = append(sessions, readinessStarted("regular", start))
		}
		return sessions
	}
	threeDays := starts(8, 21, 22, 23)
	twoDaysManySessions := append(starts(8, 22, 23), starts(8, 22, 23)...)
	winnerWithoutEnoughDays := append(append(append([]ReadinessSession{}, twoDaysManySessions...), twoDaysManySessions...), starts(9, 21, 22, 23)...)
	cutoff := now.Add(-14 * 24 * time.Hour)
	boundary := []ReadinessSession{
		readinessStarted("regular", cutoff),
		readinessStarted("regular", cutoff.Add(24*time.Hour)),
		readinessStarted("regular", cutoff.Add(2*24*time.Hour)),
		readinessStarted("regular", now.Add(-time.Hour)),
	}
	beforeBoundary := append([]ReadinessSession{}, boundary...)
	beforeBoundary[0] = readinessStarted("regular", cutoff.Add(-time.Nanosecond))
	futureUpdate := starts(8, 21, 22, 23)
	futureUpdate[2].UpdatedAt = now.Add(time.Nanosecond)
	zeroAudible := starts(8, 21, 22, 23)
	zeroAudible[2].ListenedMS = 0
	negativeAudible := starts(8, 21, 22, 23)
	negativeAudible[2].ListenedMS = -1
	zeroUpdate := starts(8, 21, 22, 23)
	zeroUpdate[2].UpdatedAt = time.Time{}
	cases := []struct {
		name     string
		sessions []ReadinessSession
		want     *int
	}{
		{"no history", nil, nil},
		{"three distinct days", threeDays, readinessInt(8)},
		{"two days insufficient", twoDaysManySessions, nil},
		{"winner must meet day threshold", winnerWithoutEnoughDays, nil},
		{"tie chooses earlier hour", append(starts(9, 21, 22, 23), threeDays...), readinessInt(8)},
		{"future start ignored", append(starts(8, 21, 22), readinessStarted("regular", time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC))), nil},
		{"future update ignored", futureUpdate, nil},
		{"zero audible ignored", zeroAudible, nil},
		{"negative audible ignored", negativeAudible, nil},
		{"zero update ignored", zeroUpdate, nil},
		{"fourteen day boundary included", boundary, readinessInt(12)},
		{"older than fourteen days excluded", beforeBoundary, nil},
		{"inactive listeners excluded", starts(8, 13, 14, 15), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := UsualTuneInHour(tc.sessions, now, nil)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("usual hour = %v, want %v", readinessHourValue(got), readinessHourValue(tc.want))
			}
		})
	}
}

func TestUsualTuneInHourTimezonesAndDST(t *testing.T) {
	losAngeles := readinessZone(t, "America/Los_Angeles")
	newYork := readinessZone(t, "America/New_York")
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	var sessions []ReadinessSession
	for _, day := range []int{21, 22, 23} {
		sessions = append(sessions, readinessStarted("regular", time.Date(2026, 10, day, 0, 30, 0, 0, time.UTC)))
	}
	if got := UsualTuneInHour(sessions, now, losAngeles); got == nil || *got != 17 {
		t.Fatalf("Los Angeles hour = %v", readinessHourValue(got))
	}
	if got := UsualTuneInHour(sessions, now, nil); got == nil || *got != 0 {
		t.Fatalf("UTC hour = %v", readinessHourValue(got))
	}
	now = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	sessions = []ReadinessSession{
		readinessStarted("regular", time.Date(2026, 10, 31, 8, 30, 0, 0, newYork)),
		readinessStarted("regular", time.Date(2026, 11, 1, 8, 30, 0, 0, newYork)),
		readinessStarted("regular", time.Date(2026, 11, 2, 8, 30, 0, 0, newYork)),
	}
	if got := UsualTuneInHour(sessions, now, newYork); got == nil || *got != 8 {
		t.Fatalf("routine across DST = %v", readinessHourValue(got))
	}
	// Repeated 01:30 hours on the fall-back day are still a single local date.
	first, err := time.Parse(time.RFC3339, "2026-11-01T01:30:00-04:00")
	if err != nil {
		t.Fatal(err)
	}
	sessions = []ReadinessSession{
		readinessStarted("regular", first),
		readinessStarted("regular", first.Add(time.Hour)),
		readinessStarted("regular", time.Date(2026, 11, 2, 1, 30, 0, 0, newYork)),
	}
	if got := UsualTuneInHour(sessions, now, newYork); got != nil {
		t.Fatalf("repeated DST hour manufactured a third day: %d", *got)
	}
}

func TestUsualTuneInHourRegulars(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	sessions := []ReadinessSession{
		readinessStarted("regular", now.Add(-8*24*time.Hour)),
		readinessStarted("regular", now.Add(-9*24*time.Hour)),
		readinessStarted("regular", now.Add(-10*24*time.Hour)),
		readinessStarted("regular", now.Add(-7*24*time.Hour-time.Minute)),
	}
	sessions[3].UpdatedAt = now.Add(-7 * 24 * time.Hour)
	if got := UsualTuneInHour(sessions, now, nil); got == nil || *got != 12 {
		t.Fatalf("regular at seven-day boundary = %v", readinessHourValue(got))
	}
	sessions[3].UpdatedAt = sessions[3].UpdatedAt.Add(-time.Nanosecond)
	if got := UsualTuneInHour(sessions, now, nil); got != nil {
		t.Fatalf("inactive listener supplied a usual hour: %d", *got)
	}

	// Twenty tied regulars precede listener z by ID. Their 08:00 routine wins
	// unless z's more numerous sessions incorrectly escape the regulars bound.
	sessions = nil
	for i := 0; i < 20; i++ {
		listenerID := fmt.Sprintf("a%02d", i)
		for _, day := range []int{22, 23, 24} {
			sessions = append(sessions, readinessStarted(listenerID, time.Date(2026, 10, day, 8, 0, 0, 0, time.UTC)))
		}
		sessions[len(sessions)-1].UpdatedAt = now.Add(-time.Minute)
	}
	for _, day := range []int{22, 23, 24} {
		for minute := 0; minute < 30; minute++ {
			sessions = append(sessions, readinessStarted("z", time.Date(2026, 10, day, 9, minute, 0, 0, time.UTC)))
		}
	}
	sessions[len(sessions)-1].UpdatedAt = now.Add(-time.Minute)
	if got := UsualTuneInHour(sessions, now, nil); got == nil || *got != 8 {
		t.Fatalf("bounded tied regulars hour = %v", readinessHourValue(got))
	}
	sessions[len(sessions)-1].UpdatedAt = now
	if got := UsualTuneInHour(sessions, now, nil); got == nil || *got != 9 {
		t.Fatalf("most recent regular was excluded: %v", readinessHourValue(got))
	}
}

func readinessInt(value int) *int           { return &value }
func readinessFloat(value float64) *float64 { return &value }
func readinessHourValue(hour *int) any {
	if hour == nil {
		return nil
	}
	return *hour
}

func readinessSessionAt(now time.Time, age time.Duration) ReadinessSession {
	updated := now.Add(-age)
	return ReadinessSession{ListenerID: "regular", StartedAt: updated.Add(-time.Minute), UpdatedAt: updated, ListenedMS: 1000}
}

func readinessEnded(session ReadinessSession) ReadinessSession {
	session.Ended = true
	return session
}

func readinessStarted(listenerID string, started time.Time) ReadinessSession {
	return ReadinessSession{ListenerID: listenerID, StartedAt: started, UpdatedAt: started.Add(time.Minute), ListenedMS: 1000}
}

func readinessZone(t *testing.T, name string) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func TestReadinessAheadBudgetMicroUSD(t *testing.T) {
	const weeklyLimit int64 = 10_000_000
	const shareLimit int64 = 5_000_000
	const dailyPace int64 = 1_428_571
	cases := []struct {
		name                 string
		limit, weekly, daily int64
		share                float64
		wantShare, wantDaily int64
		want                 bool
	}{
		{"empty week", weeklyLimit, 0, 0, .5, shareLimit, dailyPace, true},
		{"weekly exact estimate fits", weeklyLimit, shareLimit - AheadStoryEstimate, 0, .5, shareLimit, dailyPace, true},
		{"weekly one micro over", weeklyLimit, shareLimit - AheadStoryEstimate + 1, 0, .5, shareLimit, dailyPace, false},
		{"weekly exhausted", weeklyLimit, shareLimit, 0, .5, shareLimit, dailyPace, false},
		{"daily exact estimate fits", weeklyLimit, dailyPace - AheadStoryEstimate, dailyPace - AheadStoryEstimate, .5, shareLimit, dailyPace, true},
		{"daily one micro over", weeklyLimit, dailyPace - AheadStoryEstimate + 1, dailyPace - AheadStoryEstimate + 1, .5, shareLimit, dailyPace, false},
		{"daily reset preserves weekly spend", weeklyLimit, dailyPace, 0, .5, shareLimit, dailyPace, true},
		{"weekly still blocks after daily reset", weeklyLimit, shareLimit, 0, .5, shareLimit, dailyPace, false},
		{"custom share", weeklyLimit, 0, 0, .75, 7_500_000, 2_142_857, true},
		{"zero share", weeklyLimit, 0, 0, 0, 0, 0, false},
		{"zero limit", 0, 0, 0, .5, 0, 0, false},
		{"small daily allowance", 1_000_000, 0, 0, .5, 500_000, 142_857, false},
		{"fractional micro share rounds down", 11, 0, 0, .3, 3, 0, false},
		{"large limit does not overflow", math.MaxInt64, 0, 0, 1, math.MaxInt64, 2_635_249_153_387_078_802, true},
		{"negative limit", -1, 0, 0, .5, 0, 0, false},
		{"negative weekly spend", weeklyLimit, -1, 0, .5, 0, 0, false},
		{"negative daily spend", weeklyLimit, 0, -1, .5, 0, 0, false},
		{"invalid share", weeklyLimit, 0, 0, 1.1, 0, 0, false},
		{"nan share", weeklyLimit, 0, 0, math.NaN(), 0, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := DefaultReadinessSettings()
			settings.Customize = &ReadinessCustomize{AheadShare: readinessFloat(tc.share)}
			got := ReadinessAheadBudget(settings, tc.limit, tc.weekly, tc.daily)
			if got.ShareMicroUSD != tc.wantShare || got.DailyPaceMicroUSD != tc.wantDaily || got.CanPrepare != tc.want {
				t.Fatalf("budget = %+v, want share %d, daily %d, can prepare %v", got, tc.wantShare, tc.wantDaily, tc.want)
			}
		})
	}
}

func TestReadinessDayWindowAndPaceRollover(t *testing.T) {
	newYork := readinessZone(t, "America/New_York")
	for _, tc := range []struct {
		name, now, start, end string
		zone                  *time.Location
	}{
		{"utc", "2026-10-24T23:59:59Z", "2026-10-24T00:00:00Z", "2026-10-25T00:00:00Z", nil},
		{"local day before utc boundary", "2026-10-25T03:59:59Z", "2026-10-24T04:00:00Z", "2026-10-25T04:00:00Z", newYork},
		{"local day rollover", "2026-10-25T04:00:00Z", "2026-10-25T04:00:00Z", "2026-10-26T04:00:00Z", newYork},
		{"short dst day", "2026-03-08T12:00:00Z", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z", newYork},
		{"long dst day", "2026-11-01T12:00:00Z", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z", newYork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			start, end := ReadinessDayWindow(now, tc.zone)
			if start.Format(time.RFC3339) != tc.start || end.Format(time.RFC3339) != tc.end {
				t.Fatalf("day = %s .. %s, want %s .. %s", start, end, tc.start, tc.end)
			}
		})
	}
	// The same usage remains in the week, but leaves the daily total exactly at
	// local midnight; crossing UTC midnight must not restore the pace early.
	chargedAt := time.Date(2026, 10, 24, 16, 0, 0, 0, newYork)
	for _, tc := range []struct {
		now  string
		want bool
	}{
		{"2026-10-25T00:00:00Z", false},
		{"2026-10-25T03:59:59Z", false},
		{"2026-10-25T04:00:00Z", true},
	} {
		now, _ := time.Parse(time.RFC3339, tc.now)
		start, end := ReadinessDayWindow(now, newYork)
		var daily int64
		if !chargedAt.Before(start) && chargedAt.Before(end) {
			daily = 1_428_571
		}
		if got := ReadinessAheadBudget(DefaultReadinessSettings(), 10_000_000, 1_428_571, daily); got.CanPrepare != tc.want {
			t.Fatalf("at %s budget = %+v, want can prepare %v", tc.now, got, tc.want)
		}
	}
}
