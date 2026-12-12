package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestScopedBudgetsPreserveReservationsAndFundingEdits(t *testing.T) {
	db, _, alice, _ := admissionFixture(t)
	ctx := context.Background()
	before, _ := db.Channel(ctx, "alice-station")
	first, err := db.ReserveAttempt(ctx, operation(before.ID), 1, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := db.ProductionPolicy(ctx)
	policy, err = db.SaveOwnerProductionBudget(ctx, alice.ListenerID, true, policy.Version, testBudget(1500))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation(before.ID), 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "owner_budget_exhausted")
	_, err = db.SaveOwnerProductionBudget(ctx, alice.ListenerID, true, policy.Version-1, nil)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale cap cleared restriction", err)
	}
	policy, err = db.SaveStationProductionBudget(ctx, before.ID, alice.ListenerID, true, false, policy.Version, testBudget(1700))
	if err != nil {
		t.Fatal(err)
	}
	// An old operator JSON supplies funding/Stop and no restriction fields.
	oldInput := usage.ProductionPolicy{Stopped: true, Limits: policy.Limits}
	policy, err = db.SaveProductionPolicy(ctx, oldInput, policy.Version)
	if err != nil || *policy.OwnerCap(alice.AccountID) != 1500 || *policy.StationCap(before.ID) != 1700 {
		t.Fatal("administrator save erased restrictions", policy, err)
	}
	policy.Stopped = false
	policy, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	// Clearing the owner restriction is a negative control: the station cap now denies.
	policy, err = db.SaveOwnerProductionBudget(ctx, alice.ListenerID, true, policy.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation(before.ID), 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "station_budget_exhausted")
	policy, err = db.SaveStationProductionBudget(ctx, before.ID, alice.ListenerID, true, false, policy.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.ReserveAttempt(ctx, operation(before.ID), 2, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal("cleared caps did not inherit assigned funding", err)
	}
	state, _ := db.AdmissionState(ctx, before.ID, admissionAt, true)
	if state.PayerUsed != 2000 || state.StationUsed != 2000 || state.GlobalUsed != 2000 {
		t.Fatal("cap edits refilled consumed costs", state)
	}
	first.Outcome, first.At = "canceled", admissionAt.Add(2*time.Hour)
	if err := db.RecordUsage(ctx, first); err != nil {
		t.Fatal(err)
	}
	events, _ := db.UsageEvents(ctx, time.Time{}, before.ID)
	if len(events) != 2 || second.ID == first.ID || *events[1].Admission.ChargedMicroUSD != 1000 || !events[1].At.Equal(admissionAt) {
		t.Fatal("lost original canceled reservation", events)
	}
	after, _ := db.Channel(ctx, before.ID)
	if after.SettingsVersion != before.SettingsVersion || domain.JSONHash(after) != domain.JSONHash(before) {
		t.Fatal("budget changed cast/station settings")
	}
}

func TestBudgetConcurrentReservationsShareOwnerAndStationCaps(t *testing.T) {
	for _, scope := range []string{"owner", "station"} {
		t.Run(scope, func(t *testing.T) {
			db, _, alice, _ := admissionFixture(t)
			ctx := context.Background()
			channel := domain.DefaultChannel()
			channel.ID, channel.OwnerID = "second-alice", alice.ListenerID
			if _, err := db.EnsureChannel(ctx, channel); err != nil {
				t.Fatal(err)
			}
			policy, _ := db.ProductionPolicy(ctx)
			var err error
			if scope == "owner" {
				_, err = db.SaveOwnerProductionBudget(ctx, alice.ListenerID, true, policy.Version, testBudget(3000))
			} else {
				_, err = db.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, testBudget(3000))
			}
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			results := make(chan error, 24)
			for i := range 24 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					station := "alice-station"
					if scope == "owner" && i%2 == 1 {
						station = "second-alice"
					}
					_, err := db.ReserveAttempt(ctx, operation(station), 1, admissionAt, true, usage.Running{})
					results <- err
				}(i)
			}
			wg.Wait()
			close(results)
			admitted := 0
			for err := range results {
				if err == nil {
					admitted++
					continue
				}
				code := "owner_budget_exhausted"
				if scope == "station" {
					code = "station_budget_exhausted"
				}
				requireBlocked(t, err, code)
			}
			if admitted != 3 {
				t.Fatalf("admitted %d calls beyond cap", admitted)
			}
			// An independent owner is not restricted by Alice's cap.
			if _, err := db.ReserveAttempt(ctx, operation("bob-station"), 1, admissionAt, true, usage.Running{}); err != nil {
				t.Fatal("restriction crossed owners", err)
			}
		})
	}
}

