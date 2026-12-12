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

func TestDollarAdmissionIncludesSettledAndReservedCosts(t *testing.T) {
	for _, scope := range []string{"overall", "payer"} {
		for _, exactFit := range []bool{false, true} {
			t.Run(scope+map[bool]string{false: "/exceeds", true: "/exact_fit"}[exactFit], func(t *testing.T) {
				db, _, alice, _ := admissionFixture(t)
				ctx := context.Background()
				policy, _ := db.ProductionPolicy(ctx)
				limit := int64(2399)
				if exactFit {
					limit = 2400
				}
				policy.Limits.Attempts = 1 // Informational legacy counts cannot deny priced calls.
				if scope == "overall" {
					policy.Limits.BudgetMicroUSD = testBudget(limit)
				} else {
					for i := range policy.Limits.Payers {
						if policy.Limits.Payers[i].PayerID == alice.AccountID {
							policy.Limits.Payers[i].BudgetMicroUSD = testBudget(limit)
						}
					}
				}
				if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
					t.Fatal(err)
				}
				first, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
				if err != nil {
					t.Fatal(err)
				}
				first.Outcome, first.Tokens = "response", &usage.Tokens{Input: 100, Output: 100}
				if err := db.RecordUsage(ctx, first); err != nil {
					t.Fatal(err)
				}
				if _, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{}); err != nil {
					t.Fatal(err)
				}
				_, err = db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
				if exactFit {
					if err != nil {
						t.Fatalf("exact fit denied: %v", err)
					}
				} else {
					code := "platform_cap"
					if scope == "payer" {
						code = "allowance_exhausted"
					}
					requireBlocked(t, err, code)
				}
				state, err := db.AdmissionState(ctx, "alice-station", admissionAt, true)
				want := usage.MicroUSD(1400)
				if exactFit {
					want = 2400
				}
				if err != nil || state.GlobalUsed != want || state.PayerUsed != want {
					t.Fatalf("wrong monetary charge: %+v %v", state, err)
				}
			})
		}
	}
}

func TestDollarMigrationPreservesKnownAndUnknownHistoricalCharges(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	policy, _ := db.ProductionPolicy(ctx)
	known := .100001
	events := []usage.Event{
		{Operation: operation("flagship"), At: admissionAt, EstimatedUSD: &known, Admission: &usage.Admission{PayerID: "platform", State: "settled"}},
		{Operation: operation("flagship"), At: admissionAt, Outcome: "network_error", Admission: &usage.Admission{PayerID: "platform", State: "settled"}},
	}
	db.Close()
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec("ALTER TABLE usage_events DROP COLUMN charged_microusd"); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		raw, _ := json.Marshal(event)
		if _, err := legacy.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id) VALUES(?,?,?,1,'platform')", admissionAt.Format("2006-01-02T15:04:05.000000000Z07:00"), event.StationID, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	legacy.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	state, err := reopened.AdmissionState(ctx, "flagship", admissionAt, true)
	if err != nil || state.GlobalUsed != 100001 || state.UnknownCharges != 1 {
		t.Fatalf("migration invented or lost cost: %+v %v", state, err)
	}
	_, err = reopened.ReserveAttempt(ctx, operation("flagship"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "production_cost_unknown")
	after, _ := reopened.UsageEvents(ctx, time.Time{}, "")
	for i, event := range after {
		before, _ := json.Marshal(events[len(events)-1-i])
		current, _ := json.Marshal(usage.Event{Operation: event.Operation, At: event.At, Outcome: event.Outcome, EstimatedUSD: event.EstimatedUSD, Admission: event.Admission})
		if string(before) != string(current) {
			t.Fatal("migration changed historical observations")
		}
	}
	policy.Limits.PeriodStart, policy.Limits.PeriodEnd = admissionAt.Add(time.Second), admissionAt.Add(time.Hour)
	if _, err := reopened.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.ReserveAttempt(ctx, operation("flagship"), 1, admissionAt.Add(time.Second), true, usage.Running{}); err != nil {
		t.Fatal("explicit new window did not preserve future admission", err)
	}
}

