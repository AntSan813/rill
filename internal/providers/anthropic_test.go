package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

const anthropicSuccess = `{"type":"message","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"private reasoning"},{"type":"text","text":"{\"turns\":"},{"type":"text","text":"[]}"}],"usage":{"input_tokens":12,"output_tokens":8}}`

func anthropicFixture(t *testing.T, handler http.HandlerFunc) *AnthropicText {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	provider, _, err := NewRegistry().Build(Config{TextProvider: "anthropic", TextModel: "fixture-model", SpeechProvider: "none", AnthropicKey: "fixture-key", AnthropicBaseURL: server.URL + "/v1/"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return provider.(*AnthropicText)
}

func TestAnthropicMessagesRequestAndOutputCeiling(t *testing.T) {
	for _, test := range []struct {
		name      string
		requested int
		want      int
	}{{"default", 0, 4096}, {"negative_uses_default", -1, 4096}, {"small", 512, 512}, {"visible_need_above_old_ceiling", 9000, 9000}} {
		t.Run(test.name, func(t *testing.T) {
			p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-key" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("native Messages headers or path lost")
				}
				var body struct {
					Model, System string
					MaxTokens     int `json:"max_tokens"`
					Messages      []struct{ Role, Content string }
					OutputConfig  struct {
						Format struct {
							Type   string
							Schema json.RawMessage
						}
					} `json:"output_config"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.Model != "fixture-model" || body.System != "Use supplied evidence" || body.MaxTokens != test.want || len(body.Messages) != 1 || body.Messages[0].Role != "user" || body.Messages[0].Content != `{"story":"fixture"}` || body.OutputConfig.Format.Type != "json_schema" || !strings.Contains(string(body.OutputConfig.Format.Schema), `"additionalProperties":false`) {
					t.Errorf("request lost schema or configuration: %+v", body)
				}
				w.Write([]byte(anthropicSuccess))
			})
			raw, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Instructions: "Use supplied evidence", Input: map[string]string{"story": "fixture"}, Schema: json.RawMessage(`{"type":"object","additionalProperties":false}`), MaxOutputTokens: test.requested})
			if err != nil || string(raw) != `{"turns":[]}` {
				t.Fatalf("JSON extraction failed: %s %v", raw, err)
			}
			if p.Info().Name != "anthropic" || p.Info().Model != "fixture-model" || p.Info().Mode != "generated" || p.Info().Namespace != domain.Hash(strings.TrimRight(p.transport.base, "/")) {
				t.Fatal("provider identity lost", p.Info())
			}
		})
	}
}

func TestAnthropicResponsesAndUsage(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
		want   error
	}{
		{"success", anthropicSuccess, 200, nil},
		{"refusal_stop", `{"stop_reason":"refusal","content":[{"type":"text","text":"{}"}]}`, 200, ErrRefusal},
		{"refusal_block", `{"stop_reason":"end_turn","content":[{"type":"text","text":"{}"},{"type":"refusal","text":"no"}]}`, 200, ErrRefusal},
		{"truncated", `{"stop_reason":"max_tokens","content":[{"type":"text","text":"{}"}]}`, 200, ErrIncomplete},
		{"pause_turn", `{"stop_reason":"pause_turn","content":[{"type":"text","text":"{}"}]}`, 200, ErrIncomplete},
		{"tool_stop", `{"stop_reason":"tool_use","content":[{"type":"text","text":"{}"}]}`, 200, ErrIncomplete},
		{"missing_stop", `{"content":[{"type":"text","text":"{}"}]}`, 200, ErrIncomplete},
		{"non_json_text", `{"stop_reason":"end_turn","content":[{"type":"text","text":"not JSON"}]}`, 200, ErrMalformed},
		{"empty", `{"stop_reason":"end_turn","content":[]}`, 200, ErrMalformed},
		{"non_text", `{"stop_reason":"end_turn","content":[{"type":"thinking","text":"{}"}]}`, 200, ErrMalformed},
		{"malformed_envelope", `not JSON`, 200, ErrMalformed},
		{"http_error", `{"error":{"message":"fixture-key private source"}}`, 401, errors.New("http")},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				w.Write([]byte(test.body))
			})
			p.transport.maxAttempts = 1
			sink := &recordingUsage{}
			RecordUsage(p, sink)
			ctx := usage.WithScope(context.Background(), "station", "story", "")
			raw, err := p.GenerateJSON(ctx, JSONRequest{Task: "editorial_review", Input: map[string]string{}, Schema: json.RawMessage(`{"type":"object"}`)})
			if test.want == nil {
				if err != nil || string(raw) != `{"turns":[]}` {
					t.Fatal("valid structured response rejected", string(raw), err)
				}
			} else if err == nil || test.want == ErrRefusal && !errors.Is(err, ErrRefusal) || test.want == ErrMalformed && !errors.Is(err, ErrMalformed) || test.want == ErrIncomplete && !errors.Is(err, ErrIncomplete) {
				t.Fatal("failure classification lost", err)
			}
			if err != nil && (strings.Contains(err.Error(), "fixture-key") || strings.Contains(err.Error(), "private source")) {
				t.Fatal("private provider response leaked", err)
			}
			if len(sink.events) != 1 || sink.canceled {
				t.Fatal("provider attempt was not recorded", sink)
			}
			event := sink.events[0]
			if event.Provider != "anthropic" || event.Model != "fixture-model" || event.Namespace != p.Info().Namespace || event.StationID != "station" || event.ResourceID != "story" || event.Stage != "editorial_review" || event.Attempt != 1 || event.HTTPStatus != test.status {
				t.Fatal("usage lost request attribution", event)
			}
			if test.name == "success" {
				if event.Tokens == nil || event.Tokens.Input != 12 || event.Tokens.Output != 8 || !event.UsageReported {
					t.Fatal("native token usage lost", event)
				}
			} else if event.Tokens != nil || event.UsageReported {
				t.Fatal("missing usage invented", event)
			}
		})
	}
}

func TestAnthropicSchemaRetainsConstraintsAsInstructions(t *testing.T) {
	input := json.RawMessage(`{"type":"object","properties":{"minimum":{"type":"integer","minimum":0,"maximum":10},"text":{"type":"string","minLength":1,"maxLength":240,"pattern":"^[a-z]+$","description":"Speak plainly."},"members":{"type":"array","minItems":1,"maxItems":2,"uniqueItems":true,"items":{"type":"string","enum":["a","b"]}}},"required":["minimum","text","members"],"additionalProperties":false,"$defs":{"fraction":{"type":"number","exclusiveMinimum":0,"exclusiveMaximum":1,"multipleOf":0.1}},"anyOf":[{"type":"integer","maximum":2}]}`)
	original := string(input)
	raw, err := anthropicSchema(input)
	if err != nil || string(input) != original {
		t.Fatal("schema adaptation mutated the request", string(input), err)
	}
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		t.Fatal("adapted schema is not JSON")
	}
	properties := schema["properties"].(map[string]any)
	for _, name := range []string{"minimum", "text", "members"} {
		property := properties[name].(map[string]any)
		if property["description"] == nil {
			t.Fatal("bound instructions lost", name)
		}
		for _, key := range []string{"minimum", "maximum", "minLength", "maxLength", "pattern", "minItems", "maxItems", "uniqueItems"} {
			if _, exists := property[key]; exists {
				t.Fatal("unsupported grammar constraint remained", key)
			}
		}
	}
	text := properties["text"].(map[string]any)["description"].(string)
	if !strings.Contains(text, "Speak plainly.") || !strings.Contains(text, "maxLength: 240.") || !strings.Contains(text, "pattern: ^[a-z]+$.") || schema["additionalProperties"] != false || properties["members"].(map[string]any)["items"].(map[string]any)["enum"] == nil {
		t.Fatal("schema adaptation lost content", string(raw))
	}
	definition := schema["$defs"].(map[string]any)["fraction"].(map[string]any)
	if definition["exclusiveMinimum"] != nil || definition["exclusiveMaximum"] != nil || definition["multipleOf"] != nil || schema["anyOf"].([]any)[0].(map[string]any)["maximum"] != nil {
		t.Fatal("nested schema constraints remained", string(raw))
	}
}

func TestAnthropicInvalidInputNeverDispatches(t *testing.T) {
	var calls atomic.Int32
	p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(anthropicSuccess))
	})
	for _, request := range []JSONRequest{
		{Input: make(chan int), Schema: json.RawMessage(`{"type":"object"}`)},
		{Input: "fixture", Schema: json.RawMessage(`not JSON`)},
		{Input: "fixture", Schema: json.RawMessage(`[]`)},
		{Input: "fixture", Schema: json.RawMessage(`null`)},
	} {
		if _, err := p.GenerateJSON(context.Background(), request); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid input dispatched", calls.Load())
	}
}

func TestAnthropicClientTimeoutRetained(t *testing.T) {
	p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected HTTP dispatch") })
	roundTrip := attemptRoundTrip(func(r *http.Request) (*http.Response, error) {
		deadline, bounded := r.Context().Deadline()
		if !bounded || time.Until(deadline) > time.Second || time.Until(deadline) <= 0 {
			t.Error("native header wrapper discarded the configured client timeout")
		}
		if r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Error("configured client transport lost native headers")
		}
		return fixtureResponse(r, 200, anthropicSuccess), nil
	})
	p.transport.client.Transport = roundTrip
	p.transport.client.Timeout = time.Second
	if _, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, wrapped := p.transport.client.Transport.(anthropicHeaders); wrapped {
		t.Fatal("native headers mutated the shared client's transport")
	}
}

func TestAnthropicResponseSizeAndCanceledContext(t *testing.T) {
	var calls atomic.Int32
	p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(strings.Repeat(" ", (2<<20)+1)))
	})
	sink := &recordingUsage{}
	RecordUsage(p, sink)
	request := JSONRequest{Task: "dialogue", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`)}
	if _, err := p.GenerateJSON(context.Background(), request); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatal("oversized response accepted", err)
	}
	if calls.Load() != 1 || len(sink.events) != 1 || sink.events[0].Outcome != "response_too_large" || sink.events[0].Tokens != nil {
		t.Fatal("response size failure lost its unknown attempt", calls.Load(), sink.events)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.GenerateJSON(ctx, request); !errors.Is(err, context.Canceled) || calls.Load() != 1 || len(sink.events) != 1 {
		t.Fatal("canceled generation dispatched or charged a new request", err, calls.Load())
	}
}

func TestAnthropicConfigurationAndEndpointIdentity(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "fixture-key")
	t.Setenv("ANTHROPIC_BASE_URL", "http://localhost:1234/v1")
	c := ConfigFromEnv()
	if c.AnthropicKey != "fixture-key" || c.AnthropicBaseURL != "http://localhost:1234/v1" {
		t.Fatal("Anthropic environment configuration lost")
	}
	c = Config{TextProvider: "anthropic", SpeechProvider: "none", AnthropicKey: "fixture-key"}
	resolved, err := ResolveConfig(c)
	if err != nil || resolved.TextModel != DefaultAnthropicTextModel || resolved.AnthropicBaseURL != "https://api.anthropic.com/v1" {
		t.Fatal("provider defaults lost", resolved, err)
	}
	first, _, err := NewRegistry().Build(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.AnthropicBaseURL = "http://localhost:1234/v1"
	second, _, err := NewRegistry().Build(c, nil)
	if err != nil || first.Info().Model != second.Info().Model || first.Info().Fingerprint() == second.Info().Fingerprint() {
		t.Fatal("endpoint identity lost", err)
	}
	c.TextModel = "claude-sonnet-4-5-custom"
	custom, _, err := NewRegistry().Build(c, nil)
	if err != nil || custom.Info().Model != c.TextModel {
		t.Fatal("custom model lost", err)
	}
	c.AnthropicKey = ""
	if _, _, err := NewRegistry().Build(c, nil); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatal("missing credential did not fail locally", err)
	}
	resolved, err = ResolveConfig(Config{AnthropicKey: "fixture-key"})
	if err != nil || resolved.TextProvider != "preview" || resolved.SpeechProvider != "none" {
		t.Fatal("new credential silently selected a provider", resolved, err)
	}
}

func configureAnthropicAdmission(t *testing.T, p *AnthropicText) (*store.Store, *usage.Gate, context.Context) {
	t.Helper()
	_, db, gate, ctx := controlledTransport(t, 2, 1, nil)
	settings, err := db.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	info := p.Info()
	settings.Rates = []usage.Rate{{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", CachedInputPerMillion: "0.1", Source: "fixture"}}
	if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	if err := ConfigureAdmission(p, gate); err != nil {
		t.Fatal(err)
	}
	p.transport.retryWait = func(context.Context, time.Duration) error { return nil }
	fakePacerClock(p.transport.pacer)
	return db, gate, ctx
}

func TestAnthropicAdmissionChargesRetriesAndRechecksStop(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "retry", true: "stopped_retry"}[stop], func(t *testing.T) {
			var calls atomic.Int32
			var db *store.Store
			ready := make(chan struct{})
			p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				<-ready
				attempt := calls.Add(1)
				events, err := db.UsageEvents(context.Background(), time.Time{}, "")
				if err != nil || len(events) != int(attempt) || events[0].Admission == nil || events[0].Admission.State != "reserved" {
					t.Error("dispatch preceded durable reservation", events, err)
				}
				if attempt == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					w.Write([]byte(`{"usage":{"input_tokens":1,"output_tokens":1},"error":{"message":"private source"}}`))
					return
				}
				w.Write([]byte(anthropicSuccess))
			})
			var ctx context.Context
			db, _, ctx = configureAnthropicAdmission(t, p)
			close(ready)
			if stop {
				p.transport.retryWait = func(context.Context, time.Duration) error {
					policy, err := db.ProductionPolicy(context.Background())
					if err != nil {
						return err
					}
					policy.Stopped = true
					_, err = db.SaveProductionPolicy(context.Background(), policy, policy.Version)
					return err
				}
			}
			_, err := p.GenerateJSON(ctx, JSONRequest{Task: "dialogue", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300})
			wantAttempts := 2
			if stop {
				wantAttempts = 1
				if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "production_stopped" {
					t.Fatal("Stop did not fence the retry", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, "")
			if err != nil || calls.Load() != int32(wantAttempts) || len(events) != wantAttempts {
				t.Fatal("retry charge count wrong", calls.Load(), events, err)
			}
			for _, event := range events {
				if event.Provider != "anthropic" || event.Stage != "dialogue" || event.Admission == nil || event.Admission.State != "settled" || event.Admission.ChargedMicroUSD == nil || *event.Admission.ChargedMicroUSD <= 0 || event.Tokens == nil {
					t.Fatal("native attempt lost its charge", event)
				}
			}
		})
	}
}

