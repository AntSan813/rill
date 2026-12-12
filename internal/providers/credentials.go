package providers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
)

var ErrInvalidCredential = errors.New("invalid provider key or endpoint")

type ProviderEntry struct {
	Definition *ProviderDefinition
	Removed    bool
	Revision   int64
}

func ProviderKeyEnv(provider string) string {
	switch provider {
	case "gemini":
		return "GEMINI_API_KEY"
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "openai":
		return "OPENAI_API_KEY"
	case "openai-compatible":
		return "FINALFM_COMPATIBLE_API_KEY"
	}
	return "FINALFM_PROVIDER_KEY_" + strings.ToUpper(strings.ReplaceAll(provider, "-", "_"))
}

type ProviderStatus struct {
	Provider  string `json:"provider"`
	Label     string `json:"label"`
	KeySource string `json:"key_source"`
	KeyEnv    string `json:"key_env"`
	Ready     bool   `json:"ready"`
	BaseURL   string `json:"base_url,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

var credentialProviders = []string{"gemini", "anthropic", "openai", "openai-compatible"}

func knownCredentialProvider(provider string) bool {
	for _, known := range credentialProviders {
		if known == provider {
			return true
		}
	}
	return false
}

func validProviderEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	return err == nil && parsed.Host != "" && parsed.Hostname() != "" && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && !parsed.ForceQuery
}

func validateEntries(config Config, entries map[string]ProviderEntry) error {
	for id, entry := range entries {
		if !ValidProviderID(id) || !entry.Removed && entry.Definition == nil {
			return ErrInvalidCredential
		}
		if entry.Definition != nil && (entry.Definition.ID != id || ValidateProviderDefinition(*entry.Definition, config.AllowPrivateCompatibleEndpoints) != nil) {
			return ErrInvalidCredential
		}
	}
	return nil
}

func compatibleClient(config Config, base *http.Client) (*http.Client, error) {
	return providerClient(config, "openai-compatible", base)
}

func endpointClient(endpoint string, saved, allowPrivate bool, base *http.Client) (*http.Client, error) {
	client := http.Client{Timeout: 180 * time.Second}
	if base != nil {
		client = *base
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if !saved || allowPrivate {
		return &client, nil
	}
	if !validProviderEndpoint(endpoint) || !strings.HasPrefix(endpoint, "https://") {
		return nil, ErrInvalidCredential
	}
	roundTrip := client.Transport
	if roundTrip == nil {
		roundTrip = http.DefaultTransport
	}
	standard, ok := roundTrip.(*http.Transport)
	if !ok {
		return nil, ErrInvalidCredential
	}
	guarded := standard.Clone()
	// Proxies and custom TLS dialers could bypass the resolved-address check.
	guarded.Proxy, guarded.Dial, guarded.DialTLS, guarded.DialTLSContext = nil, nil, nil, nil
	guarded.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, ControlContext: publicProviderConnection}).DialContext
	client.Transport = guarded
	return &client, nil
}

func publicProviderConnection(_ context.Context, _ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrInvalidCredential
	}
	addr, err := netip.ParseAddr(host)
	// ControlContext receives the actual resolved socket address on every dial,
	// so a hostname cannot rebind between a URL check and the connection.
	if err != nil || !acquisitionurl.PublicAddress(addr) {
		return ErrInvalidCredential
	}
	return nil
}

func containsCredential(config Config, value string) bool {
	for _, provider := range providerIDs(config) {
		if key := providerKey(config, provider); key != "" && strings.Contains(value, key) {
			return true
		}
	}
	return false
}

func ConfigWithEntries(config Config, entries map[string]ProviderEntry) Config {
	config.ProviderDefinitions = cloneDefinitions(config.ProviderDefinitions)
	config.disabledProviders = cloneBools(config.disabledProviders)
	config.savedEndpoints = cloneBools(config.savedEndpoints)
	for id, entry := range entries {
		if entry.Removed {
			config.disabledProviders[id] = true
			delete(config.ProviderDefinitions, id)
			continue
		}
		delete(config.disabledProviders, id)
		if entry.Definition != nil {
			config.ProviderDefinitions[id] = cloneDefinition(*entry.Definition)
			config.savedEndpoints[id] = true
		}
	}
	return config
}

func providerKey(config Config, provider string) string {
	if config.disabledProviders[provider] {
		return ""
	}
	if key, ok := config.providerKeys[ProviderKeyEnv(provider)]; ok {
		return key
	}
	switch provider {
	case "gemini":
		return config.GeminiKey
	case "openai":
		return config.OpenAIKey
	case "anthropic":
		return config.AnthropicKey
	case "openai-compatible":
		return config.CompatibleKey
	}
	return ""
}
func providerEndpoint(config Config, provider string) string {
	value, _ := definition(config, provider)
	return value.BaseURL
}

func (r *Runtime) modelInfo(selection ModelSelection) Info {
	if selection.Provider == "preview" {
		return Preview{}.Info()
	}
	if selection.Provider == "none" {
		return DisabledSpeech{}.Info()
	}
	return Info{Name: selection.Provider, Model: selection.Model, Mode: "generated", Namespace: domain.Hash(strings.TrimRight(providerEndpoint(r.config, selection.Provider), "/"))}
}

func (r *Runtime) ProviderStatuses() []ProviderStatus {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	result := []ProviderStatus{}
	for _, provider := range providerIDs(r.config) {
		source := "none"
		if providerKey(r.config, provider) != "" {
			source = "deployment"
		}
		endpoint := providerEndpoint(r.config, provider)
		status := ProviderStatus{Provider: provider, Label: definitionLabel(r.config, provider), KeySource: source, KeyEnv: ProviderKeyEnv(provider), Ready: validProviderEndpoint(endpoint) && source != "none", Namespace: domain.Hash(strings.TrimRight(endpoint, "/"))}
		if (provider == "openai-compatible" || !knownCredentialProvider(provider)) && validProviderEndpoint(endpoint) && !containsCredential(r.config, endpoint) && !containsCredential(r.serverConfig, endpoint) {
			status.BaseURL = endpoint
		}
		result = append(result, status)
	}
	return result
}

func (r *Runtime) prepareEntriesLocked(entries map[string]ProviderEntry) (*Runtime, Snapshot, error) {
	if err := validateEntries(r.serverConfig, entries); err != nil {
		return nil, Snapshot{}, err
	}
	config, err := ResolveConfig(ConfigWithEntries(r.serverConfig, entries))
	if err != nil {
		return nil, Snapshot{}, ErrInvalidCredential
	}
	for provider, value := range entries {
		if !value.Removed && value.Definition != nil && !validProviderEndpoint(providerEndpoint(config, provider)) {
			return nil, Snapshot{}, ErrInvalidCredential
		}
	}
	active := r.Current()
	roles := make(map[domain.AIRole]domain.RoleModelSettings, len(active.Roles))
	for _, role := range domain.TextRoles() {
		selection := Selection(active.TextProviderFor(role).Info())
		if active.Efforts[role] != "" && providerAPIType(config, selection.Provider) == "openai-compatible" &&
			(providerAPIType(config, selection.Provider) != providerAPIType(r.config, selection.Provider) || providerEndpoint(config, selection.Provider) != providerEndpoint(r.config, selection.Provider)) {
			return nil, Snapshot{}, fmt.Errorf("%w: %s: set thinking effort to Default before changing this compatible provider's address or API format, then refresh its model catalog and reselect the effort", ErrUnsupportedEffort, role)
		}
		roles[role] = domain.RoleModelSettings{Model: &selection, AdditionalInstructions: active.AdditionalInstructions[role], Effort: active.Efforts[role], Retries: active.Retries[role]}
	}
	// Reuse only matching catalog identities during the local rebuild. No
	// discovery request is allowed while saving provider configuration.
	catalog := map[string]catalogCacheEntry{}
	r.catalogMu.Lock()
	for id, entry := range r.catalogCache {
		if entry.identity == catalogIdentity(config, id) {
			catalog[id] = entry
		}
	}
	r.catalogMu.Unlock()
	candidate := &Runtime{registry: r.registry, config: config, client: r.client, recorder: r.recorder, admission: r.admission, textCache: map[ModelSelection]TextProvider{}, speechCache: map[ModelSelection]SpeechProvider{}, catalogCache: catalog}
	pair, err := candidate.prepareRoleSettingsLocked(Selection(active.Text.Info()), Selection(active.Speech.Info()), roles, active.SpeechRetries)
	if err != nil {
		return nil, Snapshot{}, err
	}
	state := domain.ModelState{Text: Selection(active.Text.Info()), Speech: Selection(active.Speech.Info()), SpeechIdentities: r.SpeechHistory()}
	state, err = state.WithSelections(state.Text, state.Speech, pair.Speech.Info())
	if err != nil {
		return nil, Snapshot{}, err
	}
	candidate.speechHistory = state.SpeechIdentities
	pair.Revision = active.Revision
	return candidate, pair, nil
}

// Validate the local rebuild before the caller makes the durable settings CAS.
func (r *Runtime) PrepareEntries(entries map[string]ProviderEntry) (Snapshot, error) {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	_, pair, err := r.prepareEntriesLocked(entries)
	return pair, err
}

func (r *Runtime) SetEntries(entries map[string]ProviderEntry) error {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	candidate, pair, err := r.prepareEntriesLocked(entries)
	if err != nil {
		return err
	}
	if r.registry.setPacingRate != nil {
		r.registry.setPacingRate(candidate.config)
	}
	r.config = candidate.config
	r.textCache, r.speechCache = candidate.textCache, candidate.speechCache
	r.historyMu.Lock()
	r.speechHistory = candidate.speechHistory
	r.historyMu.Unlock()
	r.active.Store(&pair)
	return nil
}

// RestoreSaved refreshes a standby after settings were saved by the other
// process. Keep the shared runtime/manager/gate; admitted contexts retain their
// immutable adapter snapshots. This rebuild performs no provider request.
func (r *Runtime) RestoreSaved(settings ModelSettings, state ModelState, entries map[string]ProviderEntry) error {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	candidate, err := newRuntime(r.registry, r.serverConfig, r.client, r.recorder, r.admission, settings, state, entries)
	if err != nil {
		return err
	}
	r.config = candidate.config
	r.textCache, r.speechCache = candidate.textCache, candidate.speechCache
	r.historyMu.Lock()
	r.speechHistory = candidate.speechHistory
	r.historyMu.Unlock()
	pair := candidate.Current()
	r.active.Store(&pair)
	return nil
}

func missingProviderKey(config Config, provider string) error {
	if provider == "preview" || provider == "none" || providerKey(config, provider) != "" {
		return nil
	}
	return fmt.Errorf("%w: %s is required for provider %q", ErrModelNotReady, ProviderKeyEnv(provider), provider)
}
