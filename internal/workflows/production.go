package workflows

import (
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	StationPreparationName = "rill.station-preparation.v1"
	DialogueName           = "rill.dialogue.v1"
	PreparePublicationName = "rill.station.prepare-publication.v1"
	RecordPublicationName  = "rill.station.record-publication.v1"
	DialogueStageName      = "rill.dialogue.stage.v1"
	FinishOperationName    = "rill.operation.finish.v1"

	productionWaitVersion    = "rill-production-durable-waits-v2"
	initialProductionBackoff = 5 * time.Second
	maximumProductionBackoff = 5 * time.Minute
)

// Only opaque references and bounded outcomes enter Temporal history. Private
// evidence, model instructions, review objections and audio stay in local data.
type OperationRef struct {
	ID       string    `json:"id"`
	Deadline time.Time `json:"deadline"`
}

type StageRef struct {
	OperationRef
	Stage string `json:"stage"`
}

type StepResult struct {
	State         string        `json:"state,omitempty"`
	Code          string        `json:"code,omitempty"`
	CompositionID string        `json:"composition_id,omitempty"`
	OverBudget    bool          `json:"over_budget,omitempty"`
	Approved      bool          `json:"approved,omitempty"`
	RetryAfter    time.Duration `json:"retry_after,omitempty"`
}

type FinishRef struct {
	OperationRef
	State   string    `json:"state"`
	Stage   string    `json:"stage,omitempty"`
	Code    string    `json:"code,omitempty"`
	RetryAt time.Time `json:"retry_at,omitempty"`
}

func stageContext(ctx workflow.Context, ref OperationRef) workflow.Context {
	remaining := max(time.Second, ref.Deadline.Sub(workflow.Now(ctx)))
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		ScheduleToCloseTimeout: remaining,
		StartToCloseTimeout:    remaining,
		HeartbeatTimeout:       min(5*time.Minute, remaining),
		// The workflow persists the waiting reason before sleeping. Provider
		// admission still limits paid attempts independently of redeliveries.
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
	})
}

func finish(ctx workflow.Context, ref OperationRef, state, stage, code string) (StepResult, error) {
	return recordOutcome(ctx, FinishRef{OperationRef: ref, State: state, Stage: stage, Code: code})
}

func recordOutcome(ctx workflow.Context, ref FinishRef) (StepResult, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		ScheduleToCloseTimeout: 45 * time.Second,
		StartToCloseTimeout:    10 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second, BackoffCoefficient: 2,
			MaximumInterval: 5 * time.Second, MaximumAttempts: 3,
		},
	})
	var result StepResult
	err := workflow.ExecuteActivity(ctx, FinishOperationName, ref).Get(ctx, &result)
	return result, err
}

func stepFailure(result StepResult, err error) StepResult {
	if err == nil {
		return result
	}
	result.State = domain.WorkflowStatusWaiting
	result.Code = "workflow_interrupted"
	var applicationError *temporal.ApplicationError
	if errors.As(err, &applicationError) {
		if applicationError.HasDetails() {
			var code string
			if applicationError.Details(&code) == nil && code != "" {
				result.Code = code
			}
		}
		if applicationError.Type() == "ProviderBusy" && result.Code == "workflow_interrupted" {
			result.Code = "provider_busy"
		}
		result.RetryAfter = applicationError.NextRetryDelay()
	}
	return result
}

func productionStep(ctx workflow.Context, ref OperationRef, stage, name string, input any) (StepResult, error) {
	backoff := initialProductionBackoff
	for {
		if !workflow.Now(ctx).Before(ref.Deadline) {
			return StepResult{State: domain.WorkflowStatusExpired, Code: "workflow_deadline_exceeded"}, nil
		}
		var result StepResult
		err := workflow.ExecuteActivity(stageContext(ctx, ref), name, input).Get(ctx, &result)
		if ctx.Err() != nil {
			return StepResult{}, ctx.Err()
		}
		result = stepFailure(result, err)
		if result.Code == "workflow_attempts_exhausted" {
			return StepResult{State: domain.WorkflowStatusExpired, Code: result.Code}, nil
		}
		if domain.WorkflowRejected(domain.WorkflowStatusFailed, result.Code) {
			result.State = domain.WorkflowStatusRejected
			return result, nil
		}
		if err == nil && result.Code == "" && result.State != "deferred" && !domain.WorkflowWaiting(result.State) {
			return result, nil
		}
		if result.Code == "" {
			result.Code = "production_deferred"
		}
		remaining := ref.Deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return StepResult{State: domain.WorkflowStatusExpired, Code: "workflow_deadline_exceeded"}, nil
		}
		if err := waitForProduction(ctx, ref, stage, result.Code, min(max(backoff, result.RetryAfter), remaining)); err != nil {
			return StepResult{}, err
		}
		backoff = min(2*backoff, maximumProductionBackoff)
	}
}

func waitForProduction(ctx workflow.Context, ref OperationRef, stage, code string, delay time.Duration) error {
	delay = min(delay, max(0, ref.Deadline.Sub(workflow.Now(ctx))))
	retryAt := workflow.Now(ctx).Add(delay)
	if _, err := recordOutcome(ctx, FinishRef{OperationRef: ref, State: domain.WorkflowStatusWaiting, Stage: stage, Code: code, RetryAt: retryAt}); err != nil {
		return err
	}
	if remaining := retryAt.Sub(workflow.Now(ctx)); remaining > 0 {
		return workflow.Sleep(ctx, remaining)
	}
	return nil
}

