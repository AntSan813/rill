package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// BriefRevision is an immutable saved brief. Revision is independent of the
// channel settings version, so an older binary's settings saves cannot erase it.
type BriefRevision struct {
	StationID       string               `json:"station_id"`
	Revision        int                  `json:"revision"`
	SettingsVersion int                  `json:"settings_version"`
	SavedAt         time.Time            `json:"saved_at"`
	SavedBy         string               `json:"saved_by"`
	Origin          string               `json:"origin"`
	ProducerBrief   domain.ProducerBrief `json:"producer_brief"`
}

func (s *Store) ensureBriefRevisionsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS station_brief_revisions(
station_id TEXT NOT NULL REFERENCES channels(id), revision INTEGER NOT NULL,
settings_version INTEGER NOT NULL, saved_at TEXT NOT NULL, saved_by TEXT NOT NULL,
origin TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,revision));`)
	return err
}

const channelBriefSelect = `SELECT c.data,b.revision,b.data FROM channels c
LEFT JOIN station_brief_revisions b ON b.station_id=c.id AND b.revision=(
SELECT max(revision) FROM station_brief_revisions WHERE station_id=c.id)`

func scanChannelWithBrief(row interface{ Scan(...any) error }) (domain.Channel, error) {
	var value domain.Channel
	var raw []byte
	var revision sql.NullInt64
	var brief sql.NullString
	if err := row.Scan(&raw, &revision, &brief); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return value, err
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, err
	}
	if brief.Valid {
		value.ProducerBrief = &domain.ProducerBrief{}
		if err := json.Unmarshal([]byte(brief.String), value.ProducerBrief); err != nil {
			return value, err
		}
		value.ProducerBriefRevision = int(revision.Int64)
	}
	return stationDefaults(value), nil
}

func channelWithBrief(ctx context.Context, q querier, id string) (domain.Channel, error) {
	return scanChannelWithBrief(q.QueryRowContext(ctx, channelBriefSelect+" WHERE c.id=?", id))
}

func channelsWithBrief(ctx context.Context, q querier, query string, args ...any) ([]domain.Channel, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.Channel{}
	for rows.Next() {
		value, err := scanChannelWithBrief(rows)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// SaveChannelWithBriefRevision shares all settings-save guards and commits the
// channel settings and one append-only brief revision together. Both expected
// versions must match; sibling settings saves do not consume brief revisions.
func (s *Store) SaveChannelWithBriefRevision(ctx context.Context, value domain.Channel, expectedSettings, expectedBrief int, revision BriefRevision) (domain.Channel, error) {
	if value.ProducerBrief == nil {
		return domain.Channel{}, &domain.BriefValidationError{Field: "producer_brief", Message: "Supply a producer brief."}
	}
	if err := value.ProducerBrief.Validate(); err != nil {
		return domain.Channel{}, err
	}
	if revision.Origin != "owner" && revision.Origin != "assistant" && revision.Origin != "template" {
		return domain.Channel{}, fmt.Errorf("invalid producer brief origin")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Channel{}, err
	}
	defer tx.Rollback()
	current, err := channelWithBrief(ctx, tx, value.ID)
	if err != nil {
		return domain.Channel{}, err
	}
	if expectedSettings < 1 || current.SettingsVersion != expectedSettings || expectedBrief < 0 || current.ProducerBriefRevision != expectedBrief {
		return domain.Channel{}, ErrConflict
	}
	brief := domain.NextProducerBrief(current, *value.ProducerBrief)
	value, err = saveChannelTx(ctx, tx, value, expectedSettings)
	if err != nil {
		return domain.Channel{}, err
	}
	raw, err := json.Marshal(brief)
	if err != nil {
		return domain.Channel{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO station_brief_revisions(station_id,revision,settings_version,saved_at,saved_by,origin,data) VALUES(?,?,?,?,?,?,?)`, value.ID, expectedBrief+1, value.SettingsVersion, revision.SavedAt.UTC().Format(sqlTimeLayout), revision.SavedBy, revision.Origin, string(raw))
	if err != nil {
		return domain.Channel{}, err
	}
	value.ProducerBrief, value.ProducerBriefRevision = &brief, expectedBrief+1
	return value, tx.Commit()
}

// BriefRevisions returns newest first and never prunes the append-only history.
func (s *Store) BriefRevisions(ctx context.Context, station string, limit int) ([]BriefRevision, error) {
	if limit <= 0 || limit > domain.BriefRevisionsListed {
		limit = domain.BriefRevisionsListed
	}
	rows, err := s.db.QueryContext(ctx, `SELECT revision,settings_version,saved_at,saved_by,origin,data FROM station_brief_revisions WHERE station_id=? ORDER BY revision DESC LIMIT ?`, station, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []BriefRevision{}
	for rows.Next() {
		value := BriefRevision{StationID: station}
		var stamp, raw string
		if err := rows.Scan(&value.Revision, &value.SettingsVersion, &stamp, &value.SavedBy, &value.Origin, &raw); err != nil {
			return nil, err
		}
		value.SavedAt, err = time.Parse(sqlTimeLayout, stamp)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &value.ProducerBrief); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
