package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

// Inject at the provider boundary so the workflow sees the same typed pacing
// and transient outcomes without clocks, network requests or provider retries.
type revisionCutInterruption struct {
	providers.TextProvider
	server       *api.Server
	t            *testing.T
	failure      error
	cutCalls     int
	correctionID string
	correction   json.RawMessage
}

func (p *revisionCutInterruption) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	raw, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	var input struct {
		DraftWords int `json:"draft_words"`
	}
	if json.Unmarshal(raw, &input) != nil || input.DraftWords == 0 {
		return p.TextProvider.GenerateJSON(ctx, request)
	}
	p.cutCalls++
	stage, ok := usage.WorkflowStageFromContext(ctx)
	if !ok || stage.Name != "revision" {
		p.t.Error("corrective cut lost its existing admitted revision stage")
	}
	correction, receiptErr := p.server.Store.WorkflowStage(ctx, stage.OperationID, "revision_correction")
	if receiptErr != nil || correction.Status != "done" {
		p.t.Errorf("successful correction was not persisted before its cut: receipt=%+v err=%v", correction, receiptErr)
	} else if p.correction == nil {
		p.correctionID, p.correction = stage.OperationID, append(json.RawMessage(nil), correction.Output...)
	} else if !bytes.Equal(p.correction, correction.Output) {
		p.t.Error("cut retry replaced the successful correction receipt")
	}
	if p.cutCalls == 1 && p.failure != nil {
		return nil, p.failure
	}
	return p.TextProvider.GenerateJSON(ctx, request)
}

func TestScriptQualityRevisionReceiptSurvivesCutRetry(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure error
	}{
		{"pacing_deferral", &providers.PacingDeferred{Delay: 17 * time.Second}},
		{"retryable_provider_failure", &providers.RequestError{Status: 503, Transient: true, RetryAfter: 19 * time.Second}},
		{"under_ceiling_no_cut", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := &scriptQualityWorkflowTransport{rejectFirstReview: true, revisionOverrun: test.failure != nil}
			server, _, operation, _ := scriptQualityWorkflowFixture(t, fixture)
			provider := &revisionCutInterruption{TextProvider: server.Producer.Text, server: server, t: t, failure: test.failure}
			server.Producer.Text = provider
			if result := runStationWorkflow(t, server, operation); result.State != "ready" || result.Code != "" {
				t.Fatalf("corrective cut did not recover: %+v", result)
			}
			wantCutCalls, wantCuts := 0, 0
			if test.failure != nil {
				wantCutCalls, wantCuts = 2, 1
			}
			if provider.cutCalls != wantCutCalls || fixture.corrections != 1 || fixture.cuts != wantCuts || fixture.reviews != 2 {
				t.Fatalf("cut retry repurchased the correction: corrections=%d cuts=%d cut_calls=%d reviews=%d", fixture.corrections, fixture.cuts, provider.cutCalls, fixture.reviews)
			}
			if test.failure != nil {
				composition := scriptQualityWorkflowComposition(t, server, operation)
				saved, err := server.Store.WorkflowStage(context.Background(), composition, "revision_correction")
				if err != nil || saved.Status != "done" {
					t.Fatalf("correction has no durable receipt: %+v %v", saved, err)
				}
				var correction providers.Dialogue
				if json.Unmarshal(saved.Output, &correction) != nil {
					t.Fatal("correction receipt is not its exact provider dialogue")
				}
				wantWords := fixture.maxWords + 30
				if got := scriptQualityWorkflowWords(correction); got != wantWords {
					t.Fatalf("correction receipt was overwritten by the cut: words=%d want=%d", got, wantWords)
				}
			}
			before, err := server.Store.UsageEvents(context.Background(), time.Time{}, "ai-tech")
			if err != nil {
				t.Fatal(err)
			}
			if result := runStationWorkflow(t, server, operation); result.State != "ready" {
				t.Fatal("redelivery failed", result)
			}
			after, err := server.Store.UsageEvents(context.Background(), time.Time{}, "ai-tech")
			if err != nil || len(after) != len(before) || fixture.corrections != 1 || provider.cutCalls != wantCutCalls {
				t.Fatal("completed revision redelivery purchased another provider attempt", len(before), len(after), err)
			}
		})
	}
}

type interruptedRevisionRegistry struct {
	*testsuite.TestWorkflowEnvironment
	interrupted bool
}

func (r *interruptedRevisionRegistry) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name == workflows.DialogueStageName {
		original := fn.(func(context.Context, workflows.StageRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.StageRef) (workflows.StepResult, error) {
			result, err := original(ctx, ref)
			if ref.Stage == "revision" && !r.interrupted && (result.State == "deferred" || err != nil) {
				// Model the original workflow's bounded waiting window expiring
				// after the acknowledged cut deferral. Its completed receipts
				// must survive a later explicitly retried generation.
				r.interrupted = true
				return workflows.StepResult{Code: "workflow_attempts_exhausted"}, nil
			}
			return result, err
		}
	}
	r.TestWorkflowEnvironment.RegisterActivityWithOptions(fn, options)
}

