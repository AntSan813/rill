package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func ownedPlanAdmission(t *testing.T, db *store.Store, base plans.Tier) auth.Account {
	t.Helper()
	ctx := context.Background()
	owner := auth.Account{Principal: auth.Principal{AccountID: "plan-owner", ListenerID: "plan-listener", Handle: "plan-owner", Role: "listener"}, CreatedAt: admissionAt, Active: true, BaseTier: base}
	if err := db.CreateAccount(ctx, owner); err != nil {
		t.Fatal(err)
	}
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "plan-station", owner.ListenerID, "private"
	if _, err := db.CreateChannel(ctx, station); err != nil {
		t.Fatal(err)
	}
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Limits.Payers = append(policy.Limits.Payers, usage.PayerAllowance{PayerID: owner.AccountID, BudgetMicroUSD: testBudget(10000000), ConcurrentAttempts: 2, ConcurrentJobs: 2})
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestPlanAdmissionExpiresBeforeRetryAndDoesNotUseAdministratorRequesterTier(t *testing.T) {
	db, _, _, admin := admissionFixture(t)
	owner := ownedPlanAdmission(t, db, plans.Free)
	ctx := auth.WithPrincipal(context.Background(), admin.Principal)
	ctx = usage.WithProvider(usage.WithScope(ctx, "plan-station", "script", "dialogue"), "fixture", "local-test", "fake-endpoint", "")
	clock := admissionAt
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return clock }}
	_, _, err := gate.BeginJob(ctx)
	requireBlocked(t, err, "plan_required")
	_, err = db.ReserveAttempt(ctx, operation("plan-station"), 1, clock, true, usage.Running{})
	requireBlocked(t, err, "plan_required")
	grant, err := db.ChangeAccountGrant(context.Background(), admin.AccountID, owner.AccountID, "assign", 0, plans.Studio, time.Minute, "plan-gift", clock)
	if err != nil {
		t.Fatal(err)
	}
	job, releaseJob, err := gate.BeginJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseJob()
	first, release, err := gate.BeginAttempt(bounded(job), 1)
	if err != nil {
		t.Fatal(err)
	}
	reservation, ok := usage.Reservation(first)
	release()
	if !ok || reservation.Admission.PayerID != owner.AccountID {
		t.Fatal("administrator requester sponsored another owner's work")
	}
	clock = grant.ExpiresAt
	nested, nestedRelease, err := gate.BeginJob(job)
	if err != nil {
		t.Fatal(err)
	}
	nestedRelease()
	_, _, err = gate.BeginAttempt(bounded(nested), 2)
	requireBlocked(t, err, "plan_required")
	_, _, err = gate.BeginJob(ctx)
	requireBlocked(t, err, "plan_required")
	report, err := db.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 1 || report.Totals.Unresolved != 1 {
		t.Fatal("expired attempts charged or discarded earlier reservations", report, err)
	}
	// The platform catalog remains consumable independently of the caller's
	// effective plan and another owner's expired complimentary grant.
	if _, err := db.ReserveAttempt(context.Background(), operation("flagship"), 1, clock, true, usage.Running{}); err != nil {
		t.Fatal("expired owner blocked platform catalog consumption", err)
	}
	access, err := db.ListenerAccountAccess(context.Background(), owner.ListenerID, clock)
	if err != nil || access.EffectiveTier != plans.Free || access.GrantActive || !access.Allows(plans.ReadStories) {
		t.Fatal("expiry removed account read access", access, err)
	}
	if _, err := db.ChangeAccountGrant(context.Background(), admin.AccountID, owner.AccountID, "assign", grant.Revision, plans.Creator, time.Minute, "replacement-gift", clock); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveAttempt(context.Background(), operation("plan-station"), 3, clock, true, usage.Running{}); err != nil {
		t.Fatal("Creator grant did not restore bounded production", err)
	}
}

func TestPlanAdmissionUnknownBaseFailsClosedAndLocalGateKeepsPrototypeBehavior(t *testing.T) {
	for _, test := range []struct {
		name    string
		base    plans.Tier
		invited bool
		denied  bool
	}{
		{"unknown invited", "unknown", true, true},
		{"local explicit Free account", plans.Free, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, _, _, _ := admissionFixture(t)
			ownedPlanAdmission(t, db, test.base)
			_, err := db.ReserveAttempt(context.Background(), operation("plan-station"), 1, admissionAt, test.invited, usage.Running{})
			if (err != nil) != test.denied {
				t.Fatal("unexpected admission result", err)
			}
			events, err := db.UsageEvents(context.Background(), admissionAt.Add(-time.Hour), "plan-station")
			if err != nil || test.denied && len(events) != 0 || !test.denied && len(events) != 1 {
				t.Fatal("fail-closed reservation changed usage history", events, err)
			}
		})
	}
}
