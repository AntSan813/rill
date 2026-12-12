package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func weeklyPolicy(t *testing.T, db *store.Store, limit, shared int64) usage.ProductionPolicy {
	t.Helper()
	ctx := context.Background()
	policy, _ := db.ProductionPolicy(ctx)
	policy.Weekly = &usage.WeeklyLimits{Timezone: "America/New_York", DefaultStationMicroUSD: usage.MicroUSD(limit), SharedMicroUSD: usage.MicroUSD(shared)}
	channels, _ := db.Channels(ctx)
	for _, channel := range channels {
		policy.Weekly.Stations = append(policy.Weekly.Stations, usage.WeeklyStationLimit{StationID: channel.ID, AdminMicroUSD: usage.MicroUSD(limit)})
	}
	saved, err := db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestWeeklyAdmissionStationSharedAndRetry(t *testing.T) {
	db, _, alice, _ := admissionFixture(t)
	ctx := context.Background()
	policy, _ := db.ProductionPolicy(ctx)
	// Obsolete payer and owner ceilings cannot gate weekly admission.
	zero := usage.MicroUSD(1)
	policy.Limits.BudgetMicroUSD = &zero
	policy.Limits.Payers[1].BudgetMicroUSD = &zero

	// Persist legacy JSON as it would be retained on migration.
	_, err := db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	weeklyPolicy(t, db, 2000, 1000)
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := db.ReserveAttempt(ctx, operation("alice-station"), attempt, admissionAt, true, usage.Running{}); err != nil {
			t.Fatalf("exact fit attempt %d: %v", attempt, err)
		}
	}
	_, err = db.ReserveAttempt(ctx, operation("alice-station"), 3, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "station_budget_exhausted")
	shared := operation("alice-station")
	shared.Stage = "story_judge"
	first, err := db.ReserveAttempt(ctx, shared, 1, admissionAt, true, usage.Running{})
	if err != nil || first.Admission.PayerID != alice.AccountID {
		t.Fatal("Shared lost original payer", first, err)
	}
	shared.StationID = "flagship"
	_, err = db.ReserveAttempt(ctx, shared, 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "shared_budget_exhausted")
	state, err := db.AdmissionState(ctx, "alice-station", admissionAt, true)
	if err != nil || state.StationUsed != 2000 || state.SharedUsed != 1000 || state.GlobalUsed != 3000 {
		t.Fatalf("charges overlap: %+v %v", state, err)
	}
	// A later Monday counts no old charges, even though legacy's explicit window is closed.
	next := time.Date(2026, 10, 5, 4, 0, 0, 0, time.UTC)
	fresh, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, next, true, usage.Running{})
	if err != nil || !fresh.Admission.PeriodStart.Equal(next) {
		t.Fatal("week did not reset", fresh, err)
	}
}

func TestWeeklyOwnerMaximumAndPinnedNewStationDefault(t *testing.T) {
	db, _, alice, bob := admissionFixture(t)
	ctx := context.Background()
	policy := weeklyPolicy(t, db, 3000, 1000)
	_, err := db.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, testBudget(3001))
	if !errors.Is(err, store.ErrInvalidProductionBudget) {
		t.Fatal("owner exceeded admin maximum", err)
	}
	_, err = db.SaveStationProductionBudget(ctx, "alice-station", bob.ListenerID, true, false, policy.Version, testBudget(1))
	// Bob is an administrator in this fixture, and an admin edits the administrator limit.
	if err != nil {
		t.Fatal(err)
	}
	policy, _ = db.ProductionPolicy(ctx)
	policy, err = db.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, testBudget(0))
	if err != nil || policy.Weekly.Effective("alice-station") != 0 {
		t.Fatal(policy, err)
	}
	_, err = db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "station_budget_exhausted")
	policy, err = db.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, nil)
	if err != nil || policy.Weekly.Effective("alice-station") != 1 {
		t.Fatal("clear owner limit did not inherit", policy, err)
	}
	newStation := domain.DefaultChannel()
	newStation.ID, newStation.OwnerID = "new-weekly-station", alice.ListenerID
	if _, err := db.CreateChannel(ctx, newStation); err != nil {
		t.Fatal(err)
	}
	policy, _ = db.ProductionPolicy(ctx)
	if policy.Weekly.Station(newStation.ID).AdminMicroUSD != 3000 {
		t.Fatal("new station did not pin default")
	}
	policy.Weekly.DefaultStationMicroUSD = 5000
	policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil || policy.Weekly.Effective(newStation.ID) != 3000 {
		t.Fatal("default edit changed existing station", policy, err)
	}
	other := newStation
	other.ID = "later-weekly-station"
	if _, err := db.CreateChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	policy, _ = db.ProductionPolicy(ctx)
	if policy.Weekly.Effective(other.ID) != 5000 {
		t.Fatal("new default ignored")
	}
	policy.Stopped = true
	policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation(other.ID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "production_stopped")
	policy.Stopped = false
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReserveAttempt(ctx, operation(other.ID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal("resume changed limits", err)
	}
}

