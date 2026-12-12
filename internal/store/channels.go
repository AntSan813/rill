package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
)

var ErrConflict = errors.New("station settings changed")

// EnsureChannel seeds a new station; saved settings take precedence on restart.
func (s *Store) EnsureChannel(ctx context.Context, seed domain.Channel) (domain.Channel, error) {
	seed.SettingsVersion = 1
	seed = stationDefaults(seed)
	raw, err := json.Marshal(seed)
	if err != nil {
		return domain.Channel{}, err
	}
	if _, err = s.db.ExecContext(ctx, "INSERT INTO channels(id,version,data) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", seed.ID, seed.SettingsVersion, string(raw)); err != nil {
		return domain.Channel{}, err
	}
	return s.Channel(ctx, seed.ID)
}

func (s *Store) Channel(ctx context.Context, id string) (domain.Channel, error) {
	return channelWithBrief(ctx, s.db, id)
}

func stationDefaults(value domain.Channel) domain.Channel {
	// Retired or unknown stored styles resolve as unchosen without rewriting rows.
	if value.PlayerStyle != nil && !domain.ValidPlayerStyle(*value.PlayerStyle) {
		value.PlayerStyle = nil
	}
	if value.PublicationMode == "" {
		value.PublicationMode = domain.PublicationAutomatic
	}
	if value.SourceMode == "" {
		value.SourceMode = domain.SourcesCatalog
	}
	if value.SourceMode == domain.SourcesOriginalOnly {
		value.SourceIDs, value.TopicIDs, value.Labels = []string{}, []string{}, []string{}
		value.PublicationMode = domain.PublicationManual
	}
	if value.OwnerID == "" {
		value.OwnerID = "system"
	}
	if value.Visibility == "" {
		value.Visibility = "public"
	}
	return value
}

func (s *Store) Channels(ctx context.Context) ([]domain.Channel, error) {
	values, err := channelsWithBrief(ctx, s.db, channelBriefSelect+" ORDER BY lower(json_extract(c.data,'$.name')),c.id")
	active := []domain.Channel{}
	for _, value := range values {
		if value.DeletedAt == nil {
			active = append(active, value)
		}
	}
	return active, err
}

// CreateChannel persists the settings and catalog links together. It performs
// no evidence acquisition, production or speech work.
func (s *Store) CreateChannel(ctx context.Context, value domain.Channel) (domain.Channel, error) {
	value.SettingsVersion = 1
	value = stationDefaults(value)
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO channels(id,version,data) VALUES(?,?,?)", value.ID, value.SettingsVersion, raw); err != nil {
		return value, err
	}
	if err = pinNewStationLimit(ctx, tx, value.ID); err != nil {
		return value, err
	}
	for _, id := range value.TopicIDs {
		if _, err = tx.ExecContext(ctx, "INSERT INTO channel_topics(channel_id,topic_id) VALUES(?,?)", value.ID, id); err != nil {
			return value, err
		}
	}
	return value, tx.Commit()
}

func (s *Store) SaveChannel(ctx context.Context, value domain.Channel, expected int) (domain.Channel, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Channel{}, err
	}
	defer tx.Rollback()
	if _, err = saveChannelTx(ctx, tx, value, expected); err != nil {
		return domain.Channel{}, err
	}
	// A sibling save cannot replace the side-table brief, even if its caller
	// supplied an outdated in-memory projection.
	value, err = channelWithBrief(ctx, tx, value.ID)
	if err != nil {
		return domain.Channel{}, err
	}
	return value, tx.Commit()
}

func saveChannelTx(ctx context.Context, tx *sql.Tx, value domain.Channel, expected int) (domain.Channel, error) {
	value = stationDefaults(value)
	value.SettingsVersion = expected + 1
	raw, err := json.Marshal(value)
	if err != nil {
		return domain.Channel{}, err
	}
	if err = guardStationSuggestionSave(ctx, tx, value, expected); err != nil {
		return domain.Channel{}, err
	}
	if err = guardAgentChannelSave(ctx, tx, value); err != nil {
		return domain.Channel{}, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE channels SET version=?,data=? WHERE id=? AND version=?", value.SettingsVersion, string(raw), value.ID, expected)
	if err != nil {
		return domain.Channel{}, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return domain.Channel{}, err
	}
	if changed != 1 {
		return domain.Channel{}, ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM channel_topics WHERE channel_id=?", value.ID); err != nil {
		return value, err
	}
	for _, id := range value.TopicIDs {
		if _, err = tx.ExecContext(ctx, "INSERT INTO channel_topics(channel_id,topic_id) VALUES(?,?)", value.ID, id); err != nil {
			return value, err
		}
	}
	return value, nil
}
