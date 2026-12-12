package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/decisions"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

const (
	OpenRouterBaseURL = "https://openrouter.ai/api"
	JevModel          = "typesafe/jev-1.13-20260917"
	LunaModel         = "openai/gpt-5.6-luna"
	HaikuModel        = "anthropic/claude-haiku-4.5"
	// Jev rounds probabilities to two decimals, so valid distributions can total 0.99 or 1.01.
	jevDistributionTolerance = 0.015
)

type DecisionConfig struct {
	Model   string
	Key     string
	BaseURL string
}

func DecisionConfigFromEnv() DecisionConfig {
	key := os.Getenv("FINALFM_PROVIDER_KEY_OPENROUTER")
	if strings.TrimSpace(key) == "" {
		// Deprecated compatibility fallback; share the provider entry's key for
		// new configuration rather than maintaining a second credential.
		key = os.Getenv("OPENROUTER_API_KEY")
	}
	return DecisionConfig{Model: os.Getenv("DECISION_MODEL"), Key: key, BaseURL: OpenRouterBaseURL}
}

func DecisionModel(name string) (string, error) {
	switch strings.TrimSpace(name) {
	case "jev", "typesafe/jev-1.13", JevModel:
		return JevModel, nil
	case "luna", LunaModel:
		return LunaModel, nil
	case "haiku", HaikuModel:
		return HaikuModel, nil
	default:
		return "", fmt.Errorf("DECISION_MODEL must select jev, luna or haiku")
	}
}

// DecisionModels exposes prices without constructing an adapter or selecting a
// production winner before the comparison has been reviewed.
func DecisionModels() []Info {
	models := []Info{}
	for _, model := range []string{JevModel, LunaModel, HaikuModel} {
		models = append(models, decisionInfo(model, OpenRouterBaseURL))
	}
	return models
}

func decisionInfo(model, base string) Info {
	return Info{Name: "openrouter", Model: model, Mode: "generated", Namespace: domain.Hash(strings.TrimRight(base, "/"))}
}

func NewDecisionProvider(c DecisionConfig, client *http.Client) (decisions.Provider, error) {
	model, err := DecisionModel(c.Model)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.Key) == "" {
		return nil, fmt.Errorf("FINALFM_PROVIDER_KEY_OPENROUTER is required for decision models (OPENROUTER_API_KEY is a deprecated fallback)")
	}
	if c.BaseURL == "" {
		c.BaseURL = OpenRouterBaseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	t := transport{base: strings.TrimRight(c.BaseURL, "/"), key: c.Key, client: client, maxAttempts: 3, providerName: "openrouter"}
	if model == JevModel {
		return &JevDecisions{transport: t, model: model}, nil
	}
	return &CompatibleDecisions{transport: t, model: model}, nil
}

type JevDecisions struct {
	transport transport
	model     string
}

func (p *JevDecisions) Info() Info                        { return decisionInfo(p.model, p.transport.base) }
func (p *JevDecisions) SetUsageRecorder(r usage.Recorder) { p.transport.recorder = r }
func (p *JevDecisions) SetAdmissionGate(gate *usage.Gate) { p.transport.setAdmission(gate) }

func (p *JevDecisions) Decide(ctx context.Context, r decisions.Request) (decisions.Result, error) {
	if err := r.Validate(); err != nil {
		return decisions.Result{}, err
	}
	questions := map[string]any{}
	for _, q := range r.Questions {
		question := map[string]any{"instructions": strings.TrimSpace(r.Instructions + "\n\n" + q.Instructions)}
		switch q.Kind {
		case decisions.YesNo:
			question["type"] = "noul"
		case decisions.Choice:
			criteria := map[string]string{}
			for _, option := range q.Options {
				criteria[option.Value] = option.Description
			}
			question["type"], question["criteria"] = "choice", criteria
		case decisions.Score:
			question["type"], question["criteria"] = "score", q.Levels
		}
		questions[q.ID] = question
	}
	payload := map[string]any{"model": p.model, "state": r.State, "questions": questions}
	data, err := p.transport.post(operation(ctx, p.Info(), r.Stage), "/alpha/decisions", payload, 256<<10)
	if err != nil {
		return decisions.Result{}, err
	}
	result := decisionUsage(data)
	var response struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Type          string             `json:"type"`
			Noul          *float64           `json:"noul"`
			Choice        string             `json:"choice"`
			Score         *float64           `json:"score"`
			Confidence    *float64           `json:"confidence"`
			Probabilities map[string]float64 `json:"probabilities"`
		} `json:"answers"`
	}
	if json.Unmarshal(data, &response) != nil || response.Model != p.model || len(response.Answers) != len(r.Questions) {
		return result, ErrMalformed
	}
	for _, q := range r.Questions {
		value, ok := response.Answers[q.ID]
		if !ok {
			return result, ErrMalformed
		}
		answer := decisions.Answer{Kind: q.Kind, Confidence: value.Confidence}
		switch q.Kind {
		case decisions.YesNo:
			if value.Type != "noul" || value.Noul == nil || !decisions.UnitInterval(*value.Noul) {
				return result, ErrMalformed
			}
			yes := *value.Noul >= 0.5
			probability := *value.Noul
			if !yes {
				probability = 1 - probability
			}
			answer.Yes, answer.Probability = &yes, &probability
			answer.Probabilities = map[string]float64{"true": *value.Noul, "false": 1 - *value.Noul}
		case decisions.Choice:
			if value.Type != "choice" {
				return result, ErrMalformed
			}
			keys := []string{}
			for _, option := range q.Options {
				keys = append(keys, option.Value)
			}
			if !validDistribution(value.Probabilities, keys) {
				return result, ErrMalformed
			}
			answer.Choice, answer.Probabilities = value.Choice, value.Probabilities
			if len(value.Probabilities) > 0 {
				probability, exists := value.Probabilities[value.Choice]
				if !exists {
					return result, ErrMalformed
				}
				answer.Probability = &probability
			}
		case decisions.Score:
			if value.Type != "score" || value.Score == nil {
				return result, ErrMalformed
			}
			keys := []string{}
			for i := range q.Levels {
				keys = append(keys, strconv.Itoa(i))
			}
			if !validDistribution(value.Probabilities, keys) {
				return result, ErrMalformed
			}
			// Jev indexes levels from zero and returns their weighted mean.
			score := *value.Score + 1
			answer.Score = &score
			if len(value.Probabilities) > 0 {
				answer.Probabilities = map[string]float64{}
				for i := range q.Levels {
					answer.Probabilities[strconv.Itoa(i+1)] = value.Probabilities[strconv.Itoa(i)]
				}
			}
		}
		if !answer.Valid(q) {
			return result, ErrMalformed
		}
		result.Answers[q.ID] = answer
	}
	return result, nil
}

