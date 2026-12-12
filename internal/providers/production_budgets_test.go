package providers

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

func TestProductionBudgetChangesFenceTransportRetry(t *testing.T) {
	for _, scope := range []string{"owner", "station"} {
		t.Run(scope, func(t *testing.T) {
			var calls, phase atomic.Int32
			client, db, gate, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				status := http.StatusOK
				if phase.Add(1) == 1 {
					status = http.StatusServiceUnavailable
				}
				// A complete error response can still report billable usage.
				return fixtureResponse(request, status, `{"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`), nil
			})
			account := auth.Account{Principal: auth.Principal{AccountID: "retry-budget-owner", ListenerID: "retry-budget-listener", Handle: "retry-owner", Role: "listener"}, CreatedAt: gate.Now(), Active: true, BaseTier: plans.Creator}
			if err := db.CreateAccount(context.Background(), account); err != nil {
				t.Fatal(err)
			}
			station := domain.DefaultChannel()
			station.ID, station.OwnerID = "retry-budget-station", account.ListenerID
			if _, err := db.EnsureChannel(context.Background(), station); err != nil {
				t.Fatal(err)
			}
			policy, _ := db.ProductionPolicy(context.Background())
			policy.Limits.Payers = append(policy.Limits.Payers, usage.PayerAllowance{PayerID: account.AccountID, BudgetMicroUSD: testBudget(2_000_000), ConcurrentAttempts: 1, ConcurrentJobs: 1})
			if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			ctx = usage.WithScope(ctx, station.ID, "retry-budget-story", "dialogue")
			saveCap := func(budget *usage.MicroUSD) error {
				policy, err := db.ProductionPolicy(context.Background())
				if err != nil {
					return err
				}
				if scope == "owner" {
					_, err = db.SaveOwnerProductionBudget(context.Background(), account.ListenerID, true, policy.Version, budget)
				} else {
					_, err = db.SaveStationProductionBudget(context.Background(), station.ID, account.ListenerID, true, false, policy.Version, budget)
				}
				return err
			}
			restrict := true
			client.retryWait = func(context.Context, time.Duration) error {
				if gate.Running().Attempts != 0 {
					t.Error("retry wait retained its attempt slot")
				}
				if restrict {
					return saveCap(testBudget(4))
				}
				return nil
			}
			request := func() error {
				job, release, err := gate.BeginJob(ctx)
				if err != nil {
					return err
				}
				defer release()
				_, err = client.post(job, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
				return err
			}
			err := request()
			blocked, ok := usage.Blocked(err)
			if !ok || blocked.Code != scope+"_budget_exhausted" || calls.Load() != 1 {
				t.Fatalf("changed cap failed to fence the retry: calls=%d error=%v", calls.Load(), err)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, station.ID)
			if err != nil || len(events) != 1 {
				t.Fatal("denied retry wrote another reservation", events, err)
			}
			first := events[0]
			if first.Admission.State != "settled" || first.Admission.PayerID != account.AccountID || first.Admission.ChargedMicroUSD == nil || *first.Admission.ChargedMicroUSD != 4 || first.Attempt != 1 || first.HTTPStatus != 503 || first.Rate == nil {
				t.Fatal("first paid rejection lost its immutable charge", first)
			}
			// Negative control: clearing the cap permits a new request and its retry;
			// the previous paid rejection remains consumed in the same window.
			if err := saveCap(nil); err != nil {
				t.Fatal(err)
			}
			restrict = false
			phase.Store(0)
			if err := request(); err != nil || calls.Load() != 3 {
				t.Fatal("cleared restriction did not permit the controlled retry", calls.Load(), err)
			}
			events, err = db.UsageEvents(context.Background(), time.Time{}, station.ID)
			state, stateErr := db.AdmissionState(context.Background(), station.ID, gate.Now(), true)
			if err != nil || stateErr != nil || len(events) != 3 || state.PayerUsed != 12 || state.StationUsed != 12 || state.GlobalUsed != 12 {
				t.Fatal("clearing or retrying refilled the existing charge", events, state, err, stateErr)
			}
			found := false
			for _, event := range events {
				if event.ID == first.ID {
					found = event.At.Equal(first.At) && *event.Admission.ChargedMicroUSD == 4 && event.Admission.PayerID == first.Admission.PayerID
				}
			}
			if !found || gate.Running().Attempts != 0 || gate.Running().Jobs != 0 {
				t.Fatal("retry altered the old charge or retained concurrency")
			}
		})
	}
}
