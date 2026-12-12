package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type modelSettingsResponse struct {
	Settings providers.ModelSettings `json:"settings"`
	Active   struct {
		Text   providers.Info                   `json:"text"`
		Speech providers.Info                   `json:"speech"`
		Roles  map[domain.AIRole]providers.Info `json:"roles"`
	} `json:"active"`
	Catalog struct {
		Text      []providers.ModelChoice    `json:"text"`
		Speech    []speechModelChoice        `json:"speech"`
		Providers []providers.ProviderChoice `json:"providers"`
	} `json:"catalog"`
	ReadinessScope     string                                       `json:"readiness_scope"`
	AppliesTo          string                                       `json:"applies_to"`
	Roles              []editorial.AIRoleDescription                `json:"roles"`
	ProviderKeys       []providerKeyStatus                          `json:"provider_keys"`
	PricingVersion     int                                          `json:"pricing_version"`
	Providers          []providers.ProviderDefinition               `json:"providers"`
	ProviderPresets    []providers.ProviderPreset                   `json:"provider_presets"`
	OperationSpend     []store.OperationSpend                       `json:"operation_spend"`
	ProviderRevisions  map[string]int64                             `json:"provider_revisions"`
	InstructionHistory map[domain.AIRole][]modelInstructionRevision `json:"instruction_history"`
}

type speechModelChoice struct {
	providers.SpeechModelChoice
	VoiceCompatibility providers.VoiceCompatibility `json:"voice_compatibility"`
}

func (s *Server) pinModels(ctx context.Context) context.Context {
	if s.Models != nil {
		return s.Models.Pin(ctx)
	}
	if s.Producer != nil {
		return s.Producer.PinModels(ctx)
	}
	return ctx
}

func (s *Server) registerModelSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/settings/models", s.modelSettings)
	mux.HandleFunc("PUT /v1/admin/settings/models", s.updateModelSettings)
	mux.HandleFunc("POST /v1/admin/settings/models/refresh", s.refreshModelCatalog)
	mux.HandleFunc("PUT /v1/admin/settings/models/providers/{provider}", s.saveProviderEntry)
	mux.HandleFunc("DELETE /v1/admin/settings/models/providers/{provider}", s.removeProviderEntry)
}

func (s *Server) modelSettingsAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	if !localAdmin(r) {
		apiError(w, http.StatusForbidden, "admin_required", "Only an administrator can configure production models.")
		return false
	}
	if s.Models == nil {
		apiError(w, http.StatusServiceUnavailable, "model_settings_unavailable", "Production model settings are unavailable in this service.")
		return false
	}
	return true
}