func failedStep(ctx workflow.Context, ref OperationRef, stage string, result StepResult, err error) (StepResult, error) {
	if err != nil {
		result = stepFailure(result, err)
	}
	state := domain.WorkflowStatusExpired
	if domain.WorkflowRejected(domain.WorkflowStatusFailed, result.Code) {
		state = domain.WorkflowStatusRejected
	}
	if result.Code == "" {
		result.Code = "workflow_interrupted"
	}
	return finish(ctx, ref, state, stage, result.Code)
}

func StationPreparation(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	if workflow.GetVersion(ctx, productionWaitVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return legacyStationPreparation(ctx, ref)
	}
	return stationPreparation(ctx, ref)
}

func stationPreparation(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	prepare := func(stage string) (StepResult, error) {
		return productionStep(ctx, ref, stage, PreparePublicationName, ref)
	}
	plan, err := prepare("preparation")
	if err != nil || plan.Code != "" {
		return failedStep(ctx, ref, "preparation", plan, err)
	}
	lastComposition := ""
	backoff := initialProductionBackoff
	for plan.CompositionID != "" {
		if plan.CompositionID != lastComposition {
			child := OperationRef{ID: plan.CompositionID, Deadline: ref.Deadline}
			lastComposition = child.ID
			childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
				WorkflowID:            "rill-dialogue-" + child.ID,
				WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
				ParentClosePolicy:     enumspb.PARENT_CLOSE_POLICY_ABANDON,
			})
			var composed StepResult
			err := workflow.ExecuteChildWorkflow(childCtx, DialogueName, child).Get(ctx, &composed)
			if err == nil {
				if composed.Code != "" || composed.State != domain.WorkflowStatusDone {
					return failedStep(ctx, ref, "review", composed, nil)
				}
				plan, err = prepare("publication")
				if err != nil || plan.Code != "" {
					return failedStep(ctx, ref, "publication", plan, err)
				}
				if plan.CompositionID == "" {
					break
				}
			}
		}
		if !workflow.Now(ctx).Before(ref.Deadline) {
			return finish(ctx, ref, domain.WorkflowStatusExpired, "review", "workflow_deadline_exceeded")
		}
		if err := waitForProduction(ctx, ref, "review", "workflow_interrupted", backoff); err != nil {
			return failedStep(ctx, ref, "review", StepResult{}, err)
		}
		backoff = min(2*backoff, maximumProductionBackoff)
		plan, err = prepare("publication")
		if err != nil || plan.Code != "" {
			return failedStep(ctx, ref, "publication", plan, err)
		}
	}

	recording, err := productionStep(ctx, ref, "recording", RecordPublicationName, ref)
	if err != nil || recording.Code != "" {
		return failedStep(ctx, ref, "recording", recording, err)
	}
	return finish(ctx, ref, domain.WorkflowStatusReady, "recording", "")
}

func Dialogue(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	if workflow.GetVersion(ctx, productionWaitVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return legacyDialogue(ctx, ref)
	}
	return dialogue(ctx, ref)
}

func dialogue(ctx workflow.Context, ref OperationRef) (StepResult, error) {
	run := func(stage string) (StepResult, error) {
		return productionStep(ctx, ref, stage, DialogueStageName, StageRef{OperationRef: ref, Stage: stage})
	}
	draft, err := run("draft")
	if err != nil || (draft.Code != "" && draft.Code != "dialogue_invalid") {
		return failedStep(ctx, ref, "draft", draft, err)
	}
	if draft.Code == "dialogue_invalid" {
		return reviseDialogue(ctx, ref, run)
	}
	finalDraft := "draft"
	if draft.OverBudget {
		cut, err := run("cut")
		if err != nil || cut.Code != "" {
			return failedStep(ctx, ref, "cut", cut, err)
		}
		if cut.OverBudget {
			return finish(ctx, ref, domain.WorkflowStatusRejected, "cut", "dialogue_invalid")
		}
		finalDraft = "cut"
	}
	review, err := run("review")
	if err != nil || (review.Code != "" && review.Code != "dialogue_invalid") {
		return failedStep(ctx, ref, "review", review, err)
	}
	if review.Code == "dialogue_invalid" || !review.Approved {
		return reviseDialogue(ctx, ref, run)
	}
	return finish(ctx, ref, domain.WorkflowStatusDone, finalDraft, "")
}

func reviseDialogue(ctx workflow.Context, ref OperationRef, run func(string) (StepResult, error)) (StepResult, error) {
	revision, err := run("revision")
	if err != nil || revision.Code != "" {
		return failedStep(ctx, ref, "revision", revision, err)
	}
	if revision.OverBudget {
		return finish(ctx, ref, domain.WorkflowStatusRejected, "revision", "dialogue_invalid")
	}
	review, err := run("review_revision")
	if err != nil || review.Code != "" {
		return failedStep(ctx, ref, "review_revision", review, err)
	}
	if !review.Approved {
		return finish(ctx, ref, domain.WorkflowStatusRejected, "review_revision", "editorial_review_rejected")
	}
	return finish(ctx, ref, domain.WorkflowStatusDone, "revision", "")
}
