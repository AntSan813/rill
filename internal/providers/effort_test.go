package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestEffortValidationRefusesUnsupportedNativeCombinations(t *testing.T) {
	for _, tc := range []struct {
		api, model, effort string
		valid              bool
	}{
		{"anthropic", "claude-haiku-5-5", "low", true},
		{"anthropic", "claude-haiku-5-5", "none", true},
		{"anthropic", "claude-sonnet-5-5", "none", true},
		{"anthropic", "claude-opus-5-5", "none", false},
		{"anthropic", "claude-opus-5-5", "high", true},
		{"anthropic", "claude-opus-4-7", "none", true},
		{"anthropic", "claude-haiku-4-5", "low", false},
		{"anthropic", "unknown-model", "default", true},
		{"openai", "gpt-5.6-luna", "none", true},
		{"openai", "gpt-6-luna", "none", true},
		{"openai", "gpt-6-astra", "none", false},
		{"openai", "gpt-6.1-sol", "none", false},
		{"openai", "gpt-5-mini", "none", false},
		{"openai", "gpt-5-mini", "medium", true},
		{"openai", "gpt-4o-mini", "low", false},
		{"gemini", "gemini-3.5-flash-lite", "low", true},
		{"gemini", "gemini-3.5-flash-lite", "none", false},
		{"gemini", "gemini-3-pro-preview", "medium", false},
		{"gemini", "gemini-3.1-pro-preview", "medium", true},
		{"gemini", "gemini-2.5-flash", "none", true},
		{"gemini", "gemini-2.5-flash-lite", "high", true},
		{"gemini", "gemini-2.5-pro", "none", false},
		{"gemini", "gemini-2.0-flash", "low", false},
		{"gemini", "gemini-3.8-flash-tts", "low", false},
		{"gemini", "gemini-3.1-flash-lite-image", "low", false},
		{"openai-compatible", "arbitrary/new-model", "high", true},
		{"openai-compatible", "arbitrary/new-model", "very-high", false},
		{"preview", "source-preview", "low", false},
	} {
		t.Run(tc.api+"/"+tc.model+"/"+tc.effort, func(t *testing.T) {
			err := ValidateEffort(tc.api, tc.model, tc.effort)
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, ErrUnsupportedEffort) {
				t.Fatalf("support = %v; got %v", tc.valid, err)
			}
		})
	}
}

func TestJSONRequestEmptyEffortPreservesHistoricalSerialization(t *testing.T) {
	legacy := struct {
		Task            string
		Instructions    string
		Input           any
		Schema          json.RawMessage
		MaxOutputTokens int
	}{"dialogue", "immutable core", json.RawMessage(`{"max_words":450}`), json.RawMessage(`{"type":"object"}`), 0}
	before, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	request := JSONRequest{Task: legacy.Task, Instructions: legacy.Instructions, Input: legacy.Input, Schema: legacy.Schema}
	after, err := json.Marshal(request)
	if err != nil || string(before) != string(after) {
		t.Fatalf("empty effort changed historical request identity:\n%s\n%s (%v)", before, after, err)
	}
	request.Effort = "low"
	explicit, err := json.Marshal(request)
	if err != nil || !strings.Contains(string(explicit), `"Effort":"low"`) {
		t.Fatal("pinned request lost explicit effort", string(explicit), err)
	}
}

