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
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestCompatibleModelBudgetsUseCatalogLimitsAndDefaultThinking(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, effort  string
		visible, first, ceiling int
	}{
		{"command-a-default", `"context_length":256000,"top_provider":{"max_completion_tokens":8192},"supported_parameters":["structured_outputs"]`, "", 1924, 1924, 8192},
		{"default-disabled", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null,"default_enabled":false,"default_effort":"high"}`, "default", 1924, 1924, 8192},
		{"small-low", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null}`, "low", 1924, 2948, 8192},
		{"small-medium", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null}`, "medium", 1924, 3972, 8192},
		{"small-high", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null}`, "high", 1924, 6020, 8192},
		{"default-high", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null,"default_enabled":true,"default_effort":"high"}`, "", 1924, 6020, 8192},
		{"large-low", `"top_provider":{"max_completion_tokens":65536},"reasoning":{"supported_efforts":null}`, "low", 1924, 3972, 32768},
		{"none", `"top_provider":{"max_completion_tokens":8192},"reasoning":{"supported_efforts":null}`, "none", 1924, 1924, 8192},
		{"clamp-visible", `"top_provider":{"max_completion_tokens":2048}`, "", 9000, 2048, 2048},
		{"context-only", `"context_length":4096`, "", 9000, 1024, 1024},
		{"top-context", `"context_length":100000,"top_provider":{"context_length":4096,"max_completion_tokens":8192}`, "", 9000, 1024, 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var budgets []int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/models" {
					fmt.Fprintf(w, `{"data":[{"id":"vendor/limit-fixture",%s}]}`, tc.metadata)
					return
				}
				var body struct {
					MaxTokens int `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				budgets = append(budgets, body.MaxTokens)
				fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"content":""}}]}`)
			}))
			defer server.Close()
			config := Config{TextProvider: "openai-compatible", TextModel: "vendor/limit-fixture", SpeechProvider: "none", CompatibleKey: "limit-fixture-key", CompatibleBaseURL: server.URL}
			runtime, state := runtimeFixture(t, config, server.Client(), nil, nil)
			// Adapters already exist before metadata arrives. Generation must
			// read the cached list without fetching it or rebuilding settings.
			runtime.RefreshCatalog(context.Background(), true)
			pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: tc.effort, Retries: &domain.RetryOverrides{MaxAttempts: retryInt(8)}}})
			if err != nil {
				t.Fatal(err)
			}
			input := json.RawMessage(`{"max_words":450}`)
			instructions := "Evidence only."
			schema := json.RawMessage(`{"type":"object"}`)
			if strings.Contains(tc.name, "context") {
				// A conservative byte bound includes instructions, input,
				// schema and 256 tokens of request framing, leaving 1,024.
				instructions = strings.Repeat("x", 4096-1024-len(input)-len(schema)-256)
			}
			_, err = pair.TextProviderFor(domain.RoleWriter).GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Instructions: instructions, Input: input, Schema: schema, MaxOutputTokens: tc.visible})
			if !errors.Is(err, ErrIncomplete) || len(budgets) == 0 {
				t.Fatalf("expected bounded length failure: %v, budgets %v", err, budgets)
			}
			if budgets[0] != tc.first || budgets[len(budgets)-1] != tc.ceiling {
				t.Errorf("budgets %v; want first %d and ceiling %d", budgets, tc.first, tc.ceiling)
			}
			for i, value := range budgets {
				if value > tc.ceiling || i > 0 && value <= budgets[i-1] {
					t.Errorf("retry exceeds model limit or fails to grow: %v", budgets)
				}
			}
		})
	}
}

func TestGeminiDefaultRetainsLowAcrossSavedSettingsAndWorkflowReplay(t *testing.T) {
	for _, model := range []string{"gemini-3-flash", "gemini-3.5-flash-lite", "gemini-4-argon"} {
		t.Run(model, func(t *testing.T) {
			var thinking []map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					GenerationConfig struct {
						Thinking map[string]any `json:"thinkingConfig"`
					} `json:"generationConfig"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				thinking = append(thinking, body.GenerationConfig.Thinking)
				fmt.Fprint(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{}"}]}}]}`)
			}))
			defer server.Close()
			config := Config{TextProvider: "gemini", TextModel: model, SpeechProvider: "none", GeminiKey: "low-fixture-key", GeminiBaseURL: server.URL}
			runtime, state := runtimeFixture(t, config, server.Client(), nil, nil)
			old := frozenWorkflowModels(t, runtime.DescribeWorkflowModels(runtime.Current()))
			for _, effort := range []string{"", "default", "high"} {
				pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {Effort: effort}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pair.TextProviderFor(domain.RoleWriter).GenerateJSON(context.Background(), JSONRequest{Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
					t.Fatal(err)
				}
				if effort == "high" {
					runtime.Publish(2, pair, state.SpeechIdentities)
				}
			}
			pair, err := runtime.RestoreWorkflowModels(old)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pair.TextProviderFor(domain.RoleWriter).GenerateJSON(context.Background(), JSONRequest{Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
				t.Fatal(err)
			}
			want := []map[string]any{{"thinkingLevel": "LOW"}, {"thinkingLevel": "LOW"}, {"thinkingLevel": "HIGH"}, {"thinkingLevel": "LOW"}}
			if model == "gemini-4-argon" {
				want[0], want[1], want[3] = nil, nil, nil
			}
			if !reflect.DeepEqual(thinking, want) {
				t.Fatalf("saved/default/replayed thinking %v; want %v", thinking, want)
			}
		})
	}
}