func TestDollarSettlementReplacesOrRetainsReservation(t *testing.T) {
	for _, test := range []struct {
		name, outcome string
		status        int
		tokens        *usage.Tokens
		usageReported bool
		want          usage.MicroUSD
	}{
		{"measured", "response", 200, &usage.Tokens{Input: 2, Output: 3}, true, 11},
		{"timeout", "network_error", 0, nil, false, 1000},
		{"canceled", "canceled", 0, nil, false, 1000},
		{"lost_response", "read_error", 200, nil, false, 1000},
		{"success_without_usage", "response", 200, nil, false, 1000},
		{"http_503_without_usage", "http_error", 503, nil, false, 0},
		{"http_429_without_usage", "http_error", 429, nil, false, 0},
		{"http_503_with_usage", "http_error", 503, &usage.Tokens{Input: 4, Output: 1}, true, 7},
		{"http_503_invalid_usage", "http_error", 503, nil, true, 1000},
		{"redirect", "http_error", 307, nil, false, 1000},
		{"actual_exceeds_bound", "response", 200, &usage.Tokens{Input: 2, Output: 1000}, true, 3002},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, _, _, _ := admissionFixture(t)
			ctx := context.Background()
			event, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
			if err != nil {
				t.Fatal(err)
			}
			event.Outcome, event.HTTPStatus, event.Tokens, event.UsageReported = test.outcome, test.status, test.tokens, test.usageReported
			if err := db.RecordUsage(ctx, event); err != nil {
				t.Fatal(err)
			}
			report, err := db.ProductionReport(ctx)
			if err != nil || report.Totals.ChargedMicroUSD != test.want || report.Totals.Charged != 1 || report.Totals.UnknownCharge != 0 {
				t.Fatalf("wrong settlement: %+v %v", report, err)
			}
			state, err := db.AdmissionState(ctx, "alice-station", admissionAt, true)
			if err != nil || state.GlobalUsed != test.want {
				t.Fatalf("charge index differs: %+v %v", state, err)
			}
			events, _ := db.UsageEvents(ctx, admissionAt, "alice-station")
			if len(events) != 1 || *events[0].Admission.ReservedMicroUSD != 1000 || *events[0].Admission.ChargedMicroUSD != test.want {
				t.Fatalf("lost reservation evidence: %+v", events)
			}
			if test.tokens == nil && test.want > 0 && events[0].EstimatedUSD != nil {
				t.Fatal("invented actual cost from a reservation")
			}
		})
	}
}

func TestDollarAdmissionRequiresPriceAndRequestBound(t *testing.T) {
	for _, name := range []string{"unpriced", "unbounded"} {
		t.Run(name, func(t *testing.T) {
			db, _, _, _ := admissionFixture(t)
			ctx := context.Background()
			op := operation("alice-station")
			code := "cost_bound_unavailable"
			if name == "unpriced" {
				op.Model = "unpriced-model"
				code = "model_unpriced"
			} else {
				op.RequestTokens = nil
			}
			_, err := db.ReserveAttempt(ctx, op, 1, admissionAt, true, usage.Running{})
			requireBlocked(t, err, code)
			events, err := db.UsageEvents(ctx, admissionAt, "")
			if err != nil || len(events) != 0 {
				t.Fatal("denied work charged an attempt", events, err)
			}
		})
	}
}

func TestDollarLegacyAttemptPolicyRequiresExplicitBudgets(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	policy, _ := db.ProductionPolicy(ctx)
	policy.Limits.BudgetMicroUSD = nil
	policy.Limits.Attempts = 10
	for i := range policy.Limits.Payers {
		policy.Limits.Payers[i].BudgetMicroUSD = nil
		policy.Limits.Payers[i].Attempts = 10
	}
	raw, _ := json.Marshal(policy)
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec("UPDATE production_policy SET data=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "production_unconfigured")
	policy.Stopped = true
	policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal("legacy policy could not stop", err)
	}
	policy.Stopped = false
	_, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	requireBlocked(t, err, "production_unconfigured")
	policy.Limits.BudgetMicroUSD = testBudget(10_000_000)
	for i := range policy.Limits.Payers {
		policy.Limits.Payers[i].BudgetMicroUSD = testBudget(5_000_000)
	}
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal("explicit budgets did not enable production", err)
	}
}
