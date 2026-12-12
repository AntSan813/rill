package usage

import (
	"testing"
	"time"
)

func TestWeeklyWindowMondayAndDST(t *testing.T) {
	for _, tc := range []struct{ now, start, end string }{
		{"2026-10-26T04:00:00Z", "2026-10-26T04:00:00Z", "2026-11-02T05:00:00Z"},
		{"2026-11-02T04:59:59Z", "2026-10-26T04:00:00Z", "2026-11-02T05:00:00Z"},
		{"2026-11-02T05:00:00Z", "2026-11-02T05:00:00Z", "2026-11-09T05:00:00Z"},
		{"2026-03-04T12:00:00Z", "2026-03-02T05:00:00Z", "2026-03-09T04:00:00Z"},
	} {
		t.Run(tc.now, func(t *testing.T) {
			at, _ := time.Parse(time.RFC3339, tc.now)
			start, end := (WeeklyLimits{Timezone: "America/New_York"}).Window(at)
			if start.Format(time.RFC3339) != tc.start || end.Format(time.RFC3339) != tc.end {
				t.Fatalf("%s to %s", start, end)
			}
		})
	}
}
func TestWeeklyEffectiveDefaultAndSharedStages(t *testing.T) {
	admin, owner := MicroUSD(100), MicroUSD(40)
	weekly := WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 70, SharedMicroUSD: 50, Stations: []WeeklyStationLimit{{StationID: "a", AdminMicroUSD: admin, OwnerMicroUSD: &owner}}}
	if weekly.Effective("a") != owner || weekly.Effective("new") != 70 {
		t.Fatal("wrong effective limit")
	}
	owner = 200
	if weekly.Effective("a") != admin {
		t.Fatal("owner raised administrator maximum")
	}
	for _, stage := range []string{"matcher", "story_matching", "judge", "story_judge", "grouping", "story_frame", "story_frame_review"} {
		if !SharedStage(stage) {
			t.Fatalf("%s not shared", stage)
		}
	}
	for _, stage := range []string{"writer", "dialogue", "reviewer", "editorial_review", "segue", "transition_dialogue", "assistant", "station_setup", "story_audio", "voice_audition", ""} {
		if SharedStage(stage) {
			t.Fatalf("%s is station work", stage)
		}
	}
}

func TestWeeklyAdmissionStopUnknownAndConcurrency(t *testing.T) {
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	policy := ProductionPolicy{Weekly: &WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 100, SharedMicroUSD: 100}, Limits: &ProductionLimits{ConcurrentAttempts: 1, ConcurrentJobs: 1}}
	for _, tc := range []struct {
		name    string
		stopped bool
		unknown int64
		running Running
		job     bool
		code    string
	}{
		{name: "Stop", stopped: true, code: "production_stopped"},
		{name: "unknown", unknown: 1, code: "production_cost_unknown"},
		{name: "attempt capacity", running: Running{Attempts: 1}, code: "generation_busy"},
		{name: "job capacity", running: Running{Jobs: 1}, job: true, code: "generation_busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy
			p.Stopped = tc.stopped
			err := CheckAdmission(AdmissionState{Policy: p, PayerID: "new-owner", StationID: "station", UnknownCharges: tc.unknown}, tc.running, tc.job, at)
			block, ok := Blocked(err)
			if !ok || block.Code != tc.code {
				t.Fatal(err)
			}
		})
	}
	if err := CheckAdmission(AdmissionState{Policy: policy, PayerID: "new-owner", StationID: "station", Reservation: 100}, Running{}, false, at); err != nil {
		t.Fatal("exact weekly fit denied", err)
	}
}
