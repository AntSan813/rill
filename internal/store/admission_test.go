package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

var admissionAt = time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

func admissionFixture(t *testing.T) (*store.Store, string, auth.Account, auth.Account) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "admission.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	accounts := &auth.Service{Repository: db, Now: func() time.Time { return admissionAt }}
	alice, err := accounts.CreateAccount(context.Background(), "admission-alice", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := accounts.CreateAccount(context.Background(), "admission-bob", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, channel := range []struct{ id, owner string }{{"flagship", "system"}, {"alice-station", alice.ListenerID}, {"bob-station", bob.ListenerID}, {"unmapped", "old-local-owner"}} {
		value := domain.DefaultChannel()
		value.ID, value.OwnerID = channel.id, channel.owner
		if _, err := db.EnsureChannel(context.Background(), value); err != nil {
			t.Fatal(err)
		}
	}
	policy := usage.ProductionPolicy{Stopped: false, Limits: &usage.ProductionLimits{PeriodStart: admissionAt.Add(-time.Hour), PeriodEnd: admissionAt.Add(time.Hour), BudgetMicroUSD: testBudget(10000000), ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(10000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}, {PayerID: alice.AccountID, BudgetMicroUSD: testBudget(10000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}, {PayerID: bob.AccountID, BudgetMicroUSD: testBudget(10000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}}}}
	if _, err := db.SaveProductionPolicy(context.Background(), policy, 1); err != nil {
		t.Fatal(err)
	}
	settings, _ := db.PricingSettings(context.Background())
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "local-test", Namespace: "fake-endpoint", InputPerMillion: "1", OutputPerMillion: "3", Source: "fixture"}}
	if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	return db, path, alice, bob
}

func operation(station string) usage.Operation {
	return usage.Operation{Provider: "fixture", Model: "local-test", Namespace: "fake-endpoint", StationID: station, ResourceID: "story", Stage: "dialogue", RequestTokens: &usage.Tokens{Input: 100, Output: 300}}
}

func requireBlocked(t *testing.T, err error, code string) {
	t.Helper()
	if blocked, ok := usage.Blocked(err); !ok || blocked.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestAdmissionAtomicGlobalAndTwoPayerContention(t *testing.T) {
	db, _, alice, bob := admissionFixture(t)
	policy, _ := db.ProductionPolicy(context.Background())
	policy.Limits.BudgetMicroUSD = testBudget(6000)
	for i := range policy.Limits.Payers {
		policy.Limits.Payers[i].BudgetMicroUSD = testBudget(3000)
	}
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errors := make(chan error, 40)
	for i := range 40 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			station := "alice-station"
			if i%2 == 1 {
				station = "bob-station"
			}
			_, err := db.ReserveAttempt(context.Background(), operation(station), 1, admissionAt, true, usage.Running{})
			errors <- err
		}(i)
	}
	wg.Wait()
	close(errors)
	admitted := 0
	for err := range errors {
		if err == nil {
			admitted++
		} else if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "platform_cap" && blocked.Code != "allowance_exhausted" {
			t.Fatal(err)
		}
	}
	report, err := db.ProductionReport(context.Background())
	if err != nil || admitted != 6 || report.Totals.Charged != 6 || report.Totals.Unresolved != 6 || report.Totals.UnknownCost != 6 {
		t.Fatalf("atomic cap failed: %d %+v %v", admitted, report, err)
	}
	for _, payer := range report.Payers {
		if payer.PayerID == alice.AccountID || payer.PayerID == bob.AccountID {
			if payer.Totals.Charged != 3 || payer.RemainingMicroUSD != 0 {
				t.Fatalf("payer cap failed: %+v", payer)
			}
		}
	}
}

