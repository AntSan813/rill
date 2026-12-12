package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func freshWeeklyConcurrencyStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "concurrency.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID = "flagship", "system"
	if _, err := db.EnsureChannel(context.Background(), channel); err != nil {
		t.Fatal(err)
	}
	settings, err := db.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "local-test", Namespace: "fake-endpoint", InputPerMillion: "1", OutputPerMillion: "3", Source: "fixture"}}
	if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestWeeklyConcurrencySaveUpdatesAdmission(t *testing.T) {
	for _, mode := range []string{"fresh activation", "legacy activation", "existing weekly"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			var db *store.Store
			if mode == "fresh activation" {
				db = freshWeeklyConcurrencyStore(t)
			} else {
				db, _, _, _ = admissionFixture(t)
			}
			if mode == "existing weekly" {
				weeklyPolicy(t, db, 100_000, 100_000)
			}
			before, err := db.ProductionPolicy(ctx)
			if err != nil {
				t.Fatal(err)
			}
			expected := &usage.ProductionLimits{}
			if before.Limits != nil {
				raw, _ := json.Marshal(before.Limits)
				if err := json.Unmarshal(raw, expected); err != nil {
					t.Fatal(err)
				}
			}
			expected.ConcurrentAttempts, expected.ConcurrentJobs = 4, 4
			foundPlatform := false
			for i := range expected.Payers {
				if expected.Payers[i].PayerID == "platform" {
					expected.Payers[i].ConcurrentAttempts, expected.Payers[i].ConcurrentJobs = 3, 3
					foundPlatform = true
				}
			}
			if !foundPlatform {
				expected.Payers = append(expected.Payers, usage.PayerAllowance{PayerID: "platform", ConcurrentAttempts: 3, ConcurrentJobs: 3})
			}
			expected.Payers = append(expected.Payers, usage.PayerAllowance{PayerID: "new-payer", ConcurrentAttempts: 2, ConcurrentJobs: 2})

			// Monetary fields are obsolete in weekly mode, even in old operator payloads.
			input := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: admissionAt.Add(24 * time.Hour), PeriodEnd: admissionAt, BudgetMicroUSD: testBudget(-1), Attempts: 88, ConcurrentAttempts: 4, ConcurrentJobs: 4, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(-1), Attempts: 99, ConcurrentAttempts: 3, ConcurrentJobs: 3}, {PayerID: "new-payer", BudgetMicroUSD: testBudget(9000), ConcurrentAttempts: 2, ConcurrentJobs: 2}}}}
			if before.Weekly == nil {
				input.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 100_000, SharedMicroUSD: 100_000, Stations: []usage.WeeklyStationLimit{{StationID: "flagship", AdminMicroUSD: 100_000}}}
			}
			saved, err := db.SaveProductionPolicy(ctx, input, before.Version)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(saved.Limits, expected) {
				t.Fatalf("save lost concurrency or changed legacy financial fields: got %+v; want %+v", saved.Limits, expected)
			}
			persisted, err := db.ProductionPolicy(ctx)
			if err != nil || !reflect.DeepEqual(persisted.Limits, expected) {
				t.Fatalf("concurrency did not persist: %+v %v", persisted, err)
			}
			state, err := db.AdmissionState(ctx, "flagship", admissionAt, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range []bool{false, true} {
				if err := usage.CheckAdmission(state, usage.Running{Attempts: 3, Jobs: 3, PayerAttempts: map[string]int{"platform": 2}, PayerJobs: map[string]int{"platform": 2}}, job, admissionAt); err != nil {
					t.Fatalf("saved slots did not admit job=%t: %v", job, err)
				}
				requireBlocked(t, usage.CheckAdmission(state, usage.Running{Attempts: 4, Jobs: 4}, job, admissionAt), "generation_busy")
				requireBlocked(t, usage.CheckAdmission(state, usage.Running{PayerAttempts: map[string]int{"platform": 3}, PayerJobs: map[string]int{"platform": 3}}, job, admissionAt), "generation_busy")
				newPayer := state
				newPayer.PayerID = "new-payer"
				requireBlocked(t, usage.CheckAdmission(newPayer, usage.Running{PayerAttempts: map[string]int{"new-payer": 2}, PayerJobs: map[string]int{"new-payer": 2}}, job, admissionAt), "generation_busy")
			}

			gate := &usage.Gate{Repository: db, Now: func() time.Time { return admissionAt }}
			background := usage.WithBackground(usage.WithScope(ctx, "flagship", "top-story", "dialogue"))
			background, releaseJob, err := gate.BeginJob(background)
			if err != nil {
				t.Fatal("saved concurrency still deferred ahead-of-time preparation", err)
			}
			defer releaseJob()
			_, releaseAttempt, err := gate.BeginAttempt(bounded(usage.WithProvider(background, "fixture", "local-test", "fake-endpoint", "dialogue")), 1)
			if err != nil {
				t.Fatal("saved concurrency still deferred an ahead-of-time attempt", err)
			}
			defer releaseAttempt()

			stopped, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Stopped: true}, saved.Version)
			if err != nil || !reflect.DeepEqual(stopped.Limits, expected) {
				t.Fatalf("omitting limits changed saved concurrency: %+v %v", stopped, err)
			}
		})
	}
}

