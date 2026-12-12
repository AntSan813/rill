package usage_test

import (
	"math"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func TestResponseUsageIncludesGeminiThinkingAndDoesNotDoubleCountResponsesReasoning(t *testing.T) {
	for _, fixture := range []struct{ provider, raw string }{
		{"gemini", `{"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":200,"thoughtsTokenCount":50,"cachedContentTokenCount":200}}`},
		{"openai", `{"usage":{"input_tokens":1000,"output_tokens":250,"input_tokens_details":{"cached_tokens":200},"output_tokens_details":{"reasoning_tokens":50}}}`},
		{"openai-compatible", `{"usage":{"prompt_tokens":1000,"completion_tokens":250,"prompt_tokens_details":{"cached_tokens":200},"completion_tokens_details":{"reasoning_tokens":50}}}`},
		{"anthropic", `{"usage":{"input_tokens":1000,"output_tokens":250,"input_tokens_details":{"cached_tokens":200},"output_tokens_details":{"thinking_tokens":50}}}`},
	} {
		tokens := usage.ParseTokens(fixture.provider, []byte(fixture.raw))
		if tokens == nil || *tokens != (usage.Tokens{Input: 1000, Output: 250, CachedInput: 200, Thinking: 50}) {
			t.Fatalf("bad %s usage: %+v", fixture.provider, tokens)
		}
		cost := usage.Estimate(tokens, &usage.Rate{Provider: fixture.provider, Model: "fixture", InputPerMillion: "0.3", OutputPerMillion: "2.5", CachedInputPerMillion: "0.03"})
		if cost == nil || math.Abs(*cost-.000871) > 1e-12 {
			t.Fatalf("cached or thinking tokens priced incorrectly: %v", cost)
		}
	}
}

func TestAnthropicThinkingUsesNativeInclusiveBreakdown(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		thinking int64
	}{
		{`{"usage":{"input_tokens":25,"output_tokens":348,"output_tokens_details":{"thinking_tokens":312,"reasoning_tokens":1}}}`, 312},
		{`{"usage":{"input_tokens":25,"output_tokens":348},"content":[{"type":"thinking","thinking":"short summary"}]}`, 0},
		{`{"usage":{"input_tokens":25,"output_tokens":348,"output_tokens_details":{"thinking_tokens":0}}}`, 0},
	} {
		tokens := usage.ParseTokens("anthropic", []byte(tc.raw))
		if tokens == nil || tokens.Output != 348 || tokens.Thinking != tc.thinking {
			t.Fatal("native thinking was double-counted or guessed", tokens)
		}
	}
	for _, raw := range []string{
		`{"usage":{"input_tokens":25,"output_tokens":348,"output_tokens_details":{"thinking_tokens":349}}}`,
		`{"usage":{"input_tokens":25,"output_tokens":348,"output_tokens_details":{"thinking_tokens":-1}}}`,
	} {
		if usage.ParseTokens("anthropic", []byte(raw)) != nil {
			t.Fatal("invalid native breakdown accepted", raw)
		}
	}
}

func TestProviderReportedCostUnknownZeroAndNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want float64
	}{
		{`{"usage":{"cost":0.00123}}`, 0.00123},
		{`{"usage":{"cost":"0.00123"}}`, 0.00123},
		{`{"usage":{"cost":0}}`, 0},
	} {
		cost := usage.ParseReportedCost([]byte(tc.raw))
		if cost == nil || *cost != tc.want {
			t.Fatal("provider cost missing", tc.raw, cost)
		}
	}
	for _, raw := range []string{`{}`, `{"usage":{}}`, `{"usage":{"cost":null}}`, `{"usage":{"cost":-0.1}}`, `{"usage":{"cost":"NaN"}}`, `{"usage":{"cost":"+Inf"}}`, `{"usage":{"cost":1e309}}`, `{"usage":{"cost":true}}`, `{"usage":{"cost":{}}}`, `raw PCM`} {
		if usage.ParseReportedCost([]byte(raw)) != nil {
			t.Fatal("invalid cost became a reported value", raw)
		}
	}
}

func TestUnknownUsageAndPricingNeverBecomeZero(t *testing.T) {
	for _, raw := range []string{`{}`, `{"usageMetadata":{"promptTokenCount":2}}`, `{"usageMetadata":{"promptTokenCount":-1,"candidatesTokenCount":2}}`, `{"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"cachedContentTokenCount":4}}`, `raw PCM`} {
		if usage.ParseTokens("gemini", []byte(raw)) != nil {
			t.Fatalf("invented usage from %s", raw)
		}
	}
	if usage.Estimate(nil, &usage.Rate{}) != nil || usage.Estimate(&usage.Tokens{}, nil) != nil {
		t.Fatal("missing data reported free")
	}
	tokens := usage.ParseTokens("gemini", []byte(`{"usageMetadata":{"promptTokenCount":0,"candidatesTokenCount":0}}`))
	if tokens == nil {
		t.Fatal("explicit zero usage lost")
	}
	cost := usage.Estimate(tokens, &usage.Rate{Provider: "fixture", Model: "fixture"})
	if cost == nil || *cost != 0 {
		t.Fatal("explicit free rate not respected")
	}
}

func TestRatesRespectEndpointAndPromotionalExpiry(t *testing.T) {
	op := usage.Operation{Provider: "gemini", Model: "gemini-3.8-flash-tts", Namespace: domain.Hash("https://generativelanguage.googleapis.com/v1beta")}
	before := usage.DefaultRate(op, time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC))
	after := usage.DefaultRate(op, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if before == nil || after == nil || before.InputPerMillion != "0.50" || before.OutputPerMillion != "9" || after.InputPerMillion != "1" || after.OutputPerMillion != "18" {
		t.Fatal("promotion applied outside its period")
	}
	op.Namespace = "custom-gateway"
	if usage.DefaultRate(op, time.Now()) != nil {
		t.Fatal("direct-vendor price assigned to a custom endpoint")
	}
}

func TestSummaryPricesModelsSeparatelyAndExposesUnpricedAttempts(t *testing.T) {
	one, two := .3, .5
	result := usage.Summarize([]usage.Event{
		{Operation: usage.Operation{Provider: "gemini", Model: "writer", Stage: "dialogue"}, Outcome: "response", Attempt: 1, Tokens: &usage.Tokens{Input: 1e6}, EstimatedUSD: &one},
		{Operation: usage.Operation{Provider: "gemini", Model: "speech", Stage: "story_audio"}, Outcome: "response", Attempt: 1, Tokens: &usage.Tokens{Input: 1e6}, EstimatedUSD: &two},
		{Operation: usage.Operation{Provider: "gemini", Model: "writer", Stage: "dialogue"}, Outcome: "http_error", Attempt: 2},
	})
	if math.Abs(result.Total.EstimatedUSD-.8) > 1e-12 || result.Total.Requests != 3 || result.Total.Retries != 1 || result.Total.FailedRequests != 1 || result.Total.UnknownUsage != 1 || result.Total.UnpricedRequests != 1 {
		t.Fatalf("incorrect summary: %+v", result)
	}
	if len(result.Models) != 2 || len(result.Stages) != 2 {
		t.Fatal("different models or stages merged")
	}
}