func TestAdmissionPinsRatesAndSettlesExactlyOnce(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	settings, _ := db.PricingSettings(ctx)
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "local-test", Namespace: "fake-endpoint", InputPerMillion: "1", OutputPerMillion: "3", Source: "fixture"}}
	settings, err := db.SavePricing(ctx, settings, settings.Version)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	settings.Rates[0].InputPerMillion, settings.Rates[0].OutputPerMillion = "100", "100"
	if _, err := db.SavePricing(ctx, settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	reserved.Outcome, reserved.HTTPStatus, reserved.Tokens = "response", 200, &usage.Tokens{Input: 2, Output: 3}
	reserved.At, reserved.Operation, reserved.Rate = admissionAt.Add(time.Hour), operation("bob-station"), nil
	if err := db.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	// A repeated delivery with conflicting observations cannot reprice or add
	// a second row. The first finalized observation is authoritative.
	reserved.Tokens = &usage.Tokens{Input: 1000, Output: 1000}
	if err := db.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	events, err := db.UsageEvents(ctx, admissionAt.Add(-time.Hour), "")
	if err != nil || len(events) != 1 {
		t.Fatalf("settlement inserted another row: %d %v", len(events), err)
	}
	event := events[0]
	if event.Admission.State != "settled" || event.StationID != "alice-station" || !event.At.Equal(admissionAt) || event.Tokens.Input != 2 || event.Rate.InputPerMillion != "1" || event.EstimatedUSD == nil || *event.EstimatedUSD != 11.0/1e6 {
		t.Fatalf("settlement changed reservation: %+v", event)
	}
}

func TestAdmissionCrashChargesAndRateSnapshotSurviveReopen(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ctx := context.Background()
	policy, _ := db.ProductionPolicy(ctx)
	policy.Limits.BudgetMicroUSD = testBudget(1000)
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	reserved, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil || reserved.Rate == nil || *reserved.Admission.ChargedMicroUSD != 1000 {
		t.Fatal("reservation did not pin its cost", err)
	}
	db.Close() // Model a process crash before the attempt result was saved.
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gate := &usage.Gate{Repository: reopened, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	if gate.Running().Attempts != 0 {
		t.Fatal("crash charge was confused with a live semaphore")
	}
	_, _, err = gate.BeginAttempt(bounded(usage.WithProvider(usage.WithScope(ctx, "alice-station", "story", "dialogue"), "fixture", "local-test", "fake-endpoint", "")), 1)
	requireBlocked(t, err, "platform_cap")
	report, _ := reopened.ProductionReport(ctx)
	if report.Totals.Charged != 1 || report.Totals.Unresolved != 1 || report.Totals.UnknownCost != 1 {
		t.Fatalf("lost crash reservation: %+v", report)
	}
	settings, _ := reopened.PricingSettings(ctx)
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "local-test", Namespace: "fake-endpoint", InputPerMillion: "5", OutputPerMillion: "5", Source: "late fixture price"}}
	if _, err := reopened.SavePricing(ctx, settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	reserved.Outcome, reserved.Tokens = "response", &usage.Tokens{Input: 10, Output: 5}
	if err := reopened.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	events, _ := reopened.UsageEvents(ctx, admissionAt.Add(-time.Hour), "")
	if len(events) != 1 || events[0].Rate.InputPerMillion != "1" || events[0].EstimatedUSD == nil || *events[0].Admission.ChargedMicroUSD != 25 {
		t.Fatal("late rate changed the pre-dispatch snapshot")
	}
}

func TestAdmissionStationPayerIgnoresRequesterAndNestedJobRechecksRevocation(t *testing.T) {
	db, _, alice, bob := admissionFixture(t)
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	ctx := auth.WithPrincipal(context.Background(), bob.Principal)
	ctx = usage.WithScope(ctx, "alice-station", "story", "speech")
	jobCtx, done, err := gate.BeginJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	nested, nestedDone, err := gate.BeginJob(jobCtx)
	if err != nil || gate.Running().Jobs != 1 {
		t.Fatal("nested job consumed another root slot", err)
	}
	nestedDone()
	attemptCtx, release, err := gate.BeginAttempt(bounded(usage.WithProvider(nested, "fixture", "local-test", "fake-endpoint", "")), 1)
	if err != nil {
		t.Fatal(err)
	}
	reservation, _ := usage.Reservation(attemptCtx)
	release()
	if reservation.Admission.PayerID != alice.AccountID {
		t.Fatal("listener/admin request silently sponsored owner production")
	}
	if err := db.RevokeAccount(context.Background(), alice.AccountID, admissionAt); err != nil {
		t.Fatal(err)
	}
	_, _, err = gate.BeginAttempt(bounded(usage.WithProvider(nested, "fixture", "local-test", "fake-endpoint", "")), 1)
	requireBlocked(t, err, "payer_unavailable")
	_, _, err = gate.BeginAttempt(bounded(usage.WithProvider(usage.WithScope(context.Background(), "unmapped", "story", "speech"), "fixture", "local-test", "fake-endpoint", "")), 1)
	requireBlocked(t, err, "payer_unavailable")
}

func TestAdmissionPolicyVersionDoesNotRefillAndLateSettlementKeepsPeriod(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	reserved, err := db.ReserveAttempt(ctx, operation("flagship"), 1, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := db.ProductionPolicy(ctx)
	policy.Limits.BudgetMicroUSD = testBudget(1000)
	policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation("flagship"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "platform_cap")
	oldPeriod := reserved.Admission.PeriodStart
	policy.Limits.PeriodStart, policy.Limits.PeriodEnd = admissionAt.Add(time.Hour), admissionAt.Add(2*time.Hour)
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	reserved.Outcome, reserved.At = "network_error", admissionAt.Add(90*time.Minute)
	if err := db.RecordUsage(ctx, reserved); err != nil {
		t.Fatal(err)
	}
	events, _ := db.UsageEvents(ctx, admissionAt.Add(-time.Hour), "")
	report, _ := db.ProductionReport(ctx)
	if len(events) != 1 || !events[0].At.Equal(admissionAt) || !events[0].Admission.PeriodStart.Equal(oldPeriod) || report.Totals.Charged != 0 {
		t.Fatal("late response moved an old charge into the new operator window")
	}
}

func TestAdmissionProcessConcurrencyIsIndependentPerOwner(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	policy, _ := db.ProductionPolicy(context.Background())
	for i := range policy.Limits.Payers {
		policy.Limits.Payers[i].ConcurrentAttempts, policy.Limits.Payers[i].ConcurrentJobs = 1, 1
	}
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	alice := usage.WithProvider(usage.WithScope(context.Background(), "alice-station", "one", "speech"), "fixture", "local-test", "fake-endpoint", "")
	bob := usage.WithProvider(usage.WithScope(context.Background(), "bob-station", "two", "speech"), "fixture", "local-test", "fake-endpoint", "")
	aliceJob, aliceDone, err := gate.BeginJob(alice)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = gate.BeginJob(alice)
	requireBlocked(t, err, "generation_busy")
	bobJob, bobDone, err := gate.BeginJob(bob)
	if err != nil || gate.Running().Jobs != 2 {
		t.Fatal("one owner consumed another owner's job slots", err)
	}
	_, aliceAttemptDone, err := gate.BeginAttempt(bounded(aliceJob), 1)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = gate.BeginAttempt(bounded(aliceJob), 1)
	requireBlocked(t, err, "generation_busy")
	_, bobAttemptDone, err := gate.BeginAttempt(bounded(bobJob), 1)
	if err != nil || gate.Running().Attempts != 2 {
		t.Fatal("one owner consumed another owner's attempt slots", err)
	}
	aliceAttemptDone()
	bobAttemptDone()
	aliceDone()
	bobDone()
	if running := gate.Running(); running.Attempts != 0 || running.Jobs != 0 {
		t.Fatal("finished owner jobs retained process slots")
	}
}

func TestSponsorAdmissionPlatformCapacityAndAuthority(t *testing.T) {
	db, _, alice, admin := admissionFixture(t)
	ctx := auth.WithPrincipal(context.Background(), admin.Principal)
	ctx = usage.WithProvider(usage.WithScope(ctx, "", "sponsor-one", "sponsor_spot"), "fixture", "local-test", "fake-endpoint", "")
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range policy.Limits.Payers {
		if policy.Limits.Payers[i].PayerID == "platform" {
			policy.Limits.Payers[i].ConcurrentJobs, policy.Limits.Payers[i].ConcurrentAttempts = 1, 1
		}
	}
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	job, releaseJob, err := gate.BeginJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseJob()
	// Sponsor jobs share the same platform slots as system stations.
	_, _, err = gate.BeginJob(usage.WithScope(context.Background(), "flagship", "story", "story_audio"))
	requireBlocked(t, err, "generation_busy")
	attempt, releaseAttempt, err := gate.BeginAttempt(bounded(job), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseAttempt()
	reserved, ok := usage.Reservation(attempt)
	if !ok || reserved.StationID != "" || reserved.Admission.PayerID != "platform" || *reserved.Admission.ReservedMicroUSD != 1000 {
		t.Fatal("sponsor reservation did not use platform funding", reserved)
	}
	_, _, err = gate.BeginAttempt(bounded(job), 1)
	requireBlocked(t, err, "generation_busy")
	releaseAttempt()
	for _, invalid := range []context.Context{
		usage.WithScope(auth.WithPrincipal(ctx, alice.Principal), "", "sponsor-one", "sponsor_spot"),
		usage.WithScope(context.Background(), "", "sponsor-one", "sponsor_spot"),
		usage.WithScope(ctx, "", "sponsor-one", "story_audio"),
		usage.WithScope(ctx, "", "", "sponsor_spot"),
	} {
		_, _, err := gate.BeginAttempt(bounded(usage.WithProvider(invalid, "fixture", "local-test", "fake-endpoint", "")), 1)
		requireBlocked(t, err, "payer_unavailable")
	}
	if err := db.RevokeAccount(context.Background(), admin.AccountID, admissionAt); err != nil {
		t.Fatal(err)
	}
	_, _, err = gate.BeginAttempt(bounded(job), 2)
	requireBlocked(t, err, "payer_unavailable")
}

func TestSponsorAdmissionUsesSharedWeeklyPool(t *testing.T) {
	db, _, _, admin := admissionFixture(t)
	weeklyPolicy(t, db, 0, 1000)
	ctx := auth.WithPrincipal(context.Background(), admin.Principal)
	operation := operation("")
	operation.ResourceID, operation.Stage = "sponsor-weekly", "sponsor_spot"
	first, err := db.ReserveAttempt(ctx, operation, 1, admissionAt, true, usage.Running{})
	if err != nil || first.Admission.PayerID != "platform" || *first.Admission.ReservedMicroUSD != 1000 {
		t.Fatal("stationless sponsor did not use Shared funding", first, err)
	}
	_, err = db.ReserveAttempt(ctx, operation, 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "shared_budget_exhausted")
}

func TestAdmissionUpgradePreservesUnattributedLegacyUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec("CREATE TABLE usage_events(id INTEGER PRIMARY KEY AUTOINCREMENT,at TEXT NOT NULL,station_id TEXT NOT NULL,data TEXT NOT NULL)")
	if err != nil {
		t.Fatal(err)
	}
	before := usage.Event{Operation: operation("old-unmapped-station"), At: admissionAt, Attempt: 1, Outcome: "network_error"}
	raw, _ := json.Marshal(before)
	_, err = legacy.Exec("INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", admissionAt.Format("2006-01-02T15:04:05.000000000Z07:00"), before.StationID, string(raw))
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	events, err := db.UsageEvents(context.Background(), time.Time{}, "")
	if err != nil || len(events) != 1 || events[0].StationID != before.StationID || events[0].Admission != nil || events[0].Tokens != nil || events[0].EstimatedUSD != nil || !events[0].At.Equal(before.At) {
		t.Fatalf("migration reassigned or rewrote unknown history: %+v %v", events, err)
	}
	if summary := usage.Summarize(events); summary.Total.UnadmittedRequests != 1 || summary.Total.AdmissionCharges != 0 || summary.Total.UnknownUsage != 1 {
		t.Fatal("legacy usage was represented as controlled or zero-priced")
	}
}

func testBudget(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }

func bounded(ctx context.Context) context.Context {
	return usage.WithRequestEstimate(ctx, usage.Tokens{Input: 100, Output: 300})
}
