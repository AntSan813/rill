package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func withoutUsageLimitMetadata(t *testing.T, value string) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(value), &body); err != nil {
		t.Fatal(err)
	}
	if report, ok := body["report"].(map[string]any); ok {
		delete(report, "usage_limits")
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestWeeklyLimitsAdministratorOwnerAndOperator(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	legacy, _ := controlledFixture(t, f, &calls, false)
	admin, err := f.server.Auth.CreateAccount(ctx, "weekly-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	initial := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/production", nil, 200, nil)
	var response struct {
		Report struct {
			Usage store.WeeklyUsageReport `json:"usage_limits"`
		} `json:"report"`
	}
	if err := json.Unmarshal(initial.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range response.Report.Usage.Stations {
		if row.StationID == f.station.ID && row.Name == f.station.Name && row.Owner == f.alice.Handle {
			found = true
		}
	}
	if !found {
		t.Fatal("administrator cannot configure the private station's usage limit", initial.Body.String())
	}
	// Budget administration never grants the station's content or Studio access.
	for _, path := range []string{"/v1/channels/" + f.station.ID, "/v1/channels/" + f.station.ID + "/production", "/v1/segments/" + f.segment.ID} {
		secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
		secureRequest(t, f.handler, cookie, "GET", path, nil, 404, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/admin/production", nil, 403, nil)
	weekly := usage.WeeklyLimits{Timezone: "America/New_York", DefaultStationMicroUSD: 3_000_000, SharedMicroUSD: 1_000_000, Stations: []usage.WeeklyStationLimit{{StationID: f.station.ID, AdminMicroUSD: 2_000_000}}}
	body := map[string]any{"version": legacy.Version, "weekly": weekly}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/admin/production", body, 403, nil)
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", body, 403, map[string]string{"Origin": ""})
	secureRequest(t, f.handler, cookie, "PATCH", "/v1/admin/production", body, 200, nil)
	current, _ := f.server.Store.ProductionPolicy(ctx)
	path := "/v1/channels/" + f.station.ID + "/production-budget"
	ownerBody := func(n int) map[string]any { return map[string]any{"version": current.Version, "budget_microusd": n} }
	secureRequest(t, f.handler, f.bobCookie, "PATCH", path, ownerBody(1), 404, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, ownerBody(2_000_001), 400, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, ownerBody(800_000), 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, ownerBody(700_000), 409, nil)
	current, _ = f.server.Store.ProductionPolicy(ctx)
	budget := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+f.station.ID+"/production", nil, 200, nil)
	for _, want := range []string{`"weekly":true`, `"effective_cap_microusd":800000`, `"administrator_allowance_microusd":2000000`, `"timezone":"America/New_York"`} {
		if !strings.Contains(budget.Body.String(), want) {
			t.Fatalf("missing %s in %s", want, budget.Body)
		}
	}
	// Admin updates never overwrite an owner's own lower limit.
	weekly.Stations[0].OwnerMicroUSD = testBudget(1_900_000)
	body = map[string]any{"version": current.Version, "weekly": weekly}
	client := operatorClient(t, f.server.Handler())
	operatorRequest(t, client, "GET", "/v1/admin/production", nil, 200)
	operatorRequest(t, client, "PATCH", "/v1/admin/production", body, 200)
	current, _ = f.server.Store.ProductionPolicy(ctx)
	if current.Weekly.Effective(f.station.ID) != 800_000 || current.Stopped != legacy.Stopped || domain.JSONHash(current.Limits) != domain.JSONHash(legacy.Limits) {
		t.Fatal("weekly edits changed protected state", current)
	}
	for _, stopped := range []bool{true, false} {
		operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": current.Version, "stopped": stopped}, 200)
		current, _ = f.server.Store.ProductionPolicy(ctx)
		if current.Stopped != stopped || current.Weekly.Effective(f.station.ID) != 800_000 {
			t.Fatal("Stop/Resume changed limits")
		}
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/me/production-budget", nil, 410, nil)
	report, _ := f.server.Store.ProductionReportAt(ctx, now)
	if calls.Load() != 0 || report.Totals.Charged != 0 {
		t.Fatal("settings called provider", calls.Load(), report)
	}
}

func TestWeeklyLimitsInvalidConfiguration(t *testing.T) {
	s, client, _ := operatorFixture(t)
	policy, _ := s.Store.ProductionPolicy(context.Background())
	for _, weekly := range []usage.WeeklyLimits{
		{Timezone: "Mars/Olympus", DefaultStationMicroUSD: 1, SharedMicroUSD: 1},
		{Timezone: "Local", DefaultStationMicroUSD: 1, SharedMicroUSD: 1},
		{Timezone: "UTC", DefaultStationMicroUSD: -1, SharedMicroUSD: 1},
		{Timezone: "UTC", DefaultStationMicroUSD: 1, SharedMicroUSD: 1, Stations: []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: 1}, {StationID: "ai-tech", AdminMicroUSD: 2}}},
	} {
		operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "weekly": weekly}, 400)
	}
}
