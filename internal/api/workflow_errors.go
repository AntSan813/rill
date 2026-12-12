package api

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

type workflowCondition struct {
	code       string
	retryAfter time.Duration
	provider   bool
}

func classifyWorkflowError(err error) workflowCondition {
	condition := workflowCondition{code: "preparation_failed", retryAfter: providers.RetryAfter(err)}
	switch {
	case errors.Is(err, editorial.ErrReviewRejected):
		condition.code = "editorial_review_rejected"
	case errors.Is(err, editorial.ErrChannelChanged), errors.Is(err, editorial.ErrListeningSelectionChanged), errors.Is(err, store.ErrConflict):
		condition.code = "selection_changed"
	case errors.Is(err, providers.ErrWorkflowConfiguration):
		condition.code = "configuration_changed"
	case errors.Is(err, audio.ErrBackgroundPreempted):
		condition.code = "background_preempted"
	case errors.Is(err, errReadinessPreempted):
		condition.code = "background_preempted"
	case errors.Is(err, context.Canceled):
		condition.code = "preparation_interrupted"
	case errors.Is(err, context.DeadlineExceeded):
		condition.code = "workflow_deadline_exceeded"
	default:
		if blocked, ok := usage.Blocked(err); ok {
			condition.code = blocked.Code
			break
		}
		var response *providers.RequestError
		if providers.IsTransient(err) || errors.As(err, &response) && (response.Status == 429 || response.Status >= 500) {
			condition.code, condition.provider = "provider_busy", true
		} else if response != nil && response.Status == 0 {
			condition.code = "workflow_interrupted"
		} else {
			var rejected providers.Rejection
			if errors.As(err, &rejected) {
				condition.code = "provider_response_invalid"
			}
		}
	}
	return condition
}

// Every stage releases only its own claim. An acknowledged transient response
// and an uncertain redelivery both retain the original transport accounting.
func (s *Server) workflowActivityFailure(ctx context.Context, operation domain.WorkflowOperation, stage, claim string, cause error) (workflows.StepResult, error) {
	if errors.Is(cause, errReadinessPreempted) {
		current, err := s.Store.Workflow(ctx, operation.ID)
		if err != nil {
			return workflows.StepResult{}, err
		}
		if !domain.WorkflowStatusClosed(current.Status) {
			if err := s.Store.SetWorkflowState(ctx, current.ID, domain.WorkflowStatusCanceled, current.Stage, "background_preempted", current.Result, s.now()); err != nil {
				return workflows.StepResult{}, err
			}
		}
		// The retained workflow protocol already understands this terminal
		// control code. Finish returns the closed receipt's actual cancellation
		// outcome, avoiding a workflow command/version change during rollout.
		return workflows.StepResult{Code: "workflow_attempts_exhausted"}, nil
	}
	condition := classifyWorkflowError(cause)
	if condition.retryAfter == 0 {
		switch condition.code {
		case "station_budget_exhausted", "shared_budget_exhausted", "owner_budget_exhausted", "allowance_exhausted", "platform_cap":
			condition.retryAfter = 5 * time.Minute
			if policy, err := s.Store.ProductionPolicy(ctx); err == nil {
				_, reset := policy.Window(s.now())
				if until := reset.Sub(s.now()); until > 0 {
					condition.retryAfter = min(condition.retryAfter, until)
				}
			}
		}
	}
	if stage != "" && claim != "" {
		if err := s.Store.RetryWorkflowStage(ctx, operation.ID, stage, claim, condition.code, time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
	}
	if condition.code == "editorial_review_rejected" || condition.code == "dialogue_invalid" || condition.code == "workflow_attempts_exhausted" {
		return workflows.StepResult{Code: condition.code}, nil
	}
	if condition.code == "generation_busy" || providers.IsPacingDeferred(cause) {
		return workflows.StepResult{State: "deferred", Code: condition.code, RetryAfter: condition.retryAfter}, nil
	}
	typeName := "ProductionDeferred"
	if condition.provider {
		typeName = "ProviderBusy"
	}
	return workflows.StepResult{}, temporal.NewApplicationErrorWithOptions("production waiting", typeName, temporal.ApplicationErrorOptions{
		NextRetryDelay: condition.retryAfter, Details: []any{condition.code},
	})
}
