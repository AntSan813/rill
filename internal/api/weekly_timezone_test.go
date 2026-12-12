package api_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestWeeklyTimezonePendingReadbacksShareChargedWindow(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	policy, text := controlledFixture(t, f, &calls, false)
	admin, err := f.server.Auth.CreateAccount(ctx, "timezone-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	chargedAt := time.Date(2026, 10, 12, 1, 0, 0, 0, time.UTC)
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	f.server.Now = func() time.Time { return at }
	weekly := usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 1000, SharedMicroUSD: 1000, Stations: []usage.WeeklyStationLimit{{StationID: f.station.ID, AdminMicroUSD: 1000}}}
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "weekly": weekly}, 200, nil)
	info := text.Info()
	if _, err := f.server.Store.ReserveAttempt(ctx, usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, StationID: f.station.ID, Stage: "dialogue", RequestTokens: &usage.Tokens{Input: 100, Output: 300}}, 1, chargedAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	policy, _ = f.server.Store.ProductionPolicy(ctx)
	weekly.Timezone = "America/New_York"
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "weekly": weekly}, 200, nil)
	read := func() {
		t.Helper()
		// The AI summary and usage-limit editor consume this same report.
		response := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/production", nil, 200, nil)
		var report struct {
			Report struct {
				Usage      store.WeeklyUsageReport `json:"usage_limits"`
				Operations []store.OperationSpend  `json:"operations"`
			} `json:"report"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		w := report.Report.Usage
		if w.Timezone != "UTC" || w.PendingTimezone != "America/New_York" || w.TimezoneEffectiveAt == nil || !w.TimezoneEffectiveAt.Equal(reset) || !w.PeriodEnd.Equal(reset) || w.SpentMicroUSD != 1000 {
			t.Fatal("administrator readback changed week", response.Body)
		}
		var writer usage.MicroUSD
		for _, row := range report.Report.Operations {
			if row.Operation == "writer" {
				writer = row.SpentMicroUSD
			}
		}
		if writer != 1000 {
			t.Fatal("operation spend lost current charge", report.Report.Operations)
		}
		owner := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+f.station.ID+"/production", nil, 200, nil)
		var budget struct {
			Budget struct {
				Timezone    string          `json:"timezone"`
				Pending     string          `json:"pending_timezone"`
				EffectiveAt time.Time       `json:"timezone_effective_at"`
				End         time.Time       `json:"period_end"`
				Charged     usage.MicroUSD  `json:"charged_microusd"`
				Remaining   *usage.MicroUSD `json:"remaining_microusd"`
			} `json:"budget"`
		}
		if err := json.Unmarshal(owner.Body.Bytes(), &budget); err != nil {
			t.Fatal(err)
		}
		b := budget.Budget
		if b.Timezone != "UTC" || b.Pending != "America/New_York" || !b.EffectiveAt.Equal(reset) || !b.End.Equal(reset) || b.Charged != 1000 || b.Remaining == nil || *b.Remaining != 0 {
			t.Fatal("owner readback changed week", owner.Body)
		}
	}
	read()
	policy, _ = f.server.Store.ProductionPolicy(ctx)
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true}, 200, nil)
	read()
	if calls.Load() != 0 {
		t.Fatal("policy or readback dispatched a provider", calls.Load())
	}
}
