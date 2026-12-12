package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func entryFixture(id, name, apiType, base string) ProviderDefinition {
	return ProviderDefinition{ID: id, Name: name, APIType: apiType, BaseURL: base, Limits: DefaultProviderLimits()}
}

func TestProviderPresetsAndDefinitionValidation(t *testing.T) {
	presets := ProviderPresets()
	if len(presets) != 6 {
		t.Fatal("missing provider presets", presets)
	}
	expected := map[string]string{"anthropic": "anthropic", "openai": "openai", "gemini": "gemini", "deepseek": "openai-compatible", "openrouter": "openai-compatible", "custom": "openai-compatible"}
	for _, preset := range presets {
		if expected[preset.ID] != preset.APIType || preset.Limits.RequestsPerMinute != nil || preset.Limits.MaxAttempts != 3 || preset.Limits.MaxRetryWaitSeconds != 60 {
			t.Fatal("invalid preset", preset)
		}
		if preset.ID == "deepseek" && preset.BaseURL != "https://api.deepseek.com" || preset.ID == "openrouter" && preset.BaseURL != "https://openrouter.ai/api/v1" {
			t.Fatal("incorrect preset endpoint", preset)
		}
	}
	value := entryFixture("deepseek", "DeepSeek", "openai-compatible", "https://api.deepseek.com")
	if err := ValidateProviderDefinition(value, false); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*ProviderDefinition){
		func(v *ProviderDefinition) { v.RequestOptions.DataCollection = "sometimes" },
		func(v *ProviderDefinition) { v.APIType = "anthropic"; v.RequestOptions.ZeroDataRetention = true },
		func(v *ProviderDefinition) { v.ID = "preview" }, func(v *ProviderDefinition) { v.ID = "with space" }, func(v *ProviderDefinition) { v.Name = "" }, func(v *ProviderDefinition) { v.APIType = "unknown" }, func(v *ProviderDefinition) { v.BaseURL = "http://api.deepseek.com" }, func(v *ProviderDefinition) { v.BaseURL = "https://user:secret@example.com" }, func(v *ProviderDefinition) { v.BaseURL = "https://example.com?key=secret" }, func(v *ProviderDefinition) { v.Limits.MaxAttempts = 0 }, func(v *ProviderDefinition) { v.Limits.MaxAttempts = 11 }, func(v *ProviderDefinition) { v.Limits.MaxRetryWaitSeconds = 601 }, func(v *ProviderDefinition) { rpm := .001; v.Limits.RequestsPerMinute = &rpm },
	} {
		bad := value
		change(&bad)
		if err := ValidateProviderDefinition(bad, false); err == nil {
			t.Fatalf("invalid definition accepted: %+v", bad)
		}
	}
}

func TestProviderEditPreservesActiveOperationEffort(t *testing.T) {
	runtime, state := runtimeFixture(t, Config{TextProvider: "anthropic", SpeechProvider: "none", AnthropicKey: "fixture"}, nil, nil, nil)
	pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}})
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(2, pair, state.SpeechIdentities)
	pinned := runtime.Pin(context.Background())
	value := entryFixture("anthropic", "Anthropic", "anthropic", "https://api.anthropic.com/v1")
	value.Limits.MaxAttempts = 4
	if err := runtime.SetEntries(map[string]ProviderEntry{"anthropic": {Definition: &value}}); err != nil {
		t.Fatal(err)
	}
	before, _ := SnapshotFromContext(pinned)
	if before.Efforts[domain.RoleWriter] != "low" || runtime.Current().Efforts[domain.RoleWriter] != "low" {
		t.Fatal("editing the provider dropped the operation effort", before.Efforts, runtime.Current().Efforts)
	}
}

