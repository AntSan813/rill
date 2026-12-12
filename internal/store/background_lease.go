package store

import (
	"context"
	"time"
)

// Lease clocks come from the application. No SQLite clock functions are used,
// including in schema expressions, so recovery tools can open the same file.
// Persisted expiry requires a stable shared host wall clock. The holder's
// earlier monotonic watchdog provides a margin, not fencing against arbitrary
// wall-clock steps or a process suspended longer than that margin.
func (s *Store) ensureBackgroundLeaseSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS background_leases(
name TEXT PRIMARY KEY, owner_id TEXT NOT NULL, expires_at_ns INTEGER NOT NULL);`)
	return err
}

func (s *Store) ensureCapacitySchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS production_capacity(
id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('job','attempt')),
payer_id TEXT NOT NULL, station_id TEXT NOT NULL, resource_id TEXT NOT NULL, expires_at_ns INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS production_capacity_live ON production_capacity(kind,expires_at_ns,payer_id);
CREATE INDEX IF NOT EXISTS production_capacity_resource ON production_capacity(station_id,resource_id,kind,expires_at_ns);`)
	return err
}

// AcquireBackgroundLease is one atomic write, serialized by SQLite even when
// callers have separate Store handles/processes. A late heartbeat cannot revive
// an expired term: it must compete for a new acquisition.
func (s *Store) AcquireBackgroundLease(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO background_leases(name,owner_id,expires_at_ns) VALUES(?,?,?)
ON CONFLICT(name) DO UPDATE SET owner_id=excluded.owner_id,expires_at_ns=excluded.expires_at_ns
WHERE background_leases.expires_at_ns<=?`, name, owner, now.Add(ttl).UnixNano(), now.UnixNano())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) RenewBackgroundLease(ctx context.Context, name, owner string, now time.Time, ttl time.Duration) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE background_leases SET expires_at_ns=? WHERE name=? AND owner_id=? AND expires_at_ns>?`, now.Add(ttl).UnixNano(), name, owner, now.UnixNano())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) ReleaseBackgroundLease(ctx context.Context, name, owner string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM background_leases WHERE name=? AND owner_id=?", name, owner)
	return err
}
