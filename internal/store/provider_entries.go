package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

type ProviderEntry struct {
	ID            string               `json:"id"`
	Revision      int64                `json:"revision"`
	Definition    json.RawMessage      `json:"definition"`
	Removed       bool                 `json:"removed"`
	UpdatedAt     time.Time            `json:"updated_at"`
	ModelSettings domain.ModelSettings `json:"-"`
	ModelState    domain.ModelState    `json:"-"`
}

type ProviderEntryIdentity struct {
	Revision int64
	Identity domain.ProviderInfo
}

func (s *Store) ensureProviderEntriesSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS provider_entries(
id TEXT PRIMARY KEY, revision INTEGER NOT NULL CHECK(revision>=1), definition_json TEXT NOT NULL,
ciphertext BLOB, removed INTEGER NOT NULL CHECK(removed IN (0,1)), updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS provider_entry_revisions(
id TEXT NOT NULL REFERENCES provider_entries(id), revision INTEGER NOT NULL CHECK(revision>=1),
definition_json TEXT NOT NULL, ciphertext BLOB, removed INTEGER NOT NULL CHECK(removed IN (0,1)),
actor_id TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY(id,revision));`)
	return err
}
func (s *Store) ProviderEntries(ctx context.Context) ([]ProviderEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,revision,definition_json,removed,updated_at FROM provider_entries ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ProviderEntry{}
	for rows.Next() {
		var value ProviderEntry
		var updated string
		var definition []byte
		if err := rows.Scan(&value.ID, &value.Revision, &definition, &value.Removed, &updated); err != nil {
			return nil, err
		}
		value.Definition = definition
		value.UpdatedAt, err = time.Parse(sqlTimeLayout, updated)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

// New entry rows supersede legacy credentials only on an explicit admin save.
// Retired ciphertext is carried forward inside SQLite solely for legacy rollback.
func (s *Store) SaveProviderEntry(ctx context.Context, id string, expected int64, definition json.RawMessage, removed bool, actorAccountID string, trustedLocal bool, at time.Time, identity ...ProviderEntryIdentity) (ProviderEntry, error) {
	if len(identity) > 1 || !domain.ValidProviderID(id) || expected < 0 || at.IsZero() || !json.Valid(definition) || len(definition) > 8192 {
		return ProviderEntry{}, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProviderEntry{}, err
	}
	defer tx.Rollback()
	actor := actorAccountID
	if actor != "" {
		if err := checkAccountAdmin(ctx, tx, actor); err != nil {
			return ProviderEntry{}, err
		}
	} else if trustedLocal {
		actor = "local-admin"
	} else {
		return ProviderEntry{}, auth.ErrUnauthorized
	}
	current := ProviderEntry{ID: id}
	var updated string
	var storedDefinition []byte
	err = tx.QueryRowContext(ctx, "SELECT revision,definition_json,removed,updated_at FROM provider_entries WHERE id=?", id).Scan(&current.Revision, &storedDefinition, &current.Removed, &updated)
	current.Definition = storedDefinition
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProviderEntry{}, err
	}
	if exists {
		current.UpdatedAt, err = time.Parse(sqlTimeLayout, updated)
		if err != nil {
			return ProviderEntry{}, err
		}
	} else {
		// The first entry save shares the old key's visible revision, without
		// changing that production table or copying its ciphertext at startup.
		err = tx.QueryRowContext(ctx, "SELECT revision FROM provider_credentials WHERE provider=?", id).Scan(&current.Revision)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ProviderEntry{}, err
		}
	}
	if current.Revision != expected {
		return current, ErrConflict
	}
	next := current
	if !exists || !bytes.Equal(current.Definition, definition) || current.Removed != removed {
		next = ProviderEntry{ID: id, Revision: expected + 1, Definition: bytes.Clone(definition), Removed: removed, UpdatedAt: at.UTC()}
		if exists {
			_, err = tx.ExecContext(ctx, "UPDATE provider_entries SET revision=?,definition_json=?,removed=?,updated_at=? WHERE id=? AND revision=?", next.Revision, string(next.Definition), next.Removed, next.UpdatedAt.Format(sqlTimeLayout), id, expected)
		} else {
			_, err = tx.ExecContext(ctx, "INSERT INTO provider_entries(id,revision,definition_json,removed,updated_at) VALUES(?,?,?,?,?)", id, next.Revision, string(next.Definition), next.Removed, next.UpdatedAt.Format(sqlTimeLayout))
		}
		if err != nil {
			return ProviderEntry{}, err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO provider_entry_revisions(id,revision,definition_json,removed,actor_id,at) VALUES(?,?,?,?,?,?)", id, next.Revision, string(next.Definition), next.Removed, actor, next.UpdatedAt.Format(sqlTimeLayout))
		if err != nil {
			return ProviderEntry{}, err
		}
	}
	// The legacy loader authenticates both tables with the same provider ID.
	// Never read or decrypt these bytes in the new binary, replace an entry's
	// existing ciphertext, or copy credentials into metadata audit revisions.
	_, err = tx.ExecContext(ctx, `UPDATE provider_entries
SET ciphertext=(SELECT ciphertext FROM provider_credentials WHERE provider=provider_entries.id)
WHERE id=? AND (ciphertext IS NULL OR length(ciphertext)=0)
AND EXISTS(SELECT 1 FROM provider_credentials WHERE provider=provider_entries.id AND length(ciphertext)>0)`, id)
	if err != nil {
		return ProviderEntry{}, err
	}
	if len(identity) == 1 {
		next.ModelSettings, next.ModelState, err = saveProviderSpeechIdentity(ctx, tx, identity[0], actor, at)
		if err != nil {
			return ProviderEntry{}, err
		}
	}
	return next, tx.Commit()
}

func saveProviderSpeechIdentity(ctx context.Context, tx *sql.Tx, change ProviderEntryIdentity, actor string, at time.Time) (domain.ModelSettings, domain.ModelState, error) {
	record, err := systemSetting(ctx, tx, ProductionModelsSetting)
	if err != nil {
		return domain.ModelSettings{}, domain.ModelState{}, err
	}
	settings, state, err := modelSetting(record)
	if err != nil {
		return settings, state, err
	}
	if change.Revision < 1 || record.Revision != change.Revision {
		return settings, state, ErrConflict
	}
	oldCount := len(state.SpeechIdentities)
	state, err = state.WithSelections(state.Text, state.Speech, change.Identity)
	if err != nil {
		return settings, state, err
	}
	if len(state.SpeechIdentities) == oldCount {
		return settings, state, nil
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return settings, state, err
	}
	updated, err := saveSystemSettings(ctx, tx, ProductionModelsSetting, change.Revision, raw, actor, "provider-identity", at)
	if err != nil {
		return settings, state, err
	}
	return modelSetting(updated)
}
