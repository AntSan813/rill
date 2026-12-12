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

// ReadinessRevision is independent of channels.data and its settings version.
// Older binaries can save station settings without erasing readiness or changing
// recording identity when a readiness revision is saved.
type ReadinessRevision struct {
	StationID       string                   `json:"station_id"`
	Revision        int                      `json:"revision"`
	SettingsVersion int                      `json:"settings_version"`
	SavedAt         time.Time                `json:"saved_at,omitempty"`
	SavedBy         string                   `json:"saved_by,omitempty"`
	Origin          string                   `json:"origin,omitempty"`
	Readiness       domain.ReadinessSettings `json:"readiness"`
}

func (s *Store) ensureReadinessRevisionsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS station_readiness_revisions(
station_id TEXT NOT NULL REFERENCES channels(id), revision INTEGER NOT NULL,
settings_version INTEGER NOT NULL, saved_at TEXT NOT NULL, saved_by TEXT NOT NULL,
origin TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,revision));`)
	return err
}

func stationReadiness(ctx context.Context, q querier, station string) (ReadinessRevision, error) {
	value := ReadinessRevision{StationID: station, Readiness: domain.DefaultReadinessSettings()}
	var revision, settings sql.NullInt64
	var savedAt, savedBy, origin, raw sql.NullString
	err := q.QueryRowContext(ctx, `SELECT c.version,r.revision,r.settings_version,r.saved_at,r.saved_by,r.origin,r.data
FROM channels c LEFT JOIN station_readiness_revisions r ON r.station_id=c.id AND r.revision=(
SELECT max(revision) FROM station_readiness_revisions WHERE station_id=c.id) WHERE c.id=?`, station).
		Scan(&value.SettingsVersion, &revision, &settings, &savedAt, &savedBy, &origin, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if raw.Valid {
		value.Revision, value.SettingsVersion = int(revision.Int64), int(settings.Int64)
		value.SavedBy, value.Origin = savedBy.String, origin.String
		value.SavedAt, err = time.Parse(time.RFC3339Nano, savedAt.String)
		if err != nil {
			return value, err
		}
		err = json.Unmarshal([]byte(raw.String), &value.Readiness)
	}
	return value, err
}

// StationReadiness derives the default at revision zero without writing a row.
func (s *Store) StationReadiness(ctx context.Context, station string) (ReadinessRevision, error) {
	return stationReadiness(ctx, s.db, station)
}

// SaveReadinessRevision appends one immutable snapshot under an independent
// optimistic revision. It never saves the channel or wakes preparation.
func (s *Store) SaveReadinessRevision(ctx context.Context, station string, expected int, settings domain.ReadinessSettings, revision ReadinessRevision) (ReadinessRevision, error) {
	if err := settings.Validate(); err != nil {
		return ReadinessRevision{}, err
	}
	if revision.Origin != "owner" && revision.Origin != "assistant" && revision.Origin != "template" {
		return ReadinessRevision{}, fmt.Errorf("invalid readiness origin")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReadinessRevision{}, err
	}
	defer tx.Rollback()
	current, err := stationReadiness(ctx, tx, station)
	if err != nil {
		return ReadinessRevision{}, err
	}
	if expected < 0 || current.Revision != expected {
		return ReadinessRevision{}, ErrConflict
	}
	// Record the live settings version for audit, without consuming a version.
	if err := tx.QueryRowContext(ctx, "SELECT version FROM channels WHERE id=?", station).Scan(&revision.SettingsVersion); err != nil {
		return ReadinessRevision{}, err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return ReadinessRevision{}, err
	}
	revision.StationID, revision.Revision = station, expected+1
	revision.SavedAt = revision.SavedAt.UTC()
	// Decode the persisted value so the returned snapshot owns its pointers.
	revision.Readiness = domain.ReadinessSettings{}
	if err := json.Unmarshal(raw, &revision.Readiness); err != nil {
		return ReadinessRevision{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO station_readiness_revisions(station_id,revision,settings_version,saved_at,saved_by,origin,data) VALUES(?,?,?,?,?,?,?)`, station, revision.Revision, revision.SettingsVersion, revision.SavedAt.Format(sqlTimeLayout), revision.SavedBy, revision.Origin, string(raw))
	if err != nil {
		return ReadinessRevision{}, err
	}
	return revision, tx.Commit()
}

// ReadinessSessions returns audible history for stage and tune-in projections.
// No listener identities are exposed by the readiness API. Date conversion is
// query-only, retaining support for legacy RFC3339 timestamps without DDL functions.
func (s *Store) ReadinessSessions(ctx context.Context, station string, now time.Time) ([]domain.ReadinessSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT listener_id,started_at,updated_at,listened_ms,ended FROM listener_sessions
WHERE station_id=? AND listened_ms>0 AND julianday(updated_at)>=julianday(?) AND julianday(updated_at)<=julianday(?)
ORDER BY julianday(updated_at) DESC,listener_id,session_id`, station, now.Add(-domain.AlwaysReadyStop).UTC().Format(sqlTimeLayout), now.UTC().Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.ReadinessSession{}
	for rows.Next() {
		var value domain.ReadinessSession
		var started, updated string
		if err := rows.Scan(&value.ListenerID, &started, &updated, &value.ListenedMS, &value.Ended); err != nil {
			return nil, err
		}
		value.StartedAt, err = time.Parse(time.RFC3339Nano, started)
		if err != nil {
			return nil, err
		}
		value.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
