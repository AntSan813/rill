package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

// ensureAuthSchema is additive: local listener IDs, station ownership and all
// immutable publications/history remain untouched and unclaimed.
func (s *Store) ensureAuthSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS accounts(
id TEXT PRIMARY KEY, listener_id TEXT UNIQUE NOT NULL, handle TEXT NOT NULL,
role TEXT NOT NULL CHECK(role IN ('listener','admin')), active INTEGER NOT NULL,
created_at TEXT NOT NULL, revoked_at TEXT,
email TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', revision INTEGER NOT NULL DEFAULT 1,
base_tier TEXT NOT NULL DEFAULT 'studio', activated_at TEXT, password_hash TEXT NOT NULL DEFAULT '', credential_version INTEGER NOT NULL DEFAULT 1);
CREATE UNIQUE INDEX IF NOT EXISTS account_handle ON accounts(lower(handle));
CREATE TABLE IF NOT EXISTS account_login_codes(
code_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, consumed_at TEXT);
CREATE TABLE IF NOT EXISTS account_sessions(
session_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT);
CREATE INDEX IF NOT EXISTS session_account ON account_sessions(account_id);
CREATE TABLE IF NOT EXISTS audition_access(
audio_key TEXT NOT NULL, account_id TEXT NOT NULL REFERENCES accounts(id),
channel_id TEXT NOT NULL REFERENCES channels(id), PRIMARY KEY(audio_key,account_id,channel_id));`)
	if err != nil {
		return err
	}
	return s.ensureAccountEnrollmentSchema(ctx)
}

func (s *Store) CreateAccount(ctx context.Context, value auth.Account) error {
	if value.BaseTier == "" {
		value.BaseTier = plans.Studio
	}
	if value.Status == "" {
		value.Status = "active"
		if !value.Active {
			value.Status = "suspended"
		}
	}
	if value.Revision == 0 {
		value.Revision = 1
	}
	var activated any
	if value.Active {
		activated = value.CreatedAt.UTC().Format(sqlTimeLayout)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkAccountHandle(ctx, tx, value.Handle, value.AccountID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO accounts(id,listener_id,handle,role,active,created_at,email,status,revision,base_tier,activated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)", value.AccountID, value.ListenerID, value.Handle, value.Role, value.Active, value.CreatedAt.UTC().Format(sqlTimeLayout), value.Email, value.Status, value.Revision, value.BaseTier, activated)
	if err != nil {
		return accountWriteError(err)
	}
	return tx.Commit()
}

func (s *Store) Account(ctx context.Context, id string) (auth.Account, error) {
	return accountRecord(ctx, s.db, id)
}

func (s *Store) SaveLoginCode(ctx context.Context, hash, accountID string, now, expires time.Time) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO account_login_codes(code_hash,account_id,created_at,expires_at)
SELECT ?,id,?,? FROM accounts WHERE id=? AND active=1`, hash, now.UTC().Format(sqlTimeLayout), expires.UTC().Format(sqlTimeLayout), accountID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return auth.ErrUnauthorized
	}
	return err
}

// ExchangeLoginCode consumes the one-use code and inserts the session in one
// immediate transaction. Concurrent exchanges cannot mint multiple sessions.
func (s *Store) ExchangeLoginCode(ctx context.Context, codeHash, sessionHash string, now, expires time.Time) (auth.Session, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Session{}, err
	}
	defer tx.Rollback()
	var result auth.Session
	err = tx.QueryRowContext(ctx, `SELECT accounts.id,accounts.listener_id,accounts.role,accounts.handle
FROM account_login_codes JOIN accounts ON accounts.id=account_login_codes.account_id
WHERE code_hash=? AND consumed_at IS NULL AND expires_at>? AND accounts.active=1`, codeHash, now.UTC().Format(sqlTimeLayout)).Scan(&result.Principal.AccountID, &result.Principal.ListenerID, &result.Principal.Role, &result.Principal.Handle)
	if errors.Is(err, sql.ErrNoRows) {
		return result, auth.ErrUnauthorized
	}
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_login_codes SET consumed_at=? WHERE code_hash=?", now.UTC().Format(sqlTimeLayout), codeHash); err != nil {
		return result, err
	}
	result.ExpiresAt = expires.UTC()
	if _, err = tx.ExecContext(ctx, "INSERT INTO account_sessions(session_hash,account_id,created_at,expires_at) VALUES(?,?,?,?)", sessionHash, result.Principal.AccountID, now.UTC().Format(sqlTimeLayout), result.ExpiresAt.Format(sqlTimeLayout)); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *Store) AuthSession(ctx context.Context, hash string, now time.Time) (auth.Session, error) {
	var result auth.Session
	var expires string
	err := s.db.QueryRowContext(ctx, `SELECT accounts.id,accounts.listener_id,accounts.role,accounts.handle,account_sessions.expires_at
FROM account_sessions JOIN accounts ON accounts.id=account_sessions.account_id
WHERE session_hash=? AND account_sessions.revoked_at IS NULL AND account_sessions.expires_at>? AND accounts.active=1`, hash, now.UTC().Format(sqlTimeLayout)).Scan(&result.Principal.AccountID, &result.Principal.ListenerID, &result.Principal.Role, &result.Principal.Handle, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return result, auth.ErrUnauthorized
	}
	if err == nil {
		result.ExpiresAt, err = time.Parse(sqlTimeLayout, expires)
	}
	return result, err
}

func (s *Store) RevokeAuthSession(ctx context.Context, hash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE account_sessions SET revoked_at=? WHERE session_hash=? AND revoked_at IS NULL", now.UTC().Format(sqlTimeLayout), hash)
	return err
}

func (s *Store) RevokeAccount(ctx context.Context, id string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE accounts SET active=0,status='suspended',revoked_at=?,revision=revision+1,credential_version=credential_version+1 WHERE id=?", now.UTC().Format(sqlTimeLayout), id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return auth.ErrAccountNotFound
	}
	if err != nil {
		return err
	}
	if err = revokeAccountSecrets(ctx, tx, id, now, true); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GrantAudition(ctx context.Context, key, accountID, channelID string) error {
	_, err := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO audition_access(audio_key,account_id,channel_id) VALUES(?,?,?)", key, accountID, channelID)
	return err
}

func (s *Store) AuditionChannels(ctx context.Context, key, accountID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT channel_id FROM audition_access WHERE audio_key=? AND account_id=?", key, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var channel string
		if err = rows.Scan(&channel); err != nil {
			return nil, err
		}
		result = append(result, channel)
	}
	return result, rows.Err()
}
