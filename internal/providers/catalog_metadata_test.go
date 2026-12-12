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
	"sync/atomic"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

const compatibleCatalogMetadata = `{"data":[
{"id":"vendor/fixture-structured","supported_parameters":["response_format","structured_outputs","reasoning"],"architecture":{"output_modalities":["text"]},"reasoning":{"supported_efforts":["high","low","none"],"mandatory":false,"default_effort":"high","default_enabled":true},"pricing":{"prompt":"0.0000001","completion":"0.0000002","input_cache_read":"0.00000001","overrides":[{"min_prompt_tokens":100000,"prompt":"0.0000005","completion":"0.0000025","input_cache_read":"0.00000005"},{"utc_start":1600,"utc_end":0,"utc_days":["monday"],"prompt":"0.00000008","completion":"0.0000001","input_cache_read":"0.000000005"}]}},
{"id":"vendor/fixture-json-only","supported_parameters":["response_format"],"architecture":{"output_modalities":["text"]}},
{"id":"vendor/fixture-image","supported_parameters":["structured_outputs"],"architecture":{"output_modalities":["image"]}},
{"id":"vendor/fixture-embedding","supported_parameters":["structured_outputs"],"architecture":{"output_modalities":["embeddings"]}},
{"id":"vendor/fixture-legacy"},
{"id":"vendor/fixture-mandatory","supported_parameters":["structured_outputs","reasoning"],"architecture":{"output_modalities":["text"]},"reasoning":{"supported_efforts":["high","low"],"mandatory":true}},
{"id":"vendor/fixture-null-efforts","supported_parameters":["structured_outputs","reasoning"],"architecture":{"output_modalities":["text"]},"reasoning":{"supported_efforts":null,"mandatory":false}},
{"id":"vendor/fixture-omitted-efforts","supported_parameters":["structured_outputs","reasoning"],"architecture":{"output_modalities":["text"]},"reasoning":{"mandatory":false}},
{"id":"vendor/fixture-no-reasoning","supported_parameters":["structured_outputs"],"architecture":{"output_modalities":["text"]}}
]}`

func metadataRuntime(t *testing.T, body string) (*Runtime, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != http.MethodGet || request.URL.Path != "/models" {
			t.Error("metadata read dispatched generation", request.Method, request.URL)
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", CompatibleKey: "metadata-fixture-secret", CompatibleBaseURL: server.URL}, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), true)
	return runtime, calls
}

func TestCompatibleCatalogCapabilitiesPricesAndEffortValidation(t *testing.T) {
	runtime, calls := metadataRuntime(t, compatibleCatalogMetadata)
	choices := map[string]ModelChoice{}
	for _, choice := range runtime.TextCatalog() {
		if choice.Provider == "openai-compatible" {
			choices[choice.Model] = choice
		}
	}
	for _, forbidden := range []string{"vendor/fixture-json-only", "vendor/fixture-image", "vendor/fixture-embedding"} {
		if _, found := choices[forbidden]; found {
			t.Errorf("known incompatible model remained selectable: %s", forbidden)
		}
		selection := ModelSelection{Provider: "openai-compatible", Model: forbidden}
		if err := runtime.ValidateRoleEfforts(selection, nil); !errors.Is(err, ErrUnsupportedCapabilities) {
			t.Errorf("custom typed model bypassed capability validation: %s %v", forbidden, err)
		}
	}
	choice := choices["vendor/fixture-structured"]
	if !choice.CapabilitiesKnown || choice.SuggestedRate == nil || choice.SuggestedRate.InputPerMillion != "0.5" || choice.SuggestedRate.OutputPerMillion != "2.5" || choice.SuggestedRate.CachedInputPerMillion != "0.05" || choice.SuggestedRate.Namespace != runtime.modelInfo(choice.ModelSelection).Namespace || choice.SuggestedRate.Provider != choice.Provider || choice.SuggestedRate.Model != choice.Model {
		t.Fatalf("catalog suggestion did not retain maximum tier/time prices and endpoint identity: %+v", choice)
	}
	if choice.RateKnown || choice.Rate != nil {
		t.Fatal("catalog suggestion implicitly confirmed an explicit price")
	}
	if !reflect.DeepEqual(choice.SupportedParameters, []string{"response_format", "structured_outputs", "reasoning"}) || !reflect.DeepEqual(choice.OutputModalities, []string{"text"}) || choice.Reasoning == nil || !choice.Reasoning.EffortSelectionKnown || choice.Reasoning.DefaultEffort != "high" {
		t.Fatalf("capability metadata lost: %+v", choice)
	}
	for _, fixture := range []struct {
		model, effort string
		want          error
	}{
		{"vendor/fixture-structured", "low", nil},
		{"vendor/fixture-structured", "none", nil},
		{"vendor/fixture-structured", "medium", ErrUnsupportedEffort},
		{"vendor/fixture-mandatory", "none", ErrUnsupportedEffort},
		{"vendor/fixture-mandatory", "high", nil},
		{"vendor/fixture-null-efforts", "medium", nil},
		{"vendor/fixture-null-efforts", "none", nil},
		{"vendor/fixture-omitted-efforts", "low", ErrUnsupportedEffort},
		{"vendor/fixture-no-reasoning", "low", ErrUnsupportedEffort},
		{"vendor/fixture-legacy", "", nil},
		{"vendor/fixture-legacy", "low", ErrUnsupportedEffort},
		{"vendor/fixture-custom-unknown", "default", nil},
		{"vendor/fixture-custom-unknown", "low", ErrUnsupportedEffort},
	} {
		t.Run(fixture.model+"/"+fixture.effort, func(t *testing.T) {
			selection := ModelSelection{Provider: "openai-compatible", Model: fixture.model}
			err := runtime.ValidateRoleEfforts(selection, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: fixture.effort}})
			if !errors.Is(err, fixture.want) {
				t.Fatalf("got %v; want %v", err, fixture.want)
			}
		})
	}
	if calls.Load() != 1 {
		t.Fatal("local catalog/settings validation generated a request", calls.Load())
	}
}

