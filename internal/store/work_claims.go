package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// WorkClaim retains an exact shared-job generation. Completed generations stay
// addressable while a later explicit retry owns the same key, so a waiter never
// mistakes that retry's result for the generation it joined.
type WorkClaim struct {
	Key         string
	Token       string
	Owner       string
	State       string
	ExpiresAt   time.Time
	CompletedAt time.Time
	Outcome     []byte
}

func (s *Store) ensureWorkClaimSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS work_claims(
		key TEXT NOT NULL,
		token TEXT NOT NULL,
		owner TEXT NOT NULL,
		state TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		completed_at INTEGER NOT NULL DEFAULT 0,
		outcome BLOB,
		PRIMARY KEY(key,token)
	);
	CREATE UNIQUE INDEX IF NOT EXISTS work_claim_running ON work_claims(key) WHERE state='running';
	CREATE INDEX IF NOT EXISTS work_claim_completed ON work_claims(key,completed_at);`)
	return err
}

func scanWorkClaim(row interface{ Scan(...any) error }) (WorkClaim, error) {
	var result WorkClaim
	var expires, completed int64
	err := row.Scan(&result.Key, &result.Token, &result.Owner, &result.State, &expires, &completed, &result.Outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err == nil {
		result.ExpiresAt = time.Unix(0, expires).UTC()
		if completed != 0 {
			result.CompletedAt = time.Unix(0, completed).UTC()
		}
	}
	return result, err
}

const workClaimColumns = "key,token,owner,state,expires_at,completed_at,outcome"

// AcquireWorkClaim serializes ownership with the store's immediate transaction.
// startedAt is the caller's initial cache observation: a generation completed
// after that observation must be joined, even if it finishes before acquisition.
// An explicit later request can retry a failed completed generation immediately.
func (s *Store) AcquireWorkClaim(ctx context.Context, key, owner, token string, startedAt, now time.Time, ttl time.Duration) (WorkClaim, bool, error) {
	if key == "" || owner == "" || token == "" || ttl <= 0 {
		return WorkClaim{}, false, fmt.Errorf("invalid work claim")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkClaim{}, false, err
	}
	defer tx.Rollback()
	current, err := scanWorkClaim(tx.QueryRowContext(ctx, "SELECT "+workClaimColumns+" FROM work_claims WHERE key=? AND state='running'", key))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return WorkClaim{}, false, err
	}
	if err == nil && current.ExpiresAt.After(now) {
		return current, false, tx.Commit()
	}
	if err == nil {
		if _, err = tx.ExecContext(ctx, "UPDATE work_claims SET state='expired' WHERE key=? AND token=? AND state='running'", key, current.Token); err != nil {
			return WorkClaim{}, false, err
		}
	}
	completed, err := scanWorkClaim(tx.QueryRowContext(ctx, "SELECT "+workClaimColumns+" FROM work_claims WHERE key=? AND state='completed' AND completed_at>=? ORDER BY completed_at DESC LIMIT 1", key, startedAt.UnixNano()))
	if err == nil {
		return completed, false, tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return WorkClaim{}, false, err
	}
	claim := WorkClaim{Key: key, Token: token, Owner: owner, State: "running", ExpiresAt: now.Add(ttl)}
	if _, err = tx.ExecContext(ctx, "INSERT INTO work_claims(key,token,owner,state,expires_at) VALUES(?,?,?,'running',?)", key, token, owner, claim.ExpiresAt.UnixNano()); err != nil {
		return WorkClaim{}, false, err
	}
	return claim, true, tx.Commit()
}

func (s *Store) WorkClaim(ctx context.Context, key, token string) (WorkClaim, error) {
	return scanWorkClaim(s.db.QueryRowContext(ctx, "SELECT "+workClaimColumns+" FROM work_claims WHERE key=? AND token=?", key, token))
}

// RenewWorkClaim never resurrects an expired owner, including when no successor
// has acquired yet. The old process must stop rather than race a takeover.
func (s *Store) RenewWorkClaim(ctx context.Context, claim WorkClaim, now time.Time, ttl time.Duration) (bool, error) {
	result, err := s.db.ExecContext(ctx, "UPDATE work_claims SET expires_at=? WHERE key=? AND token=? AND owner=? AND state='running' AND expires_at>?", now.Add(ttl).UnixNano(), claim.Key, claim.Token, claim.Owner, now.UnixNano())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// FinishWorkClaim fences late results from expired generations. The opaque
// outcome contains result identifiers and safe application error codes; it must
// never contain provider credentials, prompts or response bodies.
func (s *Store) FinishWorkClaim(ctx context.Context, claim WorkClaim, outcome []byte, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, "UPDATE work_claims SET state='completed',completed_at=?,outcome=? WHERE key=? AND token=? AND owner=? AND state='running' AND expires_at>?", now.UnixNano(), outcome, claim.Key, claim.Token, claim.Owner, now.UnixNano())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) OwnsWorkClaim(ctx context.Context, claim WorkClaim, now time.Time) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM work_claims WHERE key=? AND token=? AND owner=? AND state='running' AND expires_at>?", claim.Key, claim.Token, claim.Owner, now.UnixNano()).Scan(&count)
	return count == 1, err
}
