package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// Usage events are version-tolerant JSON records. The additive provider cost
// requires no SQL migration and stays separate from the pinned rate estimate.
func TestProviderReportedUsageCostPersistsAlongsideEstimate(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	reported := 0.42
	reserved, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	reserved.Outcome, reserved.HTTPStatus, reserved.Tokens = "response", 200, &usage.Tokens{Input: 2, Output: 3}
	reserved.ProviderReportedUSD = &reported
	if err := db.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	// Duplicate result delivery cannot replace the first provider observation.
	conflicting := 99.0
	reserved.ProviderReportedUSD = &conflicting
	if err := db.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	// The negative control is a legacy-shaped event without reported cost.
	legacy := usage.Event{Operation: operation("alice-station"), At: admissionAt.Add(time.Second), Outcome: "response", Tokens: &usage.Tokens{Input: 1, Output: 1}}
	if err := db.RecordUsage(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	free := legacy
	free.At, free.ProviderReportedUSD = admissionAt.Add(2*time.Second), &zero
	if err := db.RecordUsage(ctx, free); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	events, err := reopened.UsageEvents(ctx, time.Time{}, "alice-station")
	if err != nil || len(events) != 3 {
		t.Fatalf("usage observations lost on reopen: %d %v", len(events), err)
	}
	if events[0].ProviderReportedUSD == nil || *events[0].ProviderReportedUSD != 0 {
		t.Fatal("reported zero became unknown", events[0])
	}
	if events[1].ProviderReportedUSD != nil {
		t.Fatal("legacy unknown provider cost became zero", events[1])
	}
	event := events[2]
	if event.ProviderReportedUSD == nil || *event.ProviderReportedUSD != reported || event.EstimatedUSD == nil || *event.EstimatedUSD != 11.0/1e6 || event.Admission == nil || event.Admission.ChargedMicroUSD == nil || *event.Admission.ChargedMicroUSD != 11 {
		t.Fatalf("provider cost overwrote the estimate/allowance or first settlement: %+v", event)
	}
}

func TestProviderReportedCostDoesNotInventTokenUsage(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	reported := 0.004
	event := usage.Event{Operation: operation("alice-station"), At: admissionAt, Outcome: "response", ProviderReportedUSD: &reported}
	if err := db.RecordUsage(ctx, event); err != nil {
		t.Fatal(err)
	}
	events, err := db.UsageEvents(ctx, time.Time{}, "alice-station")
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	if events[0].ProviderReportedUSD == nil || *events[0].ProviderReportedUSD != reported || events[0].Tokens != nil || events[0].EstimatedUSD != nil {
		t.Fatal("provider cost inferred token counts or zero estimate", events[0])
	}
}
