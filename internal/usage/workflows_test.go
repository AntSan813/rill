package usage

import (
	"context"
	"testing"
)

func TestWorkflowStageScopeSurvivesProviderScopeChangesAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ctx = WithWorkflowStage(ctx, "operation-one", "review", "execution-one")
	ctx = WithProvider(WithScope(ctx, "station", "story", "editorial_review"), "fixture", "model", "endpoint", "reviewer")
	cancel()
	scope, ok := WorkflowStageFromContext(context.WithoutCancel(ctx))
	if !ok || scope != (WorkflowStageScope{OperationID: "operation-one", Name: "review", Claim: "execution-one"}) {
		t.Fatal("existing provider scopes dropped the durable stage claim", scope, ok)
	}
	if _, ok := WorkflowStageFromContext(context.Background()); ok {
		t.Fatal("ordinary provider work acquired a workflow guard")
	}
}
