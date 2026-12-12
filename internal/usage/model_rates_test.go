package usage_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func TestVerifiedNativeModelRates(t *testing.T) {
	for _, fixture := range []struct {
		provider, model, input, output, cached, source string
	}{
		{"anthropic", "claude-opus-5-5", "4", "20", "0.20", "Anthropic standard pricing (global routing) · verified 2026-10-15"},
		{"anthropic", "claude-sonnet-5-5", "2", "10", "0.10", "Anthropic standard pricing (global routing) · verified 2026-10-15"},
		{"anthropic", "claude-haiku-5-5", "0.10", "0.50", "0.01", "Anthropic standard pricing (global routing) · verified 2026-10-15"},
		{"gemini", "gemini-4-argon", "2.00", "10.00", "0.10", "Google standard paid pricing · verified 2026-10-15"},
		{"gemini", "gemini-3.8-flash", "0.75", "3.75", "0.075", "Google standard paid pricing · verified 2026-10-15"},
		{"gemini", "gemini-3.6-flash", "0.75", "3.75", "0.075", "Google standard paid pricing · verified 2026-10-15"},
		{"gemini", "gemini-3.1-flash-lite", "0.25", "1.50", "0.025", "Google standard paid pricing · verified 2026-10-15"},
		{"gemini", "gemini-3.8-flash-lite-tts", "0.50", "6.00", "0.125", "Google standard paid pricing · verified 2026-10-15"},
	} {
		t.Run(fixture.model, func(t *testing.T) {
			config := providers.Config{TextProvider: fixture.provider, SpeechProvider: "none", TextModel: fixture.model, GeminiKey: "fixture", AnthropicKey: "fixture"}
			if fixture.model == "gemini-3.8-flash-lite-tts" {
				config.TextProvider, config.SpeechProvider, config.SpeechModel = "preview", "gemini", fixture.model
			}
			text, speech, err := providers.NewRegistry().Build(config, nil)
			if err != nil {
				t.Fatal(err)
			}
			info := text.Info()
			if config.SpeechProvider == "gemini" {
				info = speech.Info()
			}
			op := usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}
			at := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
			rate := usage.DefaultRate(op, at)
			want := usage.Rate{Provider: fixture.provider, Model: fixture.model, Namespace: info.Namespace, InputPerMillion: json.Number(fixture.input), OutputPerMillion: json.Number(fixture.output), CachedInputPerMillion: json.Number(fixture.cached), Source: fixture.source}
			if rate == nil || *rate != want || !rate.Valid() {
				t.Fatalf("verified native rate mismatch: got %+v, want %+v", rate, want)
			}
			op.Namespace = domain.Hash("https://custom.fixture.invalid/v1")
			if usage.DefaultRate(op, at) != nil {
				t.Fatal("native vendor price applied to a custom endpoint")
			}
		})
	}
}

func TestFlashLiteTTSRatesDoubleAt2027Boundary(t *testing.T) {
	op := usage.Operation{Provider: "gemini", Model: "gemini-3.8-flash-lite-tts", Namespace: domain.Hash("https://generativelanguage.googleapis.com/v1beta")}
	cutoff := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	before, after := usage.DefaultRate(op, cutoff.Add(-time.Nanosecond)), usage.DefaultRate(op, cutoff)
	if before == nil || after == nil || before.InputPerMillion != "0.50" || before.OutputPerMillion != "6.00" || before.CachedInputPerMillion != "0.125" || after.InputPerMillion != "1" || after.OutputPerMillion != "12" || after.CachedInputPerMillion != "0.25" {
		t.Fatalf("incorrect TTS boundary rates: before %+v, after %+v", before, after)
	}
}
