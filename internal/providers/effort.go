package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var ErrUnsupportedEffort = errors.New("unsupported thinking/effort setting")

// ValidateEffort validates native parameter support without making a request.
// Compatible endpoints additionally need their catalog's reasoning capabilities
// checked by the settings service: model IDs alone do not define that contract.
func ValidateEffort(apiType, model, effort string) error {
	if effort == "" || effort == "default" {
		return nil
	}
	if effort != "none" && effort != "low" && effort != "medium" && effort != "high" {
		return fmt.Errorf("%w: choose default, none, low, medium or high", ErrUnsupportedEffort)
	}
	unsupported := func(reason string) error {
		return fmt.Errorf("%w: %s does not support %s effort (%s)", ErrUnsupportedEffort, model, effort, reason)
	}
	switch apiType {
	case "openai-compatible":
		return nil
	case "anthropic":
		if !anthropicEffortModel(model) {
			return unsupported("native effort support is not verified; use default")
		}
		if effort == "none" && (modelFamily(model, "claude-opus-5-5") || strings.HasPrefix(model, "claude-fable-") || strings.HasPrefix(model, "claude-mythos-")) {
			return unsupported("thinking is always on; choose low to reduce it")
		}
		return nil
	case "openai":
		if !nativeOpenAIReasoningModel(model) {
			return unsupported("native reasoning support is not verified; use default")
		}
		if effort == "none" && !openAISupportsNone(model) {
			return unsupported("this reasoning model cannot disable reasoning")
		}
		return nil
	case "gemini":
		if strings.HasPrefix(model, "gemini-2.5-") && (strings.Contains(model, "flash") || strings.Contains(model, "pro")) && !strings.Contains(model, "image") && !strings.Contains(model, "tts") {
			if effort == "none" && strings.Contains(model, "pro") {
				return unsupported("Gemini 2.5 Pro cannot disable thinking")
			}
			return nil
		}
		if !geminiLevelModel(model) {
			return unsupported("native thinking support is not verified; use default")
		}
		if effort == "none" {
			return unsupported("thinking cannot be fully disabled; minimal is not off")
		}
		if effort == "medium" && modelFamily(model, "gemini-3-pro") {
			return unsupported("Gemini 3 Pro accepts only low and high")
		}
		return nil
	default:
		return unsupported("this adapter has no thinking control")
	}
}

func modelFamily(model, family string) bool {
	return model == family || strings.HasPrefix(model, family+"-")
}

func anthropicEffortModel(model string) bool {
	for _, family := range []string{"claude-opus-4-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-sonnet-4-6", "claude-sonnet-5", "claude-haiku-5-5", "claude-fable-5", "claude-mythos-5", "claude-mythos-preview"} {
		if modelFamily(model, family) {
			return true
		}
	}
	return false
}

func nativeOpenAIReasoningModel(model string) bool {
	for _, family := range []string{"gpt-5", "gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4", "gpt-5.5", "gpt-5.6", "gpt-6", "gpt-6.1", "o1", "o3", "o4-mini"} {
		if modelFamily(model, family) && !strings.Contains(model, "chat") && !strings.Contains(model, "pro") {
			return true
		}
	}
	return false
}

func openAISupportsNone(model string) bool {
	if modelFamily(model, "gpt-6-astra") || modelFamily(model, "gpt-6.1-sol") {
		return false
	}
	for _, family := range []string{"gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4", "gpt-5.5", "gpt-5.6", "gpt-6-sol", "gpt-6-luna"} {
		if modelFamily(model, family) && !strings.Contains(model, "codex") {
			return true
		}
	}
	return false
}

func geminiLevelModel(model string) bool {
	if strings.Contains(model, "tts") || strings.Contains(model, "image") {
		return false
	}
	for _, family := range []string{"gemini-3-flash", "gemini-3-pro", "gemini-3.1-pro", "gemini-3.1-flash-lite", "gemini-3.5-flash-lite", "gemini-3.6-flash", "gemini-3.8-flash", "gemini-4-argon", "gemini-robotics-er-2"} {
		if modelFamily(model, family) {
			return true
		}
	}
	return false
}

// This is the exact historical adapter default, independent of the narrower
// model families for which new explicit effort settings have been verified.
func geminiDefaultLow(model string) bool {
	return strings.HasPrefix(model, "gemini-3.") || strings.HasPrefix(model, "gemini-3-")
}

