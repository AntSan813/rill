package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func workflowRequest(id string) domain.WorkflowOperation {
	return domain.WorkflowOperation{ID: id, Kind: "station_preparation", StationID: "alice-station", ResourceID: "story", Status: "pending", CreatedAt: admissionAt, Deadline: admissionAt.Add(10 * time.Minute), Input: json.RawMessage(`{"evidence":"private frozen input"}`)}
}

func workflowStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workflows.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func ensureWorkflow(t *testing.T, db *store.Store, id string) domain.WorkflowOperation {
	t.Helper()
	value, _, err := db.EnsureWorkflow(context.Background(), workflowRequest(id))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestWorkflowHealthAggregatesAllActiveReceiptsFromAdmissionTime(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	empty, err := db.WorkflowHealth(ctx)
	if err != nil || empty.Operations != (store.WorkflowCounts{}) || empty.OldestPending != nil || empty.OldestRunning != nil || empty.OldestWaiting != nil {
		t.Fatal("empty workflow observations were inferred", empty, err)
	}
	for i := range 105 {
		request := workflowRequest(fmt.Sprintf("pending-%03d", i))
		request.CreatedAt = admissionAt.Add(time.Duration(i) * time.Second)
		if _, _, err := db.EnsureWorkflow(ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	for i, status := range []string{"running", "running", "waiting", "ready", "done", "failed", "interrupted", "canceled", "superseded", "rejected"} {
		request := workflowRequest(fmt.Sprintf("state-%d", i))
		request.Status = status
		request.CreatedAt = admissionAt.Add(-time.Duration(i+1) * time.Minute)
		request.UpdatedAt = admissionAt.Add(time.Minute)
		if _, _, err := db.EnsureWorkflow(ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetWorkflowState(ctx, "pending-000", "pending", "planning", "", nil, admissionAt.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	health, err := db.WorkflowHealth(ctx)
	if err != nil || health.Operations != (store.WorkflowCounts{Pending: 105, Running: 2, Waiting: 1}) {
		t.Fatal("health used dispatcher batch limit or counted terminal work", health, err)
	}
	if health.OldestPending == nil || !health.OldestPending.Equal(admissionAt) || health.OldestRunning == nil || !health.OldestRunning.Equal(admissionAt.Add(-2*time.Minute)) || health.OldestWaiting == nil || !health.OldestWaiting.Equal(admissionAt.Add(-3*time.Minute)) {
		t.Fatal("health ages used retry/updated clock or the wrong oldest receipt", health)
	}
}

func ensureWorkflowStage(t *testing.T, db *store.Store, id, name string, attempts int) domain.WorkflowStage {
	t.Helper()
	value, _, err := db.EnsureWorkflowStage(context.Background(), domain.WorkflowStage{OperationID: id, Name: name, Input: json.RawMessage(`{"draft":"private input"}`), MaxAttempts: attempts})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func claimWorkflowStage(t *testing.T, db *store.Store, id, name, claim string) domain.WorkflowStage {
	t.Helper()
	value, execute, err := db.ClaimWorkflowStage(context.Background(), id, name, claim, admissionAt)
	if err != nil || !execute {
		t.Fatal("stage did not admit its first execution", value, execute, err)
	}
	return value
}

func TestWorkflowPromotionPreservesFrozenInputDeadlineAndCompletedEffects(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	request := workflowRequest("optional-promotion")
	request.Background = true
	before, _, err := db.EnsureWorkflow(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	ensureWorkflowStage(t, db, before.ID, "draft", 2)
	claimWorkflowStage(t, db, before.ID, "draft", "one-claim")
	output := json.RawMessage(`{"private":"saved draft"}`)
	if err := db.CompleteWorkflowStage(ctx, before.ID, "draft", "one-claim", output, admissionAt); err != nil {
		t.Fatal(err)
	}
	promoted, err := db.PromoteWorkflow(ctx, before.ID, admissionAt.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Background || string(promoted.Input) != string(before.Input) || !promoted.Deadline.Equal(before.Deadline) {
		t.Fatal("promotion replaced frozen operation")
	}
	again, created, err := db.EnsureWorkflow(ctx, request)
	if err != nil || created || again.Background {
		t.Fatal("background retry demoted/replaced explicit work", err)
	}
	stage, err := db.WorkflowStage(ctx, before.ID, "draft")
	if err != nil || stage.Status != "done" || string(stage.Output) != string(output) || stage.MaxAttempts != 2 {
		t.Fatal("promotion lost completed work/budget", err)
	}
}

func TestWorkflowConcurrentEnsureFreezesOneInputAndIdentity(t *testing.T) {
	db, _ := workflowStore(t)
	type receipt struct {
		value   domain.WorkflowOperation
		created bool
		err     error
	}
	results := make(chan receipt, 16)
	var group sync.WaitGroup
	for i := range 16 {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			request := workflowRequest("same-request")
			request.Input = json.RawMessage(fmt.Sprintf(`{"contender":%d}`, i))
			request.Deadline = request.Deadline.Add(time.Duration(i) * time.Minute)
			value, created, err := db.EnsureWorkflow(context.Background(), request)
			results <- receipt{value, created, err}
		}(i)
	}
	group.Wait()
	close(results)
	var created int
	var original domain.WorkflowOperation
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.created {
			created++
		}
		if original.ID == "" {
			original = result.value
		}
		if domain.JSONHash(original) != domain.JSONHash(result.value) {
			t.Fatal("same operation returned different frozen inputs", original, result.value)
		}
	}
	if created != 1 {
		t.Fatal("concurrent requests created more than one operation", created)
	}
	for _, change := range []func(*domain.WorkflowOperation){
		func(value *domain.WorkflowOperation) { value.Kind = "creator_generation" },
		func(value *domain.WorkflowOperation) { value.StationID = "bob-station" },
		func(value *domain.WorkflowOperation) { value.ResourceID = "other-story" },
	} {
		request := original
		change(&request)
		if _, _, err := db.EnsureWorkflow(context.Background(), request); !errors.Is(err, store.ErrWorkflowChanged) {
			t.Fatal("operation identity could be rebound", err)
		}
	}
}

func TestWorkflowReopenRetainsRunningAndCompletedReceiptsWithoutRecovery(t *testing.T) {
	db, path := workflowStore(t)
	op := ensureWorkflow(t, db, "retained")
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimed := claimWorkflowStage(t, db, op.ID, "write", "activity-one")
	second, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	read, err := second.WorkflowStage(context.Background(), op.ID, "write")
	if err != nil || domain.JSONHash(read) != domain.JSONHash(claimed) {
		t.Fatal("opening another connection recovered or changed active work", read, err)
	}
	output := json.RawMessage(`{"draft_id":"private-draft-one"}`)
	if err := second.CompleteWorkflowStage(context.Background(), op.ID, "write", claimed.Claim, output, admissionAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	result := json.RawMessage(`{"publication_id":"immutable-publication"}`)
	if err := second.SetWorkflowState(context.Background(), op.ID, "ready", "record", "", result, admissionAt.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	second.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	request := workflowRequest(op.ID)
	request.Input, request.Deadline = json.RawMessage(`{"replacement":true}`), admissionAt.Add(24*time.Hour)
	retained, created, err := reopened.EnsureWorkflow(context.Background(), request)
	if err != nil || created || retained.Status != "ready" || !retained.Deadline.Equal(op.Deadline) || string(retained.Input) != string(op.Input) || string(retained.Result) != string(result) {
		t.Fatal("retry replaced the exact successful receipt", retained, created, err)
	}
	stage, execute, err := reopened.ClaimWorkflowStage(context.Background(), op.ID, "write", "activity-retry", admissionAt.Add(24*time.Hour))
	if err != nil || execute || stage.Status != "done" || string(stage.Output) != string(output) {
		t.Fatal("replayed completed stage started new work", stage, execute, err)
	}
}

func TestWorkflowClaimsAreSingleDeliveryAndNoAttemptReclaimsFenceOldExecutor(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "claim-fence")
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	var group sync.WaitGroup
	var mu sync.Mutex
	executions := 0
	for range 12 {
		group.Add(1)
		go func() {
			defer group.Done()
			_, execute, err := db.ClaimWorkflowStage(context.Background(), op.ID, "write", "same-activity", admissionAt)
			if err != nil {
				t.Error(err)
			}
			if execute {
				mu.Lock()
				executions++
				mu.Unlock()
			}
		}()
	}
	group.Wait()
	if executions != 1 {
		t.Fatal("duplicate delivery executed the same claim", executions)
	}
	reclaimed, execute, err := db.ClaimWorkflowStage(context.Background(), op.ID, "write", "new-activity", admissionAt.Add(time.Second))
	if err != nil || !execute || reclaimed.Attempts != 0 || reclaimed.Claim != "new-activity" {
		t.Fatal("undispatched stage could not be reclaimed", reclaimed, execute, err)
	}
	old := usage.WithWorkflowStage(context.Background(), op.ID, "write", "same-activity")
	_, err = db.ReserveAttempt(old, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	missingClaim := usage.WithWorkflowStage(context.Background(), op.ID, "write")
	_, err = db.ReserveAttempt(missingClaim, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	current := usage.WithWorkflowStage(context.Background(), op.ID, "write", "new-activity")
	if _, err := db.ReserveAttempt(current, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal("current claim could not dispatch", err)
	}
}

func TestWorkflowChargedUncertainClaimRetainsChargeAndRetriesWithinBudget(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "uncertain")
	ensureWorkflowStage(t, db, op.ID, "write", 5)
	claimWorkflowStage(t, db, op.ID, "write", "lost-activity")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "lost-activity")
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	value, execute, err := reopened.ClaimWorkflowStage(context.Background(), op.ID, "write", "retried-activity", admissionAt.Add(time.Minute))
	if err != nil || !execute || value.Status != "running" || value.Attempts != 1 || value.Claim != "retried-activity" {
		t.Fatal("uncertain provider attempt prevented bounded redelivery", value, execute, err)
	}
	_, err = reopened.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	if _, err := reopened.ReserveAttempt(usage.WithWorkflowStage(context.Background(), op.ID, "write", "retried-activity"), operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal("bounded redelivery could not reserve another spent attempt", err)
	}
	if err := reopened.CompleteWorkflowStage(context.Background(), op.ID, "write", "lost-activity", json.RawMessage(`{"late":true}`), admissionAt.Add(time.Minute)); !errors.Is(err, store.ErrWorkflowChanged) {
		t.Fatal("late callback revived an interrupted stage", err)
	}
	if err := reopened.RetryWorkflowStage(context.Background(), op.ID, "write", "lost-activity", "provider_busy", admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
		t.Fatal("uncertain stage entered known-safe retry", err)
	}
	report, err := reopened.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 2 || report.Totals.Unresolved != 2 {
		t.Fatal("interruption lost or duplicated a reservation", report, err)
	}
}

func TestWorkflowExpiredGenerationReusesFinishedReceipts(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	op := ensureWorkflow(t, db, "expired-generation")
	ensureWorkflowStage(t, db, op.ID, "draft", 2)
	claimWorkflowStage(t, db, op.ID, "draft", "draft-claim")
	paid := usage.WithWorkflowStage(ctx, op.ID, "draft", "draft-claim")
	if _, err := db.ReserveAttempt(paid, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	output := json.RawMessage(`{"draft":"finished private work"}`)
	if err := db.CompleteWorkflowStage(ctx, op.ID, "draft", "draft-claim", output, admissionAt); err != nil {
		t.Fatal(err)
	}
	ensureWorkflowStage(t, db, op.ID, "review", 2)
	claimWorkflowStage(t, db, op.ID, "review", "review-claim")
	if err := db.FailWorkflowStage(ctx, op.ID, "review", "review-claim", "provider_busy", admissionAt); err != nil {
		t.Fatal(err)
	}
	result := json.RawMessage(`{"publication_id":"frozen-publication"}`)
	if err := db.SetWorkflowState(ctx, op.ID, "expired", "review", "workflow_deadline_exceeded", result, op.Deadline); err != nil {
		t.Fatal(err)
	}
	request := workflowRequest(op.ID)
	request.CreatedAt, request.Deadline = op.Deadline, op.Deadline.Add(6*time.Hour)
	next, created, err := db.EnsureWorkflow(ctx, request)
	if err != nil || !created || next.ID == op.ID || next.Status != "pending" || string(next.Result) != string(result) {
		t.Fatal("expired operation did not reopen with its publication", next, created, err)
	}
	draft, execute, err := db.ClaimWorkflowStage(ctx, next.ID, "draft", "new-claim", request.CreatedAt)
	if err != nil || execute || draft.Status != "done" || string(draft.Output) != string(output) {
		t.Fatal("generation repeated a completed paid stage", draft, execute, err)
	}
	if _, err := db.WorkflowStage(ctx, next.ID, "review"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("generation inherited an unfinished stage budget", err)
	}
	prior, err := db.Workflow(ctx, op.ID)
	if err != nil || prior.Status != "expired" || !prior.Deadline.Equal(op.Deadline) {
		t.Fatal("generation rewrote the previous operation", prior, err)
	}
	report, err := db.ProductionReport(ctx)
	if err != nil || report.Totals.Charged != 1 {
		t.Fatal("receipt reuse purchased another provider call", report, err)
	}
}

func TestWorkflowDispatcherSkipsExpiredBeforeLimit(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	for i := range 101 {
		ensureWorkflow(t, db, fmt.Sprintf("expired-%03d", i))
	}
	now := time.Now().UTC()
	request := workflowRequest("live-operation")
	request.CreatedAt, request.Deadline = now, now.Add(time.Hour)
	if _, _, err := db.EnsureWorkflow(ctx, request); err != nil {
		t.Fatal(err)
	}
	pending, err := db.ListPendingWorkflows(ctx, request.Kind, 100)
	if err != nil || len(pending) != 1 || pending[0].ID != request.ID {
		t.Fatal("expired rows starved a live dispatcher row", len(pending), err)
	}
}

func TestWorkflowStageCommitIsExactAndTerminalReceiptsCannotReset(t *testing.T) {
	for _, terminal := range []string{"ready", "done", "failed", "rejected", "interrupted"} {
		t.Run(terminal, func(t *testing.T) {
			db, _ := workflowStore(t)
			op := ensureWorkflow(t, db, "terminal")
			original := ensureWorkflowStage(t, db, op.ID, "write", 3)
			claimWorkflowStage(t, db, op.ID, "write", "one")
			output := json.RawMessage(`{"draft_id":"one"}`)
			if err := db.CompleteWorkflowStage(context.Background(), op.ID, "write", "one", output, admissionAt); err != nil {
				t.Fatal(err)
			}
			if err := db.CompleteWorkflowStage(context.Background(), op.ID, "write", "one", json.RawMessage("{ \"draft_id\": \"one\" }"), admissionAt.Add(time.Hour)); err != nil {
				t.Fatal("exact commit replay failed", err)
			}
			for _, test := range []struct {
				claim  string
				output json.RawMessage
			}{{"one", json.RawMessage(`{"draft_id":"two"}`)}, {"other", output}} {
				if err := db.CompleteWorkflowStage(context.Background(), op.ID, "write", test.claim, test.output, admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
					t.Fatal("conflicting completion replaced an immutable output", err)
				}
			}
			if err := db.RetryWorkflowStage(context.Background(), op.ID, "write", "one", "provider_busy", admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
				t.Fatal("completed stage could enter another retry", err)
			}
			original.MaxAttempts = 99
			retained, created, err := db.EnsureWorkflowStage(context.Background(), original)
			if err != nil || created || retained.MaxAttempts != 3 || retained.Status != "done" || string(retained.Output) != string(output) {
				t.Fatal("stage ensure reset completion or budget", retained, created, err)
			}
			original.Input = json.RawMessage(`{"replacement":"evidence"}`)
			if _, _, err := db.EnsureWorkflowStage(context.Background(), original); !errors.Is(err, store.ErrWorkflowChanged) {
				t.Fatal("same stage accepted changed inputs", err)
			}
			if err := db.SetWorkflowState(context.Background(), op.ID, terminal, "write", "", output, admissionAt); err != nil {
				t.Fatal(err)
			}
			if err := db.SetWorkflowState(context.Background(), op.ID, terminal, "write", "", output, admissionAt.Add(time.Hour)); err != nil {
				t.Fatal("exact terminal state replay failed", err)
			}
			if err := db.SetWorkflowState(context.Background(), op.ID, "running", "review", "", nil, admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
				t.Fatal("terminal operation regressed", err)
			}
			if _, _, err := db.EnsureWorkflowStage(context.Background(), domain.WorkflowStage{OperationID: op.ID, Name: "replacement", Input: json.RawMessage(`{}`), MaxAttempts: 3}); !errors.Is(err, store.ErrWorkflowChanged) {
				t.Fatal("terminal operation accepted a new effect", err)
			}
		})
	}
}

func TestWorkflowKnownTransientRetryPreservesAttemptsDeadlineAndBudget(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "confirmed-transient")
	ensureWorkflowStage(t, db, op.ID, "review", 2)
	claimWorkflowStage(t, db, op.ID, "review", "attempt-one")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "review", "attempt-one")
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	if err := db.RetryWorkflowStage(context.Background(), op.ID, "review", "attempt-one", "provider_busy", admissionAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	pending, err := db.WorkflowStage(context.Background(), op.ID, "review")
	if err != nil || pending.Status != "pending" || pending.Attempts != 1 || pending.MaxAttempts != 2 || pending.Code != "provider_busy" {
		t.Fatal("known retry reset spent work", pending, err)
	}
	_, err = db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	retry, execute, err := db.ClaimWorkflowStage(context.Background(), op.ID, "review", "attempt-two", admissionAt.Add(2*time.Second))
	if err != nil || !execute || retry.Attempts != 1 {
		t.Fatal("confirmed transient could not be claimed safely", retry, execute, err)
	}
	ctx = usage.WithWorkflowStage(context.Background(), op.ID, "review", "attempt-two")
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_attempts_exhausted")
	saved, err := db.Workflow(context.Background(), op.ID)
	if err != nil || !saved.Deadline.Equal(op.Deadline) {
		t.Fatal("retry moved the original deadline", saved, err)
	}
	if err := db.CompleteWorkflowStage(ctx, op.ID, "review", "attempt-two", json.RawMessage(`{"approved":true}`), admissionAt); err != nil {
		t.Fatal(err)
	}
	if err := db.RetryWorkflowStage(ctx, op.ID, "review", "attempt-two", "provider_busy", admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
		t.Fatal("completed retry dispatched another review", err)
	}
}

func TestWorkflowEveryReservedTransportSharesOnePersistentCap(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "bounded")
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimWorkflowStage(t, db, op.ID, "write", "one")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "one")
	var group sync.WaitGroup
	results := make(chan error, 20)
	for range 20 {
		group.Add(1)
		go func() {
			defer group.Done()
			// Adapter/Temporal retries can both restart their local numbering.
			// Only the persisted counter determines remaining admission.
			_, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{})
			results <- err
		}()
	}
	group.Wait()
	close(results)
	admitted := 0
	for err := range results {
		if err == nil {
			admitted++
		} else {
			requireBlocked(t, err, "workflow_attempts_exhausted")
		}
	}
	stage, err := db.WorkflowStage(ctx, op.ID, "write")
	if err != nil || admitted != 3 || stage.Attempts != 3 || stage.MaxAttempts != 3 {
		t.Fatal("transport retries bypassed the operation cap", admitted, stage, err)
	}
	report, err := db.ProductionReport(ctx)
	if err != nil || report.Totals.Charged != 3 {
		t.Fatal("attempt counter and provider ledger diverged", report, err)
	}
}

func TestWorkflowFailedStageRetainsConsumedBudgetAndCannotRestart(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "permanent-failure")
	original := ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimWorkflowStage(t, db, op.ID, "write", "one")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "one")
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	if err := db.FailWorkflowStage(ctx, op.ID, "write", "one", "provider_refused", admissionAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	original.MaxAttempts = 99
	retained, created, err := db.EnsureWorkflowStage(ctx, original)
	if err != nil || created || retained.Status != "failed" || retained.Attempts != 1 || retained.MaxAttempts != 3 || retained.Code != "provider_refused" {
		t.Fatal("failure receipt lost or reset its spent budget", retained, created, err)
	}
	_, execute, err := db.ClaimWorkflowStage(ctx, op.ID, "write", "new", admissionAt.Add(time.Minute))
	if err != nil || execute {
		t.Fatal("permanent failure could be purchased again", execute, err)
	}
	_, err = db.ReserveAttempt(ctx, operation(op.StationID), 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	if err := db.RetryWorkflowStage(ctx, op.ID, "write", "one", "provider_busy", admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
		t.Fatal("permanent failure entered automatic retry", err)
	}
	report, err := db.ProductionReport(ctx)
	if err != nil || report.Totals.Charged != 1 || report.Totals.Unresolved != 1 {
		t.Fatal("failure erased its original charge", report, err)
	}
}

func TestWorkflowAdmissionDenialAndInsertionFailureDoNotConsumeStageBudget(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "atomic-budget")
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimWorkflowStage(t, db, op.ID, "write", "one")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "one")
	policy, _ := db.ProductionPolicy(ctx)
	policy.Stopped = true
	policy, err := db.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "production_stopped")
	policy.Stopped = false
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	bad := operation(op.StationID)
	bad.RequestTokens = nil
	_, err = db.ReserveAttempt(ctx, bad, 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "cost_bound_unavailable")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER reject_workflow_charge BEFORE INSERT ON usage_events BEGIN SELECT RAISE(ABORT,'fixture insertion failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err == nil {
		t.Fatal("fixture charge failure did not fail reservation")
	}
	stage, err := db.WorkflowStage(ctx, op.ID, "write")
	if err != nil || stage.Attempts != 0 {
		t.Fatal("failed transaction consumed the stage budget", stage, err)
	}
	if _, err := raw.Exec("DROP TRIGGER reject_workflow_charge"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	stage, _ = db.WorkflowStage(ctx, op.ID, "write")
	if stage.Attempts != 1 {
		t.Fatal("successful charge did not consume one stage attempt", stage)
	}
}

func TestWorkflowOriginalDeadlineAndStationFenceEveryDispatch(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "deadline")
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimWorkflowStage(t, db, op.ID, "write", "one")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "one")
	_, err := db.ReserveAttempt(ctx, operation("bob-station"), 1, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	_, err = db.ReserveAttempt(ctx, operation(op.StationID), 1, op.Deadline, true, usage.Running{})
	requireBlocked(t, err, "workflow_deadline_exceeded")
	stage, _ := db.WorkflowStage(ctx, op.ID, "write")
	if stage.Attempts != 0 {
		t.Fatal("denied deadline/station dispatch consumed attempts", stage)
	}
	if _, _, err := db.ClaimWorkflowStage(ctx, op.ID, "write", "later", op.Deadline); err == nil {
		t.Fatal("expired operation could be reclaimed")
	}
	// Retaining a response already obtained does not buy another provider call.
	if err := db.CompleteWorkflowStage(ctx, op.ID, "write", "one", json.RawMessage(`{"draft_id":"saved-before-deadline"}`), op.Deadline.Add(time.Second)); err != nil {
		t.Fatal("deadline discarded an obtained private output", err)
	}
}

func TestWorkflowPinnedStationSettingsFenceEveryProviderRetry(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	ctx := context.Background()
	channel, err := db.Channel(ctx, "alice-station")
	if err != nil {
		t.Fatal(err)
	}
	request := workflowRequest("pinned-cast")
	request.SettingsVersion = channel.SettingsVersion
	op, _, err := db.EnsureWorkflow(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	ensureWorkflowStage(t, db, op.ID, "write", 3)
	claimWorkflowStage(t, db, op.ID, "write", "one")
	work := usage.WithWorkflowStage(ctx, op.ID, "write", "one")
	if _, err := db.ReserveAttempt(work, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	channel.Hosts[0].Delivery = "A changed saved delivery."
	channel, err = db.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	request.SettingsVersion = channel.SettingsVersion
	retained, created, err := db.EnsureWorkflow(ctx, request)
	if err != nil || created || retained.SettingsVersion != op.SettingsVersion {
		t.Fatal("retry substituted a replaced cast version", retained, created, err)
	}
	_, err = db.ReserveAttempt(work, operation(op.StationID), 2, admissionAt, true, usage.Running{})
	requireBlocked(t, err, "workflow_changed")
	stage, err := db.WorkflowStage(ctx, op.ID, "write")
	if err != nil || stage.Attempts != 1 {
		t.Fatal("replaced settings consumed another attempt", stage, err)
	}
	report, err := db.ProductionReport(ctx)
	if err != nil || report.Totals.Charged != 1 {
		t.Fatal("replaced settings purchased another provider call", report, err)
	}
}

func TestWorkflowSafeFailuresAndPendingProjection(t *testing.T) {
	db, _ := workflowStore(t)
	op := ensureWorkflow(t, db, "failed-step")
	ensureWorkflowStage(t, db, op.ID, "review", 3)
	claimWorkflowStage(t, db, op.ID, "review", "one")
	if err := db.FailWorkflowStage(context.Background(), op.ID, "review", "one", "private prompt in raw error", admissionAt); !errors.Is(err, store.ErrWorkflowInvalid) {
		t.Fatal("raw error was accepted as a safe failure code", err)
	}
	if err := db.FailWorkflowStage(context.Background(), op.ID, "review", "one", "review_rejected", admissionAt); err != nil {
		t.Fatal(err)
	}
	if err := db.FailWorkflowStage(context.Background(), op.ID, "review", "one", "review_rejected", admissionAt.Add(time.Hour)); err != nil {
		t.Fatal("same failure delivery was not idempotent", err)
	}
	stage, execute, err := db.ClaimWorkflowStage(context.Background(), op.ID, "review", "new", admissionAt)
	if err != nil || execute || stage.Status != "failed" || stage.Code != "review_rejected" {
		t.Fatal("terminal failed stage was reset", stage, execute, err)
	}
	ensureWorkflow(t, db, "waiting-operation")
	if err := db.SetWorkflowState(context.Background(), op.ID, "failed", "review", "review_rejected", nil, admissionAt); err != nil {
		t.Fatal(err)
	}
	pending, err := db.ListPendingWorkflows(context.Background(), op.Kind, 10, admissionAt)
	if err != nil || len(pending) != 1 || pending[0].ID != "waiting-operation" {
		t.Fatal("reconciliation included terminal work", pending, err)
	}
}

func TestWorkflowUncertainAttemptExhaustionFencesBothExecutors(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	op := ensureWorkflow(t, db, "uncertain-exhaustion")
	ensureWorkflowStage(t, db, op.ID, "write", 1)
	claimWorkflowStage(t, db, op.ID, "write", "lost-activity")
	ctx := usage.WithWorkflowStage(context.Background(), op.ID, "write", "lost-activity")
	if _, err := db.ReserveAttempt(ctx, operation(op.StationID), 1, admissionAt, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	value, execute, err := db.ClaimWorkflowStage(context.Background(), op.ID, "write", "replacement", admissionAt.Add(time.Second))
	if err != nil || execute || value.Status != "failed" || value.Code != "workflow_attempts_exhausted" || value.Attempts != 1 {
		t.Fatal("redelivery exceeded its paid-attempt cap", value, execute, err)
	}
	for _, claim := range []string{"lost-activity", "replacement"} {
		_, err := db.ReserveAttempt(usage.WithWorkflowStage(context.Background(), op.ID, "write", claim), operation(op.StationID), 1, admissionAt, true, usage.Running{})
		requireBlocked(t, err, "workflow_changed")
		if err := db.CompleteWorkflowStage(context.Background(), op.ID, "write", claim, json.RawMessage(`{"late":true}`), admissionAt); !errors.Is(err, store.ErrWorkflowChanged) {
			t.Fatal("exhausted redelivery accepted a late result", err)
		}
	}
	report, err := db.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 1 || report.Totals.Unresolved != 1 {
		t.Fatal("exhausted redelivery changed its uncertain charge", report, err)
	}
}

func TestWorkflowAutomaticReopensAreCappedAndAdminRetryIsExact(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	request := workflowRequest("bounded-generations")
	current, _, err := db.EnsureWorkflow(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	for generation := 1; generation <= domain.MaxWorkflowGenerations; generation++ {
		if current.Generation != generation || current.BaseID != request.ID {
			t.Fatal("generation identity lost its base", current)
		}
		if err := db.SetWorkflowState(ctx, current.ID, "expired", "writing", "workflow_attempts_exhausted", nil, request.CreatedAt); err != nil {
			t.Fatal(err)
		}
		next, created, err := db.EnsureWorkflow(ctx, request)
		if err != nil || created != (generation < domain.MaxWorkflowGenerations) {
			t.Fatal("automatic retry ignored its generation cap", next, created, err)
		}
		current = next
	}
	before, err := db.LatestWorkflow(ctx, request.ID)
	if err != nil || before.ID != current.ID {
		t.Fatal("latest lookup hid the current generation", before, err)
	}
	retried, created, err := db.RetryWorkflow(ctx, current.ID, admissionAt.Add(time.Minute), admissionAt.Add(6*time.Hour))
	if err != nil || !created || retried.Generation != domain.MaxWorkflowGenerations+1 || retried.RetryRequestID != current.ID {
		t.Fatal("explicit retry could not override automatic cap", retried, created, err)
	}
	again, created, err := db.RetryWorkflow(ctx, current.ID, admissionAt.Add(2*time.Minute), admissionAt.Add(7*time.Hour))
	if err != nil || created || again.ID != retried.ID || !again.Deadline.Equal(retried.Deadline) {
		t.Fatal("retrying the same admin action created another generation", again, created, err)
	}
}

func TestWorkflowExplicitParentRetryReopensExhaustedChildOnce(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	request := workflowRequest("exhausted-child")
	request.Kind = "dialogue"
	var current domain.WorkflowOperation
	for generation := 1; generation <= domain.MaxWorkflowGenerations; generation++ {
		var err error
		current, _, err = db.EnsureWorkflow(ctx, request)
		if err != nil || current.Generation != generation {
			t.Fatal("could not create child generation", current, err)
		}
		if err := db.SetWorkflowState(ctx, current.ID, "expired", "review", "workflow_attempts_exhausted", nil, admissionAt); err != nil {
			t.Fatal(err)
		}
	}
	request.RetryRequestID = "explicit-parent-generation"
	request.Input = json.RawMessage(`{"parent_id":"explicit-parent-generation","spec":"same frozen brief"}`)
	resumed, created, err := db.EnsureWorkflow(ctx, request)
	if err != nil || !created || resumed.Generation != 4 || resumed.ReceiptID != current.ReceiptID || string(resumed.Input) != string(request.Input) {
		t.Fatal("explicit parent retry did not rebind one child generation", resumed, created, err)
	}
	if err := db.SetWorkflowState(ctx, resumed.ID, "expired", "review", "workflow_attempts_exhausted", nil, admissionAt); err != nil {
		t.Fatal(err)
	}
	for _, retryID := range []string{request.RetryRequestID, ""} {
		request.RetryRequestID = retryID
		again, created, err := db.EnsureWorkflow(ctx, request)
		if err != nil || created || again.ID != resumed.ID {
			t.Fatal("redelivery or automatic Play bypassed the exhausted child cap", again, created, err)
		}
	}
	request.RetryRequestID = "another-explicit-parent-generation"
	again, created, err := db.EnsureWorkflow(ctx, request)
	if err != nil || !created || again.Generation != 5 {
		t.Fatal("a later explicit retry could not recover the child", again, created, err)
	}
}

func TestWorkflowRejectedOutcomeRequiresFreshExplicitEditorialAttempt(t *testing.T) {
	for _, outcome := range []struct{ status, code string }{{"rejected", "editorial_review_rejected"}, {"failed", "editorial_review_rejected"}, {"failed", "dialogue_invalid"}} {
		t.Run(outcome.status+"_"+outcome.code, func(t *testing.T) {
			db, _ := workflowStore(t)
			ctx := context.Background()
			request := workflowRequest("rejected-generations")
			op, _, err := db.EnsureWorkflow(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			ensureWorkflowStage(t, db, op.ID, "review_revision", 2)
			claimWorkflowStage(t, db, op.ID, "review_revision", "rejected-claim")
			if err := db.CompleteWorkflowStage(ctx, op.ID, "review_revision", "rejected-claim", json.RawMessage(`{"approved":false}`), admissionAt); err != nil {
				t.Fatal(err)
			}
			if err := db.SetWorkflowState(ctx, op.ID, outcome.status, "review_revision", outcome.code, json.RawMessage(`{"rejected":"private"}`), admissionAt); err != nil {
				t.Fatal(err)
			}
			request.CreatedAt, request.Deadline = op.Deadline, op.Deadline.Add(6*time.Hour)
			again, created, err := db.EnsureWorkflow(ctx, request)
			if err != nil || created || again.ID != op.ID || !domain.WorkflowRejected(again.Status, again.Code) {
				t.Fatal("automatic pass reopened editorial rejection", again, created, err)
			}
			retried, created, err := db.RetryWorkflow(ctx, op.ID, request.CreatedAt, request.Deadline)
			if err != nil || !created || retried.ID == op.ID || retried.ReceiptID != retried.ID || len(retried.Result) > 0 {
				t.Fatal("explicit editorial retry retained rejected outcome", retried, created, err)
			}
			if _, err := db.WorkflowStage(ctx, retried.ID, "review_revision"); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("fresh editorial attempt reused rejected review", err)
			}
		})
	}
}

func TestWorkflowLegacyTransientFailureReopensWithoutStartupRewrite(t *testing.T) {
	for _, code := range []string{"provider_busy", "station_budget_exhausted", "selection_changed", "workflow_interrupted", "preparation_interrupted", "workflow_deadline_exceeded", "configuration_changed"} {
		t.Run(code, func(t *testing.T) {
			db, path := workflowStore(t)
			op := ensureWorkflow(t, db, "legacy-transient")
			if err := db.SetWorkflowState(context.Background(), op.ID, "failed", "recording", code, nil, admissionAt); err != nil {
				t.Fatal(err)
			}
			db.Close()
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.Exec(`UPDATE workflow_operations SET data=json_remove(data,'$.base_id','$.generation','$.receipt_id');
CREATE TRIGGER retain_workflow_receipt BEFORE UPDATE ON workflow_operations BEGIN SELECT RAISE(ABORT,'old receipt must stay immutable'); END;
CREATE TRIGGER retain_workflow_stage BEFORE UPDATE ON workflow_stages BEGIN SELECT RAISE(ABORT,'old stage must stay immutable'); END;`); err != nil {
				t.Fatal(err)
			}
			var before string
			if err := raw.QueryRow("SELECT data FROM workflow_operations WHERE id=?", op.ID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			reopened, err := store.Open(path)
			if err != nil {
				t.Fatal("startup rewrote a retained workflow", err)
			}
			defer reopened.Close()
			next, created, err := reopened.EnsureWorkflow(context.Background(), workflowRequest(op.ID))
			if err != nil || !created || next.ID == op.ID || next.Generation != 2 {
				t.Fatal("legacy transient failure remained permanently unplayable", next, created, err)
			}
			var after string
			if err := raw.QueryRow("SELECT data FROM workflow_operations WHERE id=?", op.ID).Scan(&after); err != nil || before != after {
				t.Fatal("reopening rewrote the old failure", after, err)
			}
		})
	}
}

func TestWorkflowDispatcherPagesPastActiveRowsAndKeepsWaitingForReconciliation(t *testing.T) {
	db, _ := workflowStore(t)
	ctx := context.Background()
	for i := range 103 {
		ensureWorkflow(t, db, fmt.Sprintf("pending-%03d", i))
	}
	result := json.RawMessage(`{"publication_id":"already-published"}`)
	if err := db.SetWorkflowState(ctx, "pending-000", "running", "recording", "", result, admissionAt); err != nil {
		t.Fatal(err)
	}
	if err := db.SetWorkflowWaiting(ctx, "pending-000", "recording", "provider_busy", admissionAt.Add(time.Minute), admissionAt); err != nil {
		t.Fatal(err)
	}
	first, err := db.ListPendingWorkflowsAfter(ctx, "station_preparation", 100, admissionAt, "")
	if err != nil || len(first) != 100 || first[0].Status != "waiting" || first[99].ID != "pending-099" {
		t.Fatal("first dispatcher page lost active/waiting work", len(first), err)
	}
	second, err := db.ListPendingWorkflowsAfter(ctx, "station_preparation", 100, admissionAt, first[99].ID)
	if err != nil || len(second) != 3 || second[0].ID != "pending-100" || second[2].ID != "pending-102" {
		t.Fatal("older live work starved the next dispatcher page", second, err)
	}
	value, err := db.Workflow(ctx, "pending-000")
	if err != nil || value.Code != "provider_busy" || !value.RetryAt.Equal(admissionAt.Add(time.Minute)) || string(value.Input) != string(workflowRequest(value.ID).Input) || string(value.Result) != string(result) {
		t.Fatal("waiting state lost its reason/timer/frozen work", value, err)
	}
}
