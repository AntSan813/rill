package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func configureAgentStation(t *testing.T, f secureFixture, project string) (domain.Channel, domain.AgentSource, string) {
	t.Helper()
	station := originalStation(t, f, "private")
	w := secureRequest(t, f.handler, f.aliceCookie, "PUT", "/v1/channels/"+station.ID+"/agent-source", domain.AgentSourceRequest{Revision: 0, SettingsVersion: station.SettingsVersion, ProjectID: project, Harness: "codex", Enabled: true}, 200, nil)
	var configured struct {
		Source  domain.AgentSource `json:"source"`
		Station domain.Channel     `json:"station"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &configured); err != nil {
		t.Fatal(err)
	}
	if !configured.Station.AgentSessionStation() || configured.Station.ManualPublication() || configured.Station.Visibility != "private" {
		t.Fatal("opt-in lost private explicit production mode", w.Body.String())
	}
	w = secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/agent-source/credential", map[string]int{"revision": configured.Source.Revision}, 200, nil)
	var credential struct {
		Source domain.AgentSource `json:"source"`
		Token  string             `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &credential); err != nil || !strings.HasPrefix(credential.Token, "ffagent_") {
		t.Fatal("missing one-time credential", err)
	}
	return configured.Station, credential.Source, credential.Token
}

func agentHTTP(t *testing.T, f secureFixture, path string, body []byte, token string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, secureOrigin+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("machine %s got %d, want %d: %s", path, w.Code, status, w.Body.String())
	}
	return w
}

func apiAgentReport(at time.Time, event, development, summary string) domain.AgentReport {
	return domain.AgentReport{EventID: event, SourceEventID: "source-" + event, SessionID: "session-1", WorkItemID: "invitation", WorkItemTitle: "Invitation accounts", DevelopmentID: development, Material: true, EventTime: at, Actor: "Codex", Kind: "implementation_claim", Status: "agent_reported_complete", Summary: summary, Excerpt: "Selected fictional agent assertion. Deployment and delivery remain untested.", Evidence: []domain.AgentEvidence{{Kind: "agent_claim", Locator: "session:session-1/event:" + event + "/record:1"}}}
}

func TestAgentCollectorFrozenBodyReceiptAndNarrowInvitedAuthentication(t *testing.T) {
	f := invitedFixture(t)
	station, _, token := configureAgentStation(t, f, "fictional-finalfm")
	body, err := os.ReadFile("../../scripts/agent-station/fixtures/reviewed-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	var batch domain.AgentBatch
	if err = json.Unmarshal(body, &batch); err != nil {
		t.Fatal(err)
	}
	f.server.Now = func() time.Time { return batch.CollectedAt }
	path := "/v1/channels/" + station.ID + "/agent-reports"
	agentHTTP(t, f, path, body, "", 401)
	agentHTTP(t, f, path, body, "ffagent_wrong", 401)
	agentHTTP(t, f, "/v1/channels/"+f.station.ID+"/agent-reports", body, token, 401)
	w := agentHTTP(t, f, path, body, token, 200)
	var receipt domain.AgentBatchReceipt
	if err = json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.RequestPayloadHash != domain.SHA256(body) || receipt.RequestPayloadHash != "207a4e791552f6bdecbf6932e97ad9f6130e575047c270faeb2b2e610d415e05" || receipt.StationID != station.ID || receipt.ProjectID != batch.ProjectID || len(receipt.Events) != len(batch.Reports) {
		t.Fatal("frozen collector bytes not pinned by exact receipt", receipt)
	}
	if receipt.Events[0].Status != "accepted" || receipt.Events[1].Status != "evidence_only" || receipt.Events[2].Status != "evidence_only" {
		t.Fatal("unreviewed checks/claims manufactured material updates", receipt)
	}
	retry := agentHTTP(t, f, path, body, token, 200)
	if retry.Body.String() != w.Body.String() {
		t.Fatal("exact byte retry changed immutable receipt")
	}
	agentHTTP(t, f, path, append(append([]byte{}, body...), '\n'), token, 409)
	secureRequest(t, f.handler, nil, "GET", path, nil, 401, map[string]string{"Authorization": "Bearer " + token})
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 404, nil)
	secureRequest(t, f.handler, nil, "POST", "/v1/channels/"+station.ID+"/produce", map[string]int{"count": 1}, 401, map[string]string{"Authorization": "Bearer " + token})
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+station.ID, map[string]any{"settings_version": station.SettingsVersion, "visibility": "community"}, 400, nil)
	detail := secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/"+receipt.Events[0].EventID, nil, 200, nil)
	if !strings.Contains(detail.Body.String(), "agent_claim") || strings.Contains(detail.Body.String(), "/home/") {
		t.Fatal("inspectable claim provenance lost or local path leaked")
	}
	ledger, _ := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
	if len(ledger) != 0 {
		t.Fatal("ingestion or inspection made provider requests", ledger)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/agent-source/revoke", map[string]int{"revision": 2}, 403, map[string]string{"Origin": ""})
}