func TestCompatibleUnknownEffortRestoresPinnedSettingsWithoutCatalogRequest(t *testing.T) {
	runtime, calls := metadataRuntime(t, `{"data":[]}`)
	selection := ModelSelection{Provider: "openai-compatible", Model: "vendor/pinned-custom"}
	if _, err := runtime.PrepareRoleSettings(selection, ModelSelection{Provider: "none"}, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}}, nil); err != nil {
		t.Fatal("restart/replay rejected a saved setting because discovery is unavailable", err)
	}
	if err := runtime.ValidateRoleEfforts(selection, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}}); !errors.Is(err, ErrUnsupportedEffort) || !strings.Contains(err.Error(), "refresh") {
		t.Fatal("new explicit effort without metadata was silently accepted", err)
	}
	if calls.Load() != 1 {
		t.Fatal("restart/save validation fetched metadata or generated text")
	}
}

func TestCatalogSuggestedRatesRejectUnknownInvalidAndUnrepresentablePrices(t *testing.T) {
	for _, pricing := range []string{
		`null`, `{}`, `{"prompt":"0.1"}`, `{"prompt":"-1","completion":"0"}`, `{"prompt":"NaN","completion":"0"}`, `{"prompt":"1e999999999","completion":"0"}`, `{"prompt":"1e-999999999","completion":"0"}`, `{"prompt":"0.000001","completion":"0.000002","input_cache_read":"invalid"}`, `{"prompt":"0.000001","completion":"0.000002","request":"0.01"}`, `{"prompt":"0.000001","completion":"0.000002","overrides":[{"completion":"-1"}]}`,
	} {
		if got := catalogSuggestedRate(json.RawMessage(pricing)); got != nil {
			t.Errorf("invalid or incomplete catalog price became a suggestion: %s %+v", pricing, got)
		}
	}
	if got := catalogSuggestedRate(json.RawMessage(`{"prompt":"0","completion":"0"}`)); got == nil || got.InputPerMillion != "0" || got.OutputPerMillion != "0" || got.CachedInputPerMillion != "0" {
		t.Fatal("known free price became unknown", got)
	}
	if got := catalogSuggestedRate(json.RawMessage(`{"prompt":"1e-6","completion":"2e-6","internal_reasoning":"3e-6"}`)); got == nil || got.InputPerMillion != "1" || got.OutputPerMillion != "3" || got.CachedInputPerMillion != "1" {
		t.Fatal("missing cache discount or separate thinking price became zero", got)
	}
}

func TestCatalogMetadataDoesNotExposeCredentialValues(t *testing.T) {
	runtime, _ := metadataRuntime(t, `{"data":[{"id":"vendor/fixture","supported_parameters":["structured_outputs","metadata-fixture-secret"],"architecture":{"output_modalities":["text","metadata-fixture-secret"]},"reasoning":{"supported_efforts":["low","metadata-fixture-secret"],"default_effort":"metadata-fixture-secret","mandatory":false}}]}`)
	raw, err := json.Marshal(runtime.TextCatalog())
	if err != nil || strings.Contains(string(raw), "metadata-fixture-secret") {
		t.Fatal("catalog metadata exposed a configured credential", string(raw), err)
	}
}

