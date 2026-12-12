// Package usage records provider attempts without retaining prompts or credentials.
package usage

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"time"
)

type Operation struct {
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Namespace     string  `json:"namespace"`
	StationID     string  `json:"station_id"`
	ResourceID    string  `json:"resource_id,omitempty"`
	Stage         string  `json:"stage"`
	RequestTokens *Tokens `json:"-"`
}

func WithRequestEstimate(ctx context.Context, tokens Tokens) context.Context {
	value := Scope(ctx)
	value.RequestTokens = &tokens
	return context.WithValue(ctx, scopeKey{}, value)
}

type scopeKey struct{}

func Scope(ctx context.Context) Operation {
	value, _ := ctx.Value(scopeKey{}).(Operation)
	return value
}

func WithScope(ctx context.Context, station, resource, stage string) context.Context {
	value := Scope(ctx)
	value.StationID, value.ResourceID = station, resource
	if stage != "" {
		value.Stage = stage
	}
	return context.WithValue(ctx, scopeKey{}, value)
}

func WithProvider(ctx context.Context, provider, model, namespace, stage string) context.Context {
	value := Scope(ctx)
	value.Provider, value.Model, value.Namespace = provider, model, namespace
	if stage != "" {
		value.Stage = stage
	}
	if value.Stage == "" {
		value.Stage = "speech"
	}
	return context.WithValue(ctx, scopeKey{}, value)
}

type Tokens struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"` // Includes thinking tokens when billed as output.
	CachedInput int64 `json:"cached_input"`
	Thinking    int64 `json:"thinking"`
}

type Event struct {
	ID int64 `json:"id"`
	Operation
	At                  time.Time  `json:"at"`
	Attempt             int        `json:"attempt"`
	HTTPStatus          int        `json:"http_status"`
	Outcome             string     `json:"outcome"`
	DurationMS          int64      `json:"duration_ms"`
	Tokens              *Tokens    `json:"tokens"`
	EstimatedUSD        *float64   `json:"estimated_usd"`
	ProviderReportedUSD *float64   `json:"provider_reported_usd,omitempty"`
	Rate                *Rate      `json:"rate,omitempty"`
	Admission           *Admission `json:"admission,omitempty"`
	UsageReported       bool       `json:"usage_reported,omitempty"`
	Background          bool       `json:"background,omitempty"`
}

func HasUsage(provider string, raw []byte) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return false
	}
	key := "usage"
	if provider == "gemini" {
		key = "usageMetadata"
	}
	value := envelope[key]
	return len(value) > 0 && string(value) != "null"
}

type Recorder interface {
	RecordUsage(context.Context, Event) error
}

// ParseTokens uses response metadata only. Missing usage remains unknown, even
// for failed calls or successful raw-PCM responses without a usage envelope.
func ParseTokens(provider string, raw []byte) *Tokens {
	var envelope struct {
		Gemini *struct {
			Input    *int64 `json:"promptTokenCount"`
			Output   *int64 `json:"candidatesTokenCount"`
			Cached   int64  `json:"cachedContentTokenCount"`
			Thinking int64  `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
		Usage *struct {
			Input        *int64 `json:"input_tokens"`
			Output       *int64 `json:"output_tokens"`
			Prompt       *int64 `json:"prompt_tokens"`
			Completion   *int64 `json:"completion_tokens"`
			InputDetails struct {
				Cached int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			PromptDetails struct {
				Cached int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			OutputDetails struct {
				Thinking          int64 `json:"reasoning_tokens"`
				AnthropicThinking int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
			CompletionDetails struct {
				Thinking int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil
	}
	var tokens Tokens
	if provider == "gemini" {
		value := envelope.Gemini
		if value == nil || value.Input == nil || value.Output == nil {
			return nil
		}
		tokens = Tokens{Input: *value.Input, Output: *value.Output, CachedInput: value.Cached, Thinking: value.Thinking}
		if !validTokens(tokens) {
			return nil
		}
		tokens.Output += tokens.Thinking
	} else {
		value := envelope.Usage
		if value == nil {
			return nil
		}
		if value.Input != nil && value.Output != nil {
			tokens = Tokens{Input: *value.Input, Output: *value.Output, CachedInput: value.InputDetails.Cached, Thinking: value.OutputDetails.Thinking}
			if provider == "anthropic" {
				// Native Messages output_tokens already includes thinking. The
				// read-only breakdown counts raw billed reasoning, not the
				// shorter thinking summaries returned in content blocks.
				tokens.Thinking = value.OutputDetails.AnthropicThinking
				if tokens.Thinking > tokens.Output {
					return nil
				}
			}
		} else if value.Prompt != nil && value.Completion != nil {
			tokens = Tokens{Input: *value.Prompt, Output: *value.Completion, CachedInput: value.PromptDetails.Cached, Thinking: value.CompletionDetails.Thinking}
		} else {
			return nil
		}
	}
	if !validTokens(tokens) {
		return nil
	}
	return &tokens
}

// ParseReportedCost retains provider metadata independently of the local rate
// estimate. Missing, malformed and negative cost stay unknown; explicit zero is
// meaningful. Some compatible gateways return decimal strings.
func ParseReportedCost(raw []byte) *float64 {
	var envelope struct {
		Usage struct {
			Cost json.RawMessage `json:"cost"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Usage.Cost) == 0 || string(envelope.Usage.Cost) == "null" {
		return nil
	}
	value := string(envelope.Usage.Cost)
	if len(value) > 0 && value[0] == '"' {
		if json.Unmarshal(envelope.Usage.Cost, &value) != nil {
			return nil
		}
	}
	cost, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return nil
	}
	return &cost
}

func validTokens(tokens Tokens) bool {
	return tokens.Input >= 0 && tokens.Input <= 1e12 && tokens.Output >= 0 && tokens.Output <= 1e12 && tokens.Thinking >= 0 && tokens.Thinking <= 1e12 && tokens.CachedInput >= 0 && tokens.CachedInput <= tokens.Input
}
