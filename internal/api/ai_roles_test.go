package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func attachRoleAdditionsToAdmittedFixture(t *testing.T, s *api.Server, role domain.AIRole, additional string) {
	t.Helper()
	writer := s.Producer.Text
	registry := providers.NewRegistry()
	registry.RegisterText("openai", func(providers.Config, *http.Client) (providers.TextProvider, error) { return writer, nil })
	settings, state, err := s.Store.InitializeModelSettings(context.Background(), writer.Info(), providers.DisabledSpeech{}.Info(), now)
	if err != nil {
		t.Fatal(err)
	}
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{role: {AdditionalInstructions: additional}}
	settings.Roles = state.Roles
	runtime, err := providers.NewRuntime(registry, providers.Config{TextProvider: "openai", SpeechProvider: "none", OpenAIKey: "fixture"}, nil, s.Store, s.Production, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	s.Models, s.Producer.Models, s.Audio.Models = runtime, runtime, runtime
}

func TestRoleAdditionsKeepCreatorAndAssistantAdmissionCapabilities(t *testing.T) {
	t.Run("creator", func(t *testing.T) {
		var instructions string
		f := generatedDraftFixture(t, func(request *http.Request, n int) error {
			if n == 1 {
				var body struct {
					Instructions string `json:"instructions"`
				}
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					return err
				}
				instructions = body.Instructions
			}
			return nil
		}, true)
		attachRoleAdditionsToAdmittedFixture(t, f.server, domain.RoleWriter, "Use concrete authored details.")
		w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+f.station.ID+"/draft-generations", f.request, 202, nil)
		result := waitGeneration(t, f, generationResponse(t, w.Body).ID)
		if result.Status != "succeeded" || f.calls.Load() != 2 || !strings.Contains(instructions, "Use concrete authored details.") {
			t.Fatal("writer additions hid production admission", result, f.calls.Load(), instructions)
		}
	})
	t.Run("assistant", func(t *testing.T) {
		var instructions string
		f, station, calls := stationSetupFixture(t, func(request *http.Request, _ int) {
			var body struct {
				Instructions string `json:"instructions"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			instructions = body.Instructions
		}, false)
		attachRoleAdditionsToAdmittedFixture(t, f.server, domain.RoleAssistant, "Explain one useful default.")
		request := domain.StationSetupRequest{RequestID: "role-assistant", SettingsVersion: station.SettingsVersion, Prompt: "A concise science station."}
		w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/setup-suggestions", request, 202, nil)
		var receipt domain.StationSetupSuggestion
		if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
			t.Fatal(err)
		}
		result := waitStationSetup(t, f, station, receipt.ID)
		if result.Status != "succeeded" || calls.Load() != 1 || !strings.Contains(instructions, "Explain one useful default.") {
			t.Fatal("assistant additions hid production admission", result, calls.Load(), instructions)
		}
	})
}

func TestBlockedGroupingRoleKeepsExactPreviewPlaybackAvailable(t *testing.T) {
	for _, blocked := range []string{"stop", "unconfigured", "expired", "budget"} {
		t.Run(blocked, func(t *testing.T) {
			s, h := setup(t, providers.DisabledSpeech{})
			var calls atomic.Int32
			client := &http.Client{Transport: productionTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("blocked grouping must not dispatch")
			})}
			gate := &usage.Gate{Repository: s.Store, Now: func() time.Time { return now }}
			s.Production, s.Producer.Admission, s.Audio.Admission = gate, gate, gate
			runtime := attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture"}, client)
			settings, state, _ := s.Store.ModelSettings(context.Background())
			grouping := domain.ModelSelection{Provider: "openai", Model: "gpt-5.6-luna"}
			pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleGrouping: {Model: &grouping}})
			if err != nil {
				t.Fatal(err)
			}
			runtime.Publish(settings.Revision+1, pair, state.SpeechIdentities)
			if blocked != "unconfigured" && blocked != "stop" {
				start, end := now.Add(-time.Hour), now.Add(time.Hour)
				if blocked == "expired" {
					start, end = now.Add(-2*time.Hour), now.Add(-time.Hour)
				}
				limits := &usage.ProductionLimits{PeriodStart: start, PeriodEnd: end, BudgetMicroUSD: testBudget(1000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(0), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
				if _, err := s.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: limits}, 1); err != nil {
					t.Fatal(err)
				}
			} else if blocked == "unconfigured" {
				if _, err := s.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{}, 1); err != nil {
					t.Fatal(err)
				}
			}
			request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/blocked-grouping", Publisher: "Example", Title: "Fictional AI researchers report a bounded experiment", Excerpt: "A concise fictional report.", PublishedAt: now.Add(-time.Hour)}}}, 200)
			path := "/v1/listeners/alice/stations/ai-tech"
			selection := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
			if selection.Selected == nil {
				t.Fatal("missing preview selection")
			}
			prepared := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]string{"expected_coverage_id": selection.Selected.CoverageID}, 200))
			if prepared.Segment.Review != "source-excerpt-preview" || prepared.Segment.ID == "" || calls.Load() != 0 {
				t.Fatal("optional AI blocked preview or dispatched", prepared, calls.Load())
			}
		})
	}
}

func TestAIRoleSettingsCustomModelsInstructionsCASAndPricing(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	var calls atomic.Int32
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet {
			return modelListResponse(request, providers.DefaultOpenAITextModel), nil
		}
		calls.Add(1)
		return nil, errors.New("settings must never dispatch")
	})}
	runtime := attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture", AnthropicKey: "fixture"}, client)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	initial := decodeModels(t, secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin))
	if len(initial.Roles) != 7 || len(initial.Active.Roles) != 7 {
		t.Fatal("missing text roles", initial.Roles, initial.Active.Roles)
	}
	for _, role := range initial.Roles {
		if !strings.Contains(role.CoreInstructions, "cannot override") || initial.Active.Roles[role.ID].Name != "preview" {
			t.Fatal("missing locked instructions/default role", role)
		}
	}
	writer := domain.ModelSelection{Provider: "openai", Model: "gpt-5.6-luna"}
	reviewer := domain.ModelSelection{Provider: "anthropic", Model: "claude-sonnet-5-5"}
	roles := map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Model: &writer, AdditionalInstructions: "Use concrete examples."}, domain.RoleReviewer: {Model: &reviewer, AdditionalInstructions: "Check dates."}, domain.RoleJudge: {AdditionalInstructions: strings.Repeat("音", 2000)}}
	body := modelUpdate(1, initial.Settings.Text, initial.Settings.Speech, false).(map[string]any)
	body["roles"] = roles
	setFixtureModelRates(t, s, writer, reviewer)
	updated := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if updated.Settings.Revision != 2 || updated.Active.Roles[domain.RoleWriter].Model != writer.Model || updated.Active.Roles[domain.RoleReviewer].Name != "anthropic" || updated.Active.Roles[domain.RoleJudge].Name != "preview" || updated.Settings.Roles[domain.RoleWriter].AdditionalInstructions != "Use concrete examples." {
		t.Fatal("role save did not resolve/reload settings", updated)
	}
	old := runtime.Pin(context.Background())
	secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 409, admin)
	for _, bad := range []map[domain.AIRole]domain.RoleModelSettings{{"speech": {}}, {domain.RoleMatcher: {AdditionalInstructions: strings.Repeat("a", 2001)}}} {
		body["revision"], body["roles"] = 2, bad
		w := secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 400, admin)
		if !strings.Contains(w.Body.String(), "invalid_instructions") {
			t.Fatal(w.Body.String())
		}
	}
	var prices struct {
		Models []struct {
			Role     string `json:"role"`
			Model    string `json:"model"`
			Rate     any    `json:"rate"`
			Tracking bool   `json:"tracking_available"`
		} `json:"models"`
	}
	w := secureRequest(t, h, nil, "GET", "/v1/settings/pricing", nil, 200, admin)
	if json.Unmarshal(w.Body.Bytes(), &prices) != nil {
		t.Fatal(w.Body.String())
	}
	found := map[string]bool{}
	for _, price := range prices.Models {
		if price.Role == "Writer" || price.Role == "Reviewer" {
			if price.Rate == nil || !price.Tracking {
				t.Fatal("explicit native rate or tracking lost", price)
			}
			found[price.Role] = true
		}
	}
	if len(found) != 2 {
		t.Fatal("pricing did not show separate active role models", prices)
	}
	// Old clients leave role overrides intact; explicit empty map clears them.
	legacy := modelUpdate(2, writer, initial.Settings.Speech, false)
	retained := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, legacy, 200, admin))
	if retained.Settings.Roles[domain.RoleReviewer].Model.Model != reviewer.Model {
		t.Fatal("legacy save cleared role override")
	}
	body = modelUpdate(3, writer, initial.Settings.Speech, false).(map[string]any)
	body["roles"] = map[domain.AIRole]domain.RoleModelSettings{}
	cleared := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if len(cleared.Settings.Roles) != 0 || cleared.Active.Roles[domain.RoleReviewer].Model != writer.Model {
		t.Fatal("follow-default reset failed", cleared)
	}
	if s.Producer.TextProviderFor(old, domain.RoleReviewer).Info().Model != reviewer.Model || s.Producer.MatcherProvider(old).Info().Name != "preview" || s.Producer.JudgeProvider(old).Info().Name != "preview" {
		t.Fatal("role getters lost pinned models")
	}
	if calls.Load() != 0 {
		t.Fatal("model/instruction/pricing save dispatched", calls.Load())
	}
	events, _ := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	if len(events) != 0 {
		t.Fatal("settings created paid work")
	}
}
