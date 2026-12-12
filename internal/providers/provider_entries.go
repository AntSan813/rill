package providers

import (
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
)

var ErrInvalidProvider = errors.New("invalid provider definition")

// Provider IDs are stable accounting identities; APIType selects a transport.
type ProviderLimits struct {
	RequestsPerMinute   *float64 `json:"requests_per_minute,omitempty"`
	MaxAttempts         int      `json:"max_attempts"`
	MaxRetryWaitSeconds int      `json:"max_retry_wait_seconds"`
}

// ProviderRequestOptions applies to compatible gateways. Empty policy is deny.
// The schema requirement and application attribution are always supplied by
// the transport, so administrators cannot accidentally disable either.
type ProviderRequestOptions struct {
	DataCollection    string `json:"data_collection,omitempty"`
	ZeroDataRetention bool   `json:"zero_data_retention,omitempty"`
}

type ProviderDefinition struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	APIType        string                 `json:"api_type"`
	BaseURL        string                 `json:"base_url"`
	Limits         ProviderLimits         `json:"limits"`
	RequestOptions ProviderRequestOptions `json:"request_options,omitzero"`
	Revision       int64                  `json:"revision"`
	KeySource      string                 `json:"key_source,omitempty"`
	KeyEnv         string                 `json:"key_env"`
	Ready          bool                   `json:"ready"`
	Namespace      string                 `json:"namespace,omitempty"`
}

type ProviderPreset struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	APIType string         `json:"api_type"`
	BaseURL string         `json:"base_url"`
	Limits  ProviderLimits `json:"limits"`
}

func DefaultProviderLimits() ProviderLimits {
	return ProviderLimits{MaxAttempts: 3, MaxRetryWaitSeconds: 60}
}

func ProviderPresets() []ProviderPreset {
	limits := DefaultProviderLimits()
	return []ProviderPreset{
		{"anthropic", "Anthropic", "anthropic", "https://api.anthropic.com/v1", limits},
		{"openai", "OpenAI", "openai", "https://api.openai.com/v1", limits},
		{"gemini", "Gemini", "gemini", "https://generativelanguage.googleapis.com/v1beta", limits},
		{"deepseek", "DeepSeek", "openai-compatible", "https://api.deepseek.com", limits},
		{"openrouter", "OpenRouter", "openai-compatible", "https://openrouter.ai/api/v1", limits},
		{"custom", "Custom", "openai-compatible", "", limits},
	}
}

func ValidProviderID(id string) bool { return domain.ValidProviderID(id) }

func ValidateProviderDefinition(value ProviderDefinition, allowPrivate bool) error {
	if !ValidProviderID(value.ID) || !utf8.ValidString(value.Name) || strings.TrimSpace(value.Name) != value.Name || len(value.Name) == 0 || len(value.Name) > 120 || strings.ContainsAny(value.Name, "\r\n\x00") {
		return ErrInvalidProvider
	}
	switch value.APIType {
	case "anthropic", "openai", "gemini", "openai-compatible":
	default:
		return ErrInvalidProvider
	}
	if value.RequestOptions.DataCollection != "" && value.RequestOptions.DataCollection != "deny" && value.RequestOptions.DataCollection != "allow" {
		return ErrInvalidProvider
	}
	if value.APIType != "openai-compatible" && value.RequestOptions != (ProviderRequestOptions{}) {
		return ErrInvalidProvider
	}
	if !validProviderEndpoint(value.BaseURL) || strings.TrimRight(value.BaseURL, "/") != value.BaseURL || !allowPrivate && !strings.HasPrefix(value.BaseURL, "https://") {
		return ErrInvalidProvider
	}
	if value.Limits.MaxAttempts < 1 || value.Limits.MaxAttempts > 10 || value.Limits.MaxRetryWaitSeconds < 1 || value.Limits.MaxRetryWaitSeconds > 600 {
		return ErrInvalidProvider
	}
	if rpm := value.Limits.RequestsPerMinute; rpm != nil && (math.IsNaN(*rpm) || math.IsInf(*rpm, 0) || *rpm < .01 || *rpm > 60000) {
		return ErrInvalidProvider
	}
	return nil
}

