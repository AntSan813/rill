package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AntSan813/rill/internal/credentials"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func providerEntryBody(id, base, key string) map[string]any {
	return map[string]any{"revision": 0, "name": id, "api_type": "openai-compatible", "base_url": base, "limits": map[string]any{"max_attempts": 2, "max_retry_wait_seconds": 12}}
}

func TestProviderEntryCRUDIndependentSelectionsPricesAndRemovalGuard(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	var generated atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"data":[{"id":"shared-model"}]}`)
			return
		}
		generated.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer upstream.Close()
	t.Setenv("FINALFM_PROVIDER_KEY_DEEPSEEK", "deepseek-sensitive-key")
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "openrouter-sensitive-key")
	config := providers.ConfigFromEnv()
	config.TextProvider, config.SpeechProvider = "preview", "none"
	config.AllowPrivateCompatibleEndpoints = true
	runtime := attachModelRuntime(t, s, config, upstream.Client())
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	for _, id := range []string{"deepseek", "openrouter"} {
		response := secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/"+id, providerEntryBody(id, upstream.URL+"/"+id, id+"-sensitive-key"), 200, admin)
		if strings.Contains(response.Body.String(), "sensitive-key") {
			t.Fatal("entry key echoed", response.Body.String())
		}
	}
	var value struct {
		Providers []providers.ProviderDefinition `json:"providers"`
		Presets   []providers.ProviderPreset     `json:"provider_presets"`
	}
	response := secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin)
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || len(value.Providers) != 6 || len(value.Presets) != 6 {
		t.Fatal("provider list/presets missing", value, err)
	}
	for _, id := range []string{"deepseek", "openrouter"} {
		found := false
		for _, entry := range value.Providers {
			if entry.ID == id {
				found = entry.Revision == 1 && entry.KeySource == "deployment" && entry.Ready
			}
		}
		if !found {
			t.Fatal("new entry status missing", value)
		}
	}
	selected := providers.ModelSelection{Provider: "deepseek", Model: "shared-model"}
	roleModel := providers.ModelSelection{Provider: "openrouter", Model: "shared-model"}
	roles := map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Model: &roleModel}}
	body := modelUpdate(1, selected, providers.ModelSelection{Provider: "none"}, false).(map[string]any)
	body["roles"] = roles
	response = secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 409, admin)
	if !strings.Contains(response.Body.String(), "model_unpriced") {
		t.Fatal("custom selection allowed unknown price", response.Body.String())
	}
	body["pricing_version"] = 1
	body["rates"] = []usage.Rate{{Provider: "deepseek", Model: "shared-model", Namespace: domain.Hash(upstream.URL + "/deepseek"), InputPerMillion: "1", OutputPerMillion: "2", CachedInputPerMillion: "0"}, {Provider: "openrouter", Model: "shared-model", Namespace: domain.Hash(upstream.URL + "/openrouter"), InputPerMillion: "3", OutputPerMillion: "4", CachedInputPerMillion: "0"}}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin)
	for _, id := range []string{"deepseek", "openrouter"} {
		response := secureRequest(t, h, nil, "DELETE", modelSettingsPath+"/providers/"+id, map[string]any{"revision": 1}, 409, admin)
		if !strings.Contains(response.Body.String(), "provider_in_use") {
			t.Fatal("in-use provider removed", response.Body.String())
		}
	}
	edit := providerEntryBody("DeepSeek renamed", upstream.URL+"/deepseek", "")
	edit["revision"] = 1
	secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/deepseek", edit, 200, admin)
	loaded, err := credentials.LoadProviders(context.Background(), s.Store)
	if err != nil || loaded["deepseek"].Definition.Name != "DeepSeek renamed" {
		t.Fatal("provider edit discarded metadata", loaded, err)
	}
	if runtime.Current().Text.Info().Name != "deepseek" || runtime.Current().TextProviderFor(domain.RoleReviewer).Info().Name != "openrouter" {
		t.Fatal("provider update changed selected operation identity")
	}
	clear := modelUpdate(2, providers.ModelSelection{Provider: "preview"}, providers.ModelSelection{Provider: "none"}, false).(map[string]any)
	clear["roles"] = map[string]any{}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, clear, 200, admin)
	secureRequest(t, h, nil, "DELETE", modelSettingsPath+"/providers/deepseek", map[string]any{"revision": 2}, 200, admin)
	secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/deepseek", edit, 409, admin)
	for _, entry := range runtime.ProviderDefinitions() {
		if entry.ID == "deepseek" {
			t.Fatal("removed provider still listed")
		}
	}
	loaded, err = credentials.LoadProviders(context.Background(), s.Store)
	if err != nil || !loaded["deepseek"].Removed {
		t.Fatal("removed provider resurrects on restart", loaded, err)
	}
	if generated.Load() != 0 {
		t.Fatal("provider configuration generated content", generated.Load())
	}
	oldRows, err := s.Store.ProviderCredentialRevisions(context.Background())
	if err != nil || len(oldRows) != 0 {
		t.Fatal("dynamic providers wrote old credential tables", oldRows, err)
	}
}

func TestProviderEntrySocketAuthorityAndSSRF(t *testing.T) {
	s, client, _ := operatorFixture(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); fmt.Fprint(w, `{"data":[]}`) }))
	defer upstream.Close()
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true}, upstream.Client())
	body := providerEntryBody("DeepSeek", upstream.URL, "operator-entry-sensitive-key")
	path := modelSettingsPath + "/providers/deepseek"
	operatorRequest(t, client, "PUT", path, body, 200)
	user, err := s.Auth.CreateAccount(context.Background(), "provider-entry-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, s, s.Handler(), user)
	forged := map[string]string{"X-FinalFM-Admin": "true"}
	for _, method := range []string{"PUT", "DELETE"} {
		secureRequest(t, s.Handler(), nil, method, path, body, 401, forged)
		secureRequest(t, s.Handler(), cookie, method, path, body, 403, forged)
	}
	operatorRequest(t, client, "DELETE", path, map[string]any{"revision": 1}, 200)
	// Operator permission does not waive the default public endpoint policy.
	local, h := setup(t, providers.DisabledSpeech{})
	attachModelRuntime(t, local, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, upstream.Client())
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	before := calls.Load()
	for _, apiType := range []string{"openai-compatible", "openai", "anthropic", "gemini"} {
		blocked := providerEntryBody("Private", upstream.URL, "private-entry-sensitive-key")
		blocked["api_type"] = apiType
		secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/custom-"+apiType, blocked, 400, admin)
	}
	if calls.Load() != before {
		t.Fatal("blocked admin endpoint reached private server")
	}
	rows, err := local.Store.ProviderEntries(context.Background())
	if err != nil || len(rows) != 0 {
		t.Fatal("failed validation wrote entry", rows, err)
	}
}

func TestProviderEndpointEditRetainsExactSpeechIdentityAfterSwitchAndRestart(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	upstream := func() *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"models":[]}`) }))
		t.Cleanup(server.Close)
		return server
	}
	a, b := upstream(), upstream()
	config := providers.Config{TextProvider: "preview", SpeechProvider: "gemini", SpeechModel: "gemini-fixture-tts", GeminiKey: "fixture-voice-secret", GeminiBaseURL: a.URL, AllowPrivateCompatibleEndpoints: true}
	runtime := attachModelRuntime(t, s, config, a.Client())
	before := runtime.Current().Speech.Info()
	prices, err := s.Store.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	prices.Rates = []usage.Rate{{Provider: "gemini", Model: before.Model, Namespace: domain.Hash(b.URL), InputPerMillion: "1", OutputPerMillion: "2", CachedInputPerMillion: "0"}}
	if _, err := s.Store.SavePricing(context.Background(), prices, prices.Version); err != nil {
		t.Fatal(err)
	}
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	body := map[string]any{"revision": 0, "name": "Gemini", "api_type": "gemini", "base_url": b.URL, "limits": map[string]any{"max_attempts": 3, "max_retry_wait_seconds": 60}}
	secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/gemini", body, 200, admin)
	changed := runtime.Current().Speech.Info()
	if changed.Namespace != domain.Hash(b.URL) || changed == before {
		t.Fatal("speech endpoint did not change", changed)
	}
	settings, state, err := s.Store.ModelSettings(context.Background())
	if err != nil || settings.Revision != 2 || len(state.SpeechIdentities) != 2 || state.SpeechIdentities[0] != before || state.SpeechIdentities[1] != changed {
		t.Fatal("endpoint identity did not commit with provider", settings, state, err)
	}
	if len(runtime.SpeechHistory()) != 2 {
		t.Fatal("active endpoint identity missing from runtime history")
	}
	// A later model switch must retain cached recording identities from both addresses.
	secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(settings.Revision, settings.Text, providers.ModelSelection{Provider: "none"}, false), 200, admin)
	settings, state, err = s.Store.ModelSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := credentials.LoadProviders(context.Background(), s.Store)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := providers.NewRuntimeWithEntries(providers.NewRegistry(), config, a.Client(), nil, nil, settings, state, saved)
	if err != nil {
		t.Fatal(err)
	}
	found := map[providers.Info]bool{}
	for _, info := range restored.SpeechHistory() {
		found[info] = true
	}
	if !found[before] || !found[changed] || !found[providers.DisabledSpeech{}.Info()] {
		t.Fatal("cached endpoint identity lost after switch/restart", restored.SpeechHistory())
	}
	audits, err := s.Store.SystemSettingsRevisions(context.Background(), store.ProductionModelsSetting, 50)
	if err != nil || len(audits) != 2 || audits[1].Action != "provider-identity" {
		t.Fatal("endpoint identity lacks admin audit", audits, err)
	}
}

