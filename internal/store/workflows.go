package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var (
	ErrWorkflowInvalid = errors.New("invalid workflow receipt")
	ErrWorkflowChanged = errors.New("workflow receipt changed")
)

var workflowCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,95}$`)

// This schema contains only private effect receipts. Temporal owns scheduling
// and retries; opening an operator connection never claims or recovers work.
func (s *Store) ensureWorkflowSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workflow_operations(
id TEXT PRIMARY KEY, kind TEXT NOT NULL, station_id TEXT NOT NULL,
resource_id TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS workflow_pending ON workflow_operations(kind,status,created_at,id);
CREATE INDEX IF NOT EXISTS workflow_station_resource ON workflow_operations(station_id,resource_id);
CREATE INDEX IF NOT EXISTS workflow_generations ON workflow_operations(
coalesce(json_extract(data,'$.base_id'),id),coalesce(json_extract(data,'$.generation'),1));
CREATE TABLE IF NOT EXISTS workflow_stages(
operation_id TEXT NOT NULL REFERENCES workflow_operations(id), name TEXT NOT NULL,
status TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(operation_id,name));`)
	return err
}

func validWorkflowKey(value string) bool {
	return strings.TrimSpace(value) == value && value != "" && len(value) <= 256 && !strings.ContainsAny(value, "\x00\r\n")
}

func workflowJSON(value json.RawMessage) (json.RawMessage, error) {
	if len(value) == 0 {
		return nil, nil
	}
	var compact bytes.Buffer
	if json.Compact(&compact, value) != nil {
		return nil, ErrWorkflowInvalid
	}
	return json.RawMessage(compact.Bytes()), nil
}

func sameWorkflowJSON(left, right json.RawMessage) bool {
	left, leftErr := workflowJSON(left)
	right, rightErr := workflowJSON(right)
	if bytes.Equal(left, []byte("null")) {
		left = nil
	}
	if bytes.Equal(right, []byte("null")) {
		right = nil
	}
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

func workflow(ctx context.Context, q querier, id string) (domain.WorkflowOperation, error) {
	value, err := one[domain.WorkflowOperation](q.QueryRowContext(ctx, "SELECT data FROM workflow_operations WHERE id=?", id))
	return workflowIdentity(value), err
}

func workflowIdentity(value domain.WorkflowOperation) domain.WorkflowOperation {
	if value.BaseID == "" {
		value.BaseID = value.ID
	}
	if value.ReceiptID == "" {
		value.ReceiptID = value.BaseID
	}
	if value.Generation < 1 {
		value.Generation = 1
	}
	return value
}

func latestWorkflow(ctx context.Context, q querier, baseID string) (domain.WorkflowOperation, error) {
	value, err := one[domain.WorkflowOperation](q.QueryRowContext(ctx, `SELECT data FROM workflow_operations
WHERE coalesce(json_extract(data,'$.base_id'),id)=?
ORDER BY coalesce(json_extract(data,'$.generation'),1) DESC LIMIT 1`, baseID))
	return workflowIdentity(value), err
}

func workflowStage(ctx context.Context, q querier, operationID, name string) (domain.WorkflowStage, error) {
	return one[domain.WorkflowStage](q.QueryRowContext(ctx, "SELECT data FROM workflow_stages WHERE operation_id=? AND name=?", operationID, name))
}

func saveWorkflow(ctx context.Context, tx *sql.Tx, value domain.WorkflowOperation) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE workflow_operations SET status=?,data=? WHERE id=?", value.Status, raw, value.ID)
	return err
}

func saveWorkflowStage(ctx context.Context, tx *sql.Tx, value domain.WorkflowStage) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE workflow_stages SET status=?,data=? WHERE operation_id=? AND name=?", value.Status, raw, value.OperationID, value.Name)
	return err
}

