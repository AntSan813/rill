package workflows

import (
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Retained histories must emit their original commands until their executions
// close; new generations use the versioned durable-wait path.
func legacyStageContext(ctx workflow.Context, ref OperationRef) workflow.Context {
	remaining := ref.Deadline.Sub(workflow.Now(ctx))
	if remaining < time.Second {
		remaining = time.Second
	}
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		ScheduleToCloseTimeout: remaining,
		StartToCloseTimeout:    remaining,
		HeartbeatTimeout:       30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second, BackoffCoefficient: 2,
			MaximumInterval: 10 * time.Second, MaximumAttempts: 3,
		},
	})
}

func legacyFinish(ctx workflow.Context, ref OperationRef, state, stage, code string) (StepResult, error) {
	if workflow.GetVersion(ctx, "rill-operation-finish-bounded-v2", workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		return finish(ctx, ref, state, stage, code)
	}
	// Final local bookkeeping remains possible after the production deadline.
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 15 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: 30 * time.Second},
	})
	var result StepResult
	err := workflow.ExecuteActivity(ctx, FinishOperationName, FinishRef{OperationRef: ref, State: state, Stage: stage, Code: code}).Get(ctx, &result)
	return result, err
}

// Capacity and pacing deferrals have not dispatched another provider call.
// Wait durably inside the original deadline instead of failing a good story.
func legacyProductionStep(ctx workflow.Context, ref OperationRef, name string, input any) (StepResult, error) {
	for {
		var result StepResult
		err := workflow.ExecuteActivity(legacyStageContext(ctx, ref), name, input).Get(ctx, &result)
		if err != nil || result.State != "deferred" {
			return result, err
		}
		remaining := ref.Deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return StepResult{Code: "workflow_deadline_exceeded"}, nil
		}
		if err := workflow.Sleep(ctx, min(5*time.Second, remaining)); err != nil {
			return StepResult{}, err
		}
	}
}

// legacyStationPreparation coordinates the existing scoped producer and exact audio
// cache. Planning defers missing dialogue to a child workflow, releasing the
// producer lock while the provider work runs.
func legacyStationPreparation(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	plan, err := legacyProductionStep(ctx, ref, PreparePublicationName, ref)
	if err != nil {
		return legacyFinish(ctx, ref, "failed", "preparation", "preparation_interrupted")
	}
	if plan.Code != "" {
		return legacyFinish(ctx, ref, "failed", "preparation", plan.Code)
	}
	if plan.CompositionID != "" {
		child := OperationRef{ID: plan.CompositionID, Deadline: ref.Deadline}
		childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
			WorkflowID:            "rill-dialogue-" + child.ID,
			WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			ParentClosePolicy:     enumspb.PARENT_CLOSE_POLICY_ABANDON,
		})
		var composed StepResult
		if err := workflow.ExecuteChildWorkflow(childCtx, DialogueName, child).Get(ctx, &composed); err != nil {
			return legacyFinish(ctx, ref, "failed", "review", "preparation_interrupted")
		}
		if composed.Code != "" || composed.State != "done" {
			return legacyFinish(ctx, ref, "failed", "review", composed.Code)
		}
		plan, err = legacyProductionStep(ctx, ref, PreparePublicationName, ref)
		if err != nil {
			return legacyFinish(ctx, ref, "failed", "publication", "preparation_interrupted")
		}
		if plan.Code != "" || plan.CompositionID != "" {
			code := plan.Code
			if code == "" {
				code = "selection_changed"
			}
			return legacyFinish(ctx, ref, "failed", "publication", code)
		}
	}
	recording, err := legacyProductionStep(ctx, ref, RecordPublicationName, ref)
	if err != nil {
		return legacyFinish(ctx, ref, "failed", "recording", "preparation_interrupted")
	}
	if recording.Code != "" {
		return legacyFinish(ctx, ref, "failed", "recording", recording.Code)
	}
	return legacyFinish(ctx, ref, "ready", "recording", "")
}

// legacyDialogue uses one explicit corrective branch. Editorial rejection is saved
// data, and never an unbounded retry of the original writer request.
func legacyDialogue(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	run := func(stage string) (StepResult, error) {
		return legacyProductionStep(ctx, ref, DialogueStageName, StageRef{OperationRef: ref, Stage: stage})
	}
	draft, err := run("draft")
	if err != nil || draft.Code != "" {
		return legacyDialogueFailure(ctx, ref, "draft", draft)
	}
	finalDraft := "draft"
	if draft.OverBudget {
		cut, err := run("cut")
		if err != nil || cut.Code != "" {
			return legacyDialogueFailure(ctx, ref, "cut", cut)
		}
		if cut.OverBudget {
			return legacyFinish(ctx, ref, "failed", "cut", "dialogue_invalid")
		}
		finalDraft = "cut"
	}
	review, err := run("review")
	if err != nil || review.Code != "" {
		return legacyDialogueFailure(ctx, ref, "review", review)
	}
	if !review.Approved {
		revision, err := run("revision")
		if err != nil || revision.Code != "" {
			return legacyDialogueFailure(ctx, ref, "revision", revision)
		}
		if revision.OverBudget {
			return legacyFinish(ctx, ref, "failed", "revision", "dialogue_invalid")
		}
		finalDraft = "revision"
		review, err = run("review_revision")
		if err != nil || review.Code != "" {
			return legacyDialogueFailure(ctx, ref, "review_revision", review)
		}
		if !review.Approved {
			return legacyFinish(ctx, ref, "rejected", "review_revision", "editorial_review_rejected")
		}
	}
	return legacyFinish(ctx, ref, "done", finalDraft, "")
}

func legacyDialogueFailure(ctx workflow.Context, ref OperationRef, stage string, result StepResult) (StepResult, error) {
	code := result.Code
	if code == "" {
		code = "preparation_interrupted"
	}
	return legacyFinish(ctx, ref, "failed", stage, code)
}
