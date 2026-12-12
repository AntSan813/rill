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

func TestBackgroundUsageAttributionSurvivesPromotionAndSettlement(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	background := usage.WithBackground(context.Background())
	reserved, err := db.ReserveAttempt(background, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil || !reserved.Background {
		t.Fatalf("background reservation = %+v, %v", reserved, err)
	}
	usage.PromoteBackground(background)
	// The current binary retains the original attribution of a late response,
	// even though the work now has listener priority.
	reserved.Background = false
	reserved.Outcome, reserved.HTTPStatus, reserved.Tokens = "response", 200, &usage.Tokens{Input: 2, Output: 3}
	if err := db.RecordUsage(background, reserved); err != nil {
		t.Fatal(err)
	}
	foreground, err := db.ReserveAttempt(background, operation("alice-station"), 2, admissionAt.Add(time.Second), true, usage.Running{})
	if err != nil || foreground.Background {
		t.Fatalf("promoted next reservation = %+v, %v", foreground, err)
	}
	foreground.Background = true // Settlement cannot rewrite a foreground reservation either.
	foreground.Outcome, foreground.HTTPStatus, foreground.Tokens = "response", 200, &usage.Tokens{Input: 1, Output: 1}
	if err := db.RecordUsage(usage.WithBackground(context.Background()), foreground); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	events, err := reopened.UsageEvents(context.Background(), time.Time{}, "alice-station")
	if err != nil || len(events) != 2 {
		t.Fatal(events, err)
	}
	if events[0].Background || !events[1].Background {
		t.Fatalf("promotion changed attribution: %+v", events)
	}
}

func TestBackgroundUsageOldBinarySettlementDropsAttributionButRetainsCharge(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	reserved, err := db.ReserveAttempt(usage.WithBackground(ctx), operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil || !reserved.Background {
		t.Fatalf("background reservation = %+v, %v", reserved, err)
	}
	start, end := admissionAt.Add(-time.Hour), admissionAt.Add(time.Hour)
	before, err := db.ReadinessAheadSpend(ctx, reserved.StationID, start, end, start, end)
	if err != nil || before.WeekMicroUSD != *reserved.Admission.ChargedMicroUSD || before.WeekMicroUSD == 0 {
		t.Fatalf("reserved ahead spend = %+v, %v", before, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	var raw []byte
	if err := ledger.QueryRow("SELECT data FROM usage_events WHERE id=? AND admitted=1 AND settled=0", reserved.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	// Model the old settler's decode/re-encode, not the current RecordUsage:
	// its Event has every existing field except Background, so that unknown
	// JSON field is discarded when the observation replaces the reservation.
	var legacy struct {
		ID int64 `json:"id"`
		usage.Operation
		At                  time.Time        `json:"at"`
		Attempt             int              `json:"attempt"`
		HTTPStatus          int              `json:"http_status"`
		Outcome             string           `json:"outcome"`
		DurationMS          int64            `json:"duration_ms"`
		Tokens              *usage.Tokens    `json:"tokens"`
		EstimatedUSD        *float64         `json:"estimated_usd"`
		ProviderReportedUSD *float64         `json:"provider_reported_usd,omitempty"`
		Rate                *usage.Rate      `json:"rate,omitempty"`
		Admission           *usage.Admission `json:"admission,omitempty"`
		UsageReported       bool             `json:"usage_reported,omitempty"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatal(err)
	}
	legacy.Outcome, legacy.HTTPStatus, legacy.Tokens = "response", 200, &usage.Tokens{Input: 2, Output: 3}
	legacy.Admission.State = "settled"
	legacy.EstimatedUSD = usage.Estimate(legacy.Tokens, legacy.Rate)
	legacy.Admission.ChargedMicroUSD = usage.CostMicroUSD(legacy.Tokens, legacy.Rate)
	if legacy.Admission.ChargedMicroUSD == nil || *legacy.Admission.ChargedMicroUSD == 0 {
		t.Fatal("fixture settlement must have a known nonzero charge")
	}
	raw, err = json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ledger.Exec("UPDATE usage_events SET data=?,settled=1,charged_microusd=? WHERE id=? AND admitted=1 AND settled=0", string(raw), legacy.Admission.ChargedMicroUSD, reserved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("old settlement changed %d rows, %v", count, err)
	}
	var marker sql.NullBool
	var charged int64
	if err := ledger.QueryRow("SELECT json_extract(data,'$.background'),charged_microusd FROM usage_events WHERE id=? AND settled=1", reserved.ID).Scan(&marker, &charged); err != nil {
		t.Fatal(err)
	}
	if marker.Valid || usage.MicroUSD(charged) != *legacy.Admission.ChargedMicroUSD {
		t.Fatalf("old settlement marker = %+v, charge = %d", marker, charged)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	events, err := reopened.UsageEvents(ctx, time.Time{}, reserved.StationID)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	event := events[0]
	if event.Background || event.ID != reserved.ID || event.Admission.PayerID != reserved.Admission.PayerID || event.Admission.State != "settled" || *event.Admission.ChargedMicroUSD != usage.MicroUSD(charged) {
		t.Fatalf("old settlement lost ledger identity or charge: %+v", event)
	}
	state, err := reopened.AdmissionState(ctx, reserved.StationID, admissionAt, true)
	if err != nil || state.StationUsed != usage.MicroUSD(charged) || state.UnknownCharges != 0 {
		t.Fatalf("old settlement lost admission charge: %+v, %v", state, err)
	}
	after, err := reopened.ReadinessAheadSpend(ctx, reserved.StationID, start, end, start, end)
	if err != nil || after != (store.AheadSpend{}) {
		t.Fatalf("old settlement should be absent from ahead attribution: %+v, %v", after, err)
	}
}

func TestBackgroundUsageAttributionWithoutAdmission(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := usage.WithBackground(context.Background())
	event := usage.Event{Operation: operation("alice-station"), At: admissionAt, Outcome: "response", Tokens: &usage.Tokens{Input: 1, Output: 1}}
	if err := db.RecordUsage(ctx, event); err != nil {
		t.Fatal(err)
	}
	usage.PromoteBackground(ctx)
	event.At, event.Background = admissionAt.Add(time.Second), true
	if err := db.RecordUsage(ctx, event); err != nil {
		t.Fatal(err)
	}
	events, err := db.UsageEvents(context.Background(), time.Time{}, "alice-station")
	if err != nil || len(events) != 2 {
		t.Fatal(events, err)
	}
	if events[0].Background || !events[1].Background {
		t.Fatalf("ledger ignored current work priority: %+v", events)
	}
}