// A closed infrastructure outcome can admit another bounded generation without
// mutating its old receipts or repeating completed effects.
func (s *Store) EnsureWorkflow(ctx context.Context, value domain.WorkflowOperation) (domain.WorkflowOperation, bool, error) {
	if !validWorkflowKey(value.ID) || !validWorkflowKey(value.Kind) || !validWorkflowKey(value.StationID) || !validWorkflowKey(value.ResourceID) || value.RetryRequestID != "" && !validWorkflowKey(value.RetryRequestID) {
		return domain.WorkflowOperation{}, false, ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.WorkflowOperation{}, false, err
	}
	defer tx.Rollback()
	baseID := value.ID
	if exact, exactErr := workflow(ctx, tx, value.ID); exactErr == nil {
		baseID = exact.BaseID
	} else if !errors.Is(exactErr, ErrNotFound) {
		return value, false, exactErr
	}
	prior, err := latestWorkflow(ctx, tx, baseID)
	if err == nil {
		if prior.Kind != value.Kind || prior.StationID != value.StationID || prior.ResourceID != value.ResourceID {
			return prior, false, ErrWorkflowChanged
		}
		// An explicit parent retry can reopen its exhausted child once. The
		// persisted request ID also fences redelivery after that child expires.
		explicitRetry := value.RetryRequestID != "" && prior.RetryRequestID != value.RetryRequestID
		if !workflowReopenable(prior, value.CreatedAt) || prior.Generation >= domain.MaxWorkflowGenerations && !explicitRetry {
			return prior, false, nil
		}
		value = workflowGeneration(value, prior, false)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return domain.WorkflowOperation{}, false, err
	}
	value = workflowIdentity(value)
	created, err := insertWorkflow(ctx, tx, value)
	if err != nil {
		return value, false, err
	}
	if prior.ID != "" {
		if err := reuseWorkflowStages(ctx, tx, prior.ID, created.ID); err != nil {
			return created, false, err
		}
	}
	return created, true, tx.Commit()
}

func workflowReopenable(value domain.WorkflowOperation, at time.Time) bool {
	if domain.WorkflowRejected(value.Status, value.Code) || value.Status == domain.WorkflowStatusReady || value.Status == domain.WorkflowStatusDone {
		return false
	}
	return domain.WorkflowRetryable(value.Status, value.Code) || !at.Before(value.Deadline)
}

func workflowGeneration(value, prior domain.WorkflowOperation, rejectedRetry bool) domain.WorkflowOperation {
	value.BaseID, value.ReceiptID, value.Generation = prior.BaseID, prior.ReceiptID, prior.Generation+1
	value.ID = domain.Hash("workflow-generation-v1", value.BaseID, strconv.Itoa(value.Generation))
	value.Status, value.Stage, value.Code, value.RetryAt = domain.WorkflowStatusPending, "", "", time.Time{}
	value.Result = prior.Result
	if rejectedRetry {
		value.ReceiptID, value.Result = value.ID, nil
	}
	value.UpdatedAt = value.CreatedAt
	return value
}

func insertWorkflow(ctx context.Context, tx *sql.Tx, value domain.WorkflowOperation) (domain.WorkflowOperation, error) {
	if value.Status == "" {
		value.Status = domain.WorkflowStatusPending
	}
	if !validWorkflowKey(value.Status) || value.SettingsVersion < 0 || value.CreatedAt.IsZero() || !value.Deadline.After(value.CreatedAt) || value.Code != "" && !workflowCode.MatchString(value.Code) {
		return value, ErrWorkflowInvalid
	}
	var err error
	value.Input, err = workflowJSON(value.Input)
	if err == nil {
		value.Result, err = workflowJSON(value.Result)
	}
	if err != nil {
		return value, err
	}
	value.CreatedAt, value.Deadline = value.CreatedAt.UTC(), value.Deadline.UTC()
	if value.UpdatedAt.IsZero() {
		value.UpdatedAt = value.CreatedAt
	} else {
		value.UpdatedAt = value.UpdatedAt.UTC()
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data) VALUES(?,?,?,?,?,?,?)", value.ID, value.Kind, value.StationID, value.ResourceID, value.Status, value.CreatedAt.Format(sqlTimeLayout), raw)
	if err != nil {
		return value, err
	}
	return value, nil
}

