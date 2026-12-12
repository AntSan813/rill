package providers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

// Snapshot contains immutable, fully configured adapters. Publishing a new
// snapshot never mutates adapters held by an already admitted job.
type Snapshot struct {
	Revision               int64
	Text                   TextProvider
	Speech                 SpeechProvider
	Roles                  map[domain.AIRole]TextProvider
	AdditionalInstructions map[domain.AIRole]string
	Efforts                map[domain.AIRole]string
	Retries                map[domain.AIRole]*domain.RetryOverrides
	SpeechRetries          *domain.RetryOverrides
}

func (s Snapshot) TextProviderFor(role domain.AIRole) TextProvider {
	if provider := s.Roles[role]; provider != nil {
		return provider
	}
	return s.Text
}

type modelSnapshotKey struct{}

func SnapshotFromContext(ctx context.Context) (Snapshot, bool) {
	value, ok := ctx.Value(modelSnapshotKey{}).(Snapshot)
	return value, ok
}

type Runtime struct {
	registry       *Registry
	config         Config
	serverConfig   Config
	client         *http.Client
	recorder       usage.Recorder
	admission      *usage.Gate
	active         atomic.Pointer[Snapshot]
	schedulingText Info
	textChoices    []ModelSelection
	speechChoices  []ModelSelection
	historyMu      sync.RWMutex
	speechHistory  []Info
	buildMu        sync.Mutex
	textCache      map[ModelSelection]TextProvider
	speechCache    map[ModelSelection]SpeechProvider
	catalogMu      sync.Mutex
	catalogCache   map[string]catalogCacheEntry
}

// NewRuntime restores selections without any provider request. A missing
// credential fails startup rather than substituting another provider.
func NewRuntime(registry *Registry, config Config, client *http.Client, recorder usage.Recorder, admission *usage.Gate, settings ModelSettings, state ModelState) (*Runtime, error) {
	return newRuntime(registry, config, client, recorder, admission, settings, state, nil)
}

func NewRuntimeWithEntries(registry *Registry, config Config, client *http.Client, recorder usage.Recorder, admission *usage.Gate, settings ModelSettings, state ModelState, entries map[string]ProviderEntry) (*Runtime, error) {
	return newRuntime(registry, config, client, recorder, admission, settings, state, entries)
}

