package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

// ReadinessPreparation is an immutable audit of optional work at its original
// dispatch. Listener promotion changes the operation, never this attribution.
type ReadinessPreparation struct {
	OperationID string                `json:"operation_id"`
	StationID   string                `json:"station_id"`
	StoryID     string                `json:"story_id"`
	CoverageID  string                `json:"coverage_id"`
	Stage       domain.ReadinessStage `json:"stage"`
	Target      int                   `json:"target"`
	StartedAt   time.Time             `json:"started_at"`
}

func (s *Store) ensureReadinessPreparationsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS readiness_preparations(
operation_id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
story_id TEXT NOT NULL, coverage_id TEXT NOT NULL, stage TEXT NOT NULL,
target INTEGER NOT NULL, started_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS readiness_preparation_station_date ON readiness_preparations(station_id,started_at);`)
	return err
}

// RecordReadinessPreparation inserts once, including when a pass rejoins an
// already dispatched operation. It never overwrites its original stage/target.
func (s *Store) RecordReadinessPreparation(ctx context.Context, value ReadinessPreparation) error {
	if value.OperationID == "" || value.StationID == "" || value.StoryID == "" || value.CoverageID == "" || value.StartedAt.IsZero() || value.Target < domain.ReadinessMinStories || value.Target > domain.ReadinessMaxStories {
		return fmt.Errorf("invalid readiness preparation")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO readiness_preparations(operation_id,station_id,story_id,coverage_id,stage,target,started_at)
VALUES(?,?,?,?,?,?,?) ON CONFLICT(operation_id) DO NOTHING`, value.OperationID, value.StationID, value.StoryID, value.CoverageID, value.Stage, value.Target, value.StartedAt.UTC().Format(sqlTimeLayout))
	return err
}

func (s *Store) LastReadinessPreparation(ctx context.Context, station string) (time.Time, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT started_at FROM readiness_preparations WHERE station_id=? ORDER BY started_at DESC LIMIT 1`, station).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func (s *Store) ReadinessPreparations(ctx context.Context, station string) ([]ReadinessPreparation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT operation_id,station_id,story_id,coverage_id,stage,target,started_at FROM readiness_preparations WHERE station_id=? ORDER BY started_at,operation_id`, station)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ReadinessPreparation{}
	for rows.Next() {
		var value ReadinessPreparation
		var started string
		if err := rows.Scan(&value.OperationID, &value.StationID, &value.StoryID, &value.CoverageID, &value.Stage, &value.Target, &started); err != nil {
			return nil, err
		}
		value.StartedAt, err = time.Parse(time.RFC3339Nano, started)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

// ReadinessWorkflows includes waiting retries and promoted listener operations,
// so the caller can count all open work without the worker's global page limit.
func (s *Store) ReadinessWorkflows(ctx context.Context, station string, now time.Time) ([]domain.WorkflowOperation, error) {
	closed := domain.ClosedWorkflowStatuses()
	args := []any{station, now.UTC().Format(sqlTimeLayout)}
	for _, status := range closed {
		args = append(args, status)
	}
	values, err := many[domain.WorkflowOperation](ctx, s.db, `SELECT data FROM workflow_operations
WHERE kind='station_preparation' AND station_id=? AND julianday(json_extract(data,'$.deadline'))>julianday(?)
AND status NOT IN (`+strings.TrimSuffix(strings.Repeat("?,", len(closed)), ",")+`) ORDER BY created_at,id`, args...)
	for i := range values {
		values[i] = workflowIdentity(values[i])
	}
	return values, err
}

// PreemptBackgroundWorkflow serializes optional cancellation with listener
// promotion. A listener that promoted first retains the original operation.
func (s *Store) PreemptBackgroundWorkflow(ctx context.Context, id string, at time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	value, err := workflow(ctx, tx, id)
	if err != nil {
		return false, err
	}
	if domain.WorkflowStatusClosed(value.Status) {
		return value.Code == "background_preempted", nil
	}
	if !value.Background {
		return false, nil
	}
	value.Status, value.Code, value.UpdatedAt = domain.WorkflowStatusCanceled, "background_preempted", at.UTC()
	value.RetryAt = time.Time{}
	if err := saveWorkflow(ctx, tx, value); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// RegularsHeardCoverage excludes only coverage heard by every current regular.
// The bounded regular set is shared with usual-hour policy, and the heard
// union is shared with listener selection so skipped coverage cannot refill
// a shelf that no current regular would select.
func (s *Store) RegularsHeardCoverage(ctx context.Context, station string, sessions []domain.ReadinessSession, now time.Time) (map[string]bool, error) {
	regulars := domain.ReadinessRegulars(sessions, now)
	result := map[string]bool{}
	if len(regulars) == 0 {
		return result, nil
	}
	listeners := make([]string, 0, len(regulars))
	for listener := range regulars {
		listeners = append(listeners, listener)
	}
	sort.Strings(listeners)
	return s.heardCoverage(ctx, station, listeners)
}

type AheadSpend struct {
	WeekMicroUSD       usage.MicroUSD
	DayMicroUSD        usage.MicroUSD
	WeekUnknownCharges int64
	DayUnknownCharges  int64
}

// ReadinessAheadSpend reads additive background attribution without rewriting
// old ledger rows. Shared judging belongs to Shared, not the station allowance.
// An unresolved transport charge remains unknown for the caller to fail closed.
func (s *Store) ReadinessAheadSpend(ctx context.Context, station string, weekStart, weekEnd, dayStart, dayEnd time.Time) (AheadSpend, error) {
	var result AheadSpend
	rows, err := s.db.QueryContext(ctx, `SELECT at,data,charged_microusd FROM usage_events
WHERE station_id=? AND at>=? AND at<? AND json_extract(data,'$.background')=1`, station, weekStart.UTC().Format(sqlTimeLayout), weekEnd.UTC().Format(sqlTimeLayout))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var at string
		var raw []byte
		var indexed sql.NullInt64
		if err := rows.Scan(&at, &raw, &indexed); err != nil {
			return result, err
		}
		var event usage.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return result, err
		}
		if usage.SharedStage(event.Stage) {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return result, err
		}
		inDay := !stamp.Before(dayStart) && stamp.Before(dayEnd)
		charge := usage.ChargeMicroUSD(event)
		if indexed.Valid {
			value := usage.MicroUSD(indexed.Int64)
			charge = &value
		}
		if charge == nil {
			result.WeekUnknownCharges++
			if inDay {
				result.DayUnknownCharges++
			}
			continue
		}
		result.WeekMicroUSD += *charge
		if inDay {
			result.DayMicroUSD += *charge
		}
	}
	return result, rows.Err()
}