func reuseWorkflowStages(ctx context.Context, tx *sql.Tx, previousID, nextID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO workflow_stages(operation_id,name,status,data)
SELECT ?,name,status,json_set(data,'$.operation_id',?) FROM workflow_stages
WHERE operation_id=? AND status='done'`, nextID, nextID, previousID)
	return err
}

func (s *Store) Workflow(ctx context.Context, id string) (domain.WorkflowOperation, error) {
	return workflow(ctx, s.db, id)
}

func (s *Store) LatestWorkflow(ctx context.Context, id string) (domain.WorkflowOperation, error) {
	value, err := workflow(ctx, s.db, id)
	if err != nil {
		return value, err
	}
	return latestWorkflow(ctx, s.db, value.BaseID)
}

// DialogueWorkflowChildren includes children not yet acknowledged in the
// parent's result. Match the exact parent occurrence, never a later retry.
func (s *Store) DialogueWorkflowChildren(ctx context.Context, parent domain.WorkflowOperation) ([]domain.WorkflowOperation, error) {
	values, err := many[domain.WorkflowOperation](ctx, s.db, `SELECT data FROM workflow_operations
WHERE kind='dialogue' AND station_id=? AND resource_id=? AND json_extract(data,'$.input.parent_id')=?
ORDER BY created_at,id`, parent.StationID, parent.ResourceID, parent.ID)
	for i := range values {
		values[i] = workflowIdentity(values[i])
	}
	return values, err
}

// Authorization belongs to the API. This explicit retry also permits a new
// editorial attempt after rejection, with a fresh receipt lineage.
func (s *Store) RetryWorkflow(ctx context.Context, id string, at, deadline time.Time) (domain.WorkflowOperation, bool, error) {
	if at.IsZero() || !deadline.After(at) {
		return domain.WorkflowOperation{}, false, ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.WorkflowOperation{}, false, err
	}
	defer tx.Rollback()
	prior, err := workflow(ctx, tx, id)
	if err != nil {
		return prior, false, err
	}
	latest, err := latestWorkflow(ctx, tx, prior.BaseID)
	if err != nil {
		return prior, false, err
	}
	if latest.ID != prior.ID || !domain.WorkflowStatusClosed(prior.Status) && at.Before(prior.Deadline) || prior.Status == domain.WorkflowStatusReady || prior.Status == domain.WorkflowStatusDone {
		return latest, false, nil
	}
	value := prior
	value.RetryRequestID = prior.ID
	value.CreatedAt, value.Deadline = at.UTC(), deadline.UTC()
	rejected := domain.WorkflowRejected(prior.Status, prior.Code)
	value = workflowGeneration(value, prior, rejected)
	value, err = insertWorkflow(ctx, tx, value)
	if err != nil {
		return value, false, err
	}
	if !rejected {
		if err := reuseWorkflowStages(ctx, tx, prior.ID, value.ID); err != nil {
			return value, false, err
		}
	}
	return value, true, tx.Commit()
}

// PromoteWorkflow lets an explicit listener join optional station work without
// changing its frozen input, deadline, completed effects or attempt allowance.
func (s *Store) PromoteWorkflow(ctx context.Context, id string, at time.Time) (domain.WorkflowOperation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.WorkflowOperation{}, err
	}
	defer tx.Rollback()
	value, err := workflow(ctx, tx, id)
	if err != nil {
		return value, err
	}
	if !value.Background || domain.WorkflowStatusClosed(value.Status) {
		return value, nil
	}
	value.Background = false
	value.UpdatedAt = at.UTC()
	if err := saveWorkflow(ctx, tx, value); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func (s *Store) SetWorkflowState(ctx context.Context, id, status, stage, code string, result json.RawMessage, at time.Time) error {
	if !validWorkflowKey(status) || stage != "" && !validWorkflowKey(stage) || code != "" && !workflowCode.MatchString(code) || at.IsZero() {
		return ErrWorkflowInvalid
	}
	result, err := workflowJSON(result)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	value, err := workflow(ctx, tx, id)
	if err != nil {
		return err
	}
	if value.Status == status && value.Stage == stage && value.Code == code && sameWorkflowJSON(value.Result, result) {
		return nil
	}
	if domain.WorkflowStatusClosed(value.Status) {
		return ErrWorkflowChanged
	}
	value.Status, value.Stage, value.Code, value.Result, value.UpdatedAt = status, stage, code, result, at.UTC()
	value.RetryAt = time.Time{}
	if err = saveWorkflow(ctx, tx, value); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetWorkflowWaiting(ctx context.Context, id, stage, code string, retryAt, at time.Time) error {
	if stage != "" && !validWorkflowKey(stage) || !workflowCode.MatchString(code) || at.IsZero() || retryAt.IsZero() {
		return ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	value, err := workflow(ctx, tx, id)
	if err != nil {
		return err
	}
	if domain.WorkflowStatusClosed(value.Status) {
		return ErrWorkflowChanged
	}
	value.Status, value.Stage, value.Code = domain.WorkflowStatusWaiting, stage, code
	value.RetryAt, value.UpdatedAt = retryAt.UTC(), at.UTC()
	if err := saveWorkflow(ctx, tx, value); err != nil {
		return err
	}
	return tx.Commit()
}

// ListPendingWorkflows is an internal reconciliation read; it starts no work.
func (s *Store) ListPendingWorkflows(ctx context.Context, kind string, limit int, at ...time.Time) ([]domain.WorkflowOperation, error) {
	now := time.Now().UTC()
	if len(at) > 0 {
		now = at[0]
	}
	return s.ListPendingWorkflowsAfter(ctx, kind, limit, now, "")
}

func (s *Store) ListPendingWorkflowsAfter(ctx context.Context, kind string, limit int, at time.Time, afterID string) ([]domain.WorkflowOperation, error) {
	if limit < 1 {
		limit = 100
	}
	args := []any{kind, at.UTC().Format(time.RFC3339Nano)}
	closed := domain.ClosedWorkflowStatuses()
	for _, status := range closed {
		args = append(args, status)
	}
	query := `SELECT data FROM workflow_operations
WHERE kind=? AND julianday(json_extract(data,'$.deadline'))>julianday(?)
AND status NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(closed)), ",") + `)`
	if afterID != "" {
		query += ` AND (created_at,id)>(SELECT created_at,id FROM workflow_operations WHERE id=?)`
		args = append(args, afterID)
	}
	query += ` ORDER BY created_at,id LIMIT ?`
	args = append(args, min(limit, 100))
	values, err := many[domain.WorkflowOperation](ctx, s.db, query, args...)
	for i := range values {
		values[i] = workflowIdentity(values[i])
	}
	return values, err
}

