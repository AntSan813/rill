package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
)

type readinessRetirementComposer struct {
	*pendingDialogueComposer
	before func()
}

func (c readinessRetirementComposer) Compose(ctx context.Context, spec editorial.DialogueSpec) (providers.Dialogue, string, error) {
	if c.before != nil {
		c.before()
	}
	return c.pendingDialogueComposer.Compose(ctx, spec)
}

// Run real preparation up to the child-creation boundary, leaving the parent
// acknowledgment to the caller so retirement can deterministically intervene.
func readinessUnacknowledgedDialogue(t *testing.T, s *Server, operation domain.WorkflowOperation, beforeCompose func()) domain.WorkflowOperation {
	t.Helper()
	ctx, producer, input, err := s.workflowProductionContext(context.Background(), operation)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: "planning", MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := s.Store.ClaimWorkflowStage(ctx, operation.ID, "planning", "retirement-test", time.Now().UTC()); err != nil || !claimed {
		t.Fatal("could not start planning", claimed, err)
	}
	ctx = editorial.WithDialogueComposer(ctx, readinessRetirementComposer{pendingDialogueComposer: &pendingDialogueComposer{server: s, parent: operation}, before: beforeCompose})
	_, err = producer.PrepareListeningAtVersion(ctx, input.ExpectedCoverageID, input.Actor, input.Admin, input.SettingsVersion)
	var pending *editorial.CompositionPending
	if !errors.As(err, &pending) {
		t.Fatal("preparation did not create a pending child", err)
	}
	child, err := s.Store.Workflow(ctx, pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	return child
}

func TestReadinessRetirementClosesUnacknowledgedDialogue(t *testing.T) {
	for _, boundary := range []string{"before_child_acknowledgment", "before_child_creation", "parent_finish"} {
		t.Run(boundary, func(t *testing.T) {
			s, writer, speech := developerReadinessFixture(t, 3)
			s.Producer.Text = readinessWorkflowWriter{writer}
			s.Workflows = developerJudgeWorkflows{}
			ctx := context.Background()
			s.prepareDeveloperStories(ctx)
			operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
			if err != nil || len(operations) != 3 {
				t.Fatal("missing initial preparations", len(operations), err)
			}
			operation := operations[0]
			retire := func() {
				readinessDescriptionEdit(t, s)
				if err := s.retireObsoleteReadinessWorkflows(ctx, s.Producer.SnapshotChannel(), operations); err != nil {
					t.Fatal(err)
				}
			}
			var beforeCompose func()
			if boundary == "before_child_creation" {
				beforeCompose = retire
			}
			child := readinessUnacknowledgedDialogue(t, s, operation, beforeCompose)
			if boundary == "parent_finish" {
				// A parent already canceled by another activity must also clean
				// up its child when the retained finish activity is delivered.
				for _, operation := range operations {
					if closed, err := s.Store.PreemptBackgroundWorkflow(ctx, operation.ID, s.now()); err != nil || !closed {
						t.Fatal(closed, err)
					}
				}
			} else if boundary == "before_child_acknowledgment" {
				retire()
				closed, err := s.Store.Workflow(ctx, child.ID)
				if err != nil || !readinessPreemptedOperation(closed) {
					t.Fatal("retirement left an undispatched child open", closed, err)
				}
			}
			saved := workflowJSON(stationWorkflowResult{CompositionID: child.ID})
			if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, "planning", "retirement-test", saved, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "writing", "", saved, time.Now().UTC()); !errors.Is(err, store.ErrWorkflowChanged) {
				t.Fatal("fixture did not lose the canceled parent's child acknowledgment", err)
			}
			if result := readinessExecuteWorkflow(t, s, operation); result.State != domain.WorkflowStatusCanceled || result.Code != "background_preempted" {
				t.Fatal("retry did not retain parent cancellation", result)
			}
			for _, id := range []string{operation.ID, child.ID} {
				closed, err := s.Store.Workflow(ctx, id)
				if err != nil || !readinessPreemptedOperation(closed) || closed.Status != domain.WorkflowStatusCanceled || !closed.RetryAt.IsZero() {
					t.Fatal("parent or child did not retain the same cancellation", closed, err)
				}
				result, err := s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: id}, State: domain.WorkflowStatusExpired, Code: "workflow_attempts_exhausted"})
				if err != nil || result.State != closed.Status || result.Code != closed.Code {
					t.Fatal("late finish lost cancellation", result, err)
				}
				after, err := s.Store.Workflow(ctx, id)
				if err != nil || domain.JSONHash(after) != domain.JSONHash(closed) {
					t.Fatal("late finish changed a terminal receipt", after, err)
				}
			}
			health, err := s.Store.WorkflowHealth(ctx)
			if err != nil || health.Operations != (store.WorkflowCounts{}) || health.OldestPending != nil || health.OldestRunning != nil || health.OldestWaiting != nil {
				t.Fatal("retirement left work that can raise a workflow deadline finding", health, err)
			}
			if writer.writes.Load() != 0 || writer.reviews.Load() != 0 || speech.calls.Load() != 0 {
				t.Fatal("retirement dispatched a provider", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load())
			}
		})
	}
}

func TestReadinessRetirementPreservesPromotedUnacknowledgedDialogue(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 3)
	s.Producer.Text = readinessWorkflowWriter{writer}
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(operations) != 3 {
		t.Fatal("missing initial preparations", len(operations), err)
	}
	operation := operations[0]
	child := readinessUnacknowledgedDialogue(t, s, operation, nil)
	pool, err := s.Producer.ListeningPool(ctx, "", false, s.now())
	if err != nil {
		t.Fatal(err)
	}
	var promoted domain.WorkflowOperation
	for _, candidate := range pool {
		if candidate.StoryID == operation.ResourceID {
			promoted, err = s.startStationWorkflow(ctx, s.Producer, candidate, "", false)
			break
		}
	}
	if err != nil || promoted.ID != operation.ID || promoted.Background {
		t.Fatal("listener did not promote the same story", promoted, err)
	}
	readinessDescriptionEdit(t, s)
	if err := s.retireObsoleteReadinessWorkflows(ctx, s.Producer.SnapshotChannel(), operations); err != nil {
		t.Fatal(err)
	}
	for _, before := range []domain.WorkflowOperation{promoted, child} {
		after, err := s.Store.Workflow(ctx, before.ID)
		if err != nil || domain.WorkflowStatusClosed(after.Status) || domain.JSONHash(after) != domain.JSONHash(before) {
			t.Fatal("retirement changed promoted work or its child", before, after, err)
		}
	}
	if writer.writes.Load() != 0 || writer.reviews.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("promotion/retirement dispatched a provider")
	}
}