func newRuntime(registry *Registry, config Config, client *http.Client, recorder usage.Recorder, admission *usage.Gate, settings ModelSettings, state ModelState, entries map[string]ProviderEntry) (*Runtime, error) {
	if registry == nil {
		registry = NewRegistry()
	}
	if err := validateEntries(config, entries); err != nil {
		return nil, err
	}
	resolved, err := ResolveConfig(ConfigWithEntries(config, entries))
	if err != nil {
		return nil, err
	}
	if settings.Revision < 1 || settings.Text != state.Text || settings.Speech != state.Speech || !validModelSelection(state.Text, true) || !validModelSelection(state.Speech, false) || !validIdentity(state.SchedulingText, true) || len(state.SpeechIdentities) > MaxSpeechIdentities {
		return nil, ErrUnsupportedModel
	}
	for _, identity := range state.SpeechIdentities {
		if !validIdentity(identity, false) {
			return nil, ErrUnsupportedModel
		}
	}
	roles, err := domain.NormalizeModelRoles(state.Roles)
	if err != nil {
		return nil, err
	}
	settingsRoles, err := domain.NormalizeModelRoles(settings.Roles)
	if err != nil || domain.JSONHash(roles) != domain.JSONHash(settingsRoles) {
		return nil, ErrUnsupportedModel
	}
	speechRetries, err := domain.NormalizeRetryOverrides(state.SpeechRetries)
	if err != nil || domain.JSONHash(speechRetries) != domain.JSONHash(settings.SpeechRetries) {
		return nil, domain.ErrInvalidModelRetries
	}
	r := &Runtime{registry: registry, config: resolved, serverConfig: config, client: client, recorder: recorder, admission: admission, schedulingText: state.SchedulingText, speechHistory: append([]Info(nil), state.SpeechIdentities...), textCache: map[ModelSelection]TextProvider{}, speechCache: map[ModelSelection]SpeechProvider{}, catalogCache: map[string]catalogCacheEntry{}}
	// Rebuilt entries/standby settings retain this runtime's catalog reader.
	// Each adapter supplies its frozen connection identity, so a replacement
	// endpoint cannot inherit another endpoint's limits or reasoning defaults.
	if r.config.modelMetadata == nil {
		r.config.modelMetadata = r.requestModelMetadata
	}
	r.serverConfig.modelMetadata = r.config.modelMetadata
	r.textChoices = []ModelSelection{{Provider: "preview", Model: ""}, {Provider: "gemini", Model: DefaultGeminiTextModel}, {Provider: "openai", Model: DefaultOpenAITextModel}, {Provider: "anthropic", Model: DefaultAnthropicTextModel}, {Provider: "anthropic", Model: "claude-sonnet-5-5"}, {Provider: "anthropic", Model: "claude-opus-5-5"}}
	r.speechChoices = []ModelSelection{{Provider: "none", Model: ""}, {Provider: "gemini", Model: DefaultGeminiSpeechModel}, {Provider: "openai", Model: DefaultOpenAISpeechModel}}
	configuredText := ModelSelection{Provider: resolved.TextProvider, Model: resolved.TextModel}
	configuredSpeech := ModelSelection{Provider: resolved.SpeechProvider, Model: resolved.SpeechModel}
	if configuredText.Provider == "preview" {
		configuredText.Model = ""
	}
	if configuredSpeech.Provider == "none" {
		configuredSpeech.Model = ""
	}
	r.textChoices = appendChoice(r.textChoices, configuredText)
	r.textChoices = appendChoice(r.textChoices, state.Text)
	for _, role := range domain.TextRoles() {
		if value := roles[role]; value.Model != nil {
			r.textChoices = appendChoice(r.textChoices, *value.Model)
		}
	}
	r.speechChoices = appendChoice(r.speechChoices, configuredSpeech)
	r.speechChoices = appendChoice(r.speechChoices, state.Speech)
	pair, err := r.prepareRoleSettingsLocked(state.Text, state.Speech, roles, speechRetries)
	if err != nil {
		return nil, fmt.Errorf("restore saved production models: %w", err)
	}
	state, err = state.WithSelections(state.Text, state.Speech, pair.Speech.Info())
	if err != nil {
		return nil, err
	}
	r.Publish(settings.Revision, pair, state.SpeechIdentities)
	return r, nil
}

func appendChoice(choices []ModelSelection, selection ModelSelection) []ModelSelection {
	for _, existing := range choices {
		if existing == selection {
			return choices
		}
	}
	return append(choices, selection)
}

func (r *Runtime) Current() Snapshot    { return *r.active.Load() }
func (r *Runtime) SchedulingText() Info { return r.schedulingText }

// Pin is idempotent, so nested script/audio preparation uses the same pair.
// context.WithoutCancel retains it when the shared recording detaches a waiter.
func (r *Runtime) Pin(ctx context.Context) context.Context {
	if _, exists := SnapshotFromContext(ctx); exists {
		return ctx
	}
	return context.WithValue(ctx, modelSnapshotKey{}, r.Current())
}

func (r *Runtime) build(text, speech ModelSelection) (TextProvider, SpeechProvider, error) {
	c := r.config
	c.TextProvider, c.TextModel = text.Provider, text.Model
	c.SpeechProvider, c.SpeechModel = speech.Provider, speech.Model
	return r.registry.Build(c, r.client)
}

func (r *Runtime) Prepare(text, speech ModelSelection) (Snapshot, error) {
	return r.PrepareRoles(text, speech, nil)
}

func (r *Runtime) textProvider(selection ModelSelection) (TextProvider, error) {
	if provider := r.textCache[selection]; provider != nil {
		return provider, nil
	}
	provider, _, err := r.build(selection, ModelSelection{Provider: "none"})
	if err != nil {
		return nil, ErrModelNotReady
	}
	RecordUsage(provider, r.recorder)
	if r.admission != nil {
		if err := ConfigureAdmission(provider, r.admission); err != nil {
			return nil, err
		}
	}
	r.textCache[selection] = provider
	return provider, nil
}

func (r *Runtime) speechProvider(selection ModelSelection) (SpeechProvider, error) {
	if provider := r.speechCache[selection]; provider != nil {
		return provider, nil
	}
	_, provider, err := r.build(ModelSelection{Provider: "preview"}, selection)
	if err != nil {
		return nil, ErrModelNotReady
	}
	RecordUsage(provider, r.recorder)
	if r.admission != nil {
		if err := ConfigureAdmission(provider, r.admission); err != nil {
			return nil, err
		}
	}
	r.speechCache[selection] = provider
	return provider, nil
}