func TestNativeEffortMapsAndReservesVisibleOutput(t *testing.T) {
	for _, tc := range []struct {
		api, model, effort string
		wantBudget         int
		wantThinking       any
	}{
		{"anthropic", "claude-haiku-5-5", "low", 2560, nil},
		{"anthropic", "claude-sonnet-5-5", "medium", 8704, nil},
		{"anthropic", "claude-opus-5-5", "high", 16896, nil},
		{"anthropic", "claude-haiku-5-5", "none", 512, map[string]any{"type": "disabled"}},
		{"anthropic", "claude-sonnet-5-5", "none", 512, map[string]any{"type": "between_tools"}},
		{"openai", "gpt-5.6-luna", "low", 2560, nil},
		{"openai", "gpt-5.6-luna", "none", 512, nil},
		{"gemini", "gemini-3.5-flash-lite", "low", 2560, map[string]any{"thinkingLevel": "LOW"}},
		{"gemini", "gemini-2.5-flash", "medium", 8704, map[string]any{"thinkingBudget": float64(8192)}},
		{"gemini", "gemini-2.5-flash-lite", "none", 512, map[string]any{"thinkingBudget": float64(0)}},
	} {
		t.Run(tc.api+"/"+tc.model+"/"+tc.effort, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid request")
					return
				}
				var budget, thinking any
				switch tc.api {
				case "anthropic":
					budget, thinking = body["max_tokens"], body["thinking"]
					config := body["output_config"].(map[string]any)
					if tc.effort != "none" && config["effort"] != tc.effort {
						t.Error("missing native output_config.effort", config)
					}
					w.Write([]byte(anthropicSuccess))
				case "openai":
					budget = body["max_output_tokens"]
					if body["reasoning"].(map[string]any)["effort"] != tc.effort {
						t.Error("missing reasoning.effort")
					}
					w.Write([]byte(`{"status":"completed","output":[{"content":[{"type":"output_text","text":"{}"}]}]}`))
				case "gemini":
					config := body["generationConfig"].(map[string]any)
					budget, thinking = config["maxOutputTokens"], config["thinkingConfig"]
					w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{}"}]}}]}`))
				}
				if budget != float64(tc.wantBudget) || !reflect.DeepEqual(thinking, tc.wantThinking) {
					t.Errorf("budget/thinking: %v %v; want %d %v", budget, thinking, tc.wantBudget, tc.wantThinking)
				}
			}))
			defer server.Close()
			tr := transport{base: server.URL, client: server.Client(), apiType: tc.api}
			var p TextProvider
			switch tc.api {
			case "anthropic":
				p = &AnthropicText{transport: tr, model: tc.model}
			case "openai":
				p = &OpenAIText{transport: tr, model: tc.model}
			case "gemini":
				p = &GeminiText{transport: tr, model: tc.model}
			}
			_, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "fixture", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 512, Effort: tc.effort})
			if err != nil || calls.Load() != 1 {
				t.Fatal("mapped request failed", err, calls.Load())
			}
		})
	}
}

func TestUnsupportedEffortNeverDispatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unsupported request dispatched") }))
	defer server.Close()
	for _, p := range []TextProvider{
		&AnthropicText{transport: transport{base: server.URL, client: server.Client()}, model: "claude-opus-5-5"},
		&OpenAIText{transport: transport{base: server.URL, client: server.Client()}, model: "gpt-6-astra"},
		&GeminiText{transport: transport{base: server.URL, client: server.Client()}, model: "gemini-3.5-flash-lite"},
	} {
		if _, err := p.GenerateJSON(context.Background(), JSONRequest{Effort: "none"}); !errors.Is(err, ErrUnsupportedEffort) {
			t.Fatal("unsupported effort accepted", err)
		}
	}
}

func TestCompatibleStrictFormatAlwaysRequiresParameters(t *testing.T) {
	client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Provider struct {
				RequireParameters bool `json:"require_parameters"`
			} `json:"provider"`
		}
		if json.NewDecoder(request.Body).Decode(&payload) != nil || !payload.Provider.RequireParameters {
			t.Fatal("strict response format was sent without requiring parameter support")
		}
		return fixtureResponse(request, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"{}"}}]}`), nil
	})}
	provider := &CompatibleText{model: "arbitrary/model", transport: transport{client: client, base: "https://fixture.invalid"}}
	if _, err := provider.GenerateJSON(context.Background(), JSONRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultEffortPreservesNativeParametersAndAllowsTaskOutput(t *testing.T) {
	for _, effort := range []string{"", "default"} {
		payload := map[string]any{"output_config": map[string]any{"format": "fixture"}}
		applyAnthropicEffort(payload, "claude-haiku-5-5", effort)
		if payload["thinking"] != nil || payload["output_config"].(map[string]any)["effort"] != nil {
			t.Fatal("Anthropic native default overridden")
		}
		if got := geminiThinking("gemini-3.5-flash-lite", effort); !reflect.DeepEqual(got, map[string]any{"thinkingLevel": "LOW"}) {
			t.Fatal("historical Gemini LOW default changed", got)
		}
	}
	got, _ := outputBudget(JSONRequest{Task: "dialogue", Effort: "low"}, "anthropic", "claude-haiku-5-5", []byte(`{"max_words":1500}`))
	if got != 6072 {
		t.Fatal("dialogue max_words allocation lost", got)
	}
	got, _ = outputBudget(JSONRequest{MaxOutputTokens: 9000, Effort: "low"}, "anthropic", "claude-sonnet-5-5", nil)
	if got != 11048 {
		t.Fatal("visible output clipped at old 4096 ceiling", got)
	}
}

func TestCompatibleRoutingPrivacyHeadersEffortAndProviderReportedCost(t *testing.T) {
	for _, options := range []ProviderRequestOptions{{}, {DataCollection: "allow", ZeroDataRetention: true}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			routing := body["provider"].(map[string]any)
			wantPolicy := options.DataCollection
			if wantPolicy == "" {
				wantPolicy = "deny"
			}
			if routing["require_parameters"] != true || routing["data_collection"] != wantPolicy || options.ZeroDataRetention && routing["zdr"] != true || !options.ZeroDataRetention && routing["zdr"] != nil {
				t.Error("routing safety lost", routing)
			}
			if r.Header.Get("HTTP-Referer") != publicReferer() || r.Header.Get("X-Title") != "Rill" {
				t.Error("attribution lost")
			}
			if body["reasoning"].(map[string]any)["effort"] != "low" || body["max_tokens"] != float64(2348) {
				t.Error("compatible reasoning starved visible output", body)
			}
			w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{}"}}],"usage":{"prompt_tokens":10,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":15},"cost":0.00123}}`))
		}))
		sink := &recordingUsage{}
		p := &CompatibleText{transport: transport{base: server.URL, client: server.Client(), apiType: "openai-compatible", requestOptions: options, recorder: sink}, model: "unlisted/new-model"}
		_, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300, Effort: "low"})
		server.Close()
		if err != nil || len(sink.events) != 1 || sink.events[0].ProviderReportedUSD == nil || *sink.events[0].ProviderReportedUSD != 0.00123 || sink.events[0].Tokens.Thinking != 15 {
			t.Fatal("compatible cost or reasoning telemetry lost", err, sink.events)
		}
	}
}

