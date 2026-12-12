package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/decisions"
	"github.com/AntSan813/rill/internal/usage"
)

func typedRequest() decisions.Request {
	return decisions.Request{Stage: "decision_newsworthy", Instructions: "Use only the supplied reporting.", State: map[string]string{"title": "A private fixture report"}, Questions: []decisions.Question{
		{ID: "worth", Kind: decisions.YesNo, Instructions: "Worth a segment?"},
		{ID: "topic", Kind: decisions.Choice, Instructions: "Choose one topic.", Options: []decisions.Option{{Value: "Models", Description: "Model capabilities"}, {Value: "Policy", Description: "Regulation"}}},
		{ID: "score", Kind: decisions.Score, Instructions: "Rate newsworthiness.", Levels: []string{"Skip", "Minor", "Useful", "Major", "Exceptional"}},
	}}
}

const jevResponse = `{"model":"typesafe/jev-1.13-20260917","answers":{"worth":{"type":"noul","noul":0.08},"topic":{"type":"choice","choice":"Models","confidence":0.76,"probabilities":{"Models":0.9,"Policy":0.1}},"score":{"type":"score","score":2.8,"confidence":0.6,"probabilities":{"0":0,"1":0,"2":0.2,"3":0.8,"4":0},"legend":{"0":"Skip","1":"Minor","2":"Useful","3":"Major","4":"Exceptional"}}},"usage":{"input_tokens":476,"output_tokens":70,"cost":0.000019992}}`
const chatResponse = `{"choices":[{"finish_reason":"stop","message":{"content":"{\"worth\":false,\"topic\":\"Models\",\"score\":3.8}"}}],"usage":{"prompt_tokens":500,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":20}}}`

func TestDecisionAdapterTypedProtocolsAndUsage(t *testing.T) {
	for _, model := range []string{JevModel, LunaModel, HaikuModel} {
		t.Run(model, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("missing method or credentials")
				}
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				var sentModel string
				json.Unmarshal(body["model"], &sentModel)
				if sentModel != model {
					t.Errorf("wrong model %s", sentModel)
				}
				if model == JevModel {
					if r.URL.Path != "/alpha/decisions" || len(body["state"]) == 0 {
						t.Error("Jev used the wrong endpoint or state")
					}
					var questions map[string]struct {
						Type         string `json:"type"`
						Instructions string `json:"instructions"`
					}
					json.Unmarshal(body["questions"], &questions)
					if len(questions) != 3 || questions["worth"].Type != "noul" || questions["topic"].Type != "choice" || questions["score"].Type != "score" || !strings.Contains(questions["worth"].Instructions, typedRequest().Instructions) {
						t.Error("typed Jev questions lost shared instructions")
					}
					w.Write([]byte(jevResponse))
				} else {
					var routing map[string]any
					if err := json.Unmarshal(body["provider"], &routing); err != nil || routing["data_collection"] != "deny" || routing["require_parameters"] != true {
						t.Error("missing private, parameter-compatible routing", routing, err)
					}
					if r.URL.Path != "/v1/chat/completions" {
						t.Error("chat used the wrong endpoint")
					}
					var format struct {
						Type   string `json:"type"`
						Schema struct {
							Strict bool   `json:"strict"`
							Name   string `json:"name"`
							Schema struct {
								Required   []string `json:"required"`
								Additional bool     `json:"additionalProperties"`
								Properties map[string]struct {
									Type        string          `json:"type"`
									Enum        []string        `json:"enum"`
									Description string          `json:"description"`
									Minimum     json.RawMessage `json:"minimum"`
									Maximum     json.RawMessage `json:"maximum"`
								} `json:"properties"`
							} `json:"schema"`
						} `json:"json_schema"`
					}
					json.Unmarshal(body["response_format"], &format)
					score := format.Schema.Schema.Properties["score"]
					if format.Type != "json_schema" || !format.Schema.Strict || format.Schema.Name != "decision_newsworthy" || len(format.Schema.Schema.Required) != 3 || format.Schema.Schema.Additional || format.Schema.Schema.Properties["worth"].Type != "boolean" || len(format.Schema.Schema.Properties["topic"].Enum) != 2 || score.Type != "number" || score.Description != "Score from 1 to 5 inclusive. Fractional positions are allowed." || len(score.Minimum) > 0 || len(score.Maximum) > 0 {
						t.Error("chat schema failed to bound typed answers")
					}
					if len(body["logprobs"]) > 0 {
						t.Error("requested unsupported logprobs")
					}
					w.Write([]byte(chatResponse))
				}
			}))
			defer srv.Close()
			p, err := NewDecisionProvider(DecisionConfig{Model: model, Key: "fixture-key", BaseURL: srv.URL}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingUsage{}
			RecordUsage(p, sink)
			if calls != 0 {
				t.Fatal("configuration dispatched a request")
			}
			result, err := p.Decide(usage.WithScope(context.Background(), "station", "S01", ""), typedRequest())
			if err != nil || calls != 1 || result.Usage == nil || result.Answers["worth"].Yes == nil || *result.Answers["worth"].Yes || result.Answers["topic"].Choice != "Models" || result.Answers["score"].Score == nil || *result.Answers["score"].Score != 3.8 {
				t.Fatalf("wrong typed result: %+v %v", result, err)
			}
			if len(sink.events) != 1 || sink.events[0].Stage != "decision_newsworthy" || sink.events[0].ResourceID != "S01" || sink.events[0].Provider != "openrouter" || sink.events[0].Model != model || sink.events[0].Tokens == nil {
				t.Fatalf("usage lost decision identity: %+v", sink.events)
			}
			if model == JevModel {
				if result.Answers["worth"].Probability == nil || *result.Answers["worth"].Probability != 0.92 || *result.Answers["topic"].Probability != 0.9 || result.Answers["score"].Probabilities["4"] != 0.8 || result.ReportedCostUSD == nil {
					t.Fatal("Jev probabilities or weighted levels changed")
				}
			} else if result.Answers["worth"].Probability != nil || result.Answers["topic"].Confidence != nil || result.ReportedCostUSD != nil || result.Usage.CachedInput != 20 {
				t.Fatal("unavailable probabilities became invented confidence")
			}
			encoded, _ := json.Marshal(sink.events)
			if strings.Contains(string(encoded), "private fixture") || strings.Contains(string(encoded), "fixture-key") {
				t.Fatal("ledger retained private content")
			}
			invalid := typedRequest()
			invalid.Questions[0].Kind = "free_text"
			if _, err := p.Decide(context.Background(), invalid); err == nil || calls != 1 {
				t.Fatal("invalid request reached the transport")
			}
		})
	}
}