func (r *Runtime) PrepareRoles(text, speech ModelSelection, roles map[domain.AIRole]domain.RoleModelSettings) (Snapshot, error) {
	return r.PrepareRoleSettings(text, speech, roles, nil)
}
func (r *Runtime) PrepareRoleSettings(text, speech ModelSelection, roles map[domain.AIRole]domain.RoleModelSettings, speechRetries *domain.RetryOverrides) (Snapshot, error) {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	return r.prepareRoleSettingsLocked(text, speech, roles, speechRetries)
}

func (r *Runtime) prepareRoleSettingsLocked(text, speech ModelSelection, roles map[domain.AIRole]domain.RoleModelSettings, speechRetries *domain.RetryOverrides) (Snapshot, error) {
	if !validModelSelection(text, true) || !validModelSelection(speech, false) {
		return Snapshot{}, ErrUnsupportedModel
	}
	roles, err := domain.NormalizeModelRoles(roles)
	if err != nil {
		return Snapshot{}, err
	}
	speechRetries, err = domain.NormalizeRetryOverrides(speechRetries)
	if err != nil {
		return Snapshot{}, err
	}
	for _, selection := range []ModelSelection{text, speech} {
		if err := missingProviderKey(r.config, selection.Provider); err != nil {
			return Snapshot{}, err
		}
	}
	if r.readiness(text, true) != "" || r.readiness(speech, false) != "" {
		return Snapshot{}, ErrModelNotReady
	}
	if err := r.ValidateTextSelection(text, ""); err != nil {
		return Snapshot{}, err
	}
	for _, role := range domain.TextRoles() {
		value := roles[role]
		selection := text
		if value.Model != nil {
			selection = *value.Model
		}
		if err := r.ValidateTextSelection(selection, value.Effort); err != nil {
			return Snapshot{}, fmt.Errorf("%s: %w", role, err)
		}
		if value := roles[role]; value.Model != nil {
			if err := missingProviderKey(r.config, value.Model.Provider); err != nil {
				return Snapshot{}, err
			}
			if r.readiness(*value.Model, true) != "" {
				return Snapshot{}, ErrModelNotReady
			}
		}
	}
	writer, err := r.textProvider(text)
	if err != nil {
		return Snapshot{}, err
	}
	voices, err := r.speechProvider(speech)
	if err != nil {
		return Snapshot{}, err
	}
	pair := Snapshot{Text: writer, Speech: withSpeechRetries(voices, speechRetries), Roles: map[domain.AIRole]TextProvider{}, AdditionalInstructions: map[domain.AIRole]string{}, Efforts: map[domain.AIRole]string{}, Retries: map[domain.AIRole]*domain.RetryOverrides{}, SpeechRetries: speechRetries}
	for _, role := range domain.TextRoles() {
		value := roles[role]
		provider := writer
		if value.Model != nil {
			provider, err = r.textProvider(*value.Model)
			if err != nil {
				return Snapshot{}, err
			}
		}
		pair.Roles[role] = withRoleSettings(provider, role, value)
		pair.AdditionalInstructions[role] = value.AdditionalInstructions
		pair.Efforts[role] = value.Effort
		pair.Retries[role] = value.Retries
	}
	return pair, nil
}

// Publish follows the durable settings CAS. It cannot fail or start work.
func (r *Runtime) Publish(revision int64, pair Snapshot, history []Info) {
	pair.Revision = revision
	r.historyMu.Lock()
	r.speechHistory = append([]Info(nil), history...)
	r.historyMu.Unlock()
	r.active.Store(&pair)
}

func (r *Runtime) SpeechHistory() []Info {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	return append([]Info(nil), r.speechHistory...)
}

func (r *Runtime) readiness(selection ModelSelection, text bool) string {
	if !validModelSelection(selection, text) {
		return "This model is incompatible with the provider."
	}
	if selection.Provider == "preview" || selection.Provider == "none" {
		return ""
	}
	value, ok := definition(r.config, selection.Provider)
	if !ok {
		return "Add this provider first."
	}
	if !validProviderEndpoint(value.BaseURL) {
		return "Configure a valid provider address."
	}
	if providerKey(r.config, selection.Provider) == "" {
		return "Missing: add " + ProviderKeyEnv(selection.Provider) + " to secrets."
	}
	if !text && value.APIType != "gemini" && value.APIType != "openai" {
		return "This provider does not support host voices."
	}
	if value.APIType == "gemini" && (!validGeminiModel(selection.Model) || !strings.HasPrefix(selection.Model, "gemini-") || !text && !strings.Contains(selection.Model, "tts")) {
		return "Choose a compatible Gemini model."
	}
	return ""
}