func TestWeeklyConcurrencyRejectsInvalidSaveAtomically(t *testing.T) {
	for _, mode := range []string{"activation", "existing weekly"} {
		t.Run(mode, func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				change func(*usage.ProductionLimits)
			}{
				{"zero process attempts", func(l *usage.ProductionLimits) { l.ConcurrentAttempts = 0 }},
				{"negative process jobs", func(l *usage.ProductionLimits) { l.ConcurrentJobs = -1 }},
				{"negative payer attempts", func(l *usage.ProductionLimits) { l.Payers[0].ConcurrentAttempts = -1 }},
				{"zero payer jobs", func(l *usage.ProductionLimits) { l.Payers[0].ConcurrentJobs = 0 }},
				{"duplicate payer", func(l *usage.ProductionLimits) { l.Payers = append(l.Payers, l.Payers[0]) }},
				{"empty payer", func(l *usage.ProductionLimits) { l.Payers[0].PayerID = "" }},
				{"padded payer", func(l *usage.ProductionLimits) { l.Payers[0].PayerID = " platform" }},
				{"long payer", func(l *usage.ProductionLimits) { l.Payers[0].PayerID = strings.Repeat("x", 161) }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db := freshWeeklyConcurrencyStore(t)
					if mode == "existing weekly" {
						weeklyPolicy(t, db, 100_000, 100_000)
					}
					ctx := context.Background()
					before, err := db.ProductionPolicy(ctx)
					if err != nil {
						t.Fatal(err)
					}
					beforeRaw, _ := json.Marshal(before)
					input := usage.ProductionPolicy{Stopped: !before.Stopped, Weekly: &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 900_000, SharedMicroUSD: 900_000}, Limits: &usage.ProductionLimits{ConcurrentAttempts: 4, ConcurrentJobs: 4, Payers: []usage.PayerAllowance{{PayerID: "platform", ConcurrentAttempts: 3, ConcurrentJobs: 3}}}}
					tc.change(input.Limits)
					if _, err := db.SaveProductionPolicy(ctx, input, before.Version); !errors.Is(err, store.ErrInvalidProductionBudget) {
						t.Fatalf("invalid concurrency was not rejected: %v", err)
					}
					persisted, err := db.ProductionPolicy(ctx)
					persistedRaw, _ := json.Marshal(persisted)
					if err != nil || string(persistedRaw) != string(beforeRaw) {
						t.Fatalf("rejected concurrency changed Stop, weekly limits or policy version: %+v %v", persisted, err)
					}
				})
			}
		})
	}
}