func TestJevMissingOptionalProbabilityAndMalformedAnswers(t *testing.T) {
	for _, fixture := range []struct {
		name, body string
		want       error
	}{
		{"optional_missing", `{"model":"typesafe/jev-1.13-20260917","answers":{"worth":{"type":"noul","noul":0.5},"topic":{"type":"choice","choice":"Policy"},"score":{"type":"score","score":1.5}}}`, nil},
		{"invalid_json", `{`, ErrMalformed},
		{"missing_model", strings.Replace(jevResponse, `"model":"typesafe/jev-1.13-20260917",`, "", 1), ErrMalformed},
		{"different_model", strings.Replace(jevResponse, `"model":"typesafe/jev-1.13-20260917"`, `"model":"typesafe/jev-1.14"`, 1), ErrMalformed},
		{"missing_answer", `{"answers":{}}`, ErrMalformed},
		{"missing_noul", strings.Replace(jevResponse, `"noul":0.08`, `"noul":null`, 1), ErrMalformed},
		{"probability_out_of_range", strings.Replace(jevResponse, `"noul":0.08`, `"noul":1.08`, 1), ErrMalformed},
		{"wrong_kind", strings.Replace(jevResponse, `"type":"noul"`, `"type":"choice"`, 1), ErrMalformed},
		{"unknown_choice", strings.Replace(jevResponse, `"choice":"Models"`, `"choice":"Unknown"`, 1), ErrMalformed},
		{"invalid_distribution", strings.Replace(jevResponse, `"Models":0.9`, `"Models":0.2`, 1), ErrMalformed},
		{"invalid_confidence", strings.Replace(jevResponse, `"confidence":0.76`, `"confidence":1.76`, 1), ErrMalformed},
		{"score_out_of_range", strings.Replace(jevResponse, `"score":2.8`, `"score":5`, 1), ErrMalformed},
		{"missing_score", strings.Replace(jevResponse, `"score":2.8`, `"score":null`, 1), ErrMalformed},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(fixture.body)) }))
			defer srv.Close()
			p, _ := NewDecisionProvider(DecisionConfig{Model: "jev", Key: "fixture", BaseURL: srv.URL}, srv.Client())
			result, err := p.Decide(context.Background(), typedRequest())
			if !errors.Is(err, fixture.want) {
				t.Fatalf("got %v; want %v", err, fixture.want)
			}
			if fixture.name == "optional_missing" && (result.Answers["topic"].Probability != nil || result.Answers["score"].Confidence != nil || result.Usage != nil) {
				t.Fatal("missing metadata became a zero or confidence")
			}
		})
	}
}

