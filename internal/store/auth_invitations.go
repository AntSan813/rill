package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

const invitationColumns = "i.id,i.account_id,a.email,i.tier,i.duration_days,i.created_at,i.expires_at,i.accepted_at,i.revoked_at,i.revision"

func scanInvitation(row accountScanner, now time.Time) (auth.Invitation, error) {
	var invitation auth.Invitation
	var created, expires string
	var accepted, revoked sql.NullString
	err := row.Scan(&invitation.ID, &invitation.AccountID, &invitation.Email, &invitation.Tier, &invitation.DurationDays, &created, &expires, &accepted, &revoked, &invitation.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return invitation, auth.ErrAccountNotFound
	}
	if err != nil {
		return invitation, err
	}
	invitation.CreatedAt, err = time.Parse(sqlTimeLayout, created)
	if err != nil {
		return invitation, err
	}
	invitation.ExpiresAt, err = time.Parse(sqlTimeLayout, expires)
	if err != nil {
		return invitation, err
	}
	invitation.Status = "pending"
	if !now.Before(invitation.ExpiresAt) {
		invitation.Status = "expired"
	}
	if revoked.Valid {
		at, e := time.Parse(sqlTimeLayout, revoked.String)
		if e != nil {
			return invitation, e
		}
		invitation.RevokedAt = &at
		invitation.Status = "revoked"
	}
	if accepted.Valid {
		at, e := time.Parse(sqlTimeLayout, accepted.String)
		if e != nil {
			return invitation, e
		}
		invitation.AcceptedAt = &at
		invitation.Status = "accepted"
	}
	return invitation, nil
}
func invitationRecord(ctx context.Context, q querier, id string, now time.Time) (auth.Invitation, error) {
	return scanInvitation(q.QueryRowContext(ctx, "SELECT "+invitationColumns+" FROM account_invitations i JOIN accounts a ON a.id=i.account_id WHERE i.id=?", id), now)
}
func (s *Store) Invitations(ctx context.Context, now time.Time) ([]auth.Invitation, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+invitationColumns+" FROM account_invitations i JOIN accounts a ON a.id=i.account_id ORDER BY i.created_at DESC,i.id LIMIT 500")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []auth.Invitation{}
	for rows.Next() {
		value, e := scanInvitation(rows, now)
		if e != nil {
			return nil, e
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (s *Store) ProvisionInvitation(ctx context.Context, actor string, candidate auth.Account, invitation auth.Invitation, hash string) (auth.Account, auth.Invitation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	account, invitation, err := provisionInvitation(ctx, tx, actor, candidate, invitation, hash)
	if err != nil {
		return account, invitation, err
	}
	return account, invitation, tx.Commit()
}

// Callers check the current administrator and commit the surrounding transaction.
func provisionInvitation(ctx context.Context, tx *sql.Tx, actor string, candidate auth.Account, invitation auth.Invitation, hash string) (auth.Account, auth.Invitation, error) {
	account, err := scanAccount(tx.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM accounts WHERE email=?", candidate.Email))
	if errors.Is(err, auth.ErrAccountNotFound) {
		if err = checkAccountHandle(ctx, tx, candidate.Handle, candidate.AccountID); err != nil {
			return auth.Account{}, auth.Invitation{}, err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO accounts(id,listener_id,handle,role,active,created_at,email,status,revision,base_tier) VALUES(?,?,?,'listener',0,?,?,'pending',1,'free')", candidate.AccountID, candidate.ListenerID, candidate.Handle, candidate.CreatedAt.UTC().Format(sqlTimeLayout), candidate.Email)
		if err != nil {
			return auth.Account{}, auth.Invitation{}, accountWriteError(err)
		}
		account = candidate
	} else if err != nil {
		return account, auth.Invitation{}, err
	} else {
		if account.Status != "pending" || account.Active {
			return account, auth.Invitation{}, auth.ErrConflict
		}
		if _, err = tx.ExecContext(ctx, "UPDATE accounts SET revision=revision+1 WHERE id=?", account.AccountID); err != nil {
			return account, auth.Invitation{}, err
		}
	}
	at := invitation.CreatedAt.UTC().Format(sqlTimeLayout)
	if _, err = tx.ExecContext(ctx, "UPDATE account_invitations SET revoked_at=?,revision=revision+1 WHERE account_id=? AND accepted_at IS NULL AND revoked_at IS NULL", at, account.AccountID); err != nil {
		return account, invitation, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO account_invitations(id,account_id,token_hash,tier,duration_days,created_at,expires_at,revision) VALUES(?,?,?,?,?,?,?,1)", invitation.ID, account.AccountID, hash, invitation.Tier, invitation.DurationDays, at, invitation.ExpiresAt.UTC().Format(sqlTimeLayout))
	if err != nil {
		return account, invitation, accountWriteError(err)
	}
	account, err = accountSnapshot(ctx, tx, account.AccountID, invitation.CreatedAt)
	if err != nil {
		return account, invitation, err
	}
	invitation, err = invitationRecord(ctx, tx, invitation.ID, invitation.CreatedAt)
	if err != nil {
		return account, invitation, err
	}
	if err = recordAccountAction(ctx, tx, actor, account.AccountID, "invitation_create", invitation.CreatedAt, invitation.Revision); err != nil {
		return account, invitation, err
	}
	return account, invitation, nil
}

func (s *Store) ReissueInvitation(ctx context.Context, actor, id string, revision int64, replacement auth.Invitation, hash string, now time.Time) (auth.Account, auth.Invitation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.Account{}, auth.Invitation{}, err
	}
	invitation, err := invitationRecord(ctx, tx, id, now)
	if err != nil {
		return auth.Account{}, invitation, err
	}
	account, err := accountRecord(ctx, tx, invitation.AccountID)
	if err != nil {
		return account, invitation, err
	}
	if invitation.Revision != revision || invitation.AcceptedAt != nil || account.Status != "pending" || account.Active {
		return account, invitation, auth.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_invitations SET revoked_at=?,revision=revision+1 WHERE account_id=? AND id<>? AND accepted_at IS NULL AND revoked_at IS NULL", now.UTC().Format(sqlTimeLayout), account.AccountID, id); err != nil {
		return account, invitation, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_invitations SET token_hash=?,tier=?,duration_days=?,expires_at=?,revoked_at=NULL,revision=revision+1 WHERE id=? AND revision=?", hash, replacement.Tier, replacement.DurationDays, replacement.ExpiresAt.UTC().Format(sqlTimeLayout), id, revision); err != nil {
		return account, invitation, accountWriteError(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE accounts SET revision=revision+1 WHERE id=?", account.AccountID); err != nil {
		return account, invitation, err
	}
	if err = recordAccountAction(ctx, tx, actor, account.AccountID, "invitation_reissue", now, revision+1); err != nil {
		return account, invitation, err
	}
	account, err = accountSnapshot(ctx, tx, account.AccountID, now)
	if err != nil {
		return account, invitation, err
	}
	invitation, err = invitationRecord(ctx, tx, id, now)
	if err != nil {
		return account, invitation, err
	}
	return account, invitation, tx.Commit()
}

func (s *Store) RevokeInvitation(ctx context.Context, actor, id string, revision int64, now time.Time) (auth.Invitation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Invitation{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.Invitation{}, err
	}
	invitation, err := invitationRecord(ctx, tx, id, now)
	if err != nil {
		return invitation, err
	}
	if invitation.Revision != revision || invitation.AcceptedAt != nil || invitation.RevokedAt != nil {
		return invitation, auth.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_invitations SET revoked_at=?,revision=revision+1 WHERE id=? AND revision=?", now.UTC().Format(sqlTimeLayout), id, revision); err != nil {
		return invitation, err
	}
	if err = recordAccountAction(ctx, tx, actor, invitation.AccountID, "invitation_revoke", now, revision+1); err != nil {
		return invitation, err
	}
	invitation, err = invitationRecord(ctx, tx, id, now)
	if err != nil {
		return invitation, err
	}
	return invitation, tx.Commit()
}

func (s *Store) AcceptInvitation(ctx context.Context, hash, handle, passwordHash, sessionHash string, now, expires time.Time) (auth.Session, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.Session{}, err
	}
	defer tx.Rollback()
	var id, accountID, tier string
	var days int
	at := now.UTC().Format(sqlTimeLayout)
	err = tx.QueryRowContext(ctx, `SELECT i.id,i.account_id,i.tier,i.duration_days FROM account_invitations i JOIN accounts a ON a.id=i.account_id
WHERE i.token_hash=? AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>? AND a.status='pending' AND a.active=0`, hash, at).Scan(&id, &accountID, &tier, &days)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Session{}, auth.ErrUnauthorized
	}
	if err != nil {
		return auth.Session{}, err
	}
	if err = checkAccountHandle(ctx, tx, handle, accountID); err != nil {
		return auth.Session{}, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE accounts SET handle=?,password_hash=?,credential_version=credential_version+1,active=1,status='active',activated_at=?,revoked_at=NULL,revision=revision+1 WHERE id=?", handle, passwordHash, at, accountID)
	if err != nil {
		return auth.Session{}, accountWriteError(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_invitations SET accepted_at=?,revision=revision+1 WHERE id=?", at, id); err != nil {
		return auth.Session{}, err
	}
	if err = revokeAccountSecrets(ctx, tx, accountID, now, true); err != nil {
		return auth.Session{}, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO account_grants(id,account_id,tier,starts_at,expires_at,revision) VALUES(?,?,?,?,?,1)", "grant-"+auth.HashSecret(hash)[:32], accountID, tier, at, now.Add(time.Duration(days)*24*time.Hour).UTC().Format(sqlTimeLayout))
	if err != nil {
		return auth.Session{}, accountWriteError(err)
	}
	if err = snapshotAccountGrant(ctx, tx, accountID); err != nil {
		return auth.Session{}, err
	}
	if err = recordAccountAction(ctx, tx, accountID, accountID, "invitation_accept", now, 1); err != nil {
		return auth.Session{}, err
	}
	session, err := insertAccountSession(ctx, tx, accountID, sessionHash, now, expires)
	if err != nil {
		return session, err
	}
	return session, tx.Commit()
}