type WorkflowCounts struct {
	Pending int `json:"pending"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
}

// WorkflowHealth contains aggregates only, without loading private inputs,
// results or resource identities. Ages start at admission, not the last retry.
type WorkflowHealth struct {
	Operations    WorkflowCounts
	OldestPending *time.Time
	OldestRunning *time.Time
	OldestWaiting *time.Time
}

func (s *Store) WorkflowHealth(ctx context.Context) (WorkflowHealth, error) {
	var health WorkflowHealth
	rows, err := s.db.QueryContext(ctx, `SELECT status,count(*),min(created_at) FROM workflow_operations
WHERE status IN ('pending','running','waiting') GROUP BY status`)
	if err != nil {
		return health, err
	}
	defer rows.Close()
	for rows.Next() {
		var status, createdAt string
		var count int
		if err := rows.Scan(&status, &count, &createdAt); err != nil {
			return health, err
		}
		oldest, err := time.Parse(sqlTimeLayout, createdAt)
		if err != nil {
			return health, err
		}
		switch status {
		case "pending":
			health.Operations.Pending, health.OldestPending = count, &oldest
		case "running":
			health.Operations.Running, health.OldestRunning = count, &oldest
		case "waiting":
			health.Operations.Waiting, health.OldestWaiting = count, &oldest
		}
	}
	return health, rows.Err()
}

// EnsureWorkflowStage pins the stage input, rendering policy and transport
// budget. Re-delivery returns the saved claim/result and frozen policy, even
// if a caller supplies a different policy or larger budget.
func (s *Store) EnsureWorkflowStage(ctx context.Context, value domain.WorkflowStage) (domain.WorkflowStage, bool, error) {
	if !validWorkflowKey(value.OperationID) || !validWorkflowKey(value.Name) {
		return value, false, ErrWorkflowInvalid
	}
	input, err := workflowJSON(value.Input)
	if err != nil {
		return value, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, false, err
	}
	defer tx.Rollback()
	prior, err := workflowStage(ctx, tx, value.OperationID, value.Name)
	if err == nil {
		if !sameWorkflowJSON(prior.Input, input) {
			return prior, false, ErrWorkflowChanged
		}
		return prior, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return value, false, err
	}
	operation, err := workflow(ctx, tx, value.OperationID)
	if err != nil {
		return value, false, err
	}
	if domain.WorkflowStatusClosed(operation.Status) {
		return value, false, ErrWorkflowChanged
	}
	if value.MaxAttempts < 0 {
		return value, false, ErrWorkflowInvalid
	}
	value.Input, value.Output = input, nil
	value.Status, value.Claim, value.Code, value.Attempts = "pending", "", "", 0
	if value.UpdatedAt.IsZero() {
		value.UpdatedAt = operation.CreatedAt
	} else {
		value.UpdatedAt = value.UpdatedAt.UTC()
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value, false, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO workflow_stages(operation_id,name,status,data) VALUES(?,?,?,?)", value.OperationID, value.Name, value.Status, raw)
	if err != nil {
		return value, false, err
	}
	return value, true, tx.Commit()
}

func (s *Store) WorkflowStage(ctx context.Context, operationID, name string) (domain.WorkflowStage, error) {
	return workflowStage(ctx, s.db, operationID, name)
}

func (s *Store) ClaimWorkflowStage(ctx context.Context, operationID, name, claim string, at time.Time) (domain.WorkflowStage, bool, error) {
	if !validWorkflowKey(claim) || at.IsZero() {
		return domain.WorkflowStage{}, false, ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.WorkflowStage{}, false, err
	}
	defer tx.Rollback()
	value, err := workflowStage(ctx, tx, operationID, name)
	if err != nil {
		return value, false, err
	}
	if value.Status == "done" || value.Status == "failed" {
		return value, false, nil
	}
	operation, err := workflow(ctx, tx, operationID)
	if err != nil {
		return value, false, err
	}
	if domain.WorkflowStatusClosed(operation.Status) {
		return value, false, ErrWorkflowChanged
	}
	if !at.Before(operation.Deadline) {
		return value, false, workflowDenial("workflow_deadline_exceeded")
	}
	if value.Status == "running" {
		if value.Claim == claim {
			return value, false, nil
		}
	} else if value.Status != "pending" && value.Status != "interrupted" {
		return value, false, ErrWorkflowChanged
	}
	if value.Attempts >= value.MaxAttempts {
		value.Claim, value.Status, value.Code, value.UpdatedAt = claim, "failed", "workflow_attempts_exhausted", at.UTC()
		if err = saveWorkflowStage(ctx, tx, value); err != nil {
			return value, false, err
		}
		return value, false, tx.Commit()
	}
	value.Claim, value.Status, value.Code, value.UpdatedAt = claim, "running", "", at.UTC()
	if err = saveWorkflowStage(ctx, tx, value); err != nil {
		return value, false, err
	}
	return value, true, tx.Commit()
}

func (s *Store) CompleteWorkflowStage(ctx context.Context, operationID, name, claim string, output json.RawMessage, at time.Time) error {
	output, err := workflowJSON(output)
	if err != nil {
		return err
	}
	return s.finishWorkflowStage(ctx, operationID, name, claim, "done", "", output, at)
}

func (s *Store) FailWorkflowStage(ctx context.Context, operationID, name, claim, code string, at time.Time) error {
	if !workflowCode.MatchString(code) {
		return ErrWorkflowInvalid
	}
	return s.finishWorkflowStage(ctx, operationID, name, claim, "failed", code, nil, at)
}

// RetryWorkflowStage records a confirmed retryable response, never an uncertain
// timeout or lost response. Only the caller that received that response can
// release its claim. Temporal schedules the next activity; the original budget
// and deadline remain authoritative for its next dispatch.
func (s *Store) RetryWorkflowStage(ctx context.Context, operationID, name, claim, code string, at time.Time) error {
	if !validWorkflowKey(claim) || !workflowCode.MatchString(code) || at.IsZero() {
		return ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	value, err := workflowStage(ctx, tx, operationID, name)
	if err != nil {
		return err
	}
	if value.Claim != claim {
		return ErrWorkflowChanged
	}
	if value.Status == "pending" && value.Code == code {
		return nil
	}
	if value.Status != "running" {
		return ErrWorkflowChanged
	}
	operation, err := workflow(ctx, tx, operationID)
	if err != nil {
		return err
	}
	if domain.WorkflowStatusClosed(operation.Status) {
		return ErrWorkflowChanged
	}
	value.Status, value.Code, value.UpdatedAt = "pending", code, at.UTC()
	if err = saveWorkflowStage(ctx, tx, value); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) finishWorkflowStage(ctx context.Context, operationID, name, claim, status, code string, output json.RawMessage, at time.Time) error {
	if !validWorkflowKey(claim) || at.IsZero() {
		return ErrWorkflowInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	value, err := workflowStage(ctx, tx, operationID, name)
	if err != nil {
		return err
	}
	if value.Claim != claim {
		return ErrWorkflowChanged
	}
	if value.Status == status && value.Code == code && sameWorkflowJSON(value.Output, output) {
		return nil
	}
	if value.Status != "running" {
		return ErrWorkflowChanged
	}
	value.Status, value.Code, value.Output, value.UpdatedAt = status, code, output, at.UTC()
	if err = saveWorkflowStage(ctx, tx, value); err != nil {
		return err
	}
	return tx.Commit()
}

func workflowDenial(code string) *usage.AdmissionError {
	message := "This workflow stage no longer matches its saved execution."
	switch code {
	case "workflow_attempts_exhausted":
		message = "This stage has reached its saved provider attempt limit."
	case "workflow_deadline_exceeded":
		message = "This operation has reached its original deadline."
	}
	return &usage.AdmissionError{Code: code, Message: message}
}

// reserveWorkflowAttempt runs inside ReserveAttempt's existing transaction.
// A reservation insertion or commit failure rolls this counter back too.
func reserveWorkflowAttempt(ctx context.Context, tx *sql.Tx, paid usage.Operation, at time.Time) error {
	scope, tracked := usage.WorkflowStageFromContext(ctx)
	if !tracked {
		return nil
	}
	operation, err := workflow(ctx, tx, scope.OperationID)
	if errors.Is(err, ErrNotFound) {
		return workflowDenial("workflow_changed")
	}
	if err != nil {
		return err
	}
	if operation.StationID != paid.StationID || domain.WorkflowStatusClosed(operation.Status) {
		return workflowDenial("workflow_changed")
	}
	if !at.Before(operation.Deadline) {
		return workflowDenial("workflow_deadline_exceeded")
	}
	if operation.SettingsVersion != 0 {
		var version int
		err := tx.QueryRowContext(ctx, "SELECT coalesce(json_extract(data,'$.settings_version'),0) FROM channels WHERE id=?", operation.StationID).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) || err == nil && version != operation.SettingsVersion {
			return workflowDenial("workflow_changed")
		}
		if err != nil {
			return err
		}
	}
	stage, err := workflowStage(ctx, tx, scope.OperationID, scope.Name)
	if errors.Is(err, ErrNotFound) {
		return workflowDenial("workflow_changed")
	}
	if err != nil {
		return err
	}
	if stage.Status != "running" || scope.Claim == "" || stage.Claim != scope.Claim {
		return workflowDenial("workflow_changed")
	}
	if stage.Attempts >= stage.MaxAttempts {
		return workflowDenial("workflow_attempts_exhausted")
	}
	stage.Attempts++
	stage.UpdatedAt = at.UTC()
	return saveWorkflowStage(ctx, tx, stage)
}
