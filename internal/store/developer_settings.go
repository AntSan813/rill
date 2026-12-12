package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

type DeveloperSettingsRevision struct {
	domain.DeveloperSettings
	ActorID string `json:"actor_id"`
	Action  string `json:"action"`
	Result  string `json:"result"`
}

func (s *Store) ensureDeveloperSettingsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS developer_settings(
id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL CHECK(revision>=2), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS developer_settings_revisions(
revision INTEGER PRIMARY KEY CHECK(revision>=2), data TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, result TEXT NOT NULL);`)
	return err
}

func developerSettings(ctx context.Context, q querier) (domain.DeveloperSettings, error) {
	var data []byte
	err := q.QueryRowContext(ctx, "SELECT data FROM developer_settings WHERE id=1").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		// A virtual default leaves startup and reads free of policy writes.
		return domain.DefaultDeveloperSettings(), nil
	}
	// Evolve the existing JSON policy without rewriting older rows at startup.
	value := domain.DefaultDeveloperSettings()
	if err == nil {
		err = json.Unmarshal(data, &value)
	}
	if err != nil {
		return value, err
	}
	var fields struct {
		SegmentRatings *bool `json:"segment_ratings"`
	}
	if err = json.Unmarshal(data, &fields); err != nil {
		return value, err
	}
	if fields.SegmentRatings == nil {
		// An older binary's typed writer omits fields it does not know. The
		// immutable revision journal retains the last explicit switch value,
		// so an unrelated save during overlap or rollback cannot reset it.
		err = q.QueryRowContext(ctx, `SELECT json_extract(data,'$.segment_ratings')
FROM developer_settings_revisions WHERE revision<=? AND json_type(data,'$.segment_ratings') IN ('true','false')
ORDER BY revision DESC LIMIT 1`, value.Revision).Scan(&value.SegmentRatings)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
	}
	return value, err
}

func (s *Store) DeveloperSettings(ctx context.Context) (domain.DeveloperSettings, error) {
	return developerSettings(ctx, s.db)
}

func (s *Store) SaveDeveloperSettings(ctx context.Context, patch domain.DeveloperSettingsPatch, actorAccountID string, trustedLocal bool, at time.Time) (domain.DeveloperSettings, error) {
	if at.IsZero() {
		return domain.DeveloperSettings{}, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.DeveloperSettings{}, err
	}
	defer tx.Rollback()
	actor := actorAccountID
	if actor != "" {
		if err := checkAccountAdmin(ctx, tx, actor); err != nil {
			return domain.DeveloperSettings{}, err
		}
	} else if trustedLocal {
		actor = "local-admin"
	} else {
		return domain.DeveloperSettings{}, auth.ErrUnauthorized
	}
	current, err := developerSettings(ctx, tx)
	if err != nil {
		return current, err
	}
	if patch.Revision < 1 || patch.Revision != current.Revision {
		return current, ErrConflict
	}
	next := patch.Apply(current)
	if !next.Valid() {
		return current, auth.ErrInvalidInput
	}
	if next == current {
		return current, nil
	}
	next.Revision++
	next.UpdatedAt = at.UTC()
	data, err := json.Marshal(next)
	if err != nil {
		return current, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO developer_settings(id,revision,data) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,data=excluded.data", next.Revision, string(data))
	if err != nil {
		return current, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO developer_settings_revisions(revision,data,actor_id,action,result) VALUES(?,?,?,?,?)", next.Revision, string(data), actor, "update", "success")
	if err != nil {
		return current, err
	}
	return next, tx.Commit()
}

func (s *Store) DeveloperSettingsRevisions(ctx context.Context) ([]DeveloperSettingsRevision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT current.data,current.actor_id,current.action,current.result,
COALESCE((SELECT json_extract(prior.data,'$.segment_ratings') FROM developer_settings_revisions prior
WHERE prior.revision<=current.revision AND json_type(prior.data,'$.segment_ratings') IN ('true','false')
ORDER BY prior.revision DESC LIMIT 1),0)
FROM developer_settings_revisions current ORDER BY current.revision DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []DeveloperSettingsRevision{}
	for rows.Next() {
		var value DeveloperSettingsRevision
		var data []byte
		var segmentRatings bool
		if err := rows.Scan(&data, &value.ActorID, &value.Action, &value.Result, &segmentRatings); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &value.DeveloperSettings); err != nil {
			return nil, err
		}
		value.SegmentRatings = segmentRatings
		values = append(values, value)
	}
	return values, rows.Err()
}