func TestProviderEndpointEditRejectsFullHistoryBeforePersisting(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"models":[]}`) }))
	defer server.Close()
	config := providers.Config{TextProvider: "preview", SpeechProvider: "gemini", GeminiKey: "voice-sensitive-key", GeminiBaseURL: server.URL, AllowPrivateCompatibleEndpoints: true}
	runtime := attachModelRuntime(t, s, config, server.Client())
	settings, state, err := s.Store.ModelSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for len(state.SpeechIdentities) < domain.MaxSpeechIdentities {
		info := runtime.Current().Speech.Info()
		info.Namespace = domain.Hash(fmt.Sprint(len(state.SpeechIdentities)))
		state.SpeechIdentities = append(state.SpeechIdentities, info)
	}
	settings, state, err = s.Store.SaveModelSettings(context.Background(), settings.Revision, state, "", true, now)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(settings.Revision, runtime.Current(), state.SpeechIdentities)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	body := map[string]any{"revision": 0, "name": "Gemini", "api_type": "gemini", "base_url": server.URL + "/new", "limits": map[string]any{"max_attempts": 3, "max_retry_wait_seconds": 60}}
	response := secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/gemini", body, 409, admin)
	if !strings.Contains(response.Body.String(), "model_history_full") {
		t.Fatal("full history did not produce actionable conflict", response.Body.String())
	}
	rows, err := s.Store.ProviderEntries(context.Background())
	if err != nil || len(rows) != 0 || runtime.Current().Speech.Info().Namespace != domain.Hash(server.URL) {
		t.Fatal("full history changed provider", rows, err)
	}
}