func TestProviderEditCannotBypassExplicitEffortCapabilityValidation(t *testing.T) {
	for _, change := range []string{"api_format", "address", "limits"} {
		t.Run(change, func(t *testing.T) {
			config := Config{TextProvider: "anthropic", TextModel: DefaultAnthropicTextModel, SpeechProvider: "none", AnthropicKey: "fixture"}
			value := entryFixture("anthropic", "Fixture", "openai-compatible", "https://fixture.invalid/v1")
			if change != "api_format" {
				config.ProviderDefinitions = map[string]ProviderDefinition{"anthropic": value}
			}
			runtime, state := runtimeFixture(t, config, nil, nil, nil)
			pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}})
			if err != nil {
				t.Fatal(err)
			}
			runtime.Publish(2, pair, state.SpeechIdentities)
			if change == "address" {
				value.BaseURL = "https://changed.invalid/v1"
			}
			if change == "limits" {
				value.Limits.MaxAttempts = 4
			}
			entries := map[string]ProviderEntry{"anthropic": {Definition: &value}}
			err = runtime.SetEntries(entries)
			if change == "limits" {
				if err != nil || runtime.Current().Efforts[domain.RoleWriter] != "low" {
					t.Fatal("unchanged compatible endpoint lost validated effort", err)
				}
				return
			}
			if !errors.Is(err, ErrUnsupportedEffort) || !strings.Contains(err.Error(), "Default") {
				t.Fatal("provider edit bypassed save-time effort checks", change, err)
			}
			if runtime.Current().Revision != 2 || runtime.Current().Efforts[domain.RoleWriter] != "low" {
				t.Fatal("rejected provider edit changed active settings")
			}
		})
	}
}

