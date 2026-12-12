package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/usage"
)

const DefaultAnthropicTextModel = "claude-haiku-5-5"

type AnthropicText struct {
	transport transport
	model     string
}

func (p *AnthropicText) Info() Info {
	return p.transport.info("anthropic", p.model)
}

func (p *AnthropicText) SetUsageRecorder(recorder usage.Recorder) { p.transport.recorder = recorder }
func (p *AnthropicText) SetAdmissionGate(gate *usage.Gate)        { p.transport.setAdmission(gate) }

func (p *AnthropicText) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	ctx = operation(ctx, p.Info(), request.Task)
	if err := ValidateEffort("anthropic", p.model, request.Effort); err != nil {
		return nil, err
	}
	input, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	outputTokens, ceiling, err := p.transport.outputBudget(request, "anthropic", p.model, input)
	if err != nil {
		return nil, err
	}
	schema, err := anthropicSchema(request.Schema)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"model":      p.model,
		"system":     request.Instructions,
		"messages":   []map[string]string{{"role": "user", "content": string(input)}},
		"max_tokens": outputTokens,
		"output_config": map[string]any{
			"format": map[string]any{"type": "json_schema", "schema": schema},
		},
	}
	applyAnthropicEffort(payload, p.model, request.Effort)
	// Keep native headers local to this adapter without changing the shared
	// transport's admission, retry or request-accounting boundaries.
	client := *p.transport.client
	roundTrip := client.Transport
	if roundTrip == nil {
		roundTrip = http.DefaultTransport
	}
	client.Transport = anthropicHeaders{roundTrip}
	transport := p.transport
	transport.client = &client
	return transport.postJSON(ctx, "/messages", payload, 2<<20, decodeAnthropicJSON, payload, "max_tokens", ceiling, request.Validate)
}

func decodeAnthropicJSON(data []byte) (json.RawMessage, error) {
	var response struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(data, &response) != nil {
		return nil, ErrMalformed
	}
	if response.StopReason == "refusal" {
		return nil, ErrRefusal
	}
	if response.StopReason == "max_tokens" {
		return nil, &OutputLimitError{}
	}
	if response.StopReason != "end_turn" {
		return nil, ErrIncomplete
	}
	var output strings.Builder
	for _, content := range response.Content {
		if content.Type == "refusal" {
			return nil, ErrRefusal
		}
		if content.Type == "text" {
			output.WriteString(content.Text)
		}
	}
	value := json.RawMessage(output.String())
	if !json.Valid(value) {
		return nil, ErrMalformed
	}
	return value, nil
}

type anthropicHeaders struct{ http.RoundTripper }

func (headers anthropicHeaders) RoundTrip(request *http.Request) (*http.Response, error) {
	copy := request.Clone(request.Context())
	copy.Header.Set("anthropic-version", "2023-06-01")
	return headers.RoundTripper.RoundTrip(copy)
}

func anthropicSchema(raw json.RawMessage) (json.RawMessage, error) {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil || schema == nil {
		return nil, fmt.Errorf("structured output needs a JSON object schema")
	}
	adaptAnthropicSchema(schema)
	return json.Marshal(schema)
}

func adaptAnthropicSchema(schema map[string]any) {
	// Claude's structured-output grammar does not support these constraints;
	// retain them as instructions while domain validation enforces the bounds.
	for _, keyword := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "minLength", "maxLength", "pattern", "minItems", "maxItems", "uniqueItems"} {
		if value, ok := schema[keyword]; ok {
			description, _ := schema["description"].(string)
			schema["description"] = strings.TrimSpace(description + " " + fmt.Sprintf("%s: %v.", keyword, value))
			delete(schema, keyword)
		}
	}
	for key, value := range schema {
		switch value := value.(type) {
		case map[string]any:
			if key == "properties" || key == "$defs" || key == "definitions" || key == "patternProperties" {
				for _, child := range value {
					if node, ok := child.(map[string]any); ok {
						adaptAnthropicSchema(node)
					}
				}
			} else {
				adaptAnthropicSchema(value)
			}
		case []any:
			for _, child := range value {
				if node, ok := child.(map[string]any); ok {
					adaptAnthropicSchema(node)
				}
			}
		}
	}
}
