package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func liveCapacity(ctx context.Context, q querier, at time.Time) (usage.Running, error) {
	running := usage.Running{PayerJobs: map[string]int{}, PayerAttempts: map[string]int{}}
	rows, err := q.QueryContext(ctx, `SELECT kind,payer_id,count(*) FROM production_capacity
WHERE expires_at_ns>? GROUP BY kind,payer_id`, at.UTC().UnixNano())
	if err != nil {
		return running, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, payer string
		var count int
		if err := rows.Scan(&kind, &payer, &count); err != nil {
			return running, err
		}
		if kind == "job" {
			running.Jobs += count
			running.PayerJobs[payer] = count
		} else {
			running.Attempts += count
			running.PayerAttempts[payer] = count
		}
	}
	return running, rows.Err()
}

func (s *Store) LiveCapacity(ctx context.Context, at time.Time) (usage.Running, error) {
	return liveCapacity(ctx, s.db, at)
}

func insertCapacity(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, lease usage.CapacityLease, kind, payer, station, resource string, at time.Time) error {
	if lease.ID == "" || lease.OwnerID == "" || !lease.ExpiresAt.After(at) || lease.ExpiresAt.After(at.Add(usage.CapacityLifetime)) {
		return usage.ErrCapacityLost
	}
	_, err := q.ExecContext(ctx, `INSERT INTO production_capacity(id,owner_id,kind,payer_id,station_id,resource_id,expires_at_ns)
VALUES(?,?,?,?,?,?,?)`, lease.ID, lease.OwnerID, kind, payer, station, resource, lease.ExpiresAt.UTC().UnixNano())
	return err
}

// ReserveJob checks persisted global/payer slots and the unchanged dollar
// policy in the same immediate transaction that creates the job slot.
func (s *Store) ReserveJob(ctx context.Context, station string, at time.Time, requireAccount bool, lease usage.CapacityLease) (usage.AdmissionState, error) {
	var state usage.AdmissionState
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return state, err
	}
	defer tx.Rollback()
	state, err = admissionState(ctx, tx, station, requireAccount, at)
	if err != nil {
		return state, err
	}
	running, err := liveCapacity(ctx, tx, at)
	if err != nil {
		return state, err
	}
	if err = usage.CheckAdmission(state, usage.BackgroundRunning(ctx, running, state.PayerID), true, at); err != nil {
		return state, err
	}
	if err = insertCapacity(ctx, tx, lease, "job", state.PayerID, station, usage.Scope(ctx).ResourceID, at); err != nil {
		return state, err
	}
	return state, tx.Commit()
}

func checkJobCapacity(ctx context.Context, q querier, at time.Time) error {
	lease, ok := usage.JobCapacity(ctx)
	if !ok {
		return nil
	}
	var alive bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM production_capacity
WHERE id=? AND owner_id=? AND kind='job' AND expires_at_ns>?)`, lease.ID, lease.OwnerID, at.UTC().UnixNano()).Scan(&alive); err != nil {
		return err
	}
	if !alive {
		return usage.ErrCapacityLost
	}
	return nil
}

func (s *Store) RenewCapacity(ctx context.Context, lease usage.CapacityLease, at, until time.Time) (bool, error) {
	if !until.After(at) || until.After(at.Add(usage.CapacityLifetime)) {
		return false, usage.ErrCapacityLost
	}
	result, err := s.db.ExecContext(ctx, `UPDATE production_capacity SET expires_at_ns=?
WHERE id=? AND owner_id=? AND expires_at_ns>?`, until.UTC().UnixNano(), lease.ID, lease.OwnerID, at.UTC().UnixNano())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) ReleaseCapacity(ctx context.Context, lease usage.CapacityLease) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM production_capacity WHERE id=? AND owner_id=?", lease.ID, lease.OwnerID)
	return err
}