func TestGeminiDefaultPreservesHistoricalFamilyBoundary(t *testing.T) {
	for _, model := range []string{"gemini-3-flash-preview", "gemini-3.5-flash-lite", "gemini-3.9-flash", "gemini-2.5-flash", "gemini-4-argon", "gemini-robotics-er-2"} {
		for _, effort := range []string{"", "default"} {
			want := map[string]any(nil)
			if strings.HasPrefix(model, "gemini-3.") || strings.HasPrefix(model, "gemini-3-") {
				want = map[string]any{"thinkingLevel": "LOW"}
			}
			if got := geminiThinking(model, effort); !reflect.DeepEqual(got, want) {
				t.Errorf("%s/%s changed historical default: %v; want %v", model, effort, got, want)
			}
		}
	}
}

func TestGeminiCatalogOutputLimitBoundsLengthRetries(t *testing.T) {
	var budgets []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"models":[{"name":"models/gemini-3-flash","supportedGenerationMethods":["generateContent"],"outputTokenLimit":4096}]}`)
			return
		}
		var body struct {
			GenerationConfig struct {
				MaxOutputTokens int `json:"maxOutputTokens"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		budgets = append(budgets, body.GenerationConfig.MaxOutputTokens)
		fmt.Fprint(w, `{"candidates":[{"finishReason":"MAX_TOKENS"}]}`)
	}))
	defer server.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "gemini", TextModel: "gemini-3-flash", SpeechProvider: "none", GeminiKey: "limit-fixture-key", GeminiBaseURL: server.URL}, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), true)
	_, err := runtime.Current().Text.GenerateJSON(context.Background(), JSONRequest{MaxOutputTokens: 9000})
	if !errors.Is(err, ErrIncomplete) || !reflect.DeepEqual(budgets, []int{4096}) {
		t.Fatalf("model limit did not stop retries: %v %v", budgets, err)
	}
}

func TestOutputLimitsFollowRefreshAcrossProviderAndStandbyRebuilds(t *testing.T) {
	limit := 2048
	var budgets []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[{"id":"vendor/rebuild-fixture","top_provider":{"max_completion_tokens":%d}}]}`, limit)
			return
		}
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		budgets = append(budgets, body.MaxTokens)
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{}"}}]}`)
	}))
	defer server.Close()
	config := Config{TextProvider: "openai-compatible", TextModel: "vendor/rebuild-fixture", SpeechProvider: "none", CompatibleKey: "rebuild-fixture-key", CompatibleBaseURL: server.URL + "/old", AllowPrivateCompatibleEndpoints: true}
	runtime, state := runtimeFixture(t, config, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), true)
	definition := entryFixture("openai-compatible", "Fixture", "openai-compatible", server.URL+"/old")
	entries := map[string]ProviderEntry{"openai-compatible": {Definition: &definition}}
	if err := runtime.SetEntries(entries); err != nil {
		t.Fatal(err)
	}
	generate := func(want int) {
		t.Helper()
		if _, err := runtime.Current().Text.GenerateJSON(context.Background(), JSONRequest{MaxOutputTokens: 9000}); err != nil {
			t.Fatal(err)
		}
		if budgets[len(budgets)-1] != want {
			t.Fatalf("budget %v; want latest %d", budgets, want)
		}
	}
	generate(2048)
	limit = 1024
	runtime.RefreshCatalog(context.Background(), true)
	generate(1024)
	settings := ModelSettings{Revision: 2, Text: state.Text, Speech: state.Speech, UpdatedAt: time.Now().UTC()}
	if err := runtime.RestoreSaved(settings, state, entries); err != nil {
		t.Fatal(err)
	}
	limit = 3072
	runtime.RefreshCatalog(context.Background(), true)
	generate(3072)
	definition.BaseURL = server.URL + "/new"
	if err := runtime.SetEntries(entries); err != nil {
		t.Fatal(err)
	}
	generate(9000) // The old connection's limit must not leak into this endpoint.
	limit = 512
	runtime.RefreshCatalog(context.Background(), true)
	generate(512)
}

func TestKnownLimitsApplyWithoutDiscoveryAndOversizedContextsNeverDispatch(t *testing.T) {
	for _, tc := range []struct {
		api, model string
		limit      int
	}{
		{"openai-compatible", "cohere/command-a", 8192},
		{"openai", "gpt-4o-mini", 16384},
		{"openai", "gpt-4o-2024-05-13", 4096},
		{"anthropic", "claude-3-5-haiku-latest", 8192},
		{"gemini", "gemini-2.0-flash", 8192},
	} {
		budget, ceiling := outputBudget(JSONRequest{MaxOutputTokens: 16000}, tc.api, tc.model, nil)
		if budget > tc.limit || ceiling != tc.limit {
			t.Errorf("%s/%s budget %d/%d exceeds documented %d", tc.api, tc.model, budget, ceiling, tc.limit)
		}
	}
	if budget, _ := outputBudget(JSONRequest{Task: "dialogue"}, "openai-compatible", "cohere/command-a", []byte(`{"max_words":450}`)); budget != 1924 {
		t.Fatal("nonthinking fallback added headroom", budget)
	}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("oversized context dispatched") }))
	defer server.Close()
	p := &OpenAIText{model: "gpt-4", transport: transport{base: server.URL, client: server.Client()}}
	_, err := p.GenerateJSON(context.Background(), JSONRequest{Instructions: strings.Repeat("x", 8192)})
	if err == nil || errors.Is(err, ErrIncomplete) {
		t.Fatal("oversized input was not rejected before generation", err)
	}
}