func TestLengthRetryGrowsBudgetWithinSharedAttempts(t *testing.T) {
	for _, api := range []string{"anthropic", "openai", "gemini", "openai-compatible"} {
		t.Run(api, func(t *testing.T) {
			var budgets []int
			sink := &recordingUsage{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				json.NewDecoder(r.Body).Decode(&body)
				key := "max_tokens"
				container := body
				if api == "openai" {
					key = "max_output_tokens"
				}
				if api == "gemini" {
					container = body["generationConfig"].(map[string]any)
					key = "maxOutputTokens"
				}
				budgets = append(budgets, int(container[key].(float64)))
				if len(budgets) == 1 {
					switch api {
					case "anthropic":
						w.Write([]byte(`{"stop_reason":"max_tokens","content":[],"usage":{"input_tokens":10,"output_tokens":2348,"output_tokens_details":{"thinking_tokens":2348}}}`))
					case "openai":
						w.Write([]byte(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":10,"output_tokens":2348,"output_tokens_details":{"reasoning_tokens":2348}}}`))
					case "gemini":
						w.Write([]byte(`{"candidates":[{"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":0,"thoughtsTokenCount":2348}}`))
					default:
						w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"content":""}}],"usage":{"prompt_tokens":10,"completion_tokens":2348,"completion_tokens_details":{"reasoning_tokens":2348}}}`))
					}
					return
				}
				switch api {
				case "anthropic":
					w.Write([]byte(anthropicSuccess))
				case "openai":
					w.Write([]byte(`{"status":"completed","output":[{"content":[{"type":"output_text","text":"{}"}]}]}`))
				case "gemini":
					w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{}"}]}}]}`))
				default:
					w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{}"}}]}`))
				}
			}))
			defer server.Close()
			tr := transport{base: server.URL, client: server.Client(), apiType: api, maxAttempts: 2, recorder: sink}
			var p TextProvider
			switch api {
			case "anthropic":
				p = &AnthropicText{transport: tr, model: "claude-haiku-5-5"}
			case "openai":
				p = &OpenAIText{transport: tr, model: "gpt-5.6-luna"}
			case "gemini":
				p = &GeminiText{transport: tr, model: "gemini-3.5-flash-lite"}
			default:
				p = &CompatibleText{transport: tr, model: "arbitrary-model"}
			}
			_, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300, Effort: "low"})
			if err != nil || !reflect.DeepEqual(budgets, []int{2348, 4696}) || len(sink.events) != 2 || sink.events[0].Attempt != 1 || sink.events[1].Attempt != 2 || sink.events[0].Tokens.Thinking != 2348 {
				t.Fatal("length retry lost budget or per-attempt usage", budgets, sink.events, err)
			}
		})
	}
}

