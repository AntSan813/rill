package usage_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func budgetAmount(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }

func TestNestedBudgetAdmission(t *testing.T) {
	at := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name                               string
		global, allocation                 int64
		owner, station                     *usage.MicroUSD
		globalUsed, payerUsed, stationUsed usage.MicroUSD
		reservation                        usage.MicroUSD
		code                               string
	}{
		{"inherit", 9000, 8000, nil, nil, 0, 0, 0, 1000, ""},
		{"exact owner fit", 9000, 8000, budgetAmount(2000), nil, 1000, 1000, 0, 1000, ""},
		{"owner over", 9000, 8000, budgetAmount(1999), nil, 1000, 1000, 0, 1000, "owner_budget_exhausted"},
		{"station exact fit", 9000, 8000, budgetAmount(8000), budgetAmount(2000), 1000, 1000, 1000, 1000, ""},
		{"station over", 9000, 8000, budgetAmount(8000), budgetAmount(1999), 1000, 1000, 1000, 1000, "station_budget_exhausted"},
		{"zero owner", 9000, 8000, budgetAmount(0), nil, 0, 0, 0, 0, "owner_budget_exhausted"},
		{"zero station", 9000, 8000, nil, budgetAmount(0), 0, 0, 0, 0, "station_budget_exhausted"},
		{"global ceiling", 1000, 8000, budgetAmount(9000), budgetAmount(9000), 1, 1, 1, 1000, "platform_cap"},
		{"assigned ceiling", 9000, 1000, budgetAmount(9000), budgetAmount(9000), 1, 1, 1, 1000, "allowance_exhausted"},
		{"prior station payer retained", 9000, 8000, nil, budgetAmount(1000), 1500, 0, 1500, 1, "station_budget_exhausted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			policy := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: budgetAmount(test.global), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "owner", BudgetMicroUSD: budgetAmount(test.allocation), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}}
			if test.owner != nil {
				policy.OwnerCaps = []usage.OwnerBudgetCap{{PayerID: "owner", BudgetMicroUSD: test.owner}}
			}
			if test.station != nil {
				policy.StationCaps = []usage.StationBudgetCap{{StationID: "station", BudgetMicroUSD: test.station}}
			}
			state := usage.AdmissionState{Policy: policy, PayerID: "owner", StationID: "station", GlobalUsed: test.globalUsed, PayerUsed: test.payerUsed, StationUsed: test.stationUsed, Reservation: test.reservation}
			err := usage.CheckAdmission(state, usage.Running{}, false, at)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if blocked, ok := usage.Blocked(err); !ok || blocked.Code != test.code {
				t.Fatalf("want %s, got %v", test.code, err)
			}
		})
	}
}

func TestMalformedRestrictionsFailClosed(t *testing.T) {
	for _, policy := range []usage.ProductionPolicy{
		{OwnerCaps: []usage.OwnerBudgetCap{{PayerID: "owner", BudgetMicroUSD: nil}}},
		{OwnerCaps: []usage.OwnerBudgetCap{{PayerID: "owner", BudgetMicroUSD: budgetAmount(-1)}}},
		{OwnerCaps: []usage.OwnerBudgetCap{{PayerID: "owner", BudgetMicroUSD: budgetAmount(1)}, {PayerID: "owner", BudgetMicroUSD: budgetAmount(2)}}},
		{StationCaps: []usage.StationBudgetCap{{StationID: "station", BudgetMicroUSD: budgetAmount(int64(usage.MaxMicroUSD) + 1)}}},
		{StationCaps: []usage.StationBudgetCap{{StationID: " station ", BudgetMicroUSD: budgetAmount(0)}}},
	} {
		if policy.RestrictionsValid() {
			t.Fatal("accepted malformed restrictions", policy)
		}
	}
}