func validDistribution(values map[string]float64, keys []string) bool {
	// Older or partial API envelopes can omit distributions. Unknown stays
	// unknown; a provided but invalid distribution cannot support a decision.
	if len(values) == 0 {
		return true
	}
	if len(values) != len(keys) {
		return false
	}
	sum := 0.0
	for _, key := range keys {
		value, ok := values[key]
		if !ok || !decisions.UnitInterval(value) {
			return false
		}
		sum += value
	}
	return math.Abs(sum-1) <= jevDistributionTolerance
}

type CompatibleDecisions struct {
	transport transport
	model     string
}

func (p *CompatibleDecisions) Info() Info                        { return decisionInfo(p.model, p.transport.base) }
func (p *CompatibleDecisions) SetUsageRecorder(r usage.Recorder) { p.transport.recorder = r }
func (p *CompatibleDecisions) SetAdmissionGate(gate *usage.Gate) { p.transport.setAdmission(gate) }

func (p *CompatibleDecisions) Decide(ctx context.Context, r decisions.Request) (decisions.Result, error) {
	if err := r.Validate(); err != nil {
		return decisions.Result{}, err
	}
	properties := map[string]any{}
	required := []string{}
	for _, q := range r.Questions {
		property := map[string]any{}
		switch q.Kind {
		case decisions.YesNo:
			property["type"] = "boolean"
		case decisions.Choice:
			options := []string{}
			for _, option := range q.Options {
				options = append(options, option.Value)
			}
			property["type"], property["enum"] = "string", options
		case decisions.Score:
			// Claude rejects numeric schema constraints. Validate the range after
			// parsing for either chat model and describe it in the shared schema.
			property["type"], property["description"] = "number", fmt.Sprintf("Score from 1 to %d inclusive. Fractional positions are allowed.", len(q.Levels))
		}
		properties[q.ID] = property
		required = append(required, q.ID)
	}
	input, err := json.Marshal(map[string]any{"state": r.State, "questions": r.Questions})
	if err != nil {
		return decisions.Result{}, err
	}
	schema := map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	payload := map[string]any{"model": p.model, "max_tokens": 1024, "messages": []map[string]string{{"role": "system", "content": r.Instructions + "\nAnswer each typed question against the supplied state. Scores use levels 1 through the number of levels, including fractional positions. Return only the required JSON object."}, {"role": "user", "content": string(input)}}, "response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": r.Stage, "strict": true, "schema": schema}}}
	CompatibleRequestOptions(payload, ProviderRequestOptions{}, true)
	data, err := p.transport.post(operation(ctx, p.Info(), r.Stage), "/v1/chat/completions", payload, 256<<10)
	if err != nil {
		return decisions.Result{}, err
	}
	result := decisionUsage(data)
	var response struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &response) != nil || len(response.Choices) != 1 {
		return result, ErrMalformed
	}
	choice := response.Choices[0]
	if choice.Message.Refusal != "" || choice.FinishReason == "content_filter" {
		return result, ErrRefusal
	}
	if choice.FinishReason != "stop" {
		return result, ErrMalformed
	}
	var answers map[string]json.RawMessage
	if json.Unmarshal([]byte(choice.Message.Content), &answers) != nil || len(answers) != len(r.Questions) {
		return result, ErrMalformed
	}
	for _, q := range r.Questions {
		value, ok := answers[q.ID]
		if !ok || string(value) == "null" {
			return result, ErrMalformed
		}
		answer := decisions.Answer{Kind: q.Kind}
		switch q.Kind {
		case decisions.YesNo:
			err = json.Unmarshal(value, &answer.Yes)
		case decisions.Choice:
			err = json.Unmarshal(value, &answer.Choice)
		case decisions.Score:
			err = json.Unmarshal(value, &answer.Score)
		}
		if err != nil || !answer.Valid(q) {
			return result, ErrMalformed
		}
		// Generated self-ratings and JSON sequence likelihoods are not answer
		// probabilities. Preserve unavailable confidence rather than invent it.
		result.Answers[q.ID] = answer
	}
	return result, nil
}

func decisionUsage(data []byte) decisions.Result {
	result := decisions.Result{Answers: map[string]decisions.Answer{}, Usage: usage.ParseTokens("openrouter", data)}
	var envelope struct {
		Usage struct {
			Cost *float64 `json:"cost"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &envelope) == nil && envelope.Usage.Cost != nil && *envelope.Usage.Cost >= 0 && !math.IsInf(*envelope.Usage.Cost, 0) {
		result.ReportedCostUSD = envelope.Usage.Cost
	}
	return result
}