func TestWeeklyAtomicReservationsUnknownCostsAndReport(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	policy := weeklyPolicy(t, db, 1000, 1000)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.ReserveAttempt(ctx, operation("flagship"), 1, admissionAt, true, usage.Running{})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	admitted := 0
	for err := range results {
		if err == nil {
			admitted++
		} else {
			requireBlocked(t, err, "station_budget_exhausted")
		}
	}
	if admitted != 1 {
		t.Fatal("reservation transaction overspent", admitted)
	}
	full, err := db.ProductionReportAt(ctx, admissionAt)
	if err != nil || full.UsageLimits == nil || full.UsageLimits.TotalMicroUSD != 5000 || full.RemainingMicroUSD != 4000 {
		t.Fatal("operator weekly total incorrect", full, err)
	}
	report, err := db.WeeklyUsage(ctx, policy, admissionAt)
	if err != nil || report.TotalMicroUSD != 5000 || len(report.Stations) != 4 || report.SpentMicroUSD != 1000 {
		t.Fatal("wrong derived total", report, err)
	}
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	unknown := usage.Event{Operation: operation("bob-station"), At: admissionAt, Admission: &usage.Admission{PayerID: "platform", State: "settled"}}
	raw, _ := json.Marshal(unknown)
	if _, err := ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id) VALUES(?,?,?,1,'platform')", admissionAt.Format("2006-01-02T15:04:05.000000000Z07:00"), "bob-station", string(raw)); err != nil {
		t.Fatal(err)
	}

	_, err = db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "production_cost_unknown")
}

func TestWeeklyMigrationExplicitAndNoStartupWrite(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	legacy, _ := db.ProductionPolicy(ctx)
	before, _ := json.Marshal(legacy)
	preview, err := db.WeeklyUsage(ctx, legacy, admissionAt)
	if err != nil || preview.Configured || preview.TotalMicroUSD != *legacy.Limits.BudgetMicroUSD || preview.DefaultStationMicroUSD != 2_000_000 {
		t.Fatal("prefill not derived from saved values", preview, err)
	}
	unchanged, _ := db.ProductionPolicy(ctx)
	raw, _ := json.Marshal(unchanged)
	if string(before) != string(raw) {
		t.Fatal("preview migrated policy")
	}
	// Exact existing window behavior remains active before migration.
	_, err = db.ReserveAttempt(ctx, operation("flagship"), 1, legacy.Limits.PeriodEnd, true, usage.Running{})
	requireBlocked(t, err, "production_period_inactive")
	legacy.Weekly = &usage.WeeklyLimits{Timezone: preview.Timezone, DefaultStationMicroUSD: preview.DefaultStationMicroUSD, SharedMicroUSD: preview.Shared.LimitMicroUSD}
	for _, station := range preview.Stations {
		legacy.Weekly.Stations = append(legacy.Weekly.Stations, usage.WeeklyStationLimit{StationID: station.StationID, AdminMicroUSD: station.AdminMicroUSD})
	}
	saved, err := db.SaveProductionPolicy(ctx, legacy, legacy.Version)
	if err != nil || saved.Weekly == nil || saved.Stopped != legacy.Stopped {
		t.Fatal("migration save", saved, err)
	}
	savedRaw, _ := json.Marshal(saved)
	db.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	read, _ := reopened.ProductionPolicy(ctx)
	readRaw, _ := json.Marshal(read)
	if string(savedRaw) != string(readRaw) {
		t.Fatal("startup rewrote weekly policy")
	}
	// Simulate the old decoder: new fields are ignored and the retained legacy
	// policy remains parseable; an old save would drop the weekly fields.
	var old struct {
		Version int                     `json:"version"`
		Stopped bool                    `json:"stopped"`
		Limits  *usage.ProductionLimits `json:"limits"`
	}
	if err := json.Unmarshal(readRaw, &old); err != nil || old.Limits == nil || !old.Limits.Valid() {
		t.Fatal("old binary cannot read policy", err)
	}
}