func TestScriptQualityRevisionReceiptSurvivesNewGeneration(t *testing.T) {
	ctx := context.Background()
	fixture := &scriptQualityWorkflowTransport{rejectFirstReview: true, revisionOverrun: true}
	server, _, operation, _ := scriptQualityWorkflowFixture(t, fixture)
	provider := &revisionCutInterruption{TextProvider: server.Producer.Text, server: server, t: t, failure: &providers.PacingDeferred{Delay: time.Minute}}
	server.Producer.Text = provider
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	registry := &interruptedRevisionRegistry{TestWorkflowEnvironment: env}
	server.RegisterWorkflows(registry)
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	first, err := server.Store.Workflow(ctx, operation.ID)
	if err != nil || !registry.interrupted || first.Status != domain.WorkflowStatusExpired || first.Code != "workflow_attempts_exhausted" {
		t.Fatalf("fixture did not expire after the cut deferral: %+v %v", first, err)
	}
	at := time.Now().UTC()
	resumed, created, err := server.Store.RetryWorkflow(ctx, first.ID, at, at.Add(time.Hour))
	if err != nil || !created || resumed.Generation != 2 {
		t.Fatalf("fixture did not create its explicit recovery generation: %+v %v", resumed, err)
	}
	if result := runStationWorkflow(t, server, resumed); result.State != "ready" || result.Code != "" {
		t.Fatalf("new generation did not finish the saved correction: %+v", result)
	}
	if fixture.corrections != 1 || fixture.cuts != 1 || provider.cutCalls != 2 || fixture.reviews != 2 {
		t.Fatalf("new generation repurchased the correction: corrections=%d cuts=%d cut_calls=%d reviews=%d", fixture.corrections, fixture.cuts, provider.cutCalls, fixture.reviews)
	}
	composition := scriptQualityWorkflowComposition(t, server, resumed)
	child, err := server.Store.Workflow(ctx, composition)
	if err != nil || child.Generation != 2 || child.ID == provider.correctionID {
		t.Fatalf("fixture did not recover the child generation: %+v %v", child, err)
	}
	original, err := server.Store.WorkflowStage(ctx, provider.correctionID, "revision_correction")
	if err != nil {
		t.Fatal("original correction receipt was lost", err)
	}
	copied, err := server.Store.WorkflowStage(ctx, child.ID, "revision_correction")
	if err != nil || copied.Status != "done" || !bytes.Equal(original.Output, copied.Output) || !bytes.Equal(copied.Output, provider.correction) {
		t.Fatal("new generation did not reuse the exact completed correction", original, copied, err)
	}
	// A successful revision must also retain its final receipt under the
	// original workflow stage consumed by re-review and publication.
	final, err := server.Store.WorkflowStage(ctx, child.ID, "revision")
	if err != nil || final.Status != "done" || bytes.Equal(final.Output, copied.Output) {
		t.Fatal("final bounded revision did not retain its separate receipt", final, err)
	}
}

// No successful correction exists when these outcomes are returned. Temporal
// must reclaim the pending work with a new activity claim and try it again.
type revisionCorrectionInterruption struct {
	providers.TextProvider
	failure error
	calls   int
}

func (p *revisionCorrectionInterruption) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	raw, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	var input struct {
		Brief json.RawMessage `json:"brief"`
	}
	if request.Task == "dialogue" && json.Unmarshal(raw, &input) == nil && len(input.Brief) != 0 {
		p.calls++
		if p.calls == 1 && p.failure != nil {
			return nil, p.failure
		}
	}
	return p.TextProvider.GenerateJSON(ctx, request)
}

func TestScriptQualityCorrectionReceiptRetriesBeforeSuccess(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure error
	}{
		{"correction_pacing_deferral", &providers.PacingDeferred{Delay: 17 * time.Second}},
		{"correction_retryable_provider_failure", &providers.RequestError{Status: 503, Transient: true, RetryAfter: 19 * time.Second}},
		{"correction_succeeds_first_time", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := &scriptQualityWorkflowTransport{rejectFirstReview: true, revisionOverrun: true}
			server, _, operation, _ := scriptQualityWorkflowFixture(t, fixture)
			cut := &revisionCutInterruption{TextProvider: server.Producer.Text, server: server, t: t}
			correction := &revisionCorrectionInterruption{TextProvider: cut, failure: test.failure}
			server.Producer.Text = correction
			if result := runStationWorkflow(t, server, operation); result.State != "ready" || result.Code != "" {
				t.Fatalf("correction could not retry before its receipt completed: %+v", result)
			}
			wantCorrectionCalls := 1
			if test.failure != nil {
				wantCorrectionCalls = 2
			}
			if correction.calls != wantCorrectionCalls || fixture.corrections != 1 || cut.cutCalls != 1 || fixture.cuts != 1 || fixture.reviews != 2 {
				t.Fatalf("correction retry was stuck or repeated completed work: correction_calls=%d corrections=%d cut_calls=%d cuts=%d reviews=%d", correction.calls, fixture.corrections, cut.cutCalls, fixture.cuts, fixture.reviews)
			}
			latest, err := server.Store.LatestWorkflow(context.Background(), operation.ID)
			if err != nil || latest.ID != operation.ID || latest.Generation != 1 {
				t.Fatalf("correction needed another generation to recover: %+v %v", latest, err)
			}
		})
	}
}