func TestAnthropicAdmissionDeniesBeforeDispatch(t *testing.T) {
	for _, scenario := range []string{"stop", "funding_window", "budget", "unpriced"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			p := anthropicFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Write([]byte(anthropicSuccess))
			})
			db, gate, ctx := configureAnthropicAdmission(t, p)
			policy, _ := db.ProductionPolicy(context.Background())
			want := "production_stopped"
			switch scenario {
			case "stop":
				policy.Stopped = true
			case "funding_window":
				policy.Limits.PeriodEnd = gate.Now().Add(-time.Minute)
				want = "production_period_inactive"
			case "budget":
				policy.Limits.BudgetMicroUSD = testBudget(1)
				want = "platform_cap"
			case "unpriced":
				settings, _ := db.PricingSettings(context.Background())
				settings.Rates = nil
				if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
					t.Fatal(err)
				}
				want = "model_unpriced"
			}
			if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			_, err := p.GenerateJSON(ctx, JSONRequest{Task: "dialogue", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), MaxOutputTokens: 300})
			if blocked, ok := usage.Blocked(err); !ok || blocked.Code != want || calls.Load() != 0 {
				t.Fatal("denied production dispatched", scenario, calls.Load(), err)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, "")
			if err != nil || len(events) != 0 {
				t.Fatal("denial created a paid attempt", events, err)
			}
		})
	}
}