func TestJevDistributionRoundingTolerance(t *testing.T) {
	keys := []string{"same", "other"}
	balancedProbability := 1 / float64(len(keys))
	for _, test := range []struct {
		name  string
		delta float64
		want  bool
	}{
		{"within_lower_tolerance", -jevDistributionTolerance / 2, true},
		{"within_upper_tolerance", jevDistributionTolerance / 2, true},
		{"outside_lower_tolerance", -jevDistributionTolerance * 2, false},
		{"outside_upper_tolerance", jevDistributionTolerance * 2, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validDistribution(map[string]float64{"same": balancedProbability + test.delta, "other": balancedProbability}, keys); got != test.want {
				t.Errorf("distribution accepted=%v, want %v", got, test.want)
			}
		})
	}
}

func TestCompatibleDecisionMalformedRefusedAndMissingUsage(t *testing.T) {
	for _, fixture := range []struct {
		name, body string
		want       error
	}{
		{"missing_usage", strings.Split(chatResponse, `,"usage"`)[0] + `}`, nil},
		{"invalid_json", `{`, ErrMalformed},
		{"no_choice", `{"choices":[]}`, ErrMalformed},
		{"wrong_type", strings.Replace(chatResponse, `\"worth\":false`, `\"worth\":\"false\"`, 1), ErrMalformed},
		{"unknown_choice", strings.Replace(chatResponse, `\"Models\"`, `\"Unknown\"`, 1), ErrMalformed},
		{"null_answer", strings.Replace(chatResponse, `\"worth\":false`, `\"worth\":null`, 1), ErrMalformed},
		{"score_out_of_range", strings.Replace(chatResponse, `\"score\":3.8`, `\"score\":6`, 1), ErrMalformed},
		{"truncated", strings.Replace(chatResponse, `"stop"`, `"length"`, 1), ErrMalformed},
		{"filtered", strings.Replace(chatResponse, `"stop"`, `"content_filter"`, 1), ErrRefusal},
		{"refused", `{"choices":[{"finish_reason":"stop","message":{"refusal":"private refusal"}}]}`, ErrRefusal},
		{"extra_answer", strings.Replace(chatResponse, `\"score\":3.8`, `\"score\":3.8,\"made_up\":true`, 1), ErrMalformed},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(fixture.body)) }))
			defer srv.Close()
			p, _ := NewDecisionProvider(DecisionConfig{Model: "luna", Key: "fixture", BaseURL: srv.URL}, srv.Client())
			result, err := p.Decide(context.Background(), typedRequest())
			if !errors.Is(err, fixture.want) {
				t.Fatalf("got %v; want %v", err, fixture.want)
			}
			if fixture.want == nil && result.Usage != nil {
				t.Fatal("missing usage became zero tokens")
			}
		})
	}
}

