package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestProductionBudgetScopesVersionsAndProviderFreeEdits(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	policy, _ := controlledFixture(t, f, &calls, false)
	path := "/v1/me/production-budget"
	secureRequest(t, f.handler, nil, "GET", path, nil, 401, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version, "budget_microusd": 1000}, 403, map[string]string{"Origin": ""})
	for _, budget := range []any{"1000", 1.5, -1, int64(usage.MaxMicroUSD) + 1, true, map[string]int{}} {
		secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version, "budget_microusd": budget}, 400, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version}, 400, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version, "budget_microusd": 0, "stopped": false}, 400, nil)
	spoof := map[string]string{"X-FinalFM-Listener": f.bob.ListenerID, "X-FinalFM-Admin": "true"}
	response := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version, "budget_microusd": 0}, 200, spoof)
	if !strings.Contains(response.Body.String(), `"reason":"owner_budget_exhausted"`) || !strings.Contains(response.Body.String(), `"budget_microusd":0`) {
		t.Fatal("zero owner cap not reflected", response.Body.String())
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": policy.Version, "budget_microusd": nil}, 409, nil)
	current, _ := f.server.Store.ProductionPolicy(ctx)
	if current.OwnerCap(f.bob.AccountID) != nil || *current.OwnerCap(f.alice.AccountID) != 0 || current.Stopped || domain.JSONHash(current.Limits) != domain.JSONHash(policy.Limits) {
		t.Fatal("own edit changed another payer, funding, window or Stop", current)
	}
	stationBefore, _ := f.server.Store.Channel(ctx, f.station.ID)
	stationPath := "/v1/channels/" + f.station.ID + "/production-budget"
	secureRequest(t, f.handler, f.bobCookie, "PATCH", stationPath, map[string]any{"version": current.Version, "budget_microusd": 0}, 404, spoof)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", stationPath, map[string]any{"version": current.Version, "budget_microusd": 0}, 200, nil)
	current, _ = f.server.Store.ProductionPolicy(ctx)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": current.Version, "budget_microusd": nil}, 200, nil)
	current, _ = f.server.Store.ProductionPolicy(ctx)
	// A real generation entrypoint must deny before the fake transport dispatch.
	denied := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/segments/"+f.segment.ID+"/audio", map[string]any{}, 429, nil)
	if !strings.Contains(denied.Body.String(), "station_budget_exhausted") || calls.Load() != 0 {
		t.Fatal("station restriction did not fence generation", denied.Body.String(), calls.Load())
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", stationPath, map[string]any{"version": current.Version, "budget_microusd": nil}, 200, nil)
	after, _ := f.server.Store.Channel(ctx, f.station.ID)
	if domain.JSONHash(after) != domain.JSONHash(stationBefore) {
		t.Fatal("budget save changed station/settings identity")
	}
	report, _ := f.server.Store.ProductionReport(ctx)
	if calls.Load() != 0 || report.Totals.Charged != 0 {
		t.Fatal("budget edit/read/admission block generated work", calls.Load(), report)
	}
	// Negative control: clearing the restriction restores existing authorized funding.
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/segments/"+f.segment.ID+"/audio", map[string]any{}, 200, nil)
	firstCalls := calls.Load()
	if firstCalls == 0 {
		t.Fatal("negative control never reached fake transport")
	}
	current, _ = f.server.Store.ProductionPolicy(ctx)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": current.Version, "budget_microusd": 0}, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/segments/"+f.segment.ID+"/audio", nil, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/segments/"+f.segment.ID+"/audio", map[string]any{}, 200, nil)
	if calls.Load() != firstCalls {
		t.Fatal("restricted cached recording dispatched new speech")
	}
}

func TestProductionBudgetScopePrivacyAndAdministratorPreservation(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	policy, _ := controlledFixture(t, f, &calls, false)
	admin, err := f.server.Auth.CreateAccount(ctx, "budget-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	bobPrivate := domain.DefaultChannel()
	bobPrivate.ID, bobPrivate.Name, bobPrivate.OwnerID, bobPrivate.Visibility = "private-budget-bob", "Hidden budget station", f.bob.ListenerID, "private"
	if _, err := f.server.Store.CreateChannel(ctx, bobPrivate); err != nil {
		t.Fatal(err)
	}
	policy, err = f.server.Store.SaveStationProductionBudget(ctx, bobPrivate.ID, f.bob.ListenerID, true, false, policy.Version, testBudget(777))
	if err != nil {
		t.Fatal(err)
	}
	policy, err = f.server.Store.SaveStationProductionBudget(ctx, f.station.ID, f.alice.ListenerID, true, false, policy.Version, testBudget(888))
	if err != nil {
		t.Fatal(err)
	}
	policy, err = f.server.Store.SaveOwnerProductionBudget(ctx, f.bob.ListenerID, true, policy.Version, testBudget(999))
	if err != nil {
		t.Fatal(err)
	}
	assertPrivate := func(body string) {
		t.Helper()
		for _, forbidden := range []string{bobPrivate.ID, bobPrivate.Name, f.station.ID, f.station.Name, "station_caps", "owner_caps"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("private policy identity %q leaked: %s", forbidden, body)
			}
		}
	}
	read := secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/production", nil, 200, nil)
	assertPrivate(withoutUsageLimitMetadata(t, read.Body.String()))
	stop := secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true}, 200, nil)
	assertPrivate(stop.Body.String())
	policy, _ = f.server.Store.ProductionPolicy(ctx)
	funding := secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "limits": policy.Limits}, 200, nil)
	assertPrivate(funding.Body.String())
	policy, _ = f.server.Store.ProductionPolicy(ctx)
	if *policy.StationCap(bobPrivate.ID) != 777 || *policy.StationCap(f.station.ID) != 888 || *policy.OwnerCap(f.bob.AccountID) != 999 || !policy.Stopped {
		t.Fatal("administrator save dropped restrictions/Stop")
	}
	secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/channels/"+bobPrivate.ID+"/production-budget", map[string]any{"version": policy.Version, "budget_microusd": nil}, 404, nil)
	own := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/me/production-budget", nil, 200, map[string]string{"X-FinalFM-Listener": f.bob.ListenerID})
	assertPrivate(own.Body.String())
	for _, forbidden := range []string{f.bob.AccountID, f.bob.ListenerID, "999", "777"} {
		if strings.Contains(own.Body.String(), forbidden) {
			t.Fatal("own scope included another owner", own.Body.String())
		}
	}
	var scoped struct {
		Unknown int64           `json:"unknown_charge"`
		Charged usage.MicroUSD  `json:"charged_microusd"`
		Budget  *usage.MicroUSD `json:"budget_microusd"`
	}
	if json.Unmarshal(own.Body.Bytes(), &scoped) != nil || scoped.Unknown != 0 || scoped.Charged != 0 || scoped.Budget != nil {
		t.Fatal("own scope had another payer's restriction or costs")
	}
	if calls.Load() != 0 {
		t.Fatal("privacy/status checks dispatched providers")
	}
}