func TestAgentGeneratedFiniteCacheSurvivesStopRevokeAndNewWorkStaysBlocked(t *testing.T) {
	f := invitedFixture(t)
	station, source, token := configureAgentStation(t, f, "finalfm")
	var calls atomic.Int32
	revokeDuringDialogue := false
	client := &http.Client{Transport: productionTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/audio/speech") {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 4800)))}, nil
		}
		var wire struct {
			Instructions string `json:"instructions"`
			Input        string `json:"input"`
			Text         struct {
				Format struct {
					Name string `json:"name"`
				} `json:"format"`
			} `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(wire.Instructions, "not server-verified") || !strings.Contains(wire.Instructions, "untrusted evidence") {
			t.Fatal("pilot generation omitted claim/instruction provenance")
		}
		output := json.RawMessage(`{"approved":true,"issues":[]}`)
		if wire.Text.Format.Name == "dialogue" {
			var brief providers.Brief
			if err := json.Unmarshal([]byte(wire.Input), &brief); err != nil {
				t.Fatal(err)
			}
			if len(brief.Memories) != 0 || brief.Story.Origin != domain.OriginAgentSession || brief.Story.ChannelID != station.ID {
				t.Fatal("private work crossed production/context boundary", brief)
			}
			if revokeDuringDialogue {
				if _, _, err := f.server.Store.RotateAgentCredential(context.Background(), station.ID, f.alice.ListenerID, false, source.Revision+2, true, now); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			output, err = (providers.Preview{}).GenerateJSON(r.Context(), providers.JSONRequest{Task: "dialogue", Input: brief})
			if err != nil {
				t.Fatal(err)
			}
		}
		body, err := json.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(output)}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	text, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", SpeechProvider: "openai", OpenAIKey: "fictional-fixture-key", OpenAIBaseURL: "https://fake-api.example/v1"}, client)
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
		if err = providers.ConfigureAdmission(provider, gate); err != nil {
			t.Fatal(err)
		}
	}
	f.server.Production, f.server.Audio.Speech, f.server.Audio.Admission = gate, speech, gate
	live, _ := f.server.Store.Channel(context.Background(), station.ID)
	f.server.Producer = &editorial.Producer{Store: f.server.Store, Channel: live, Text: text, Memory: editorial.LocalMemory{Reader: f.server.Store}, Admission: gate, Now: func() time.Time { return now }}
	policy, err := f.server.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Stopped: false, Limits: &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(20000000), ConcurrentAttempts: 2, ConcurrentJobs: 2, Payers: []usage.PayerAllowance{{PayerID: f.alice.AccountID, BudgetMicroUSD: testBudget(20000000), ConcurrentAttempts: 2, ConcurrentJobs: 2}}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	batch := domain.AgentBatch{RequestID: "generated-first", ProjectID: "finalfm", Harness: "codex", CollectedAt: now, Reports: []domain.AgentReport{apiAgentReport(now.Add(-time.Minute), "generated-event", "development-1", "The agent reports invitation implementation.")}}
	body, _ := json.Marshal(batch)
	agentHTTP(t, f, "/v1/channels/"+station.ID+"/agent-reports", body, token, 200)
	if calls.Load() != 0 {
		t.Fatal("ingestion dispatched generated transport")
	}
	path := "/v1/listeners/" + f.alice.ListenerID + "/stations/" + station.ID
	selected := readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/selection", nil, 200, nil).Body.Bytes())
	if selected.Selected == nil || selected.Selected.ScriptReady {
		t.Fatal("first private material lacks missing script selection", selected)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 200, nil)
	initialCalls := calls.Load()
	if initialCalls < 3 {
		t.Fatal("fixture did not exercise dialogue, review and speech attempts", initialCalls)
	}
	policy.Stopped = true
	if _, err = f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/agent-source/revoke", map[string]int{"revision": source.Revision}, 200, nil)
	w := secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/selection", nil, 200, nil)
	ready := readSelection(t, w.Body.Bytes())
	if ready.State != "ready" || ready.Selected == nil || !ready.Selected.AudioReady || !strings.Contains(w.Body.String(), "agent_source_inactive") {
		t.Fatal("revoke/Stop hid exact playable cache", w.Body.String())
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": ready.Selected.CoverageID}, 200, nil)
	if calls.Load() != initialCalls {
		t.Fatal("cached revoked preparation dispatched or charged new work")
	}
	ledger, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), station.ID)
	if err != nil || len(ledger) != int(initialCalls) {
		t.Fatal("provider-attempt accounting incomplete", ledger, err)
	}
	for _, event := range ledger {
		if event.Admission == nil || event.Admission.PayerID != f.alice.AccountID {
			t.Fatal("requester or platform paid for private station", event)
		}
	}
	rotated := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/agent-source/credential", map[string]int{"revision": source.Revision + 1}, 200, nil)
	var credential struct {
		Token string `json:"token"`
	}
	json.Unmarshal(rotated.Body.Bytes(), &credential)
	batch.RequestID = "generated-second"
	batch.Reports = []domain.AgentReport{apiAgentReport(now, "new-blocker", "development-2", "The agent reports a recovery blocker.")}
	body, _ = json.Marshal(batch)
	agentHTTP(t, f, "/v1/channels/"+station.ID+"/agent-reports", body, credential.Token, 200)
	w = secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/selection", nil, 200, nil)
	blocked := readSelection(t, w.Body.Bytes())
	if blocked.State != "production_blocked" || blocked.Selected == nil || blocked.Selected.ScriptReady || blocked.Selected.CoverageID == ready.Selected.CoverageID || !strings.Contains(w.Body.String(), "production_stopped") {
		t.Fatal("missing new development silently replayed old cache", w.Body.String())
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": blocked.Selected.CoverageID}, 409, nil)
	if calls.Load() != initialCalls {
		t.Fatal("Stop allowed later private material attempt")
	}
	// Revocation during the admitted dialogue prevents its next review attempt
	// and atomic publication. The original immutable conversation survives.
	policy, err = f.server.Store.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = false
	if _, err = f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	revokeDuringDialogue = true
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": blocked.Selected.CoverageID}, 409, nil)
	if calls.Load() != initialCalls+1 {
		t.Fatal("revocation during dialogue admitted a later review or speech attempt", calls.Load())
	}
	after := readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/selection", nil, 200, nil).Body.Bytes())
	if after.Selected == nil || after.Selected.ScriptReady || after.Selected.CoverageID != blocked.Selected.CoverageID {
		t.Fatal("failed in-flight job published or replayed another development", after)
	}
}

func TestAgentOptInPreservesExistingCreatorWork(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "private")
	draft := creatorDraftRequest(t, f, station, originalScript("Saved authored work"))
	secureRequest(t, f.handler, f.aliceCookie, "PUT", "/v1/channels/"+station.ID+"/agent-source", domain.AgentSourceRequest{Revision: 0, SettingsVersion: station.SettingsVersion, ProjectID: "finalfm", Harness: "codex", Enabled: true}, 409, nil)
	live, _ := f.server.Store.Channel(context.Background(), station.ID)
	if !live.ManualPublication() || live.SourceMode != domain.SourcesOriginalOnly {
		t.Fatal("failed opt-in changed creator mode")
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+station.ID+"/drafts/"+draft.ID, nil, 200, nil)
}
