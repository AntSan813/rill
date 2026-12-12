package usage

import "context"

// WorkflowStageScope identifies a private effect receipt, not provider input.
// The claim prevents an abandoned executor from dispatching after reclaim.
type WorkflowStageScope struct {
	OperationID string
	Name        string
	Claim       string
}

type workflowStageKey struct{}

// WithWorkflowStage carries the receipt through existing provider adapters and
// their retries. Production dispatch requires the stage's current claim.
func WithWorkflowStage(ctx context.Context, operationID, stageName string, claim ...string) context.Context {
	scope := WorkflowStageScope{OperationID: operationID, Name: stageName}
	if len(claim) > 0 {
		scope.Claim = claim[0]
	}
	return context.WithValue(ctx, workflowStageKey{}, scope)
}

func WorkflowStageFromContext(ctx context.Context) (WorkflowStageScope, bool) {
	scope, ok := ctx.Value(workflowStageKey{}).(WorkflowStageScope)
	return scope, ok
}
