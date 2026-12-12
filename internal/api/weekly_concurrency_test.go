package api_test

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func TestWeeklyConcurrencyOperatorSaves(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	initial, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	limits := usage.ProductionLimits{ConcurrentAttempts: 3, ConcurrentJobs: 3, Payers: []usage.PayerAllowance{{PayerID: "platform", ConcurrentAttempts: 2, ConcurrentJobs: 2}}}
	operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": initial.Version, "limits": limits}, 400)
	weekly := usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 100_000, SharedMicroUSD: 100_000}
	operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": initial.Version, "limits": limits, "weekly": weekly}, 200)
	current, err := s.Store.ProductionPolicy(ctx)
	if err != nil || current.Limits.ConcurrentAttempts != 3 || current.Limits.ConcurrentJobs != 3 || len(current.Limits.Payers) != 1 || current.Limits.Payers[0].ConcurrentAttempts != 2 || current.Limits.Payers[0].ConcurrentJobs != 2 {
		t.Fatalf("weekly activation discarded operator concurrency: %+v %v", current, err)
	}
	stationLimitsHash := domain.JSONHash(current.Weekly.Stations)
	start, end := current.Window(now)
	limits.ConcurrentAttempts, limits.ConcurrentJobs = 4, 4
	limits.Payers[0].ConcurrentAttempts, limits.Payers[0].ConcurrentJobs = 3, 3
	operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": current.Version, "limits": limits}, 200)
	current, err = s.Store.ProductionPolicy(ctx)
	updatedStart, updatedEnd := current.Window(now)
	if err != nil || current.Limits.ConcurrentAttempts != 4 || current.Limits.ConcurrentJobs != 4 || current.Limits.Payers[0].ConcurrentAttempts != 3 || current.Limits.Payers[0].ConcurrentJobs != 3 || current.Weekly.DefaultStationMicroUSD != weekly.DefaultStationMicroUSD || current.Weekly.SharedMicroUSD != weekly.SharedMicroUSD || domain.JSONHash(current.Weekly.Stations) != stationLimitsHash || !updatedStart.Equal(start) || !updatedEnd.Equal(end) {
		t.Fatalf("weekly update discarded concurrency or changed weekly limits: %+v %v", current, err)
	}
	before := domain.JSONHash(current)
	limits.Payers[0].ConcurrentJobs = 0
	operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": current.Version, "limits": limits}, 400)
	unchanged, err := s.Store.ProductionPolicy(ctx)
	if err != nil || domain.JSONHash(unchanged) != before {
		t.Fatalf("invalid operator concurrency changed policy: %+v %v", unchanged, err)
	}
	report, err := s.Store.ProductionReportAt(ctx, now)
	if err != nil || report.Totals.Charged != 0 {
		t.Fatalf("concurrency saves dispatched production: %+v %v", report, err)
	}
}
