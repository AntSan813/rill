package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestCapacityAcrossProcessesAtomicallyCapsJobsAndAttempts(t *testing.T) {
	for _, test := range []struct {
		name     string
		job      bool
		payerCap bool
	}{
		{"global jobs", true, false},
		{"payer jobs", true, true},
		{"global attempts", false, false},
		{"payer attempts", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			first, path, _, _ := admissionFixture(t)
			second, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			policy, err := first.ProductionPolicy(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if test.payerCap {
				for i := range policy.Limits.Payers {
					policy.Limits.Payers[i].ConcurrentJobs = 1
					policy.Limits.Payers[i].ConcurrentAttempts = 1
				}
			} else {
				policy.Limits.ConcurrentJobs = 1
				policy.Limits.ConcurrentAttempts = 1
			}
			if _, err := first.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			gates := []*usage.Gate{
				{Repository: first, RequireAccount: true, Now: func() time.Time { return admissionAt }},
				{Repository: second, RequireAccount: true, Now: func() time.Time { return admissionAt }},
			}
			stations := []string{"alice-station", "bob-station"}
			if test.payerCap {
				stations[1] = "alice-station"
			}
			type result struct {
				release func()
				err     error
			}
			results := make(chan result, 2)
			start := make(chan struct{})
			var group sync.WaitGroup
			for i, gate := range gates {
				group.Add(1)
				go func(i int, gate *usage.Gate) {
					defer group.Done()
					<-start
					ctx := bounded(usage.WithProvider(usage.WithScope(context.Background(), stations[i], "same-work", "dialogue"), "fixture", "local-test", "fake-endpoint", ""))
					var release func()
					var err error
					if test.job {
						_, release, err = gate.BeginJob(ctx)
					} else {
						_, release, err = gate.BeginAttempt(ctx, 1)
					}
					results <- result{release, err}
				}(i, gate)
			}
			close(start)
			group.Wait()
			close(results)
			admitted := 0
			var releases []func()
			for result := range results {
				if result.err == nil {
					admitted++
					releases = append(releases, result.release)
				} else {
					requireBlocked(t, result.err, "generation_busy")
				}
			}
			defer func() {
				for _, release := range releases {
					release()
				}
			}()
			if admitted != 1 {
				t.Fatalf("two independent processes admitted %d concurrent jobs/attempts at a one-slot cap", admitted)
			}
			for _, gate := range gates {
				running := gate.Running()
				if test.job && running.Jobs != 1 || !test.job && running.Attempts != 1 {
					t.Fatalf("a process cannot see shared slots: %+v", running)
				}
			}
			releases[0]()
			ctx := bounded(usage.WithProvider(usage.WithScope(context.Background(), "alice-station", "next", "dialogue"), "fixture", "local-test", "fake-endpoint", ""))
			var release func()
			if test.job {
				_, release, err = gates[1].BeginJob(ctx)
			} else {
				_, release, err = gates[1].BeginAttempt(ctx, 1)
			}
			if err != nil {
				t.Fatalf("explicit release did not free capacity: %v", err)
			}
			release()
		})
	}
}

func TestCapacityExpiryFreesSlotsButRetainsUncertainDollarCharges(t *testing.T) {
	first, path, _, _ := admissionFixture(t)
	second, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	policy, _ := first.ProductionPolicy(context.Background())
	policy.Limits.ConcurrentAttempts = 1
	policy.Limits.BudgetMicroUSD = testBudget(1000)
	if _, err := first.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: first, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	ctx := bounded(usage.WithProvider(usage.WithScope(context.Background(), "alice-station", "uncertain", "dialogue"), "fixture", "local-test", "fake-endpoint", ""))
	_, release, err := gate.BeginAttempt(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The owner died without releasing its capacity or settling its attempt.
	at := admissionAt.Add(usage.CapacityLifetime + time.Nanosecond)
	successor := &usage.Gate{Repository: second, RequireAccount: true, Now: func() time.Time { return at }}
	if running := successor.Running(); running.Attempts != 0 {
		t.Fatalf("crashed process retained capacity past expiry: %+v", running)
	}
	_, _, err = successor.BeginAttempt(ctx, 1)
	requireBlocked(t, err, "platform_cap")
	policy, _ = second.ProductionPolicy(context.Background())
	policy.Limits.BudgetMicroUSD = testBudget(2000)
	if _, err := second.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	_, finish, err := successor.BeginAttempt(ctx, 1)
	if err != nil {
		t.Fatalf("expired capacity did not allow a newly funded attempt: %v", err)
	}
	finish()
	report, err := second.ProductionReportAt(context.Background(), at)
	if err != nil || report.Totals.Charged != 2 || report.Totals.Unresolved != 2 || report.Totals.ChargedMicroUSD != 2000 {
		t.Fatalf("capacity recovery released or changed uncertain charges: %+v, %v", report.Totals, err)
	}
}

func TestCapacityRenewalCannotResurrectExpiredOrReleasedJob(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := usage.WithScope(context.Background(), "alice-station", "creator-operation", "creator_dialogue")
	lease := usage.CapacityLease{ID: "crashed-job", OwnerID: "old-process", ExpiresAt: admissionAt.Add(usage.CapacityLifetime)}
	if _, err := db.ReserveJob(ctx, "alice-station", admissionAt, true, lease); err != nil {
		t.Fatal(err)
	}
	at := admissionAt.Add(time.Second)
	if renewed, err := db.RenewCapacity(context.Background(), lease, at, at.Add(usage.CapacityLifetime)); err != nil || !renewed {
		t.Fatal("live job could not renew", renewed, err)
	}
	at = at.Add(usage.CapacityLifetime)
	if renewed, err := db.RenewCapacity(context.Background(), lease, at, at.Add(usage.CapacityLifetime)); err != nil || renewed {
		t.Fatal("expired capacity was resurrected", renewed, err)
	}
	if err := db.ReleaseCapacity(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if renewed, err := db.RenewCapacity(context.Background(), lease, admissionAt, admissionAt.Add(usage.CapacityLifetime)); err != nil || renewed {
		t.Fatal("released capacity was resurrected", renewed, err)
	}
}
