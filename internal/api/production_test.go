package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func TestPipelineReadsPersistedProductionStopWithoutWorkerAttempt(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	ctx := context.Background()
	writer := &countingWriter{}
	s.Producer.Text = writer
	s.Production = &usage.Gate{Repository: s.Store}
	initial, err := s.Store.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := s.Store.Events(ctx, "", "", 200)
	for _, stopped := range []bool{true, false} {
		policy, err := s.Store.SaveProductionPolicy(ctx, usage.ProductionPolicy{Stopped: stopped}, initial.Version)
		if err != nil {
			t.Fatal(err)
		}
		initial = policy
		for i := 0; i < 2; i++ {
			response := request(t, h, http.MethodGet, "/v1/admin/pipeline", nil, 200)
			var value struct {
				Stopped *bool `json:"production_stopped"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || value.Stopped == nil || *value.Stopped != stopped {
				t.Fatalf("saved Stop was not reported: %s (%v)", response.Body.String(), err)
			}
		}
		after, _ := s.Store.ProductionPolicy(ctx)
		if after.Version != policy.Version || after.Stopped != stopped {
			t.Fatal("reading pipeline changed the saved policy")
		}
	}
	events, _ := s.Store.Events(ctx, "", "", 200)
	if len(events) != len(before) || writer.calls.Load() != 0 {
		t.Fatal("reading pipeline wrote activity or called the writer")
	}
}

func TestPipelineReadsSelectedStationProductionBlockWithoutDispatch(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	policy, _ := controlledFixture(t, f, &calls, false)
	policy.Limits.PeriodStart, policy.Limits.PeriodEnd = now.Add(time.Hour), now.Add(2*time.Hour)
	policy, err := f.server.Store.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := f.server.Auth.CreateAccount(ctx, "pipeline-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	before, _ := f.server.Store.Events(ctx, "", "", 200)
	for i := 0; i < 2; i++ {
		w := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/pipeline?channel_id=ai-tech", nil, 200, nil)
		if !strings.Contains(w.Body.String(), `"production_block":"production_period_inactive"`) || !strings.Contains(w.Body.String(), `"production_stopped":false`) {
			t.Fatal("idle acquisition status hid the selected station's production block", w.Body.String())
		}
	}
	after, _ := f.server.Store.Events(ctx, "", "", 200)
	report, _ := f.server.Store.ProductionReport(ctx)
	if len(after) != len(before) || report.Policy.Version != policy.Version || report.Totals.Charged != 0 || calls.Load() != 0 {
		t.Fatal("pipeline status mutated activity/policy or dispatched/charged production")
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/admin/pipeline?channel_id=ai-tech", nil, 403, nil)
}

type productionTransport func(*http.Request) (*http.Response, error)

func (transport productionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func controlledFixture(t *testing.T, f secureFixture, calls *atomic.Int32, stopped bool) (usage.ProductionPolicy, providers.TextProvider) {
	t.Helper()
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(make([]byte, 4800))))}, nil
	})}
	text, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", SpeechProvider: "openai", OpenAIKey: "local-fixture-key", OpenAIBaseURL: "https://fake-api.example/v1"}, client)
	if err != nil {
		t.Fatal(err)
	}
	pricing, _ := f.server.Store.PricingSettings(context.Background())
	for _, provider := range []interface{ Info() providers.Info }{text, speech} {
		info := provider.Info()
		pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	}
	if _, err := f.server.Store.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: f.server.Store, RequireAccount: true, Now: func() time.Time { return now }}
	for _, provider := range []interface{ Info() providers.Info }{text, speech} {
		if err := providers.ConfigureAdmission(provider, gate); err != nil {
			t.Fatal(err)
		}
	}
	f.server.Production, f.server.Producer.Admission = gate, gate
	f.server.Audio.Speech, f.server.Audio.Admission = speech, gate
	policy, err := f.server.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Stopped: stopped, Limits: &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}, {PayerID: f.alice.AccountID, BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	return policy, text
}

func TestInvitedProductionPayerStatusAdminStopAndCachedAudio(t *testing.T) {
	f := invitedFixture(t)
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": f.station.SettingsVersion, "visibility": "community"}, 200, nil)
	var calls atomic.Int32
	policy, _ := controlledFixture(t, f, &calls, false)
	path := "/v1/channels/" + f.station.ID + "/production"
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	bobStatus := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, spoof)
	if !strings.Contains(bobStatus.Body.String(), `"state":"ready"`) || strings.Contains(bobStatus.Body.String(), f.alice.AccountID) || strings.Contains(bobStatus.Body.String(), "allowance") {
		t.Fatal("listener status leaked payer policy", bobStatus.Body.String())
	}
	aliceStatus := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
	if !strings.Contains(aliceStatus.Body.String(), f.alice.AccountID) || !strings.Contains(aliceStatus.Body.String(), `"remaining_microusd":100000000`) {
		t.Fatal("owner cannot inspect private allowance")
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/admin/production", nil, 403, spoof)
	secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true}, 403, spoof)
	// A listener request for an owner's shared station charges that owner,
	// never the requester, a forged header or an implicit platform sponsor.
	audioPath := "/v1/segments/" + f.segment.ID + "/audio"
	secureRequest(t, f.handler, f.bobCookie, "POST", audioPath, map[string]any{}, 200, spoof)
	firstCalls := calls.Load()
	if firstCalls == 0 {
		t.Fatal("speech fixture was not dispatched")
	}
	events, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
	if err != nil || len(events) != int(firstCalls) {
		t.Fatal("provider attempts were not settled", err)
	}
	for _, event := range events {
		if event.Admission.PayerID != f.alice.AccountID || event.StationID != f.station.ID || event.Stage != "story_audio" || event.Admission.State != "settled" || event.EstimatedUSD != nil {
			t.Fatalf("payer or unknown cost incorrect: %+v", event)
		}
	}
	admin, err := f.server.Auth.CreateAccount(context.Background(), "production-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true}, 403, map[string]string{"Origin": ""})
	secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true}, 200, nil)
	secureRequest(t, f.handler, adminCookie, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": false}, 409, nil)
	stopped := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
	if !strings.Contains(stopped.Body.String(), `"reason":"production_stopped"`) || strings.Contains(stopped.Body.String(), f.alice.AccountID) {
		t.Fatal("production stop looked ready or leaked payer details", stopped.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", audioPath, map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 200, nil)
	status := secureRequest(t, f.handler, adminCookie, "GET", "/v1/admin/production", nil, 200, nil)
	if !strings.Contains(status.Body.String(), `"hard_dollar_limit_supported":false`) || !strings.Contains(status.Body.String(), `"unknown_cost":`) || !strings.Contains(status.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("status obscured estimate/control limits")
	}
	if err := f.server.Store.RevokeAccount(context.Background(), f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	unavailable := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
	if !strings.Contains(unavailable.Body.String(), `"reason":"payer_unavailable"`) {
		t.Fatal("revoked owner silently received another payer")
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", audioPath, map[string]any{}, 200, nil)
	if calls.Load() != firstCalls {
		t.Fatal("status/settings/cached audio dispatched provider work")
	}
}

func TestInvitedStoppedWorkerRetainsShowAndTypedBlockedStatus(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	_, text := controlledFixture(t, f, &calls, true)
	f.server.Producer = &editorial.Producer{Store: f.server.Store, Text: text, Memory: editorial.LocalMemory{Reader: f.server.Store}, Channel: f.station, Now: func() time.Time { return now }, Admission: f.server.Production}
	f.server.DynamicSources, f.server.Feeds = false, []feeds.Feed{}
	f.server.SyncNews(context.Background())
	status := f.server.NewsStatus()
	if status.ProductionBlock != "" || status.ProductionError != "" || status.Producing || !status.ProductionRetryAt.IsZero() {
		t.Fatalf("acquisition worker attempted stopped production: %+v", status)
	}
	show, err := f.server.Store.LatestShow(context.Background(), f.station.ID)
	if err != nil || show.ID != f.show.ID {
		t.Fatal("blocked worker replaced the immutable current show")
	}
	response := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+f.station.ID+"/produce", map[string]int{"count": 1}, 422, nil)
	if !strings.Contains(response.Body.String(), "production_failed") {
		t.Fatal("missing script was treated as background production", response.Body.String())
	}
	news := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/news/status?channel_id="+f.station.ID, nil, 200, nil)
	if !strings.Contains(news.Body.String(), `"production_block":"production_stopped"`) || strings.Contains(news.Body.String(), "retry automatically") {
		t.Fatal("listener status labeled the block as caught-up or a transient provider outage")
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+f.station.ID+"/show", nil, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+f.station.ID+"/options", nil, 200, nil)
	report, _ := f.server.Store.ProductionReport(context.Background())
	if calls.Load() != 0 || report.Totals.Charged != 0 {
		t.Fatal("denied worker/read charged or dispatched work")
	}
}

func TestInvitedNonGeneratedProductionStatusPreservesSourceFailure(t *testing.T) {
	f := invitedFixture(t)
	f.server.Audio.Speech = providers.DisabledSpeech{}
	f.server.Production = &usage.Gate{Repository: f.server.Store, RequireAccount: true, Now: func() time.Time { return now }}
	f.server.Producer.Admission, f.server.Audio.Admission = f.server.Production, f.server.Production
	f.server.DynamicSources, f.server.Feeds = false, []feeds.Feed{}
	f.server.SyncNews(context.Background())
	station := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+f.station.ID+"/production", nil, 200, nil)
	if !strings.Contains(station.Body.String(), `"state":"non_generated"`) || !strings.Contains(station.Body.String(), `"controls_enabled":true`) || strings.Contains(station.Body.String(), "production_unconfigured") {
		t.Fatal("non-generated configuration appeared chargeable/blocked", station.Body.String())
	}
	news := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/news/status", nil, 200, nil)
	if strings.Contains(news.Body.String(), "production_block") || !strings.Contains(news.Body.String(), "News sources are temporarily unavailable") {
		t.Fatal("non-generated status obscured acquisition failure", news.Body.String())
	}
	prepareFixtureScripts(t, f.server, f.station.ID, f.alice.ListenerID, map[string]int{"count": 1})
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+f.station.ID+"/produce", map[string]int{"count": 1}, 200, nil)
	report, _ := f.server.Store.ProductionReport(context.Background())
	if report.Totals.Charged != 0 {
		t.Fatal("preview-only production reserved a provider attempt")
	}
}

func TestBusyWorkerNewsStatusDoesNotBlockListeners(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, gate, _ := finitePreparationFixture(t, s, 10)
	importFinitePreparationReport(t, s)
	_, release, err := gate.BeginJob(usage.WithScope(context.Background(), "ai-tech", "busy-fixture", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	s.DynamicSources, s.Feeds = false, []feeds.Feed{}
	// Even an active station does not admit scripts through acquisition.
	s.SyncNews(context.Background())
	worker := s.NewsStatus()
	if worker.ProductionBlock != "" || !worker.ProductionRetryAt.IsZero() {
		t.Fatalf("acquisition-only worker attempted a production job: %+v", worker)
	}
	w := request(t, h, "GET", "/v1/news/status?channel_id=ai-tech", nil, 200)
	if strings.Contains(w.Body.String(), "production_block") || strings.Contains(w.Body.String(), "concurrency limit") {
		t.Fatalf("worker capacity failure became a listener block: %s", w.Body.String())
	}
	if s.NewsStatus().ProductionBlock != "" || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
		t.Fatal("status read changed worker state or dispatched work")
	}
}

func testBudget(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }
