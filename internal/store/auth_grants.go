package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
)

func accountGrant(ctx context.Context, q querier, id string) (*auth.AdminGrant, error) {
	var grant auth.AdminGrant
	var starts, expires string
	var revoked sql.NullString
	err := q.QueryRowContext(ctx, "SELECT id,account_id,tier,starts_at,expires_at,revoked_at,revision FROM account_grants WHERE account_id=?", id).Scan(&grant.ID, &grant.AccountID, &grant.Tier, &starts, &expires, &revoked, &grant.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	grant.StartsAt, err = time.Parse(sqlTimeLayout, starts)
	if err != nil {
		return nil, err
	}
	grant.ExpiresAt, err = time.Parse(sqlTimeLayout, expires)
	if err != nil {
		return nil, err
	}
	if revoked.Valid {
		at, e := time.Parse(sqlTimeLayout, revoked.String)
		if e != nil {
			return nil, e
		}
		grant.RevokedAt = &at
	}
	return &grant, nil
}
func accountAccess(ctx context.Context, q querier, id string, now time.Time) (plans.Access, error) {
	var base plans.Tier
	err := q.QueryRowContext(ctx, "SELECT base_tier FROM accounts WHERE id=?", id).Scan(&base)
	if errors.Is(err, sql.ErrNoRows) {
		return plans.Access{}, auth.ErrAccountNotFound
	}
	if err != nil {
		return plans.Access{}, err
	}
	grant, err := accountGrant(ctx, q, id)
	if err != nil {
		return plans.Access{}, err
	}
	var policyGrant *plans.Grant
	if grant != nil {
		policyGrant = &grant.Grant
	}
	return plans.Resolve(base, policyGrant, now)
}
func (s *Store) AccountAccess(ctx context.Context, id string, now time.Time) (plans.Access, error) {
	return accountAccess(ctx, s.db, id, now)
}

func (s *Store) ChangeAccountGrant(ctx context.Context, actor, id, action string, revision int64, tier plans.Tier, duration time.Duration, newID string, now time.Time) (auth.AdminGrant, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return auth.AdminGrant{}, err
	}
	defer tx.Rollback()
	if err = checkAccountAdmin(ctx, tx, actor); err != nil {
		return auth.AdminGrant{}, err
	}
	account, err := accountRecord(ctx, tx, id)
	if err != nil {
		return auth.AdminGrant{}, err
	}
	if account.ActivatedAt == nil {
		return auth.AdminGrant{}, auth.ErrConflict
	}
	current, err := accountGrant(ctx, tx, id)
	if err != nil {
		return auth.AdminGrant{}, err
	}
	expected := int64(0)
	if current != nil {
		expected = current.Revision
	}
	if revision != expected || current == nil && action != "assign" {
		return auth.AdminGrant{}, auth.ErrConflict
	}
	next := auth.AdminGrant{Grant: plans.Grant{ID: newID, Tier: tier, StartsAt: now, ExpiresAt: now.Add(duration)}, AccountID: id, Revision: expected + 1}
	if action == "extend" || action == "revoke" {
		next = *current
		next.Revision++
		if current.RevokedAt != nil {
			return next, auth.ErrConflict
		}
		if action == "extend" {
			start := current.ExpiresAt
			if now.After(start) {
				start = now
			}
			next.ExpiresAt = start.Add(duration)
		} else {
			at := now
			next.RevokedAt = &at
		}
	} else if action != "assign" {
		return auth.AdminGrant{}, auth.ErrInvalidInput
	}
	if !plans.ValidTier(next.Tier) || !next.ExpiresAt.After(next.StartsAt) {
		return auth.AdminGrant{}, auth.ErrInvalidInput
	}
	var revoked any
	if next.RevokedAt != nil {
		revoked = next.RevokedAt.UTC().Format(sqlTimeLayout)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account_grants(id,account_id,tier,starts_at,expires_at,revoked_at,revision) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(account_id) DO UPDATE SET id=excluded.id,tier=excluded.tier,starts_at=excluded.starts_at,expires_at=excluded.expires_at,revoked_at=excluded.revoked_at,revision=excluded.revision`, next.ID, id, next.Tier, next.StartsAt.UTC().Format(sqlTimeLayout), next.ExpiresAt.UTC().Format(sqlTimeLayout), revoked, next.Revision)
	if err != nil {
		return next, accountWriteError(err)
	}
	if err = snapshotAccountGrant(ctx, tx, id); err != nil {
		return next, err
	}
	if err = recordAccountAction(ctx, tx, actor, id, "grant_"+action, now, next.Revision); err != nil {
		return next, err
	}
	return next, tx.Commit()
}

func snapshotAccountGrant(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO account_grant_revisions(account_id,revision,id,tier,starts_at,expires_at,revoked_at)
SELECT account_id,revision,id,tier,starts_at,expires_at,revoked_at FROM account_grants WHERE account_id=?`, id)
	return err
}
