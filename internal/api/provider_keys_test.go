package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func TestAIProviderStatusUsesDeploymentKeysAndRejectsKeyWrites(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	var logs bytes.Buffer
	s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	const key = "fixture-deployment-sensitive-key"
	t.Setenv("FINALFM_TEXT_PROVIDER", "preview")
	t.Setenv("FINALFM_SPEECH_PROVIDER", "none")
	t.Setenv("GEMINI_API_KEY", key)
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("FINALFM_COMPATIBLE_API_KEY", "")
	t.Setenv("FINALFM_PROVIDER_KEY_MY_VENDOR", key)
	// Catalog refresh is incidental to key-status inspection. Keep this fixture
	// offline even though it deliberately configures a deployment-style key.
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet {
			t.Errorf("key-status inspection requested generation: %s", request.Method)
		}
		return nil, errors.New("offline provider-key fixture")
	})}
	attachModelRuntime(t, s, providers.ConfigFromEnv(), client)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	path := modelSettingsPath + "/providers/my-vendor"
	body := providerEntryBody("My vendor", "https://fixture.invalid", "")
	secureRequest(t, h, nil, "PUT", path, body, 200, admin)
	missing := providerEntryBody("Missing", "https://missing.invalid", "")
	secureRequest(t, h, nil, "PUT", modelSettingsPath+"/providers/missing", missing, 200, admin)
	response := secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin)
	var value struct {
		Keys      []providers.ProviderStatus     `json:"provider_keys"`
		Providers []providers.ProviderDefinition `json:"providers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]providers.ProviderStatus{}
	for _, status := range value.Keys {
		statuses[status.Provider] = status
	}
	for _, id := range []string{"gemini", "my-vendor"} {
		if status := statuses[id]; status.KeySource != "deployment" || !status.Ready || status.KeyEnv != providers.ProviderKeyEnv(id) {
			t.Fatal("deployment status missing", status)
		}
	}
	for _, id := range []string{"openai", "anthropic", "openai-compatible", "missing"} {
		if status := statuses[id]; status.KeySource != "none" || status.Ready || status.KeyEnv != providers.ProviderKeyEnv(id) {
			t.Fatal("missing status incorrect", status)
		}
	}
	for _, provider := range value.Providers {
		if provider.KeyEnv != providers.ProviderKeyEnv(provider.ID) {
			t.Fatal("entry env name missing", provider)
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rejected := secureRequest(t, h, nil, method, path, map[string]any{"revision": 1, "api_key": key}, 400, admin)
		if strings.Contains(rejected.Body.String(), key) {
			t.Fatal("key write rejection echoed input")
		}
	}
	if strings.Contains(response.Body.String()+logs.String(), key) {
		t.Fatal("provider status or request logs exposed a key")
	}
	rows, err := s.Store.ProviderCredentialRevisions(context.Background())
	if err != nil || len(rows) != 0 {
		t.Fatal("provider settings wrote retired credentials", rows, err)
	}
}

func TestModelSaveRequiresPriceAndStoresExistingOverridesAtomically(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "gpt-fresh-model"}}})
	}))
	defer upstream.Close()
	runtime := attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture", OpenAIBaseURL: upstream.URL + "/v1"}, upstream.Client())
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	text := providers.ModelSelection{Provider: "openai", Model: "gpt-fresh-model"}
	body := modelUpdate(1, text, providers.ModelSelection{Provider: "none"}, false).(map[string]any)
	unpriced := secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 409, admin)
	if !strings.Contains(unpriced.Body.String(), "model_unpriced") || runtime.Current().Text.Info().Name != "preview" {
		t.Fatal("unpriced selection accepted", unpriced.Body.String())
	}
	pair, err := runtime.Prepare(text, providers.ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	info := pair.Text.Info()
	rate := usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "2", OutputPerMillion: "8", CachedInputPerMillion: "0.5"}
	body["pricing_version"], body["rates"] = 9, []usage.Rate{rate}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 409, admin)
	body["pricing_version"] = 1
	body["rates"] = []map[string]any{{"provider": info.Name, "model": info.Model, "namespace": info.Namespace, "input_per_million": 2, "output_per_million": 8}}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 400, admin)
	body["rates"] = []usage.Rate{rate}
	updated := decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 200, admin))
	if updated.Settings.Revision != 2 || runtime.Current().Text.Info() != info {
		t.Fatal("model selection not published")
	}
	prices, err := s.Store.PricingSettings(context.Background())
	actual := prices.Rate(usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}, now)
	if err != nil || prices.Version != 2 || actual == nil || actual.InputPerMillion != "2" || actual.Source != "Custom rate" {
		t.Fatal("rate not saved to existing pricing mechanism", prices, err)
	}
	secureRequest(t, h, nil, "PUT", modelSettingsPath, body, 409, admin)
	current, _ := s.Store.PricingSettings(context.Background())
	if current.Version != prices.Version {
		t.Fatal("stale model save changed prices")
	}
}
