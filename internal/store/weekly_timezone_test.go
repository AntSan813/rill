package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestWeeklyTimezoneSaveCannotReplenishCharges(t *testing.T) {
	ctx := context.Background()
	chargedAt := time.Date(2026, 10, 12, 1, 0, 0, 0, time.UTC)
	changedAt := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, stage, denied string
		unknown             bool
	}{
		{"station", "dialogue", "station_budget_exhausted", false},
		{"Shared", "story_judge", "shared_budget_exhausted", false},
		{"unknown station", "dialogue", "production_cost_unknown", true},
		{"unknown Shared", "story_judge", "production_cost_unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, path, alice, _ := admissionFixture(t)
			policy, _ := db.ProductionPolicy(ctx)
			policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 1000, SharedMicroUSD: 1000, Stations: []usage.WeeklyStationLimit{{StationID: "alice-station", AdminMicroUSD: 1000}}}
			policy, err := db.SaveProductionPolicyAt(ctx, policy, policy.Version, chargedAt)
			if err != nil {
				t.Fatal(err)
			}
			op := operation("alice-station")
			op.Stage = tc.stage
			if tc.unknown {
				ledger, err := sql.Open("sqlite3", path)
				if err != nil {
					t.Fatal(err)
				}
				defer ledger.Close()
				event := usage.Event{Operation: op, At: chargedAt, Admission: &usage.Admission{PayerID: alice.AccountID, State: "settled"}}
				raw, _ := json.Marshal(event)
				if _, err = ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id) VALUES(?,?,?,1,?)", chargedAt.Format("2006-01-02T15:04:05.000000000Z07:00"), op.StationID, string(raw), alice.AccountID); err != nil {
					t.Fatal(err)
				}
			} else if _, err := db.ReserveAttempt(ctx, op, 1, chargedAt, true, usage.Running{}); err != nil {
				t.Fatal(err)
			}
			_, err = db.ReserveAttempt(ctx, op, 2, changedAt, true, usage.Running{})
			requireBlocked(t, err, tc.denied)
			policy.Weekly = &usage.WeeklyLimits{Timezone: "America/New_York", DefaultStationMicroUSD: 1000, SharedMicroUSD: 1000, Stations: []usage.WeeklyStationLimit{{StationID: "alice-station", AdminMicroUSD: 1000}}}
			policy, err = db.SaveProductionPolicyAt(ctx, policy, policy.Version, changedAt)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ReserveAttempt(ctx, op, 2, changedAt, true, usage.Running{})
			requireBlocked(t, err, tc.denied)
			if policy.Weekly.Timezone != "UTC" || policy.Weekly.PendingTimezone != "America/New_York" || policy.Weekly.TimezoneEffectiveAt == nil || !policy.Weekly.TimezoneEffectiveAt.Equal(reset) {
				t.Fatalf("timezone applied before reset: %+v", policy.Weekly)
			}
			for _, readAt := range []time.Time{changedAt, reset.Add(-time.Nanosecond)} {
				_, err = db.ReserveAttempt(ctx, op, 2, readAt, true, usage.Running{})
				requireBlocked(t, err, tc.denied)
				state, err := db.StationProductionBudgetAt(ctx, op.StationID, true, readAt)
				if err != nil || !state.Policy.Weekly.TimezoneEffectiveAt.Equal(reset) {
					t.Fatal("owner view changed reset", state, err)
				}
				report, err := db.ProductionReportAt(ctx, readAt)
				if err != nil || report.UsageLimits == nil || report.UsageLimits.Timezone != "UTC" || report.UsageLimits.PendingTimezone != "America/New_York" || !report.UsageLimits.PeriodEnd.Equal(reset) || report.Totals.Charged != 1 {
					t.Fatal("report lost charges or reset", report, err)
				}
				weekly := report.UsageLimits
				var station store.WeeklyUsageStation
				for _, row := range weekly.Stations {
					if row.StationID == op.StationID {
						station = row
					}
				}
				if tc.unknown {
					if state.UnknownCharges != 1 || weekly.UnknownCharge != 1 || report.Totals.UnknownCharge != 1 {
						t.Fatal("unknown charge disappeared", state, report)
					}
					if usage.SharedStage(tc.stage) && (state.SharedUnknownCharges != 1 || weekly.Shared.UnknownCharge != 1) || !usage.SharedStage(tc.stage) && (state.StationUnknownCharges != 1 || station.UnknownCharge != 1) {
						t.Fatal("unknown charge changed scope", state, weekly)
					}
				} else {
					if state.GlobalUsed != 1000 || weekly.SpentMicroUSD != 1000 || report.Totals.ChargedMicroUSD != 1000 {
						t.Fatal("known charge disappeared", state, report)
					}
					if usage.SharedStage(tc.stage) && (state.SharedUsed != 1000 || weekly.Shared.SpentMicroUSD != 1000) || !usage.SharedStage(tc.stage) && (state.StationUsed != 1000 || station.SpentMicroUSD != 1000) {
						t.Fatal("known charge changed scope", state, weekly)
					}
				}
				operation := "writer"
				if usage.SharedStage(tc.stage) {
					operation = "judge"
				}
				for _, row := range report.Operations {
					if row.Operation == operation && (tc.unknown && row.UnknownCostAttempts != 1 || !tc.unknown && row.SpentMicroUSD != 1000) {
						t.Fatal("operation spend uses a different week", row)
					}
				}
			}
			// Reset applies exactly once at the old boundary, without counting the
			// preceding week's charges in the new zone's overlapping calendar week.
			fresh, err := db.ReserveAttempt(ctx, op, 1, reset, true, usage.Running{})
			if err != nil || !fresh.Admission.PeriodStart.Equal(reset) {
				t.Fatal("scheduled reset failed", fresh, err)
			}
			_, err = db.ReserveAttempt(ctx, op, 2, reset.Add(time.Minute), true, usage.Running{})
			code := "station_budget_exhausted"
			if usage.SharedStage(tc.stage) {
				code = "shared_budget_exhausted"
			}
			if tc.unknown {
				// Old unknown charges are outside the new period too.
				requireBlocked(t, err, code)
			} else {
				requireBlocked(t, err, tc.denied)
			}
		})
	}
}

