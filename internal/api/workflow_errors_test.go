package api

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

func TestWorkflowActivityPreemptionDefersAndFinishErrorsArePermanent(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "receipts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Store: db}
	ctx := context.Background()
	now := time.Now().UTC()
	op, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "preempted", Kind: "station_preparation", StationID: "station", ResourceID: "story", CreatedAt: now, Deadline: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = db.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: op.ID, Name: "recording", MaxAttempts: 3})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = db.ClaimWorkflowStage(ctx, op.ID, "recording", "active-claim", now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.workflowActivityFailure(ctx, op, "recording", "active-claim", audio.ErrBackgroundPreempted)
	var deferred *temporal.ApplicationError
	var code string
	if !errors.As(err, &deferred) || deferred.NonRetryable() || deferred.Details(&code) != nil || code != "background_preempted" {
		t.Fatal("background preemption was not a retryable deferral", err, code)
	}
	stage, _ := db.WorkflowStage(ctx, op.ID, "recording")
	if stage.Status != "pending" {
		t.Fatal("preemption left a failed or locked stage", stage)
	}
	_, err = s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: "missing"}, State: "ready"})
	var permanent *temporal.ApplicationError
	if !errors.As(err, &permanent) || !permanent.NonRetryable() || permanent.Type() != "InvalidOperation" {
		t.Fatal("missing finish receipt would retry forever", err)
	}
	_, err = s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: op.ID}, State: "waiting", Stage: "recording", Code: "provider_busy", RetryAt: now.Add(-time.Second)})
	if err != nil {
		t.Fatal("delayed waiting receipt rejected its already-due timer", err)
	}
}