func TestCompatibleProviderEntriesKeepKeysModelsPacersAndPricesSeparate(t *testing.T) {
	var mu sync.Mutex
	keys := map[string][]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
		mu.Lock()
		keys[id] = append(keys[id], r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[{"id":"%s-only"},{"id":"shared-model"}]}`, id)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`)
	}))
	defer server.Close()
	config := Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, providerKeys: map[string]string{"FINALFM_PROVIDER_KEY_DEEPSEEK": "deepseek-secret", "FINALFM_PROVIDER_KEY_OPENROUTER": "openrouter-secret"}}
	runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
	saved := map[string]ProviderEntry{}
	for _, id := range []string{"deepseek", "openrouter"} {
		value := entryFixture(id, strings.ToUpper(id), "openai-compatible", server.URL+"/"+id)
		saved[id] = ProviderEntry{Definition: &value}
	}
	if err := runtime.SetEntries(saved); err != nil {
		t.Fatal(err)
	}
	runtime.RefreshCatalog(context.Background(), true)
	models := map[string]map[string]bool{}
	for _, choice := range runtime.TextCatalog() {
		if models[choice.Provider] == nil {
			models[choice.Provider] = map[string]bool{}
		}
		models[choice.Provider][choice.Model] = true
	}
	if !models["deepseek"]["deepseek-only"] || models["deepseek"]["openrouter-only"] || !models["openrouter"]["openrouter-only"] || models["openrouter"]["deepseek-only"] {
		t.Fatal("model lists crossed provider identities", models)
	}
	pair, err := runtime.Prepare(ModelSelection{Provider: "deepseek", Model: "shared-model"}, ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runtime.Prepare(ModelSelection{Provider: "openrouter", Model: "shared-model"}, ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := pair.Text.(*CompatibleText), second.Text.(*CompatibleText)
	if a.transport.pacer == nil || a.transport.pacer == b.transport.pacer || a.transport.key == b.transport.key {
		t.Fatal("compatible entries shared a key or pacer")
	}
	if a.Info().Name != "deepseek" || b.Info().Name != "openrouter" || a.Info().Namespace == b.Info().Namespace {
		t.Fatal("provider accounting identities crossed", a.Info(), b.Info())
	}
	prices := usage.PricingSettings{Rates: []usage.Rate{{Provider: a.Info().Name, Model: "shared-model", Namespace: a.Info().Namespace, InputPerMillion: "1", OutputPerMillion: "2", CachedInputPerMillion: "0"}, {Provider: b.Info().Name, Model: "shared-model", Namespace: b.Info().Namespace, InputPerMillion: "8", OutputPerMillion: "9", CachedInputPerMillion: "0"}}}
	for _, p := range []TextProvider{pair.Text, second.Text} {
		if _, err := p.GenerateJSON(context.Background(), JSONRequest{Input: map[string]any{}, Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if prices.Rate(usage.Operation{Provider: a.Info().Name, Model: a.Info().Model, Namespace: a.Info().Namespace}, time.Now()).InputPerMillion != "1" || prices.Rate(usage.Operation{Provider: b.Info().Name, Model: b.Info().Model, Namespace: b.Info().Namespace}, time.Now()).InputPerMillion != "8" {
		t.Fatal("prices crossed provider identities")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range []string{"deepseek", "openrouter"} {
		if len(keys[id]) < 2 {
			t.Fatal("missing metadata or generation", keys)
		}
		for _, key := range keys[id] {
			if key != "Bearer "+id+"-secret" {
				t.Fatal("wrong provider key", keys)
			}
		}
	}
}

func TestProviderEntryLimitsUpdateSharedPacerAndReachTransport(t *testing.T) {
	config := Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, providerKeys: map[string]string{"FINALFM_PROVIDER_KEY_DEEPSEEK": "fixture-key"}}
	runtime, _ := runtimeFixture(t, config, nil, nil, nil)
	value := entryFixture("deepseek", "DeepSeek", "openai-compatible", "https://fixture.invalid")
	rpm := 20.
	value.Limits = ProviderLimits{RequestsPerMinute: &rpm, MaxAttempts: 7, MaxRetryWaitSeconds: 123}
	saved := map[string]ProviderEntry{"deepseek": {Definition: &value}}
	if err := runtime.SetEntries(saved); err != nil {
		t.Fatal(err)
	}
	pair, err := runtime.Prepare(ModelSelection{Provider: "deepseek", Model: "fixture"}, ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	before := pair.Text.(*CompatibleText).transport
	if before.maxAttempts != 7 || before.maxRetryWait != 123*time.Second || before.pacer.minimum != 3*time.Second {
		t.Fatal("provider limits did not reach adapter", before)
	}
	before.pacer.honorAdvice(time.Minute)
	until := before.pacer.until
	value.Limits.RequestsPerMinute = nil
	value.Limits.MaxAttempts = 2
	value.Limits.MaxRetryWaitSeconds = 8
	if _, err := runtime.PrepareEntries(saved); err != nil {
		t.Fatal(err)
	}
	if before.pacer.minimum != 3*time.Second {
		t.Fatal("uncommitted provider limits changed pacing")
	}
	if err := runtime.SetEntries(saved); err != nil {
		t.Fatal(err)
	}
	pair, err = runtime.Prepare(ModelSelection{Provider: "deepseek", Model: "fixture"}, ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	after := pair.Text.(*CompatibleText).transport
	if after.pacer != before.pacer || after.pacer.minimum != 0 || !after.pacer.until.Equal(until) || after.maxAttempts != 2 || after.maxRetryWait != 8*time.Second {
		t.Fatal("limits changed pacing identity, discarded upstream advice or missed transport", after)
	}
}

func TestAdminAddedNativeEndpointsUsePublicSocketGuard(t *testing.T) {
	for _, apiType := range []string{"gemini", "anthropic", "openai", "openai-compatible"} {
		t.Run(apiType, func(t *testing.T) {
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; fmt.Fprint(w, `{"data":[]}`) }))
			defer server.Close()
			id := "custom-" + apiType
			config := Config{TextProvider: "preview", SpeechProvider: "none", providerKeys: map[string]string{ProviderKeyEnv(id): "fixture"}}
			runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
			value := entryFixture(id, "Custom", apiType, server.URL)
			if err := runtime.ValidateProvider(value); err != nil || calls != 0 {
				t.Fatal("metadata validation dispatched a request", err, calls)
			}
			if err := runtime.SetEntries(map[string]ProviderEntry{id: {Definition: &value}}); err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.listModels(context.Background(), runtime.config, id); err == nil || calls != 0 {
				t.Fatal("private endpoint received a deployed key", err, calls)
			}
			value.BaseURL = "http://127.0.0.1:1"
			if err := runtime.ValidateProvider(value); !errors.Is(err, ErrInvalidCredential) {
				t.Fatal("HTTP native endpoint was accepted", err)
			}
		})
	}
}

func TestProviderDefinitionsPreserveBuiltinGeminiAccountingAndCredentials(t *testing.T) {
	config := Config{TextProvider: "gemini", SpeechProvider: "gemini", GeminiKey: "server-gemini"}
	runtime, _ := runtimeFixture(t, config, nil, nil, nil)
	old := runtime.Current()
	saved := map[string]ProviderEntry{}
	value := entryFixture("gemini", "Google voices", "gemini", "https://generativelanguage.googleapis.com/v1beta")
	saved["gemini"] = ProviderEntry{Definition: &value}
	if err := runtime.SetEntries(saved); err != nil {
		t.Fatal(err)
	}
	if runtime.Current().Text.Info() != old.Text.Info() || runtime.Current().Speech.Info() != old.Speech.Info() {
		t.Fatal("entry upgrade changed Gemini identity")
	}
	for _, info := range []Info{runtime.Current().Text.Info(), runtime.Current().Speech.Info()} {
		if rate := usage.DefaultRate(usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}, time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)); rate == nil {
			t.Fatal("live Gemini price continuity lost", info)
		}
	}
	if !runtime.ProviderInUse("gemini") || runtime.ProviderInUse("openai") {
		t.Fatal("provider use check missed active voices")
	}
	definitions := runtime.ProviderDefinitions()
	if len(definitions) != 4 {
		t.Fatal("builtin entries missing", definitions)
	}
	if err := runtime.SetEntries(nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(runtime.Current().Text.Info(), old.Text.Info()) || runtime.Current().Text.(*GeminiText).transport.key != "server-gemini" {
		t.Fatal("server key fallback changed")
	}
}

func TestProviderAPITypeIsIndependentFromItsIDAndRefusesIncompatibleActiveOperations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[{"id":"claude-fixture"}]}`) }))
	defer server.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, GeminiKey: "provider-sensitive-key"}, server.Client(), nil, nil)
	value := entryFixture("gemini", "My Claude provider", "anthropic", server.URL)
	saved := ProviderEntry{Definition: &value}
	if err := runtime.ValidateProvider(value); err != nil {
		t.Fatal("slug dictated API format", err)
	}
	if err := runtime.SetEntries(map[string]ProviderEntry{"gemini": saved}); err != nil {
		t.Fatal(err)
	}
	runtime.RefreshCatalog(context.Background(), true)
	found := false
	for _, choice := range runtime.TextCatalog() {
		if choice.Provider == "gemini" && choice.Model == "claude-fixture" {
			found = true
		}
	}
	if !found {
		t.Fatal("API type did not control listed models")
	}
	pair, err := runtime.Prepare(ModelSelection{Provider: "gemini", Model: "claude-fixture"}, ModelSelection{Provider: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pair.Text.(*AnthropicText); !ok || pair.Text.Info().Name != "gemini" {
		t.Fatal("slug selected transport or changed accounting identity", pair.Text.Info())
	}
	runtime.Publish(2, pair, runtime.SpeechHistory())
	value.APIType = "gemini"
	value.BaseURL = server.URL + "/gemini"
	if err := runtime.ValidateProvider(value); !errors.Is(err, ErrUnsupportedModel) {
		t.Fatal("API type edit broke an active operation", err)
	}
	if _, err := runtime.Prepare(ModelSelection{Provider: "preview"}, ModelSelection{Provider: "gemini", Model: "claude-fixture"}); !errors.Is(err, ErrModelNotReady) {
		t.Fatal("text-only API type admitted speech", err)
	}
}

func TestCustomNativeProviderGetsSpeechChoiceWithoutModelListing(t *testing.T) {
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, providerKeys: map[string]string{"FINALFM_PROVIDER_KEY_MY_GEMINI": "secret-gemini", "FINALFM_PROVIDER_KEY_MY_OPENAI": "secret-openai"}}, nil, nil, nil)
	saved := map[string]ProviderEntry{}
	for _, apiType := range []string{"gemini", "openai"} {
		id := "my-" + apiType
		value := entryFixture(id, "My "+apiType, apiType, "https://fixture.invalid/"+apiType)
		saved[id] = ProviderEntry{Definition: &value}
	}
	if err := runtime.SetEntries(saved); err != nil {
		t.Fatal(err)
	}
	choices := runtime.SpeechCatalog()
	for _, apiType := range []string{"gemini", "openai"} {
		found := false
		for _, choice := range choices {
			if choice.Provider == "my-"+apiType && choice.Ready && len(choice.Voices) > 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("custom speech provider absent with incomplete list", apiType, choices)
		}
	}
}

func TestProviderMetadataCannotEchoPastedKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[]}`) }))
	defer server.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, OpenAIKey: "pasted-sensitive-key"}, server.Client(), nil, nil)
	value := entryFixture("custom", "pasted-sensitive-key", "openai-compatible", server.URL)
	if err := runtime.ValidateProvider(value); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("provider name can echo pasted key", err)
	}
	value.Name = "Custom"
	value.ID = "pasted-sensitive-key"
	if err := runtime.ValidateProvider(value); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("provider ID can echo pasted key", err)
	}
}
