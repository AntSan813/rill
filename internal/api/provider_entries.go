package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/credentials"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type providerEdit struct {
	Revision       int64                             `json:"revision"`
	BaseURL        string                            `json:"base_url,omitempty"`
	Name           *string                           `json:"name,omitempty"`
	APIType        *string                           `json:"api_type,omitempty"`
	Limits         *providers.ProviderLimits         `json:"limits,omitempty"`
	RequestOptions *providers.ProviderRequestOptions `json:"request_options,omitempty"`
}

func (s *Server) providerEntryRevisions(ctx context.Context) (map[string]int64, error) {
	values, err := s.Store.ProviderCredentialRevisions(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := s.Store.ProviderEntries(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range entries {
		values[row.ID] = row.Revision
	}
	return values, nil
}

func (s *Server) editProviderEntryLocked(w http.ResponseWriter, r *http.Request, body providerEdit, remove bool) {
	id := r.PathValue("provider")
	if !providers.ValidProviderID(id) {
		apiError(w, 400, "invalid_provider", "Use a short provider ID with lowercase letters, numbers and dashes.")
		return
	}
	revisions, err := s.providerEntryRevisions(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Revision < 0 || body.Revision != revisions[id] {
		apiError(w, 409, "provider_key_changed", "This provider changed in another window. Reload AI settings before saving.")
		return
	}
	saved, err := credentials.LoadProviders(r.Context(), s.Store)
	if err != nil {
		apiError(w, 503, "provider_configuration_unavailable", "Saved provider configuration could not be read.")
		return
	}
	var value providers.ProviderDefinition
	found := false
	for _, entry := range s.Models.ProviderDefinitions() {
		if entry.ID == id {
			value = entry
			found = true
			break
		}
	}
	credential := saved[id]
	if remove {
		if !found {
			apiError(w, 404, "provider_not_found", "This provider is no longer available.")
			return
		}
		if s.Models.ProviderInUse(id) {
			apiError(w, 409, "provider_in_use", "Choose another provider for the operations using this provider before removing it.")
			return
		}
		credential = providers.ProviderEntry{Removed: true}
	} else {
		if !found {
			value = providers.ProviderDefinition{ID: id, Limits: providers.DefaultProviderLimits()}
		}
		if body.Name != nil {
			value.Name = strings.TrimSpace(*body.Name)
		}
		if body.APIType != nil {
			value.APIType = *body.APIType
		}
		if body.BaseURL != "" {
			value.BaseURL = strings.TrimRight(strings.TrimSpace(body.BaseURL), "/")
		}
		if body.Limits != nil {
			value.Limits = *body.Limits
		}
		if body.RequestOptions != nil {
			value.RequestOptions = *body.RequestOptions
		}
		credential.Removed = false
		credential.Definition = &value
		if err := s.Models.ValidateProvider(value); err != nil {
			if errors.Is(err, providers.ErrUnsupportedModel) {
				apiError(w, 400, "incompatible_provider", "This API type cannot run an operation using this provider. Choose another provider for that operation before changing the API type.")
				return
			}
			apiError(w, 400, "invalid_provider", "Check the provider name, address and limits. The address must use public HTTPS.")
			return
		}
	}
	saved[id] = credential
	pair, err := s.Models.PrepareEntries(saved)
	if err != nil {
		s.providerEntryError(w, err)
		return
	}
	if !remove {
		before := modelInfos(s.Models.Current())
		changed := []providers.Info{}
		for i, info := range modelInfos(pair) {
			if info.Name == id && info.Namespace != before[i].Namespace {
				changed = append(changed, info)
			}
		}
		if len(changed) > 0 {
			prices, err := s.Store.PricingSettings(r.Context())
			if err != nil {
				s.fail(w, err)
				return
			}
			if err := requireModelRates(prices, changed, s.now()); err != nil {
				apiError(w, 409, "model_unpriced", "Enter prices for every operation using this provider at its new address before changing it. Choose another provider first, save this address, then select its models with prices.")
				return
			}
		}
	}
	settings, state, err := s.Store.ModelSettings(r.Context())
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	if _, err := state.WithSelections(state.Text, state.Speech, pair.Speech.Info()); err != nil {
		s.providerEntryError(w, err)
		return
	}
	// Deployment status is derived from the process environment, never persisted.
	value.Revision = 0
	value.Ready = false
	value.KeySource = ""
	value.KeyEnv = ""
	value.Namespace = ""
	raw, err := json.Marshal(value)
	if err != nil {
		s.fail(w, err)
		return
	}
	actor := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	row, err := s.Store.SaveProviderEntry(r.Context(), id, body.Revision, raw, remove, actor, s.Auth == nil && localAdmin(r), s.now(), store.ProviderEntryIdentity{Revision: settings.Revision, Identity: pair.Speech.Info()})
	if err != nil {
		if err == store.ErrConflict {
			apiError(w, 409, "provider_key_changed", "This provider changed in another window. Reload AI settings before saving.")
		} else {
			s.modelSettingsError(w, err)
		}
		return
	}
	if !remove {
		value.Revision = row.Revision
		credential.Definition = &value
	}
	credential.Revision = row.Revision
	saved[id] = credential
	if err := s.Models.SetEntries(saved); err != nil {
		s.modelSettingsError(w, err)
		return
	}
	s.Models.Publish(row.ModelSettings.Revision, s.Models.Current(), row.ModelState.SpeechIdentities)
	s.writeModelSettings(w, r)
}

func (s *Server) providerEntryError(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrModelHistoryFull) {
		apiError(w, 409, "model_history_full", "This server has reached its limit of historical voice configurations. Keep the current address for this voice provider.")
		return
	}
	s.modelSettingsError(w, err)
}
