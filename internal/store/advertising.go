package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
)

func (s *Store) ensureAdvertisingSettings(ctx context.Context) error {
	data, err := json.Marshal(advertising.DefaultPolicy())
	if err != nil {
		return err
	}
	return s.SeedSystemSettings(ctx, AdvertisingSetting, data, time.Now().UTC())
}

func advertisingSettings(record SystemSetting) (advertising.Settings, error) {
	value := advertising.Settings{Revision: record.Revision, UpdatedAt: record.UpdatedAt}
	if err := json.Unmarshal(record.Data, &value.Policy); err != nil {
		return value, err
	}
	return value, advertising.Validate(value.Policy)
}

func (s *Store) AdvertisingSettings(ctx context.Context) (advertising.Settings, error) {
	record, err := s.SystemSetting(ctx, AdvertisingSetting)
	if err != nil {
		return advertising.Settings{}, err
	}
	return advertisingSettings(record)
}

func (s *Store) SaveAdvertisingSettings(ctx context.Context, value advertising.Policy, expected int64, actorAccountID string, trustedLocal bool, at time.Time) (advertising.Settings, error) {
	if err := advertising.Validate(value); err != nil {
		return advertising.Settings{}, err
	}
	value.HouseCreativeID = nil
	data, err := json.Marshal(value)
	if err != nil {
		return advertising.Settings{}, err
	}
	record, err := s.SaveSystemSettings(ctx, AdvertisingSetting, expected, data, actorAccountID, trustedLocal, at)
	if err != nil {
		return advertising.Settings{}, err
	}
	return advertisingSettings(record)
}

type AdvertisingRevision struct {
	Target   string               `json:"target"`
	Revision int64                `json:"revision"`
	ActorID  string               `json:"actor_id"`
	Action   string               `json:"action"`
	At       time.Time            `json:"at"`
	Result   string               `json:"result"`
	Settings advertising.Settings `json:"settings"`
}

func (s *Store) AdvertisingRevisions(ctx context.Context) ([]AdvertisingRevision, error) {
	records, err := s.SystemSettingsRevisions(ctx, AdvertisingSetting, 50)
	if err != nil {
		return nil, err
	}
	values := []AdvertisingRevision{}
	for _, record := range records {
		settings, err := advertisingSettings(SystemSetting{Revision: record.Revision, Data: record.Data, UpdatedAt: record.At})
		if err != nil {
			return nil, err
		}
		values = append(values, AdvertisingRevision{Target: record.Target, Revision: record.Revision, ActorID: record.ActorID, Action: record.Action, At: record.At, Result: record.Result, Settings: settings})
	}
	return values, nil
}

// ListenerAdvertisingPolicy reads the persisted plan/grant and settings from
// one snapshot. Administrative role has no ad-free or cohort exemption.
func (s *Store) ListenerAdvertisingPolicy(ctx context.Context, accountID string, at time.Time) (advertising.ListenerPolicy, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return advertising.ListenerPolicy{}, err
	}
	defer tx.Rollback()
	account, err := accountRecord(ctx, tx, accountID)
	if err != nil {
		return advertising.ListenerPolicy{}, err
	}
	if !account.Active {
		return advertising.ListenerPolicy{}, auth.ErrUnauthorized
	}
	access, err := accountAccess(ctx, tx, accountID, at)
	if err != nil {
		return advertising.ListenerPolicy{}, err
	}
	record, err := systemSetting(ctx, tx, AdvertisingSetting)
	if err != nil {
		return advertising.ListenerPolicy{}, err
	}
	settings, err := advertisingSettings(record)
	if err != nil {
		return advertising.ListenerPolicy{}, err
	}
	return advertising.Resolve(settings, access.EffectiveTier)
}