func TestDecisionErrorsAdmissionRetriesAndSettlement(t *testing.T) {
	for _, model := range []string{JevModel, LunaModel} {
		t.Run(model, func(t *testing.T) {
			calls := 0
			var beforeDispatch func()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				beforeDispatch()
				if calls == 1 {
					w.WriteHeader(503)
					w.Write([]byte(`{"error":"private key and report"}`))
					return
				}
				if model == JevModel {
					w.Write([]byte(jevResponse))
				} else {
					w.Write([]byte(chatResponse))
				}
			}))
			defer srv.Close()
			_, db, gate, ctx := controlledTransport(t, 2, 1, nil)
			p, _ := NewDecisionProvider(DecisionConfig{Model: model, Key: "fixture", BaseURL: srv.URL}, srv.Client())
			info := p.Info()
			pricing, _ := db.PricingSettings(ctx)
			pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", CachedInputPerMillion: "0.1", Source: "fictional fixture"})
			if _, err := db.SavePricing(ctx, pricing, pricing.Version); err != nil {
				t.Fatal(err)
			}
			if err := ConfigureAdmission(p, gate); err != nil {
				t.Fatal(err)
			}
			switch adapter := p.(type) {
			case *JevDecisions:
				adapter.transport.retryWait = func(context.Context, time.Duration) error { return nil }
			case *CompatibleDecisions:
				adapter.transport.retryWait = func(context.Context, time.Duration) error { return nil }
			}
			beforeDispatch = func() {
				events, err := db.UsageEvents(context.Background(), time.Time{}, "")
				if err != nil || len(events) != calls || events[0].Admission == nil || events[0].Admission.State != "reserved" || *events[0].Admission.ReservedMicroUSD <= 0 {
					t.Errorf("no durable dollar reservation before request: %+v %v", events, err)
				}
			}
			_, err := p.Decide(ctx, typedRequest())
			if err != nil || calls != 2 {
				t.Fatalf("retry failed: %v calls=%d", err, calls)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, "")
			if err != nil || len(events) != 2 || events[0].Attempt != 2 || events[0].Admission.State != "settled" || events[0].EstimatedUSD == nil || events[0].Stage != "decision_newsworthy" || events[1].EstimatedUSD == nil || *events[1].EstimatedUSD != 0 {
				t.Fatalf("decision attempts did not settle: %+v %v", events, err)
			}
			policy, _ := db.ProductionPolicy(ctx)
			policy.Stopped = true
			if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
				t.Fatal(err)
			}
			_, err = p.Decide(ctx, typedRequest())
			blocked, ok := usage.Blocked(err)
			if !ok || blocked.Code != "production_stopped" || calls != 2 {
				t.Fatal("Stop allowed another decision", err)
			}
		})
	}
	for _, model := range []string{"jev", "luna"} {
		t.Run(model+"_http_error", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(401)
				w.Write([]byte(`{"error":"private credential"}`))
			}))
			defer srv.Close()
			p, _ := NewDecisionProvider(DecisionConfig{Model: model, Key: "fixture", BaseURL: srv.URL}, srv.Client())
			sink := &recordingUsage{}
			RecordUsage(p, sink)
			_, err := p.Decide(context.Background(), typedRequest())
			var request *RequestError
			if !errors.As(err, &request) || request.Status != 401 || strings.Contains(err.Error(), "private") || len(sink.events) != 1 || sink.events[0].Outcome != "http_error" {
				t.Fatal("unsafe or missing HTTP error", err)
			}
		})
	}
}

func TestDecisionConfigurationSwapsWithoutIO(t *testing.T) {
	t.Setenv("DECISION_MODEL", "haiku")
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "")
	t.Setenv("OPENROUTER_API_KEY", "fixture-key")
	config := DecisionConfigFromEnv()
	if config.Model != "haiku" || config.Key != "fixture-key" {
		t.Fatal("decision environment was ignored")
	}
	for _, name := range []string{"jev", "luna", "haiku"} {
		config.Model = name
		p, err := NewDecisionProvider(config, &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
			t.Fatal("configuration called a provider")
			return nil, fmt.Errorf("unexpected request")
		})})
		if err != nil || p.Info().Name != "openrouter" {
			t.Fatal("model swap failed", err)
		}
	}
	for _, invalid := range []DecisionConfig{{Model: "unknown", Key: "fixture"}, {Model: "jev"}, {Key: "fixture"}} {
		if _, err := NewDecisionProvider(invalid, nil); err == nil {
			t.Fatal("invalid or unselected configuration was accepted")
		}
	}
}

func TestDecisionKeyUsesProviderEntryAndKeepsDeprecatedFallback(t *testing.T) {
	t.Setenv("DECISION_MODEL", "luna")
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "canonical-fixture-key")
	t.Setenv("OPENROUTER_API_KEY", "deprecated-fixture-key")
	if got := DecisionConfigFromEnv().Key; got != "canonical-fixture-key" {
		t.Fatalf("provider entry key did not take precedence: %q", got)
	}
	t.Setenv("FINALFM_PROVIDER_KEY_OPENROUTER", "")
	if got := DecisionConfigFromEnv().Key; got != "deprecated-fixture-key" {
		t.Fatal("deprecated compatibility key was not retained")
	}
	t.Setenv("OPENROUTER_API_KEY", "")
	if _, err := NewDecisionProvider(DecisionConfigFromEnv(), nil); err == nil || !strings.Contains(err.Error(), "FINALFM_PROVIDER_KEY_OPENROUTER") {
		t.Fatal("missing-key error did not identify canonical configuration", err)
	}
}
