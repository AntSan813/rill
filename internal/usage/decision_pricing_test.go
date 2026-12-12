package usage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func TestDecisionPricesAreDatedScopedAndOverridable(t *testing.T) {
	for _, fixture := range []struct{ model, input, output, cached string }{
		{"typesafe/jev-1.13", "0.042", "0", "0.042"},
		{"typesafe/jev-1.13-20260917", "0.042", "0", "0.042"},
		{"openai/gpt-5.6-luna", "0.20", "1.20", "0.02"},
		{"anthropic/claude-haiku-4.5", "1", "5", "0.10"},
	} {
		op := usage.Operation{Provider: "openrouter", Model: fixture.model, Namespace: domain.Hash("https://openrouter.ai/api")}
		rate := usage.DefaultRate(op, time.Now())
		if rate == nil || !rate.Valid() || string(rate.InputPerMillion) != fixture.input || string(rate.OutputPerMillion) != fixture.output || string(rate.CachedInputPerMillion) != fixture.cached || !strings.Contains(rate.Source, "2026-10-08") || !strings.Contains(rate.Source, "https://openrouter.ai/"+fixture.model) {
			t.Fatalf("wrong verified decision price: %+v", rate)
		}
		custom := *rate
		custom.InputPerMillion = "12"
		settings := usage.PricingSettings{Rates: []usage.Rate{custom}}
		if settings.Rate(op, time.Now()).InputPerMillion != "12" {
			t.Fatal("default price overrode an edit")
		}
		op.Namespace = domain.Hash("https://example.com/api")
		if usage.DefaultRate(op, time.Now()) != nil {
			t.Fatal("proxy inherited OpenRouter pricing")
		}
	}
}