func nativeEffort(apiType, model, effort string) string {
	if effort != "" && effort != "default" {
		return effort
	}
	switch apiType {
	case "anthropic":
		if strings.Contains(model, "-4-") {
			return "none" // Older native models keep thinking off by default.
		}
		if modelFamily(model, "claude-haiku-5-5") || modelFamily(model, "claude-opus-5-5") {
			return "medium"
		}
		if anthropicEffortModel(model) {
			return "high"
		}
	case "openai":
		if modelFamily(model, "gpt-5.1") || modelFamily(model, "gpt-5.2") || modelFamily(model, "gpt-5.4") {
			return "none"
		}
		if nativeOpenAIReasoningModel(model) {
			return "medium"
		}
	case "gemini":
		if geminiDefaultLow(model) {
			return "low" // Preserve the explicit LOW sent before effort settings.
		}
		if modelFamily(model, "gemini-2.5-flash-lite") {
			return "none"
		}
		if geminiLevelModel(model) || strings.HasPrefix(model, "gemini-2.5-") {
			return "medium"
		}
	case "openai-compatible":
		// A compatible API shape does not imply that a model thinks. Cached
		// reasoning metadata can establish a different effective default.
		return "none"
	}
	return "none"
}

func thinkingAllowance(effort string) int {
	switch effort {
	case "minimal":
		return 1024
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	}
	return 0
}

// These are bounded application allocations, not promised reasoning token
// counts: level-based APIs decide their own split. The domain length validator
// still enforces spoken length. A genuine length stop can grow this budget.
func outputBudget(request JSONRequest, apiType, model string, input []byte, metadata ...discoveredModel) (int, int) {
	visible := request.MaxOutputTokens
	if visible <= 0 {
		visible = 4096
		if request.Task == "dialogue" {
			var brief struct {
				MaxWords int `json:"max_words"`
			}
			if json.Unmarshal(input, &brief) == nil && brief.MaxWords > 0 {
				visible = 1024 + min(brief.MaxWords, 7500)*2
			}
		} else if request.Task == "editorial_review" {
			visible = 2048
		}
	}
	facts := discoveredModel{}
	if len(metadata) != 0 {
		facts = metadata[0]
	}
	limits := documentedOutputLimits(apiType, model)
	ceiling := positiveMinimum(32768, positiveMinimum(limits.maxOutputTokens, facts.maxOutputTokens))
	if contextLength := positiveMinimum(limits.contextLength, facts.contextLength); contextLength > 0 {
		// Use a conservative byte bound rather than pretending that one
		// tokenizer fits every provider. Include schema and request framing;
		// this is an allocation guard, not provider-reported token usage.
		remaining := contextLength - len(input) - len(request.Instructions) - len(request.Schema) - 256
		if remaining <= 0 {
			return 0, 0
		}
		ceiling = min(ceiling, remaining)
	}
	visible = min(visible, 16384)
	effort := nativeEffort(apiType, model, request.Effort)
	if apiType == "openai-compatible" && (request.Effort == "" || request.Effort == "default") {
		effort = compatibleDefaultEffort(facts)
	}
	allowance := thinkingAllowance(effort)
	// Small-output models cannot support the headroom of a large reasoning
	// model. Bound Low/Medium/High to 1/8, 1/4 and 1/2 of this request's
	// available model capacity, respectively, before adding visible output.
	divisor := map[string]int{"minimal": 16, "low": 8, "medium": 4, "high": 2}[effort]
	if divisor > 0 {
		allowance = min(allowance, ceiling/divisor)
	}
	return min(visible+allowance, ceiling), ceiling
}

func (t transport) outputBudget(request JSONRequest, apiType, model string, input []byte) (int, int, error) {
	facts := discoveredModel{}
	if t.modelMetadata != nil {
		facts, _ = t.modelMetadata(model)
	}
	initial, ceiling := outputBudget(request, apiType, model, input, facts)
	if ceiling == 0 {
		return 0, 0, Rejection("provider context window cannot fit the request")
	}
	return initial, ceiling, nil
}

func compatibleDefaultEffort(model discoveredModel) string {
	if reasoning := model.reasoning; reasoning != nil {
		if reasoning.DefaultEnabled != nil && !*reasoning.DefaultEnabled {
			return "none"
		}
		switch reasoning.DefaultEffort {
		case "none", "minimal", "low", "medium", "high":
			return reasoning.DefaultEffort
		case "xhigh", "max":
			return "high" // Allocation only; the native default is left intact.
		}
		if reasoning.Mandatory || reasoning.DefaultEnabled != nil && *reasoning.DefaultEnabled {
			return "medium"
		}
	}
	return "none"
}