func builtinDefinition(config Config, id string) (ProviderDefinition, bool) {
	limits := DefaultProviderLimits()
	value := ProviderDefinition{ID: id, Name: providerLabel(id), APIType: id, Limits: limits}
	switch id {
	case "gemini":
		value.BaseURL = config.GeminiBaseURL
		if value.BaseURL == "" {
			value.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
		}
	case "openai":
		value.Limits.MaxAttempts = 1
		value.BaseURL = config.OpenAIBaseURL
		if value.BaseURL == "" {
			value.BaseURL = "https://api.openai.com/v1"
		}
	case "anthropic":
		value.BaseURL = config.AnthropicBaseURL
		if value.BaseURL == "" {
			value.BaseURL = "https://api.anthropic.com/v1"
		}
	case "openai-compatible":
		value.Limits.MaxAttempts = 1
		value.BaseURL = config.CompatibleBaseURL
	default:
		return ProviderDefinition{}, false
	}
	value.BaseURL = strings.TrimRight(value.BaseURL, "/")
	return value, true
}

func definition(config Config, id string) (ProviderDefinition, bool) {
	if config.disabledProviders[id] {
		return ProviderDefinition{}, false
	}
	if value, ok := config.ProviderDefinitions[id]; ok {
		return value, true
	}
	return builtinDefinition(config, id)
}

func providerIDs(config Config) []string {
	seen := map[string]bool{}
	for _, id := range credentialProviders {
		if !config.disabledProviders[id] {
			seen[id] = true
		}
	}
	for id := range config.ProviderDefinitions {
		if !config.disabledProviders[id] {
			seen[id] = true
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func providerAPIType(config Config, id string) string {
	value, _ := definition(config, id)
	return value.APIType
}
func definitionLabel(config Config, id string) string {
	if value, ok := definition(config, id); ok {
		return value.Name
	}
	return providerLabel(id)
}
func (r *Runtime) modelLabel(selection ModelSelection) string {
	if selection.Provider == "preview" || selection.Provider == "none" {
		return modelLabel(selection)
	}
	return definitionLabel(r.config, selection.Provider) + " · " + selection.Model
}

func (r *Runtime) ProviderDefinitions() []ProviderDefinition {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	result := []ProviderDefinition{}
	for _, id := range providerIDs(r.config) {
		value, _ := definition(r.config, id)
		value = cloneDefinition(value)
		value.KeySource = "none"
		if providerKey(r.config, id) != "" {
			value.KeySource = "deployment"
		}
		value.KeyEnv = ProviderKeyEnv(id)
		value.Ready = validProviderEndpoint(value.BaseURL) && value.KeySource != "none"
		value.Namespace = domain.Hash(strings.TrimRight(value.BaseURL, "/"))
		if containsCredential(r.config, value.BaseURL) || containsCredential(r.serverConfig, value.BaseURL) {
			value.BaseURL = ""
			value.Ready = false
		}
		result = append(result, value)
	}
	return result
}

func (t transport) info(fallback, model string) Info {
	name := t.providerName
	if name == "" {
		name = fallback
	}
	return Info{Name: name, Model: model, Mode: "generated", Namespace: domain.Hash(strings.TrimRight(t.base, "/"))}
}

func requestRate(limits ProviderLimits) string {
	if limits.RequestsPerMinute == nil {
		return ""
	}
	return strconv.FormatFloat(*limits.RequestsPerMinute, 'g', -1, 64)
}

func providerClient(config Config, provider string, base *http.Client) (*http.Client, error) {
	endpoint := providerEndpoint(config, provider)
	saved := config.savedEndpoints[provider]
	return endpointClient(endpoint, saved, config.AllowPrivateCompatibleEndpoints, base)
}

func cloneDefinition(value ProviderDefinition) ProviderDefinition {
	if value.Limits.RequestsPerMinute != nil {
		rpm := *value.Limits.RequestsPerMinute
		value.Limits.RequestsPerMinute = &rpm
	}
	return value
}
func cloneDefinitions(values map[string]ProviderDefinition) map[string]ProviderDefinition {
	result := make(map[string]ProviderDefinition, len(values))
	for id, value := range values {
		result[id] = cloneDefinition(value)
	}
	return result
}

func cloneBools(values map[string]bool) map[string]bool {
	result := make(map[string]bool, len(values))
	for id, value := range values {
		result[id] = value
	}
	return result
}

func (r *Runtime) ProviderInUse(id string) bool {
	current := r.Current()
	if current.Text.Info().Name == id || current.Speech.Info().Name == id {
		return true
	}
	for _, provider := range current.Roles {
		if provider.Info().Name == id {
			return true
		}
	}
	return false
}

func transportLimits(value ProviderLimits) (int, time.Duration) {
	return value.MaxAttempts, time.Duration(value.MaxRetryWaitSeconds) * time.Second
}
