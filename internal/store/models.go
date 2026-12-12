package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func modelSetting(value SystemSetting) (domain.ModelSettings, domain.ModelState, error) {
	var state domain.ModelState
	if err := json.Unmarshal(value.Data, &state); err != nil {
		return domain.ModelSettings{}, state, err
	}
	roles, err := domain.NormalizeModelRoles(state.Roles)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	state.Roles = roles
	state.SpeechRetries, err = domain.NormalizeRetryOverrides(state.SpeechRetries)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	settings := domain.ModelSettings{Revision: value.Revision, Text: state.Text, Speech: state.Speech, Roles: roles, SpeechRetries: state.SpeechRetries, UpdatedAt: value.UpdatedAt}
	return settings, state, nil
}

// InitializeModelSettings seeds resolved configuration once, then restores saves.
func (s *Store) InitializeModelSettings(ctx context.Context, text, speech domain.ProviderInfo, at time.Time) (domain.ModelSettings, domain.ModelState, error) {
	raw, err := json.Marshal(domain.InitialModelState(text, speech))
	if err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	if err := s.SeedSystemSettings(ctx, ProductionModelsSetting, raw, at); err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	return s.ModelSettings(ctx)
}

func (s *Store) ModelSettings(ctx context.Context) (domain.ModelSettings, domain.ModelState, error) {
	value, err := s.SystemSetting(ctx, ProductionModelsSetting)
	if err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	return modelSetting(value)
}

func (s *Store) SaveModelSettings(ctx context.Context, expected int64, state domain.ModelState, actor string, trustedLocal bool, at time.Time) (domain.ModelSettings, domain.ModelState, error) {
	return s.SaveModelSettingsAndPricing(ctx, expected, state, actor, trustedLocal, at, nil)
}

// SaveModelSettingsAndPricing commits endpoint rates with the selections that
// require them, so an authority/version failure cannot leave a partial edit.
func (s *Store) SaveModelSettingsAndPricing(ctx context.Context, expected int64, state domain.ModelState, actor string, trustedLocal bool, at time.Time, pricing *usage.PricingSettings) (domain.ModelSettings, domain.ModelState, error) {
	roles, err := domain.NormalizeModelRoles(state.Roles)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	state.Roles = roles
	state.SpeechRetries, err = domain.NormalizeRetryOverrides(state.SpeechRetries)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	if at.IsZero() || !validSystemSetting(ProductionModelsSetting, raw) {
		return domain.ModelSettings{}, state, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	defer tx.Rollback()
	if actor != "" {
		if err := checkAccountAdmin(ctx, tx, actor); err != nil {
			return domain.ModelSettings{}, state, err
		}
	} else if trustedLocal {
		actor = "local-admin"
	} else {
		return domain.ModelSettings{}, state, auth.ErrUnauthorized
	}
	updated, err := saveSystemSettings(ctx, tx, ProductionModelsSetting, expected, raw, actor, "update", at)
	if err != nil {
		return domain.ModelSettings{}, state, err
	}
	if pricing != nil {
		if _, err := savePricing(ctx, tx, *pricing, pricing.Version); err != nil {
			return domain.ModelSettings{}, state, err
		}
	}
	settings, state, err := modelSetting(updated)
	if err != nil {
		return settings, state, err
	}
	return settings, state, tx.Commit()
}

// ReconcileModelIdentity records an adapter identity produced by startup after
// restoring the saved selections under current server endpoint configuration.
// It cannot change the selections or scheduling baseline, and it never evicts
// identities used by historical recordings. The administrator API has no path
// to this startup authority.
func (s *Store) ReconcileModelIdentity(ctx context.Context, expected int64, identity domain.ProviderInfo, at time.Time) (domain.ModelSettings, domain.ModelState, error) {
	if expected < 1 || at.IsZero() {
		return domain.ModelSettings{}, domain.ModelState{}, auth.ErrInvalidInput
	}
	if err := domain.ValidateSpeechIdentity(identity); err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	defer tx.Rollback()
	record, err := systemSetting(ctx, tx, ProductionModelsSetting)
	if err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	settings, state, err := modelSetting(record)
	if err != nil {
		return settings, state, err
	}
	if record.Revision != expected {
		return settings, state, ErrConflict
	}
	if domain.ModelSelectionFromInfo(identity) != state.Speech {
		return settings, state, domain.ErrUnsupportedModel
	}
	for _, existing := range state.SpeechIdentities {
		if existing == identity {
			return settings, state, nil
		}
	}
	state, err = state.WithSelections(state.Text, state.Speech, identity)
	if err != nil {
		return settings, state, err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return settings, state, err
	}
	updated, err := saveSystemSettings(ctx, tx, ProductionModelsSetting, expected, data, "system-startup", "runtime-identity", at)
	if err != nil {
		return settings, state, err
	}
	settings, state, err = modelSetting(updated)
	if err != nil {
		return settings, state, err
	}
	return settings, state, tx.Commit()
}
