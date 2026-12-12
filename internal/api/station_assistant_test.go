package api_test

import (
	"context"
	"encoding/json"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stationSetupFixture(t *testing.T, hook func(*http.Request, int), malformed bool) (secureFixture, domain.Channel, *atomic.Int32) {
	t.Helper()
	f := invitedFixture(t)
	calls := &atomic.Int32{}
	client := &http.Client{Transport: productionTransport(func(r *http.Request) (*http.Response, error) {
		n := int(calls.Add(1))
		if hook != nil {
			hook(r, n)
		}
		brief := "Research for curious beginners; exclude unsupported hype."
		proposal := domain.StationSetupProposal{Brief: &brief, Name: "The Research Room", Description: "Careful explanations of research.", SourceIDs: []string{}, TopicIDs: []string{}, AllowedFormats: []string{domain.FormatSolo}, PreferredDepth: "brief", Explanation: "One host keeps a short explanation focused."}
		if malformed {
			proposal.SourceIDs = []string{"unprovided"}
		}
		raw, _ := json.Marshal(proposal)
		envelope, _ := json.Marshal(map[string]any{"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(envelope))), Request: r}, nil
	})}
	writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", SpeechProvider: "none", OpenAIKey: "fixture-key", OpenAIBaseURL: "https://station-setup-fixture.example/v1"}, client)
	if err != nil {
		t.Fatal(err)
	}
	pricing, _ := f.server.Store.PricingSettings(context.Background())
	info := writer.Info()
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	if _, err = f.server.Store.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: f.server.Store, RequireAccount: true, Now: func() time.Time { return now }}
	if err = providers.ConfigureAdmission(writer, gate); err != nil {
		t.Fatal(err)
	}
	f.server.Producer.Text, f.server.Producer.Admission, f.server.Production = writer, gate, gate
	f.server.Audio.Admission = gate
	limits := &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: f.alice.AccountID, BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err = f.server.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		t.Fatal(err)
	}
	station := originalStation(t, f, "private")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := f.server.Audio.Wait(ctx); err != nil {
			t.Error(err)
		}
	})
	return f, station, calls
}
func waitStationSetup(t *testing.T, f secureFixture, station domain.Channel, id string) domain.StationSetupSuggestion {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.server.Audio.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	value, err := f.server.Store.StationSuggestion(context.Background(), station.ID, id, f.alice.ListenerID, now)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func TestStationAssistantExactPaidRequestAndExplicitFreeEditedApply(t *testing.T) {
	f, station, calls := stationSetupFixture(t, nil, false)
	path := "/v1/channels/" + station.ID + "/setup-suggestions"
	request := domain.StationSetupRequest{RequestID: "exact-question", SettingsVersion: station.SettingsVersion, Prompt: "A concise science station. Why these defaults?"}
	response := secureRequest(t, f.handler, f.aliceCookie, "POST", path, request, 202, nil)
	var receipt domain.StationSetupSuggestion
	if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	receipt = waitStationSetup(t, f, station, receipt.ID)
	if receipt.Status != "succeeded" || receipt.Proposal == nil {
		t.Fatalf("not succeeded: %+v", receipt)
	}
	live, _ := f.server.Store.Channel(context.Background(), station.ID)
	if live.Name != station.Name {
		t.Fatal("generation changed saved settings")
	}
	events, _ := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), station.ID)
	if calls.Load() != 1 || len(events) != 1 || events[0].Stage != "station_setup" || events[0].Admission.PayerID != f.alice.AccountID {
		t.Fatalf("attempt not owned/accounted: %d %+v", calls.Load(), events)
	}
	policy, _ := f.server.Store.ProductionPolicy(context.Background())
	policy.Stopped = true
	if _, err := f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, request, 202, nil)
	changed := request
	changed.Prompt = "Another question"
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, changed, 409, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/"+receipt.ID, nil, 404, nil)
	receipt.Proposal.Name = "Edited Research Room"
	apply := map[string]any{"settings_version": station.SettingsVersion, "proposal": receipt.Proposal}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/"+receipt.ID+"/apply", apply, 200, nil)
	live, _ = f.server.Store.Channel(context.Background(), station.ID)
	if live.Name != "Edited Research Room" || live.Brief != "Research for curious beginners; exclude unsupported hype." || live.Visibility != "private" || !live.ManualPublication() || live.SourceMode != domain.SourcesOriginalOnly {
		t.Fatalf("wrong applied station %+v", live)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/"+receipt.ID+"/apply", apply, 409, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
	request.RequestID = "blocked-new"
	request.SettingsVersion = live.SettingsVersion
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, request, 409, nil)
	if calls.Load() != 1 {
		t.Fatal("read, application, exact retry or Stop generated again")
	}
}
func TestStationAssistantRejectsUnauthorizedProposalAndNeverRestartsFailure(t *testing.T) {
	f, station, calls := stationSetupFixture(t, nil, true)
	path := "/v1/channels/" + station.ID + "/setup-suggestions"
	request := domain.StationSetupRequest{RequestID: "bad-proposal", SettingsVersion: station.SettingsVersion, Prompt: "Help me."}
	response := secureRequest(t, f.handler, f.aliceCookie, "POST", path, request, 202, nil)
	var receipt domain.StationSetupSuggestion
	json.Unmarshal(response.Body.Bytes(), &receipt)
	receipt = waitStationSetup(t, f, station, receipt.ID)
	if receipt.Status != "failed" || receipt.Proposal != nil {
		t.Fatal("unauthorized source accepted")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path, request, 202, nil)
	if calls.Load() != 1 {
		t.Fatal("failed receipt restarted")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/"+receipt.ID+"/apply", map[string]any{"settings_version": station.SettingsVersion}, 409, nil)
}

func TestStationAssistantLegacyBrowserApplyAcceptsDuration(t *testing.T) {
	f, station, calls := stationSetupFixture(t, nil, false)
	path := "/v1/channels/" + station.ID + "/setup-suggestions"
	response := secureRequest(t, f.handler, f.aliceCookie, http.MethodPost, path, domain.StationSetupRequest{RequestID: "legacy-browser", SettingsVersion: station.SettingsVersion, Prompt: "Help explain research."}, http.StatusAccepted, nil)
	var receipt domain.StationSetupSuggestion
	if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	receipt = waitStationSetup(t, f, station, receipt.ID)
	if receipt.Status != "succeeded" || receipt.Proposal == nil {
		t.Fatalf("suggestion failed: %+v", receipt)
	}
	// A browser loaded before rollout still sends its duration control. The
	// deprecated field is accepted, while application retains pinned settings.
	raw, err := json.Marshal(receipt.Proposal)
	if err != nil {
		t.Fatal(err)
	}
	var oldClientProposal map[string]any
	if err = json.Unmarshal(raw, &oldClientProposal); err != nil {
		t.Fatal(err)
	}
	oldClientProposal["name"] = "Legacy browser edit"
	oldClientProposal["max_segment_seconds"] = 120
	secureRequest(t, f.handler, f.aliceCookie, http.MethodPost, path+"/"+receipt.ID+"/apply", map[string]any{"settings_version": station.SettingsVersion, "proposal": oldClientProposal}, http.StatusOK, nil)
	saved, err := f.server.Store.Channel(context.Background(), station.ID)
	if err != nil || saved.Name != "Legacy browser edit" || saved.CurationSettings().MaxSegmentSeconds != station.CurationSettings().MaxSegmentSeconds {
		t.Fatalf("old-client application lost edits or pinned legacy settings: %+v %v", saved, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("application made %d provider requests; want only the original suggestion", calls.Load())
	}
}