func TestStationBudgetRetainsPinnedHistoryAcrossOwnershipAndRestart(t *testing.T) {
	db, path, alice, bob := admissionFixture(t)
	ctx := context.Background()
	first, err := db.ReserveAttempt(ctx, operation("alice-station"), 1, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := db.ProductionPolicy(ctx)
	policy, err = db.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, testBudget(2000))
	if err != nil {
		t.Fatal(err)
	}
	channel, _ := db.Channel(ctx, "alice-station")
	channel.OwnerID = bob.ListenerID
	if _, err := db.SaveChannel(ctx, channel, channel.SettingsVersion); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	second, err := reopened.ReserveAttempt(ctx, operation("alice-station"), 2, admissionAt, true, usage.Running{})
	if err != nil {
		t.Fatal("exact remaining fit denied", err)
	}
	if first.Admission.PayerID != alice.AccountID || second.Admission.PayerID != bob.AccountID {
		t.Fatal("ownership change reassigned original costs")
	}
	_, err = reopened.ReserveAttempt(ctx, operation("alice-station"), 3, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "station_budget_exhausted")
	state, err := reopened.AdmissionState(ctx, "alice-station", admissionAt, true)
	if err != nil || state.StationUsed != 2000 || state.PayerUsed != 1000 || state.GlobalUsed != 2000 {
		t.Fatal("station/payer history conflated", state, err)
	}
	_, err = reopened.SaveStationProductionBudget(ctx, "alice-station", alice.ListenerID, true, false, policy.Version, nil)
	if !errors.Is(err, store.ErrProductionBudgetAccess) {
		t.Fatal("former owner changed station restriction", err)
	}
}

func TestBudgetEditsAllowExpiredGrantButRecheckActiveAccountAndPrivacy(t *testing.T) {
	db, _, alice, admin := admissionFixture(t)
	ctx := context.Background()
	expired := ownedPlanAdmission(t, db, plans.Free)
	policy, _ := db.ProductionPolicy(ctx)
	policy, err := db.SaveOwnerProductionBudget(ctx, expired.ListenerID, true, policy.Version, testBudget(0))
	if err != nil {
		t.Fatal("lack of production grant prevented restriction", err)
	}
	policy, err = db.SaveStationProductionBudget(ctx, "plan-station", expired.ListenerID, true, false, policy.Version, testBudget(0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation("plan-station"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "plan_required")
	// Administrator authority cannot reveal/edit another owner's private station.
	_, err = db.SaveStationProductionBudget(ctx, "plan-station", admin.ListenerID, true, true, policy.Version, nil)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatal("administrator crossed private station boundary", err)
	}
	spoof := auth.WithPrincipal(ctx, admin.Principal)
	if _, err := db.SaveOwnerProductionBudget(spoof, alice.ListenerID, true, policy.Version, testBudget(0)); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("principal changed another account's own cap", err)
	}
	if err := db.RevokeAccount(ctx, expired.AccountID, admissionAt); err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveOwnerProductionBudget(ctx, expired.ListenerID, true, policy.Version, nil)
	requireBlocked(t, err, "payer_unavailable")
}
