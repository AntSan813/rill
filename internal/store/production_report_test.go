package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestProductionReportStationTotals(t *testing.T) {
	db, path, alice, bob := admissionFixture(t)
	ctx := context.Background()
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	zero, quarter, half := 0.0, .25, .5
	charge := func(station, payer, stage string, at time.Time, cost *float64, settled, knownUsage bool) usage.Event {
		event := usage.Event{Operation: operation(station), At: at, Attempt: 1, EstimatedUSD: cost,
			Admission: &usage.Admission{PayerID: payer, PolicyVersion: 1, State: "reserved"}}
		event.Stage = stage
		if settled {
			event.Admission.State = "settled"
		}
		if knownUsage {
			event.Tokens = &usage.Tokens{}
		}
		return event
	}
	events := []usage.Event{
		charge("flagship", "platform", "dialogue", policy.Limits.PeriodStart, &quarter, true, true),
		charge("flagship", "platform", "editorial_review", admissionAt, nil, false, false),
		charge("flagship", "platform", "story_audio", admissionAt, &zero, true, true),
		charge("alice-station", alice.AccountID, "dialogue", admissionAt, &half, true, true),
		// Payer identity remains the reservation's identity even after an ownership change.
		charge("alice-station", bob.AccountID, "transition_audio", admissionAt, nil, true, true),
		charge("", "platform", "", admissionAt, nil, false, false),
		charge("excluded-before", "platform", "dialogue", policy.Limits.PeriodStart.Add(-time.Nanosecond), &half, true, true),
		charge("excluded-end", "platform", "dialogue", policy.Limits.PeriodEnd, &half, true, true),
		{Operation: operation("excluded-unadmitted"), At: admissionAt, EstimatedUSD: &half},
	}
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		payer := ""
		if event.Admission != nil {
			payer = event.Admission.PayerID
		}
		if _, err := ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id) VALUES(?,?,?,?,?)", event.At.UTC().Format("2006-01-02T15:04:05.000000000Z07:00"), event.StationID, string(raw), event.Admission != nil, payer); err != nil {
			t.Fatal(err)
		}
	}
	report, err := db.ProductionReport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.StationProduction{
		{StationID: "", PayerID: "platform", Totals: store.AttemptTotals{Charged: 1, Unresolved: 1, UnknownUsage: 1, UnknownCost: 1, UnknownCharge: 1}, Stages: map[string]int64{"": 1}},
		{StationID: "alice-station", PayerID: alice.AccountID, Totals: store.AttemptTotals{Charged: 1, Settled: 1, EstimatedUSD: .5, ChargedMicroUSD: 500000}, Stages: map[string]int64{"dialogue": 1}},
		{StationID: "alice-station", PayerID: bob.AccountID, Totals: store.AttemptTotals{Charged: 1, Settled: 1, UnknownCost: 1, UnknownCharge: 1}, Stages: map[string]int64{"transition_audio": 1}},
		{StationID: "flagship", PayerID: "platform", Totals: store.AttemptTotals{Charged: 3, Settled: 2, Unresolved: 1, UnknownUsage: 1, UnknownCost: 1, UnknownCharge: 1, EstimatedUSD: .25, ChargedMicroUSD: 250000}, Stages: map[string]int64{"dialogue": 1, "editorial_review": 1, "story_audio": 1}},
	}
	// Account IDs are generated, so compare in the report's stable identity order.
	if alice.AccountID > bob.AccountID {
		want[1], want[2] = want[2], want[1]
	}
	if !reflect.DeepEqual(report.Stations, want) {
		t.Fatalf("station totals: got %+v, want %+v", report.Stations, want)
	}
	var sum store.AttemptTotals
	for _, station := range report.Stations {
		sum.Merge(station.Totals)
		var stages int64
		for _, charged := range station.Stages {
			stages += charged
		}
		if stages != station.Totals.Charged {
			t.Fatalf("stage counts do not sum to station charges: %+v", station)
		}
	}
	if report.Totals != (store.AttemptTotals{Charged: 6, Settled: 4, Unresolved: 2, UnknownUsage: 2, UnknownCost: 3, EstimatedUSD: .75, ChargedMicroUSD: 750000, UnknownCharge: 3}) || sum != report.Totals || report.RemainingMicroUSD != 0 {
		t.Fatalf("station totals do not match the window's overall totals: %+v, sum %+v", report, sum)
	}
	spend, err := db.OperationSpend(ctx)
	wantSpend := []store.OperationSpend{
		{Operation: "writer", SpentMicroUSD: 750000},
		{Operation: "reviewer", UnknownCostAttempts: 1},
		{Operation: "grouping"}, {Operation: "segue"}, {Operation: "assistant"}, {Operation: "matcher"}, {Operation: "judge"},
		{Operation: "speech", UnknownCostAttempts: 1},
	}
	if err != nil || !reflect.DeepEqual(spend, wantSpend) {
		t.Fatalf("operation spend must use current-window ledger charges, preserving unknowns: got %+v, want %+v (%v)", spend, wantSpend, err)
	}
}