func (s *Server) modelSettingsValue(ctx context.Context, settings providers.ModelSettings) (modelSettingsResponse, error) {
	channels, err := s.Store.Channels(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	value := modelSettingsResponse{Settings: settings, ReadinessScope: "local_configuration", AppliesTo: "new_jobs"}
	value.Roles = editorial.AIRoles()
	value.InstructionHistory, err = s.modelInstructionHistory(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	value.Providers = s.Models.ProviderDefinitions()
	value.ProviderPresets = providers.ProviderPresets()
	value.ProviderRevisions, err = s.providerEntryRevisions(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	value.OperationSpend, err = s.Store.OperationSpend(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	pair := s.Models.Current()
	value.Active.Text, value.Active.Speech = pair.Text.Info(), pair.Speech.Info()
	value.Active.Roles = map[domain.AIRole]providers.Info{}
	for _, role := range domain.TextRoles() {
		value.Active.Roles[role] = pair.TextProviderFor(role).Info()
	}
	value.Catalog.Text = s.Models.TextCatalog()
	value.Catalog.Providers = s.Models.TextProviders()
	pricing, err := s.Store.PricingSettings(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	value.PricingVersion = pricing.Version
	value.ProviderKeys, err = s.providerKeyStatuses(ctx)
	if err != nil {
		return modelSettingsResponse{}, err
	}
	rateFor := func(info *providers.Info) *usage.Rate {
		if info == nil || info.Mode != "generated" {
			return nil
		}
		return pricing.Rate(usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}, s.now())
	}
	for i := range value.Catalog.Text {
		value.Catalog.Text[i].Rate = rateFor(value.Catalog.Text[i].Info)
		value.Catalog.Text[i].RateKnown = value.Catalog.Text[i].Rate != nil
	}
	value.Catalog.Speech = []speechModelChoice{}
	for _, choice := range s.Models.SpeechCatalog() {
		choice.Rate = rateFor(choice.Info)
		choice.RateKnown = choice.Rate != nil
		compatibility := providers.CheckVoiceCompatibility(choice.Voices, choice.Provider != "none", channels)
		value.Catalog.Speech = append(value.Catalog.Speech, speechModelChoice{choice, compatibility})
	}
	return value, nil
}

func (s *Server) modelSettings(w http.ResponseWriter, r *http.Request) {
	if !s.modelSettingsAdmin(w, r) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.Models.RefreshCatalog(r.Context(), false)
	settings, _, err := s.Store.ModelSettings(r.Context())
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	value, err := s.modelSettingsValue(r.Context(), settings)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) modelSettingsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		apiError(w, http.StatusConflict, "settings_changed", "Production models changed in another window. Reload before saving.")
	case errors.Is(err, providers.ErrUnsupportedModel):
		apiError(w, http.StatusBadRequest, "unsupported_model", "Choose a valid model ID for a supported provider.")
	case errors.Is(err, domain.ErrInvalidModelInstructions):
		apiError(w, http.StatusBadRequest, "invalid_instructions", "Use a supported text role and at most 2000 characters of additional instructions per role.")
	case errors.Is(err, domain.ErrInvalidModelRetries):
		apiError(w, http.StatusBadRequest, "invalid_retries", "Use 1–10 attempts and a request timeout of 1–600 seconds, or leave an override blank to use the provider policy.")
	case errors.Is(err, domain.ErrInvalidModelEffort), errors.Is(err, providers.ErrUnsupportedEffort):
		apiError(w, http.StatusBadRequest, "unsupported_effort", err.Error())
	case errors.Is(err, providers.ErrUnsupportedCapabilities):
		apiError(w, http.StatusBadRequest, "unsupported_model", err.Error())
	case errors.Is(err, providers.ErrModelNotReady):
		apiError(w, http.StatusServiceUnavailable, "provider_not_ready", "This provider has no API key configured. Set its environment variable in .env or your server environment and restart before selecting this model.")
	case errors.Is(err, errPricingChanged):
		apiError(w, http.StatusConflict, "pricing_changed", "Prices changed in another window. Reload AI settings before saving.")
	case errors.Is(err, errInvalidPricing):
		apiError(w, http.StatusBadRequest, "invalid_pricing", "Enter input, output and cached-input prices between 0 and 10000 for each selected model, without duplicates.")
	case errors.Is(err, auth.ErrUnauthorized), errors.Is(err, auth.ErrAccountNotFound):
		apiError(w, http.StatusForbidden, "admin_required", "An active administrator account is required to configure production models.")
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusServiceUnavailable, "model_settings_unavailable", "Production model settings have not been initialized for this service.")
	default:
		s.fail(w, err)
	}
}

func voiceCompatibilityError(w http.ResponseWriter, compatibility providers.VoiceCompatibility) {
	body := map[string]any{"error": "voice_incompatible", "message": "This speech provider does not support all saved station voices. Acknowledge the affected stations before saving.", "voice_compatibility": compatibility}
	if observation, ok := w.(interface {
		diagnosticReference() string
		diagnosticCode(string)
	}); ok {
		observation.diagnosticCode("voice_incompatible")
		body["request_id"] = observation.diagnosticReference()
	}
	writeJSON(w, http.StatusConflict, body)
}

func (s *Server) updateModelSettings(w http.ResponseWriter, r *http.Request) {
	if !s.modelSettingsAdmin(w, r) {
		return
	}
	var body struct {
		Revision                int64                                      `json:"revision"`
		Text                    providers.ModelSelection                   `json:"text"`
		Speech                  providers.ModelSelection                   `json:"speech"`
		Roles                   map[domain.AIRole]domain.RoleModelSettings `json:"roles"`
		SpeechRetries           json.RawMessage                            `json:"speech_retries"`
		AllowIncompatibleVoices bool                                       `json:"allow_incompatible_voices"`
		PricingVersion          int                                        `json:"pricing_version"`
		Rates                   []usage.Rate                               `json:"rates"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	settings, state, err := s.Store.ModelSettings(r.Context())
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	if body.Revision < 1 || body.Revision != settings.Revision {
		s.modelSettingsError(w, store.ErrConflict)
		return
	}
	roles := state.Roles
	if body.Roles != nil {
		roles = body.Roles
	}
	roles, err = domain.NormalizeModelRoles(roles)
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	speechRetries := state.SpeechRetries
	if len(body.SpeechRetries) > 0 {
		speechRetries = nil
		decoder := json.NewDecoder(bytes.NewReader(body.SpeechRetries))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&speechRetries); err != nil {
			s.modelSettingsError(w, domain.ErrInvalidModelRetries)
			return
		}
	}
	speechRetries, err = domain.NormalizeRetryOverrides(speechRetries)
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	if err := s.Models.ValidateRoleEfforts(body.Text, roles); err != nil {
		s.modelSettingsError(w, err)
		return
	}
	pair, err := s.Models.PrepareRoleSettings(body.Text, body.Speech, roles, speechRetries)
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	compatibility := providers.CheckVoiceCompatibility(providers.Voices(pair.Speech), pair.Speech.Info().Mode == "generated", channels)
	if !compatibility.Compatible && !body.AllowIncompatibleVoices {
		voiceCompatibilityError(w, compatibility)
		return
	}
	state, err = state.WithSelections(body.Text, body.Speech, pair.Speech.Info())
	if err != nil {
		apiError(w, http.StatusConflict, "model_history_full", "The retained recording identity limit has been reached. Existing recording identities must be preserved before adding another.")
		return
	}
	state.Roles = roles
	state.SpeechRetries = speechRetries
	pricing, err := s.modelPricing(r.Context(), pair, body.PricingVersion, body.Rates)
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	actor := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	settings, state, err = s.Store.SaveModelSettingsAndPricing(r.Context(), body.Revision, state, actor, s.Auth == nil && localAdmin(r), s.now(), pricing)
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	// Keep already admitted jobs on their adapters. A no-op keeps the current
	// snapshot as well as the persisted revision and creates no work.
	if settings.Revision != s.Models.Current().Revision {
		s.Models.Publish(settings.Revision, pair, state.SpeechIdentities)
	}
	value, err := s.modelSettingsValue(r.Context(), settings)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