func TestOpenRouterCatalogReadsAllPagesAndRetainsLastGoodMetadata(t *testing.T) {
	var calls, mode, leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { leaked.Add(1) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != http.MethodGet || request.URL.Path != "/v1/models" || request.URL.Query().Get("output_modalities") != "all" || request.Header.Get("Authorization") != "Bearer catalog-fixture-key" || request.Header.Get("HTTP-Referer") != defaultPublicOrigin || request.Header.Get("X-Title") != "Rill" {
			t.Error("OpenRouter metadata lost its read-only, full-list or attribution contract", request.Method, request.URL, request.Header)
		}
		if mode.Load() == 1 {
			fmt.Fprintf(w, `{"data":[{"id":"vendor/fixture-new"}],"total_count":2,"links":{"next":%q}}`, target.URL+"/v1/models?offset=1")
			return
		}
		if mode.Load() == 2 {
			fmt.Fprint(w, `{"data":[{"id":"vendor/fixture-incomplete"}],"total_count":2,"links":{"next":null}}`)
			return
		}
		if request.URL.Query().Get("offset") == "1" {
			fmt.Fprint(w, `{"data":[{"id":"vendor/fixture-second","supported_parameters":["structured_outputs"],"architecture":{"output_modalities":["text"]},"pricing":{"prompt":"0.000001","completion":"0.000002"}}],"total_count":2,"links":{"next":null}}`)
		} else {
			fmt.Fprint(w, `{"data":[{"id":"vendor/fixture-first","supported_parameters":["structured_outputs"],"architecture":{"output_modalities":["text"]}}],"total_count":2,"links":{"next":"/v1/models?offset=1&limit=1&output_modalities=all"}}`)
		}
	}))
	defer server.Close()
	config := Config{TextProvider: "preview", SpeechProvider: "none", AllowPrivateCompatibleEndpoints: true, providerKeys: map[string]string{"FINALFM_PROVIDER_KEY_OPENROUTER": "catalog-fixture-key"}}
	runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
	definition := entryFixture("openrouter", "OpenRouter", "openai-compatible", server.URL+"/v1")
	if err := runtime.SetEntries(map[string]ProviderEntry{"openrouter": {Definition: &definition}}); err != nil {
		t.Fatal(err)
	}
	runtime.RefreshCatalog(context.Background(), true)
	want := []string{"vendor/fixture-first", "vendor/fixture-second"}
	if got := catalogIDs(runtime, "openrouter", true); !reflect.DeepEqual(got, want) || calls.Load() != 2 {
		t.Fatal("catalog did not read every model page", got, calls.Load())
	}
	for _, invalid := range []int32{1, 2} {
		mode.Store(invalid)
		runtime.RefreshCatalog(context.Background(), true)
		if got := catalogIDs(runtime, "openrouter", true); !reflect.DeepEqual(got, want) {
			t.Fatal("invalid pagination replaced last-good complete list", got)
		}
		for _, choice := range runtime.TextCatalog() {
			if choice.Provider == "openrouter" && choice.Model == "vendor/fixture-second" && (choice.SuggestedRate == nil || choice.SuggestedRate.OutputPerMillion != "2") {
				t.Fatal("failed refresh discarded last-good price/capability metadata", choice)
			}
		}
	}
	if leaked.Load() != 0 {
		t.Fatal("provider-controlled pagination forwarded the credential")
	}
}

func TestFailedReplacementEndpointCannotReuseOldCatalogPricesAndCapabilities(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/new/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"vendor/fixture-old","supported_parameters":["structured_outputs","reasoning"],"reasoning":{"supported_efforts":["low"],"mandatory":false},"pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`)
	}))
	defer server.Close()
	config := Config{TextProvider: "preview", SpeechProvider: "none", CompatibleKey: "fixture-key", CompatibleBaseURL: server.URL + "/old", AllowPrivateCompatibleEndpoints: true}
	runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), true)
	if len(catalogIDs(runtime, "openai-compatible", true)) != 1 {
		t.Fatal("old catalog was not established")
	}
	definition := entryFixture("openai-compatible", "Compatible", "openai-compatible", server.URL+"/new")
	if err := runtime.SetEntries(map[string]ProviderEntry{"openai-compatible": {Definition: &definition}}); err != nil {
		t.Fatal(err)
	}
	for _, refresh := range []bool{false, true} {
		if refresh {
			runtime.RefreshCatalog(context.Background(), true)
		}
		if ids := catalogIDs(runtime, "openai-compatible", true); len(ids) != 0 {
			t.Fatal("new endpoint inherited old model metadata", ids)
		}
		selection := ModelSelection{Provider: "openai-compatible", Model: "vendor/fixture-old"}
		if err := runtime.ValidateRoleEfforts(selection, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: "low"}}); !errors.Is(err, ErrUnsupportedEffort) {
			t.Fatal("new endpoint inherited old effort support", err)
		}
	}
}