func positiveMinimum(a, b int) int {
	if a <= 0 {
		return max(0, b)
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}

// Lower-output documented models also need safe bounds before discovery (for
// example on restart or when a compatible server omits model metadata). Larger
// and unknown models retain the application ceiling; discovery can lower it.
func documentedOutputLimits(apiType, model string) discoveredModel {
	if apiType == "openai-compatible" && model == "cohere/command-a" {
		return discoveredModel{maxOutputTokens: 8192, contextLength: 256000}
	}
	if apiType == "openai" || apiType == "openai-compatible" && strings.HasPrefix(model, "openai/") {
		id := strings.TrimPrefix(model, "openai/")
		switch {
		case id == "gpt-4o-2024-05-13":
			return discoveredModel{maxOutputTokens: 4096, contextLength: 128000}
		case modelFamily(id, "gpt-4o"), modelFamily(id, "chatgpt-4o"):
			return discoveredModel{maxOutputTokens: 16384, contextLength: 128000}
		case modelFamily(id, "gpt-4-turbo"):
			return discoveredModel{maxOutputTokens: 4096, contextLength: 128000}
		case id == "gpt-4" || id == "gpt-4-0613" || id == "gpt-4-0314":
			return discoveredModel{maxOutputTokens: 8192, contextLength: 8192}
		case modelFamily(id, "gpt-3.5-turbo"):
			return discoveredModel{maxOutputTokens: 4096}
		}
	}
	if apiType == "gemini" && (modelFamily(model, "gemini-2.0-flash") || strings.HasPrefix(model, "gemini-1.5-")) {
		return discoveredModel{maxOutputTokens: 8192}
	}
	if apiType == "anthropic" {
		switch {
		case modelFamily(model, "claude-3-haiku"), modelFamily(model, "claude-3-opus"), modelFamily(model, "claude-3-sonnet"), modelFamily(model, "claude-2"), modelFamily(model, "claude-instant"):
			return discoveredModel{maxOutputTokens: 4096}
		case modelFamily(model, "claude-3-5-sonnet"), modelFamily(model, "claude-3-5-haiku"):
			return discoveredModel{maxOutputTokens: 8192}
		}
	}
	return discoveredModel{}
}

func applyAnthropicEffort(payload map[string]any, model, effort string) {
	if effort == "" || effort == "default" {
		return
	}
	if effort == "none" {
		kind := "disabled"
		if modelFamily(model, "claude-sonnet-5-5") {
			// Sonnet 5.5 disallows disabled; no tool loop is used by this
			// adapter, so between_tools means no up-front thinking.
			kind = "between_tools"
		}
		payload["thinking"] = map[string]string{"type": kind}
		return
	}
	payload["output_config"].(map[string]any)["effort"] = effort
	if strings.Contains(model, "-4-") {
		if modelFamily(model, "claude-opus-4-5") {
			payload["thinking"] = map[string]any{"type": "enabled", "budget_tokens": thinkingAllowance(effort)}
		} else {
			payload["thinking"] = map[string]string{"type": "adaptive"}
		}
	}
}

func geminiThinking(model, effort string) map[string]any {
	if effort == "" || effort == "default" {
		if geminiDefaultLow(model) {
			return map[string]any{"thinkingLevel": "LOW"}
		}
		return nil
	}
	if strings.HasPrefix(model, "gemini-2.5-") {
		return map[string]any{"thinkingBudget": thinkingAllowance(effort)}
	}
	return map[string]any{"thinkingLevel": strings.ToUpper(effort)}
}

// OutputLimitError is distinct from refusals, malformed JSON and context
// exhaustion. Only pure structured generation retries it with a larger budget,
// inside the existing transport attempt count and admission boundary.
type OutputLimitError struct{ OutputTokens int }

func (e *OutputLimitError) Error() string {
	return "provider exhausted the combined thinking and output token budget"
}
func (e *OutputLimitError) Unwrap() error { return ErrIncomplete }

// CompatibleRequestOptions applies the same conservative routing policy to
// every compatible provider entry and to the decision comparison adapter.
func CompatibleRequestOptions(payload map[string]any, options ProviderRequestOptions, strictSchema bool) {
	policy := options.DataCollection
	if policy == "" {
		policy = "deny"
	}
	routing := map[string]any{"data_collection": policy}
	if strictSchema {
		routing["require_parameters"] = true
	}
	if options.ZeroDataRetention {
		routing["zdr"] = true
	}
	payload["provider"] = routing
}
