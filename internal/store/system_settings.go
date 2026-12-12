package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

// System settings are limited to the two delivered typed policies. Their
// validation and interpretation remain with the model and advertising callers.
const (
	ProductionModelsSetting = "production_models"
	AdvertisingSetting      = "advertising"
)

type SystemSetting struct {
	Revision  int64           `json:"revision"`
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type SystemSettingsRevision struct {
	Target   string          `json:"target"`
	Revision int64           `json:"revision"`
	Data     json.RawMessage `json:"data"`
	ActorID  string          `json:"actor_id"`
	Action   string          `json:"action"`
	At       time.Time       `json:"at"`
	Result   string          `json:"result"`
}

func validSystemSetting(key string, data json.RawMessage) bool {
	return (key == ProductionModelsSetting || key == AdvertisingSetting) && len(data) > 0 && len(data) <= 65536 && json.Valid(data)
}

func (s *Store) ensureSystemSettingsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS system_settings(
key TEXT PRIMARY KEY CHECK(key IN ('production_models','advertising')),
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS system_settings_revisions(
key TEXT NOT NULL REFERENCES system_settings(key), revision INTEGER NOT NULL CHECK(revision>=2),
data TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,
PRIMARY KEY(key,revision));`)
	return err
}

// SeedSystemSettings is called only at startup. An existing policy wins over
// process defaults on every reopen, and seeding is not an administrator edit.
func (s *Store) SeedSystemSettings(ctx context.Context, key string, data json.RawMessage, at time.Time) error {
	if !validSystemSetting(key, data) || at.IsZero() {
		return auth.ErrInvalidInput
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO system_settings(key,revision,data,updated_at) VALUES(?,1,?,?) ON CONFLICT(key) DO NOTHING", key, string(data), at.UTC().Format(sqlTimeLayout))
	return err
}

func systemSetting(ctx context.Context, q querier, key string) (SystemSetting, error) {
	var value SystemSetting
	var data []byte
	var updated string
	err := q.QueryRowContext(ctx, "SELECT revision,data,updated_at FROM system_settings WHERE key=?", key).Scan(&value.Revision, &data, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err == nil {
		value.Data = append(json.RawMessage(nil), data...)
		value.UpdatedAt, err = time.Parse(sqlTimeLayout, updated)
	}
	return value, err
}

func (s *Store) SystemSetting(ctx context.Context, key string) (SystemSetting, error) {
	if key != ProductionModelsSetting && key != AdvertisingSetting {
		return SystemSetting{}, auth.ErrInvalidInput
	}
	return systemSetting(ctx, s.db, key)
}

// SaveSystemSettings rechecks invited administrator authority and stale edits
// within the same immediate transaction as the accepted immutable snapshot.
// Trusted local authority is explicit and cannot exempt a supplied account.
func (s *Store) SaveSystemSettings(ctx context.Context, key string, expected int64, data json.RawMessage, actorAccountID string, trustedLocal bool, at time.Time) (SystemSetting, error) {
	if !validSystemSetting(key, data) || at.IsZero() {
		return SystemSetting{}, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SystemSetting{}, err
	}
	defer tx.Rollback()
	actor := actorAccountID
	if actor != "" {
		if err := checkAccountAdmin(ctx, tx, actor); err != nil {
			return SystemSetting{}, err
		}
	} else if actor == "" && trustedLocal {
		actor = "local-admin"
	} else if actor == "" {
		return SystemSetting{}, auth.ErrUnauthorized
	}
	value, err := saveSystemSettings(ctx, tx, key, expected, data, actor, "update", at)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

// saveSystemSettings receives authority only from the enclosing typed entrypoint.
// The public save requires an administrator; runtime identity reconciliation
// records a distinct startup actor without accepting caller-supplied authority.
func saveSystemSettings(ctx context.Context, tx *sql.Tx, key string, expected int64, data json.RawMessage, actor, action string, at time.Time) (SystemSetting, error) {
	current, err := systemSetting(ctx, tx, key)
	if err != nil {
		return SystemSetting{}, err
	}
	if expected < 1 || current.Revision != expected {
		return current, ErrConflict
	}
	if string(current.Data) == string(data) {
		return current, nil
	}
	next := SystemSetting{Revision: expected + 1, Data: append(json.RawMessage(nil), data...), UpdatedAt: at.UTC()}
	result, err := tx.ExecContext(ctx, "UPDATE system_settings SET revision=?,data=?,updated_at=? WHERE key=? AND revision=?", next.Revision, string(next.Data), next.UpdatedAt.Format(sqlTimeLayout), key, expected)
	if err != nil {
		return SystemSetting{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return SystemSetting{}, err
	}
	if count != 1 {
		return current, ErrConflict
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO system_settings_revisions(key,revision,data,actor_id,action,at,result) VALUES(?,?,?,?,?,?,?)", key, next.Revision, string(next.Data), actor, action, next.UpdatedAt.Format(sqlTimeLayout), "success")
	if err != nil {
		return SystemSetting{}, err
	}
	return next, nil
}

func (s *Store) SystemSettingsRevisions(ctx context.Context, key string, limit int) ([]SystemSettingsRevision, error) {
	if key != ProductionModelsSetting && key != AdvertisingSetting || limit < 1 || limit > 50 {
		return nil, auth.ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, "SELECT key,revision,data,actor_id,action,at,result FROM system_settings_revisions WHERE key=? ORDER BY revision DESC LIMIT ?", key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []SystemSettingsRevision{}
	for rows.Next() {
		var value SystemSettingsRevision
		var data []byte
		var at string
		if err = rows.Scan(&value.Target, &value.Revision, &data, &value.ActorID, &value.Action, &at, &value.Result); err != nil {
			return nil, err
		}
		value.Data = append(json.RawMessage(nil), data...)
		value.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