func TestWeeklyTimezoneSaveExactlyAtResetWaitsForNextReset(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	policy, _ := db.ProductionPolicy(ctx)
	policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 1000, SharedMicroUSD: 1000}
	policy, err := db.SaveProductionPolicyAt(ctx, policy, policy.Version, at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly.Timezone = "America/New_York"
	policy, err = db.SaveProductionPolicyAt(ctx, policy, policy.Version, at)
	if err != nil {
		t.Fatal(err)
	}
	if policy.Weekly.TimezoneEffectiveAt == nil || !policy.Weekly.TimezoneEffectiveAt.Equal(at.AddDate(0, 0, 7)) {
		t.Fatal("boundary save changed current week", policy.Weekly)
	}
	reserved, err := db.ReserveAttempt(ctx, operation("flagship"), 1, at, true, usage.Running{})
	if err != nil || !reserved.Admission.PeriodStart.Equal(at) || !reserved.Admission.PeriodEnd.Equal(at.AddDate(0, 0, 7)) {
		t.Fatal("reservation used changed boundary", reserved, err)
	}
}

func TestWeeklyTimezonePolicyRoundTripPreservesAndReplacesPendingChange(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	policy, _ := db.ProductionPolicy(ctx)
	policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 1000, SharedMicroUSD: 1000}
	save := func() {
		t.Helper()
		var err error
		policy, err = db.SaveProductionPolicyAt(ctx, policy, policy.Version, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	save()
	policy.Weekly.Timezone = "America/New_York"
	save()
	reset := *policy.Weekly.TimezoneEffectiveAt
	policy.Stopped = true
	save()
	if policy.Weekly.PendingTimezone != "America/New_York" || !policy.Weekly.TimezoneEffectiveAt.Equal(reset) {
		t.Fatal("ordinary full-policy save canceled pending timezone", policy.Weekly)
	}
	policy.Weekly.Timezone = "Europe/Lisbon"
	save()
	if policy.Weekly.Timezone != "UTC" || policy.Weekly.PendingTimezone != "Europe/Lisbon" || !policy.Weekly.TimezoneEffectiveAt.Equal(reset) {
		t.Fatal("full-policy timezone edit ignored or moved reset", policy.Weekly)
	}
	policy.Weekly.PendingTimezone = ""
	policy.Weekly.TimezoneEffectiveAt = nil
	save()
	if policy.Weekly.Timezone != "UTC" || policy.Weekly.PendingTimezone != "" {
		t.Fatal("pending change could not be canceled", policy.Weekly)
	}
}
