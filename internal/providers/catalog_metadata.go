package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var ErrUnsupportedCapabilities = errors.New("model does not support this operation")

var metadataValue = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,79}$`)
var catalogDecimal = regexp.MustCompile(`^(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

func safeMetadataValues(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if metadataValue.MatchString(value) && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result
}

func decodeModelReasoning(raw json.RawMessage) *ModelReasoning {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value struct {
		SupportedEfforts  json.RawMessage `json:"supported_efforts"`
		Mandatory         bool            `json:"mandatory"`
		SupportsMaxTokens bool            `json:"supports_max_tokens"`
		DefaultEffort     string          `json:"default_effort"`
		DefaultEnabled    *bool           `json:"default_enabled"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	result := &ModelReasoning{Mandatory: value.Mandatory, SupportsMaxTokens: value.SupportsMaxTokens, DefaultEnabled: value.DefaultEnabled}
	if metadataValue.MatchString(value.DefaultEffort) {
		result.DefaultEffort = value.DefaultEffort
	}
	if len(value.SupportedEfforts) != 0 {
		result.EffortSelectionKnown = true
		if string(value.SupportedEfforts) != "null" {
			var efforts []string
			if json.Unmarshal(value.SupportedEfforts, &efforts) != nil {
				result.EffortSelectionKnown = false
			} else {
				result.SupportedEfforts = safeMetadataValues(efforts)
			}
		}
	}
	return result
}

// The catalog supplies per-token USD values. The existing explicit-price
// editor uses USD per million and a flat rate, so suggest the highest component
// across all context/time overrides, independent of the current clock. Missing
// cache prices use full input price rather than inventing a cache discount.
func catalogSuggestedRate(raw json.RawMessage) *usage.Rate {
	var pricing map[string]json.RawMessage
	if json.Unmarshal(raw, &pricing) != nil || pricing == nil {
		return nil
	}
	input, ok := catalogPrice(pricing["prompt"])
	if !ok {
		return nil
	}
	output, ok := catalogPrice(pricing["completion"])
	if !ok {
		return nil
	}
	cached, hasCache := catalogPrice(pricing["input_cache_read"])
	if len(pricing["input_cache_read"]) != 0 && !hasCache {
		return nil
	}
	var overrides []map[string]json.RawMessage
	if len(pricing["overrides"]) != 0 && json.Unmarshal(pricing["overrides"], &overrides) != nil {
		return nil
	}
	for _, rates := range append([]map[string]json.RawMessage{pricing}, overrides...) {
		for _, field := range []struct {
			key    string
			target **big.Rat
		}{{"prompt", &input}, {"completion", &output}, {"internal_reasoning", &output}, {"input_cache_read", &cached}} {
			if len(rates[field.key]) == 0 {
				continue
			}
			value, valid := catalogPrice(rates[field.key])
			if !valid {
				return nil
			}
			if *field.target == nil || value.Cmp(*field.target) > 0 {
				*field.target = value
			}
		}
	}
	if !hasCache {
		cached = new(big.Rat).Set(input)
	}
	// Fixed request charges are not representable by this token-only rate.
	// Do not suggest a misleading complete price for such an endpoint.
	if len(pricing["request"]) != 0 {
		request, valid := catalogPrice(pricing["request"])
		if !valid || request.Sign() != 0 {
			return nil
		}
	}
	rate := &usage.Rate{InputPerMillion: catalogPerMillion(input), OutputPerMillion: catalogPerMillion(output), CachedInputPerMillion: catalogPerMillion(cached), Source: "Provider model catalog · highest listed token prices including context/time overrides; confirm before saving"}
	// Identities are assigned from the current endpoint when presenting the
	// suggestion. Validate numbers using a harmless temporary identity.
	check := *rate
	check.Provider, check.Model = "catalog", "suggestion"
	if !check.Valid() {
		return nil
	}
	return rate
}

func catalogPrice(raw json.RawMessage) (*big.Rat, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	value := string(raw)
	if strings.HasPrefix(value, `"`) && json.Unmarshal(raw, &value) != nil {
		return nil, false
	}
	if len(value) > 80 || !catalogDecimal.MatchString(value) {
		return nil, false
	}
	if index := strings.IndexAny(value, "eE"); index >= 0 {
		exponent, err := strconv.Atoi(value[index+1:])
		if err != nil || exponent < -24 || exponent > 24 {
			return nil, false
		}
	}
	price, ok := new(big.Rat).SetString(value)
	if !ok || price.Sign() < 0 || price.Cmp(big.NewRat(1, 100)) > 0 || price.Sign() > 0 && price.Cmp(big.NewRat(1, 1000000000000000000)) < 0 {
		return nil, false
	}
	return price, true
}

func catalogPerMillion(value *big.Rat) json.Number {
	text := new(big.Rat).Mul(value, big.NewRat(1000000, 1)).FloatString(12)
	text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	if text == "" {
		text = "0"
	}
	return json.Number(text)
}

// Caller owns buildMu; cached discovery never takes that lock after catalogMu.
func (r *Runtime) discoveredModelLocked(selection ModelSelection) (discoveredModel, bool) {
	r.catalogMu.Lock()
	defer r.catalogMu.Unlock()
	entry := r.catalogCache[selection.Provider]
	if entry.identity != "" && entry.identity != catalogIdentity(r.config, selection.Provider) {
		return discoveredModel{}, false
	}
	for _, model := range entry.models {
		if model.selection == selection {
			return model, true
		}
	}
	return discoveredModel{}, false
}

// Request-time lookup is read-only and never refreshes discovery. It also
// serves adapters created before a refresh and pinned jobs after a settings edit.
func (r *Runtime) requestModelMetadata(identity string, selection ModelSelection) (discoveredModel, bool) {
	r.catalogMu.Lock()
	defer r.catalogMu.Unlock()
	entry := r.catalogCache[selection.Provider]
	if entry.identity != identity {
		return discoveredModel{}, false
	}
	for _, model := range entry.models {
		if model.selection == selection {
			return model, true
		}
	}
	return discoveredModel{}, false
}

func (model discoveredModel) textCapabilityError() error {
	if model.outputModalities != nil && !slices.Contains(model.outputModalities, "text") {
		return fmt.Errorf("%w: choose a model with text output", ErrUnsupportedCapabilities)
	}
	if model.supportedParameters != nil && !slices.Contains(model.supportedParameters, "structured_outputs") {
		return fmt.Errorf("%w: this model does not support strict JSON schema structured outputs", ErrUnsupportedCapabilities)
	}
	return nil
}

// ValidateTextSelection is local and preserves restart/replay compatibility
// when a compatible server omits metadata. An explicit model-settings save uses
// ValidateRoleEfforts as well so unknown effort support cannot be silently lost.
// Caller owns buildMu, as in prepareRoleSettingsLocked.
func (r *Runtime) ValidateTextSelection(selection ModelSelection, effort string) error {
	apiType := providerAPIType(r.config, selection.Provider)
	if err := ValidateEffort(apiType, selection.Model, effort); err != nil {
		return err
	}
	if apiType != "openai-compatible" {
		return nil
	}
	model, known := r.discoveredModelLocked(selection)
	if !known {
		return nil
	}
	if err := model.textCapabilityError(); err != nil {
		return err
	}
	return model.effortCapabilityError(effort)
}

func (model discoveredModel) effortCapabilityError(effort string) error {
	if effort == "" || effort == "default" {
		return nil
	}
	if model.supportedParameters != nil && !slices.Contains(model.supportedParameters, "reasoning") && !slices.Contains(model.supportedParameters, "reasoning_effort") && !slices.Contains(model.supportedParameters, "reasoning.effort") {
		return fmt.Errorf("%w: this model does not support reasoning effort", ErrUnsupportedEffort)
	}
	if model.reasoning == nil {
		return nil
	}
	if effort == "none" && model.reasoning.Mandatory {
		return fmt.Errorf("%w: this model requires reasoning and cannot use none", ErrUnsupportedEffort)
	}
	if !model.reasoning.EffortSelectionKnown {
		return fmt.Errorf("%w: this model does not expose effort selection", ErrUnsupportedEffort)
	}
	if model.reasoning.SupportedEfforts != nil && !slices.Contains(model.reasoning.SupportedEfforts, effort) {
		return fmt.Errorf("%w: this model does not support %s effort; choose a listed effort", ErrUnsupportedEffort, effort)
	}
	return nil
}

// ValidateRoleEfforts runs only on an explicit administrator save. A known
// model's allowlist is authoritative; an unknown compatible model can still be
// selected at default effort, but explicit effort requires refreshed metadata.
func (r *Runtime) ValidateRoleEfforts(text ModelSelection, roles map[domain.AIRole]domain.RoleModelSettings) error {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	for _, role := range domain.TextRoles() {
		value, selection := roles[role], text
		if value.Model != nil {
			selection = *value.Model
		}
		if err := r.ValidateTextSelection(selection, value.Effort); err != nil {
			return fmt.Errorf("%s: %w", role, err)
		}
		if providerAPIType(r.config, selection.Provider) != "openai-compatible" || value.Effort == "" || value.Effort == "default" {
			continue
		}
		model, known := r.discoveredModelLocked(selection)
		if !known || model.reasoning == nil || !model.reasoning.EffortSelectionKnown {
			return fmt.Errorf("%w: %s: refresh the provider model catalog before saving explicit effort for this model", ErrUnsupportedEffort, role)
		}
	}
	return nil
}

func (r *Runtime) catalogModelChoicesLocked(choices []ModelChoice) []ModelChoice {
	result := make([]ModelChoice, 0, len(choices))
	selected := map[ModelSelection]bool{}
	if r.active.Load() != nil {
		active := r.Current()
		selected[Selection(active.Text.Info())] = true
		for _, role := range domain.TextRoles() {
			selected[Selection(active.TextProviderFor(role).Info())] = true
		}
	}
	for _, choice := range choices {
		model, known := r.discoveredModelLocked(choice.ModelSelection)
		if !known {
			result = append(result, choice)
			continue
		}
		if err := model.textCapabilityError(); err != nil {
			// A typed custom/current choice is validated at save time too, but
			// incompatible discovered entries do not crowd every operation menu.
			if !selected[choice.ModelSelection] {
				continue
			}
			choice.Ready, choice.UnavailableReason = false, err.Error()
		}
		choice.CapabilitiesKnown = model.capabilitiesKnown
		choice.SupportedParameters = r.publicMetadataValues(model.supportedParameters)
		choice.OutputModalities = r.publicMetadataValues(model.outputModalities)
		if model.reasoning != nil {
			reasoning := *model.reasoning
			reasoning.SupportedEfforts = r.publicMetadataValues(reasoning.SupportedEfforts)
			if containsCredential(r.config, reasoning.DefaultEffort) || containsCredential(r.serverConfig, reasoning.DefaultEffort) {
				reasoning.DefaultEffort = ""
			}
			choice.Reasoning = &reasoning
		}
		if model.suggestedRate != nil {
			rate := *model.suggestedRate
			rate.Provider, rate.Model = choice.Provider, choice.Model
			rate.Namespace = r.modelInfo(choice.ModelSelection).Namespace
			choice.SuggestedRate = &rate
		}
		result = append(result, choice)
	}
	return result
}

func (r *Runtime) publicMetadataValues(values []string) []string {
	if values == nil {
		return nil
	}
	result := []string{}
	for _, value := range values {
		if !containsCredential(r.config, value) && !containsCredential(r.serverConfig, value) {
			result = append(result, value)
		}
	}
	return result
}