func TestLengthStopDoesNotRetryOtherIncompleteOrUnsafeCalls(t *testing.T) {
	for _, tc := range []struct {
		api, body string
		want      error
	}{
		{"anthropic", `{"stop_reason":"model_context_window_exceeded","content":[]}`, ErrIncomplete},
		{"anthropic", `{"stop_reason":"pause_turn","content":[]}`, ErrIncomplete},
		{"openai", `{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}`, ErrIncomplete},
		{"openai-compatible", `{"choices":[{"finish_reason":"content_filter","message":{"content":"{}"}}]}`, ErrRefusal},
		{"gemini", `{"candidates":[{"finishReason":"SAFETY"}]}`, ErrRefusal},
	} {
		t.Run(tc.api+tc.body, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.Write([]byte(tc.body)) }))
			defer server.Close()
			tr := transport{base: server.URL, client: server.Client(), maxAttempts: 3}
			var p TextProvider
			switch tc.api {
			case "anthropic":
				p = &AnthropicText{transport: tr, model: "fixture"}
			case "openai":
				p = &OpenAIText{transport: tr, model: "fixture"}
			case "gemini":
				p = &GeminiText{transport: tr, model: "fixture"}
			default:
				p = &CompatibleText{transport: tr, model: "fixture"}
			}
			_, err := p.GenerateJSON(context.Background(), JSONRequest{Schema: json.RawMessage(`{"type":"object"}`)})
			var exhausted *OutputLimitError
			if !errors.Is(err, tc.want) || errors.As(err, &exhausted) || calls != 1 {
				t.Fatal("nonlength rejection retried or misclassified", calls, err)
			}
		})
	}
	// post (speech/decision transports) has no response-level retry callback.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"stop_reason":"max_tokens"}`)) }))
	defer server.Close()
	tr := transport{base: server.URL, client: server.Client(), maxAttempts: 3}
	if _, err := tr.post(context.Background(), "/audio/speech", map[string]any{"input": "fixture"}, 1024); err != nil {
		t.Fatal(err)
	}
}

func TestLengthRetrySharesHTTPAttemptCountAndAdmissionStop(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "mixed_http_length", true: "stop_before_growth"}[stop], func(t *testing.T) {
			calls := 0
			var db *store.Store
			p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if !stop && calls == 1 {
					w.WriteHeader(503)
					w.Write([]byte(`{"usage":{"input_tokens":1,"output_tokens":1}}`))
					return
				}
				if stop {
					policy, _ := db.ProductionPolicy(context.Background())
					policy.Stopped = true
					_, _ = db.SaveProductionPolicy(context.Background(), policy, policy.Version)
				}
				w.Write([]byte(`{"stop_reason":"max_tokens","content":[],"usage":{"input_tokens":10,"output_tokens":300}}`))
			})
			var ctx context.Context
			db, _, ctx = configureAnthropicAdmission(t, p)
			p.transport.maxAttempts = 2
			_, err := p.GenerateJSON(ctx, JSONRequest{Task: "dialogue", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300})
			if stop {
				if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "production_stopped" || calls != 1 {
					t.Fatal("Stop did not fence larger-budget retry", calls, err)
				}
			} else {
				var exhausted *OutputLimitError
				if !errors.As(err, &exhausted) || exhausted.OutputTokens != 300 || calls != 2 {
					t.Fatal("length retry multiplied HTTP attempts", calls, err)
				}
			}
			events, readErr := db.UsageEvents(context.Background(), time.Time{}, "")
			if readErr != nil || len(events) != calls {
				t.Fatal("wrong charge count", events, readErr)
			}
			for _, event := range events {
				if event.Admission == nil || event.Admission.State != "settled" || event.Tokens == nil {
					t.Fatal("length attempt escaped ledger", event)
				}
			}
		})
	}
}

func TestLengthExhaustionIsTypedAndDoesNotLeakBody(t *testing.T) {
	p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"stop_reason":"max_tokens","content":[{"type":"text","text":"private source secret"}]}`))
	})
	p.transport.maxAttempts = 1
	_, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300})
	var exhausted *OutputLimitError
	if !errors.As(err, &exhausted) || !errors.Is(err, ErrIncomplete) || exhausted.OutputTokens != 300 || strings.Contains(err.Error(), "private source") {
		t.Fatal("lost typed safe length error", err)
	}
}

func TestLargerOutputRetryReservesNewBudgetBeforeDispatch(t *testing.T) {
	var db *store.Store
	calls := 0
	var reservations []usage.MicroUSD
	p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		events, err := db.UsageEvents(context.Background(), time.Time{}, "")
		if err != nil || len(events) != calls {
			t.Error("retry dispatched without durable attempt", events, err)
			return
		}
		var latest usage.Event
		for _, event := range events {
			if event.Attempt == calls {
				latest = event
			}
		}
		if latest.Admission == nil || latest.Admission.State != "reserved" || latest.Admission.ReservedMicroUSD == nil {
			t.Error("missing reservation at dispatch", latest)
			return
		}
		reservations = append(reservations, *latest.Admission.ReservedMicroUSD)
		if calls == 1 {
			w.Write([]byte(`{"stop_reason":"max_tokens","content":[],"usage":{"input_tokens":10,"output_tokens":300}}`))
			return
		}
		w.Write([]byte(anthropicSuccess))
	})
	var ctx context.Context
	db, _, ctx = configureAnthropicAdmission(t, p)
	p.transport.maxAttempts = 2
	_, err := p.GenerateJSON(ctx, JSONRequest{Task: "dialogue", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300})
	if err != nil || calls != 2 || len(reservations) != 2 || reservations[1] <= reservations[0] {
		t.Fatal("larger output used stale allowance estimate", reservations, err, calls)
	}
}
