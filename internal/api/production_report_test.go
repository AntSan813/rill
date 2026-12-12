package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestProductionReportHidesOtherListenersPrivateStations(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "allowance-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	station := func(id, name, owner, visibility string) domain.Channel {
		value := domain.DefaultChannel()
		value.ID, value.Name, value.OwnerID, value.Visibility = id, name, owner, visibility
		saved, err := f.server.Store.CreateChannel(ctx, value)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	bobPrivate := station("hidden-bob-station", "Bob's secret station", f.bob.ListenerID, "private")
	adminPrivate := station("admin-private-station", "My private station", admin.ListenerID, "private")
	community := station("community-station", "A shared station", f.alice.ListenerID, "community")
	policy := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}
	for _, payer := range []string{"platform", f.alice.AccountID, f.bob.AccountID, admin.AccountID} {
		policy.Limits.Payers = append(policy.Limits.Payers, usage.PayerAllowance{PayerID: payer, BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 1, ConcurrentJobs: 1})
	}
	if _, err := f.server.Store.SaveProductionPolicy(ctx, policy, 1); err != nil {
		t.Fatal(err)
	}
	settings, err := f.server.Store.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "fixture-model", Namespace: "fixture", InputPerMillion: "1", Source: "fixture"}}
	if _, err := f.server.Store.SavePricing(ctx, settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct {
		station, stage string
		settled        bool
	}{
		{f.station.ID, "dialogue", true},
		{f.station.ID, "editorial_review", false},
		{bobPrivate.ID, "story_audio", false},
		{adminPrivate.ID, "dialogue", true},
		{community.ID, "voice_audition", true},
		{domain.DefaultChannel().ID, "transition_audio", false},
	} {
		event, err := f.server.Store.ReserveAttempt(ctx, usage.Operation{StationID: input.station, Stage: input.stage, Provider: "fixture", Model: "fixture-model", Namespace: "fixture", RequestTokens: &usage.Tokens{Input: 100, Output: 300}}, 1, now, true, usage.Running{})
		if err != nil {
			t.Fatal(err)
		}
		if input.settled {
			event.Outcome, event.Tokens = "response", &usage.Tokens{Input: 250000}
			if err := f.server.Store.RecordUsage(ctx, event); err != nil {
				t.Fatal(err)
			}
		}
	}
	response := secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/production", nil, 200, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID})
	content := withoutUsageLimitMetadata(t, response.Body.String())
	for _, hidden := range []string{f.station.ID, f.station.Name, bobPrivate.ID, bobPrivate.Name} {
		if strings.Contains(content, hidden) {
			t.Fatalf("private station identity %q leaked in the response: %s", hidden, response.Body.String())
		}
	}
	var body struct {
		Report struct {
			Totals   store.AttemptTotals `json:"totals"`
			Stations []struct {
				store.StationProduction
				Name string `json:"name"`
			} `json:"stations"`
		} `json:"report"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Report.Stations) != 4 {
		t.Fatalf("hidden stations did not merge into one row: %+v", body.Report.Stations)
	}
	var sum store.AttemptTotals
	for _, row := range body.Report.Stations {
		sum.Merge(row.Totals)
		switch row.Name {
		case "Other listeners' private stations":
			if row.StationID != "" || row.PayerID != "" || row.Totals != (store.AttemptTotals{Charged: 3, Settled: 1, Unresolved: 2, UnknownUsage: 2, UnknownCost: 2, EstimatedUSD: .2502, ChargedMicroUSD: 250200}) || row.Stages["dialogue"] != 1 || row.Stages["editorial_review"] != 1 || row.Stages["story_audio"] != 1 {
				t.Fatalf("private row lost counts or kept identifiers: %+v", row)
			}
		case adminPrivate.Name, community.Name, domain.DefaultChannel().Name:
			if row.StationID == "" || row.PayerID == "" || row.Totals.Charged != 1 {
				t.Fatalf("accessible station label or counts missing: %+v", row)
			}
		default:
			t.Fatalf("unexpected station label: %+v", row)
		}
	}
	if sum != body.Report.Totals || sum.Charged != 6 {
		t.Fatalf("privacy merge changed the overall totals: %+v, sum %+v", body.Report.Totals, sum)
	}
	var raw struct {
		Report struct {
			Stations []map[string]any `json:"stations"`
		} `json:"report"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, row := range raw.Report.Stations {
		if row["name"] == "Other listeners' private stations" && (row["station_id"] != nil || row["payer_id"] != nil) {
			t.Fatal("private row identifiers must be omitted, not empty", row)
		}
	}
	if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("production use must not be cached")
	}
}
