package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

func insertAccountSession(ctx context.Context, tx *sql.Tx, id, hash string, now, expires time.Time) (auth.Session, error) {
	account, err := accountRecord(ctx, tx, id)
	if err != nil {
		return auth.Session{}, err
	}
	if !account.Active || account.Status != "active" {
		return auth.Session{}, auth.ErrUnauthorized
	}
	session := auth.Session{Principal: account.Principal, ExpiresAt: expires.UTC()}
	_, err = tx.ExecContext(ctx, "INSERT INTO account_sessions(session_hash,account_id,created_at,expires_at) VALUES(?,?,?,?)", hash, id, now.UTC().Format(sqlTimeLayout), expires.UTC().Format(sqlTimeLayout))
	return session, err
}

func (s *Store) PasswordCredential(ctx context.Context, email string) (auth.PasswordCredential, error) {
	var value auth.PasswordCredential
	err := s.db.QueryRowContext(ctx, "SELECT id,password_hash,credential_version FROM accounts WHERE email=? AND email<>'' AND active=1 AND status='active' AND password_hash<>''", email).Scan(&value.AccountID, &value.Hash, &value.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return value, auth.ErrUnauthorized
	}
	return value, err
}
func (s *Store) CreatePasswordSession(ctx context.Context, id string, version int64, hash string, now, expires time.Time) (auth.Session, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Session{}, err
	}
	defer tx.Rollback()
	var current int64
	var active bool
	err = tx.QueryRowContext(ctx, "SELECT credential_version,active FROM accounts WHERE id=? AND status='active'", id).Scan(&current, &active)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!active || current != version) {
		return auth.Session{}, auth.ErrUnauthorized
	}
	if err != nil {
		return auth.Session{}, err
	}
	session, err := insertAccountSession(ctx, tx, id, hash, now, expires)
	if err != nil {
		return session, err
	}
	return session, tx.Commit()
}

func (s *Store) SavePasswordReset(ctx context.Context, hash, id string, version int64, now, expires time.Time, actor string, revision int64) (auth.Account, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Account{}, err
	}
	defer tx.Rollback()
	if actor != "" {
		if err = checkAccountAdmin(ctx, tx, actor); err != nil {
			return auth.Account{}, err
		}
	}
	account, err := accountRecord(ctx, tx, id)
	if err != nil {
		return account, err
	}
	if !account.Active || account.Status != "active" || account.Email == "" {
		return account, auth.ErrUnauthorized
	}
	var currentVersion int64
	if err = tx.QueryRowContext(ctx, "SELECT credential_version FROM accounts WHERE id=?", id).Scan(&currentVersion); err != nil {
		return account, err
	}
	if actor != "" && account.Revision != revision {
		return account, auth.ErrConflict
	}
	if actor == "" && currentVersion != version {
		return account, auth.ErrUnauthorized
	}
	at := now.UTC().Format(sqlTimeLayout)
	if _, err = tx.ExecContext(ctx, "UPDATE account_password_resets SET revoked_at=? WHERE account_id=? AND consumed_at IS NULL AND revoked_at IS NULL", at, id); err != nil {
		return account, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO account_password_resets(token_hash,account_id,credential_version,created_at,expires_at) VALUES(?,?,?,?,?)", hash, id, currentVersion, at, expires.UTC().Format(sqlTimeLayout)); err != nil {
		return account, err
	}
	action, actionActor := "password_recovery_request", id
	if actor != "" {
		if _, err = tx.ExecContext(ctx, "UPDATE accounts SET revision=revision+1 WHERE id=? AND revision=?", id, revision); err != nil {
			return account, err
		}
		action, actionActor = "password_reset_issue", actor
	}
	account, err = accountSnapshot(ctx, tx, id, now)
	if err != nil {
		return account, err
	}
	if err = recordAccountAction(ctx, tx, actionActor, id, action, now, account.Revision); err != nil {
		return account, err
	}
	return account, tx.Commit()
}

func (s *Store) ResetPassword(ctx context.Context, hash, passwordHash string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now.UTC().Format(sqlTimeLayout)
	var id string
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT a.id,a.revision FROM account_password_resets r JOIN accounts a ON a.id=r.account_id
WHERE r.token_hash=? AND r.consumed_at IS NULL AND r.revoked_at IS NULL AND r.expires_at>? AND r.credential_version=a.credential_version AND a.active=1 AND a.status='active'`, hash, at).Scan(&id, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE accounts SET password_hash=?,credential_version=credential_version+1,revision=revision+1 WHERE id=?", passwordHash, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_password_resets SET consumed_at=? WHERE token_hash=?", at, hash); err != nil {
		return err
	}
	if err = revokeAccountSecrets(ctx, tx, id, now, true); err != nil {
		return err
	}
	if err = recordAccountAction(ctx, tx, id, id, "password_reset", now, revision+1); err != nil {
		return err
	}
	return tx.Commit()
}