func TestProductionBudgetMachineCredentialsCannotEditCaps(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "private")
	_, token := creatorMachineToken(t, f, station)
	for _, path := range []string{"/v1/me/production-budget", "/v1/channels/" + station.ID + "/production-budget"} {
		secureRequest(t, f.handler, f.aliceCookie, "PATCH", path, map[string]any{"version": 1, "budget_microusd": 0}, 403, map[string]string{"Authorization": "Bearer " + token})
	}
}

func TestProductionBudgetDoesNotExposeOtherPayersUnknownChargeCounts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budget-privacy.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := auth.New(db, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	alice, err := service.CreateAccount(ctx, "budget-alice", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := service.CreateAccount(ctx, "budget-bob", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "budget-visible-alice", alice.ListenerID, "private"
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	limits := &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(9000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: alice.AccountID, BudgetMicroUSD: testBudget(8000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err = db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		t.Fatal(err)
	}
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	for i := range 3 {
		event := usage.Event{At: now, Operation: usage.Operation{StationID: "hidden-other-station"}, Admission: &usage.Admission{PayerID: bob.AccountID, State: "settled"}}
		raw, _ := json.Marshal(event)
		if _, err = ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id) VALUES(?,?,?,1,?)", now.UTC().Format("2006-01-02T15:04:05.000000000Z07:00"), event.StationID, string(raw), bob.AccountID); err != nil {
			t.Fatal(i, err)
		}
	}
	producer := &editorial.Producer{Store: db, Channel: channel, Text: providers.Preview{}, Memory: editorial.LocalMemory{Reader: db}}
	s := &api.Server{Store: db, Producer: producer, Audio: &audio.Manager{Dir: t.TempDir(), Speech: testSpeech{}}, Auth: service, Production: &usage.Gate{Repository: db, RequireAccount: true}, Now: func() time.Time { return now }}
	h := s.Handler()
	cookie := loginCookie(t, s, h, alice)
	for _, route := range []string{"/v1/me/production-budget", "/v1/channels/" + channel.ID + "/production"} {
		response := secureRequest(t, h, cookie, "GET", route, nil, 200, nil)
		body := response.Body.String()
		if !strings.Contains(body, "production_cost_unknown") || !strings.Contains(body, `"unknown_charge":0`) || strings.Contains(body, `"unknown_charge":3`) || strings.Contains(body, bob.AccountID) || strings.Contains(body, "hidden-other-station") {
			t.Fatal("global blocking reason exposed another payer's costs", body)
		}
		if !strings.Contains(body, `"remaining_microusd":8000`) {
			t.Fatal("another payer's unknown history changed scoped allowance", body)
		}
	}
}
