package usage

import (
	"encoding/json"
	"math/big"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type Rate struct {
	Provider              string      `json:"provider"`
	Model                 string      `json:"model"`
	Namespace             string      `json:"namespace"`
	InputPerMillion       json.Number `json:"input_per_million"`
	OutputPerMillion      json.Number `json:"output_per_million"`
	CachedInputPerMillion json.Number `json:"cached_input_per_million"`
	Source                string      `json:"source"`
}

func (rate Rate) Key() string { return domain.Hash(rate.Provider, rate.Model, rate.Namespace) }

func (rate Rate) Valid() bool {
	if rate.Provider == "" || rate.Model == "" || len(rate.Provider) > 80 || len(rate.Model) > 200 || len(rate.Namespace) > 80 {
		return false
	}
	for _, price := range []json.Number{rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion} {
		value := decimal(price)
		if value == nil || value.Cmp(big.NewRat(10000, 1)) > 0 {
			return false
		}
	}
	return true
}

// Standard paid rates; no assumption about credits or free tiers. Custom
// endpoints have no automatic rate. Sources and verification dates are pinned
// in each rate snapshot; Gemini's promotional TTS rates expire in 2027.
func DefaultRate(op Operation, at time.Time) *Rate {
	if op.Provider == "openrouter" && op.Namespace == domain.Hash("https://openrouter.ai/api") {
		rate := &Rate{Provider: op.Provider, Model: op.Model, Namespace: op.Namespace, Source: "https://openrouter.ai/" + op.Model + " · verified 2026-10-08"}
		switch op.Model {
		case "typesafe/jev-1.13", "typesafe/jev-1.13-20260917":
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.042", "0", "0.042"
		case "openai/gpt-5.6-luna":
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.20", "1.20", "0.02"
		case "anthropic/claude-haiku-4.5":
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "1", "5", "0.10"
		default:
			return nil
		}
		return rate
	}
	if op.Provider == "anthropic" && op.Namespace == domain.Hash("https://api.anthropic.com/v1") {
		rate := &Rate{Provider: op.Provider, Model: op.Model, Namespace: op.Namespace, Source: "Anthropic standard pricing (global routing) · verified 2026-10-15"}
		switch op.Model {
		case "claude-opus-5-5":
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "4", "20", "0.20"
		case "claude-sonnet-5-5":
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "2", "10", "0.10"
		case "claude-haiku-5-5":
			// Rate cannot express prompt-size tiers. Rill's short prompts assume
			// at most 100,000 input tokens; above that the prices are 0.50/2.50/0.05.
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.10", "0.50", "0.01"
		default:
			return nil
		}
		return rate
	}
	if op.Provider != "gemini" || op.Namespace != domain.Hash("https://generativelanguage.googleapis.com/v1beta") {
		return nil
	}
	rate := &Rate{Provider: op.Provider, Model: op.Model, Namespace: op.Namespace, Source: "Google standard paid pricing · verified 2026-10-02"}
	switch op.Model {
	case "gemini-3.5-flash-lite":
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.30", "2.50", "0.03"
	case "gemini-3.8-flash-tts":
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.50", "9", "0.125"
		if !at.Before(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "1", "18", "0.25"
		}
	case "gemini-4-argon":
		rate.Source = "Google standard paid pricing · verified 2026-10-15"
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "2.00", "10.00", "0.10"
	case "gemini-3.8-flash", "gemini-3.6-flash":
		rate.Source = "Google standard paid pricing · verified 2026-10-15"
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.75", "3.75", "0.075"
	case "gemini-3.1-flash-lite":
		rate.Source = "Google standard paid pricing · verified 2026-10-15"
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.25", "1.50", "0.025"
	case "gemini-3.8-flash-lite-tts":
		rate.Source = "Google standard paid pricing · verified 2026-10-15"
		rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "0.50", "6.00", "0.125"
		if !at.Before(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			rate.InputPerMillion, rate.OutputPerMillion, rate.CachedInputPerMillion = "1", "12", "0.25"
		}
	default:
		return nil
	}
	return rate
}

func Estimate(tokens *Tokens, rate *Rate) *float64 {
	value := CostMicroUSD(tokens, rate)
	if value == nil {
		return nil
	}
	cost := value.Dollars()
	return &cost
}

type PricingSettings struct {
	Version           int       `json:"version"`
	TrackingStartedAt time.Time `json:"tracking_started_at"`
	Rates             []Rate    `json:"rates"`
}

func (settings PricingSettings) Rate(op Operation, at time.Time) *Rate {
	key := (Rate{Provider: op.Provider, Model: op.Model, Namespace: op.Namespace}).Key()
	for _, rate := range settings.Rates {
		if rate.Key() == key {
			return &rate
		}
	}
	return DefaultRate(op, at)
}