func (r *Runtime) TextCatalog() []ModelChoice {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	choices := append([]ModelSelection{}, r.textChoices...)
	for _, model := range r.discoveredModelsLocked(true) {
		choices = appendChoice(choices, model)
	}
	if r.active.Load() != nil {
		active := r.Current()
		choices = appendChoice(choices, Selection(active.Text.Info()))
		for _, role := range domain.TextRoles() {
			choices = appendChoice(choices, Selection(active.TextProviderFor(role).Info()))
		}
	}
	result := make([]ModelChoice, 0, len(choices))
	for _, choice := range choices {
		if r.config.disabledProviders[choice.Provider] {
			continue
		}
		reason := r.readiness(choice, true)
		identity := r.modelInfo(choice)
		info := &identity
		if reason == "" {
			provider, err := r.textProvider(choice)
			if err != nil {
				reason = "The text adapter configuration is unavailable."
			} else {
				value := provider.Info()
				info = &value
			}
		}
		result = append(result, ModelChoice{ModelSelection: choice, Label: r.modelLabel(choice), Ready: reason == "", UnavailableReason: reason, Info: info})
	}
	return r.catalogModelChoicesLocked(result)
}

type SpeechModelChoice struct {
	ModelChoice
	Voices []Voice `json:"voices"`
}

func (r *Runtime) SpeechCatalog() []SpeechModelChoice {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	choices := append([]ModelSelection{}, r.speechChoices...)
	for _, id := range providerIDs(r.config) {
		model := ""
		switch providerAPIType(r.config, id) {
		case "gemini":
			model = DefaultGeminiSpeechModel
		case "openai":
			model = DefaultOpenAISpeechModel
		}
		if model != "" {
			choices = appendChoice(choices, ModelSelection{Provider: id, Model: model})
		}
	}
	for _, model := range r.discoveredModelsLocked(false) {
		choices = appendChoice(choices, model)
	}
	if r.active.Load() != nil {
		choices = appendChoice(choices, Selection(r.Current().Speech.Info()))
	}
	result := make([]SpeechModelChoice, 0, len(choices))
	for _, choice := range choices {
		if r.config.disabledProviders[choice.Provider] {
			continue
		}
		reason := r.readiness(choice, false)
		voices := []Voice{}
		// Voice catalogs are adapter-owned and do not require credentials.
		switch providerAPIType(r.config, choice.Provider) {
		case "gemini":
			voices = (&GeminiSpeech{model: choice.Model}).Voices()
		case "openai":
			voices = (&OpenAISpeech{model: choice.Model}).Voices()
		}
		identity := r.modelInfo(choice)
		info := &identity
		if reason == "" {
			provider, err := r.speechProvider(choice)
			if err != nil {
				reason = "The speech adapter configuration is unavailable."
			} else {
				value := provider.Info()
				info = &value
			}
		}
		result = append(result, SpeechModelChoice{ModelChoice{ModelSelection: choice, Label: r.modelLabel(choice), Ready: reason == "", UnavailableReason: reason, Info: info}, voices})
	}
	return result
}

type ProviderChoice struct {
	Provider          string `json:"provider"`
	Label             string `json:"label"`
	Ready             bool   `json:"ready"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	Namespace         string `json:"namespace,omitempty"`
}

func (r *Runtime) TextProviders() []ProviderChoice {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	result := []ProviderChoice{}
	choices := []ModelSelection{{Provider: "preview"}}
	for _, id := range providerIDs(r.config) {
		value, _ := definition(r.config, id)
		model := "custom-model"
		switch value.APIType {
		case "gemini":
			model = DefaultGeminiTextModel
		case "openai":
			model = DefaultOpenAITextModel
		case "anthropic":
			model = DefaultAnthropicTextModel
		}
		choices = append(choices, ModelSelection{Provider: id, Model: model})
	}
	for _, choice := range choices {
		reason := r.readiness(choice, true)
		result = append(result, ProviderChoice{Provider: choice.Provider, Label: definitionLabel(r.config, choice.Provider), Ready: reason == "", UnavailableReason: reason, Namespace: r.modelInfo(choice).Namespace})
	}
	return result
}
