package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

const (
	privateProductionEvidence = "PRIVATE frozen reporting and source content"
	privateProductionIssue    = "PRIVATE review objection tied to an unpublished turn"
)

var productionTestTime = time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)

type productionResponse struct {
	result StepResult
	err    error
}

// These fixtures exercise orchestration, not factual quality or provider
// speech. Inspect activity and child boundaries for references and bounded
// outcomes; private artifacts remain the real activities' local responsibility.
type productionWorkflowFixture struct {
	t          *testing.T
	env        *testsuite.TestWorkflowEnvironment
	mu         sync.Mutex
	replies    map[string][]productionResponse
	calls      []string
	boundaries []any
}

func productionRef(id string) OperationRef {
	return OperationRef{ID: id, Deadline: productionTestTime.Add(10 * time.Minute)}
}

func newProductionWorkflowFixture(t *testing.T, replies map[string][]productionResponse) *productionWorkflowFixture {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(quietSDKLogger{})
	fixture := &productionWorkflowFixture{t: t, env: suite.NewTestWorkflowEnvironment(), replies: replies}
	fixture.env.SetStartTime(productionTestTime)
	fixture.env.SetTestTimeout(10 * time.Second)
	fixture.env.RegisterWorkflowWithOptions(Dialogue, workflow.RegisterOptions{Name: DialogueName})
	fixture.env.RegisterWorkflowWithOptions(StationPreparation, workflow.RegisterOptions{Name: StationPreparationName})
	fixture.env.RegisterActivityWithOptions(func(_ context.Context, ref StageRef) (StepResult, error) {
		return fixture.respond(ref.ID+"/"+ref.Stage, ref)
	}, activity.RegisterOptions{Name: DialogueStageName})
	fixture.env.RegisterActivityWithOptions(func(_ context.Context, ref OperationRef) (StepResult, error) {
		return fixture.respond(ref.ID+"/publication", ref)
	}, activity.RegisterOptions{Name: PreparePublicationName})
	fixture.env.RegisterActivityWithOptions(func(_ context.Context, ref OperationRef) (StepResult, error) {
		return fixture.respond(ref.ID+"/recording", ref)
	}, activity.RegisterOptions{Name: RecordPublicationName})
	fixture.env.RegisterActivityWithOptions(func(_ context.Context, ref FinishRef) (StepResult, error) {
		result := StepResult{State: ref.State, Code: ref.Code}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.calls = append(fixture.calls, finishCall(ref.ID, ref.State, ref.Stage, ref.Code))
		fixture.boundaries = append(fixture.boundaries, ref, result)
		return result, nil
	}, activity.RegisterOptions{Name: FinishOperationName})
	fixture.env.SetOnChildWorkflowStartedListener(func(info *workflow.Info, _ workflow.Context, args converter.EncodedValues) {
		var ref OperationRef
		if err := args.Get(&ref); err != nil {
			t.Error("child argument was not an opaque operation reference", err)
			return
		}
		if info.WorkflowType.Name != DialogueName || info.WorkflowExecution.ID != "rill-dialogue-"+ref.ID {
			t.Error("composition did not use its stable child identity", info.WorkflowType.Name, info.WorkflowExecution.ID)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.calls = append(fixture.calls, ref.ID+"/child")
		fixture.boundaries = append(fixture.boundaries, ref)
	})
	return fixture
}

func finishCall(id, state, stage, code string) string {
	return fmt.Sprintf("%s/finish/%s/%s/%s", id, state, stage, code)
}

func (fixture *productionWorkflowFixture) respond(name string, argument any) (StepResult, error) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.calls = append(fixture.calls, name)
	fixture.boundaries = append(fixture.boundaries, argument)
	queue := fixture.replies[name]
	if len(queue) == 0 {
		fixture.t.Errorf("unexpected activity %s", name)
		return StepResult{}, temporal.NewNonRetryableApplicationError("unexpected fixture activity", "InvalidOperation", nil)
	}
	response := queue[0]
	fixture.replies[name] = queue[1:]
	fixture.boundaries = append(fixture.boundaries, response.result)
	return response.result, response.err
}

func (fixture *productionWorkflowFixture) run(name string, ref OperationRef, want StepResult, calls []string) {
	fixture.t.Helper()
	fixture.env.ExecuteWorkflow(name, ref)
	if !fixture.env.IsWorkflowCompleted() || fixture.env.GetWorkflowError() != nil {
		fixture.t.Fatal("workflow did not finish its safe receipt", fixture.env.GetWorkflowError())
	}
	var result StepResult
	if err := fixture.env.GetWorkflowResult(&result); err != nil || result != want {
		fixture.t.Fatal("unexpected terminal workflow result", result, want, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if !reflect.DeepEqual(fixture.calls, calls) {
		fixture.t.Errorf("activities or corrective branches escaped their bound:\n got %v\nwant %v", fixture.calls, calls)
	}
	for name, responses := range fixture.replies {
		if len(responses) != 0 {
			fixture.t.Errorf("required activity %s was not run (%d responses remain)", name, len(responses))
		}
	}
	fixture.boundaries = append(fixture.boundaries, ref, result)
	for _, value := range fixture.boundaries {
		fixture.assertSafeBoundary(value)
	}
}

func (fixture *productionWorkflowFixture) assertSafeBoundary(value any) {
	fixture.t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		fixture.t.Fatal(err)
	}
	for _, secret := range []string{privateProductionEvidence, privateProductionIssue} {
		if strings.Contains(string(raw), secret) {
			fixture.t.Error("private artifact text escaped into workflow arguments or results")
		}
	}
	var allowed []string
	var deadline time.Time
	switch ref := value.(type) {
	case OperationRef:
		allowed, deadline = []string{"id", "deadline"}, ref.Deadline
	case StageRef:
		allowed, deadline = []string{"id", "deadline", "stage"}, ref.Deadline
	case FinishRef:
		allowed, deadline = []string{"id", "deadline", "stage", "state", "code", "retry_at"}, ref.Deadline
	case StepResult:
		allowed = []string{"state", "code", "composition_id", "over_budget", "approved", "retry_after"}
	default:
		fixture.t.Fatalf("unexpected Temporal payload type %T", value)
	}
	if !deadline.IsZero() && !deadline.Equal(productionTestTime.Add(10*time.Minute)) {
		fixture.t.Error("an activity or child extended the operation deadline", deadline)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		fixture.t.Fatal(err)
	}
	for field := range fields {
		known := false
		for _, candidate := range allowed {
			known = known || candidate == field
		}
		if !known {
			fixture.t.Errorf("unreviewed field %q crossed the Temporal boundary", field)
		}
	}
}

func writtenResponse() productionResponse {
	return productionResponse{result: StepResult{State: "written"}}
}

func reviewResponse(approved bool) productionResponse {
	return productionResponse{result: StepResult{State: "reviewed", Approved: approved}}
}

func TestDialogueWorkflowApprovesOnlyTheFinalReviewedDraft(t *testing.T) {
	for _, test := range []struct {
		name       string
		replies    map[string][]productionResponse
		stages     []string
		finalDraft string
	}{
		{"draft", map[string][]productionResponse{"draft": {writtenResponse()}, "review": {reviewResponse(true)}}, []string{"draft", "review"}, "draft"},
		{"cut", map[string][]productionResponse{"draft": {{result: StepResult{State: "written", OverBudget: true}}}, "cut": {writtenResponse()}, "review": {reviewResponse(true)}}, []string{"draft", "cut", "review"}, "cut"},
		{"revision", map[string][]productionResponse{"draft": {writtenResponse()}, "review": {reviewResponse(false)}, "revision": {writtenResponse()}, "review_revision": {reviewResponse(true)}}, []string{"draft", "review", "revision", "review_revision"}, "revision"},
		{"cut_then_revision", map[string][]productionResponse{"draft": {{result: StepResult{State: "written", OverBudget: true}}}, "cut": {writtenResponse()}, "review": {reviewResponse(false)}, "revision": {writtenResponse()}, "review_revision": {reviewResponse(true)}}, []string{"draft", "cut", "review", "revision", "review_revision"}, "revision"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ref := productionRef("dialogue")
			replies, calls := map[string][]productionResponse{}, []string{}
			for name, values := range test.replies {
				replies[ref.ID+"/"+name] = values
			}
			for _, stage := range test.stages {
				calls = append(calls, ref.ID+"/"+stage)
			}
			calls = append(calls, finishCall(ref.ID, "done", test.finalDraft, ""))
			newProductionWorkflowFixture(t, replies).run(DialogueName, ref, StepResult{State: "done"}, calls)
		})
	}
}

func TestDialogueWorkflowSecondReviewRejectionIsTerminal(t *testing.T) {
	ref := productionRef("rejected-dialogue")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/draft":           {writtenResponse()},
		ref.ID + "/review":          {reviewResponse(false)},
		ref.ID + "/revision":        {writtenResponse()},
		ref.ID + "/review_revision": {reviewResponse(false)},
	})
	fixture.run(DialogueName, ref, StepResult{State: "rejected", Code: "editorial_review_rejected"}, []string{
		ref.ID + "/draft", ref.ID + "/review", ref.ID + "/revision", ref.ID + "/review_revision",
		finishCall(ref.ID, "rejected", "review_revision", "editorial_review_rejected"),
	})
}

func TestDialogueWorkflowDoesNotReviewAnOverlongCutOrRevision(t *testing.T) {
	for _, stage := range []string{"cut", "revision"} {
		t.Run(stage, func(t *testing.T) {
			ref := productionRef("overlong-dialogue")
			draft := writtenResponse()
			draft.result.OverBudget = stage == "cut"
			replies := map[string][]productionResponse{ref.ID + "/draft": {draft}}
			calls := []string{ref.ID + "/draft"}
			if stage == "revision" {
				replies[ref.ID+"/review"] = []productionResponse{reviewResponse(false)}
				calls = append(calls, ref.ID+"/review")
			}
			replies[ref.ID+"/"+stage] = []productionResponse{{result: StepResult{State: "written", OverBudget: true}}}
			calls = append(calls, ref.ID+"/"+stage, finishCall(ref.ID, "rejected", stage, "dialogue_invalid"))
			newProductionWorkflowFixture(t, replies).run(DialogueName, ref, StepResult{State: "rejected", Code: "dialogue_invalid"}, calls)
		})
	}
}

func TestDialogueWorkflowInfrastructureRetriesStopAtReservedAttemptLimit(t *testing.T) {
	ref := productionRef("infrastructure-failure")
	failure := productionResponse{err: temporal.NewApplicationErrorWithOptions("fixture unavailable", "ProviderBusy", temporal.ApplicationErrorOptions{Details: []any{"provider_busy"}, NextRetryDelay: 17 * time.Second})}
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/draft": {failure, failure, failure, {result: StepResult{Code: "workflow_attempts_exhausted"}}},
	})
	fixture.run(DialogueName, ref, StepResult{State: "expired", Code: "workflow_attempts_exhausted"}, []string{
		ref.ID + "/draft", finishCall(ref.ID, "waiting", "draft", "provider_busy"),
		ref.ID + "/draft", finishCall(ref.ID, "waiting", "draft", "provider_busy"),
		ref.ID + "/draft", finishCall(ref.ID, "waiting", "draft", "provider_busy"),
		ref.ID + "/draft", finishCall(ref.ID, "expired", "draft", "workflow_attempts_exhausted"),
	})
	if elapsed := fixture.env.Now().Sub(productionTestTime); elapsed != 54*time.Second {
		t.Fatalf("Retry-After/backoff was not honored: %s", elapsed)
	}
}

func TestDialogueWorkflowUncertainAttemptCanResume(t *testing.T) {
	ref := productionRef("uncertain-dialogue")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/draft":  {{err: temporal.NewApplicationError("provider outcome is unknown", "InterruptedProviderAttempt")}, writtenResponse()},
		ref.ID + "/review": {reviewResponse(true)},
	})
	fixture.run(DialogueName, ref, StepResult{State: "done"}, []string{
		ref.ID + "/draft", finishCall(ref.ID, "waiting", "draft", "workflow_interrupted"),
		ref.ID + "/draft", ref.ID + "/review", finishCall(ref.ID, "done", "draft", ""),
	})
}

func TestStationPreparationWorkflowComposesPublishesAndRecordsInOrder(t *testing.T) {
	parent, child := productionRef("station-operation"), productionRef("composition-operation")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		parent.ID + "/publication": {{result: StepResult{State: "writing", CompositionID: child.ID}}, {result: StepResult{State: "published"}}},
		child.ID + "/draft":        {writtenResponse()},
		child.ID + "/review":       {reviewResponse(true)},
		parent.ID + "/recording":   {{result: StepResult{State: "recorded"}}},
	})
	fixture.run(StationPreparationName, parent, StepResult{State: "ready"}, []string{
		parent.ID + "/publication", child.ID + "/child", child.ID + "/draft", child.ID + "/review",
		finishCall(child.ID, "done", "draft", ""), parent.ID + "/publication", parent.ID + "/recording",
		finishCall(parent.ID, "ready", "recording", ""),
	})
}

func TestStationPreparationWorkflowChangedSelectionWaitsUntilDeadline(t *testing.T) {
	ref := productionRef("changed-station")
	ref.Deadline = productionTestTime.Add(10 * time.Minute)
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/publication": {{result: StepResult{Code: "selection_changed", RetryAfter: 10 * time.Minute}}},
	})
	fixture.run(StationPreparationName, ref, StepResult{State: "expired", Code: "workflow_deadline_exceeded"}, []string{
		ref.ID + "/publication", finishCall(ref.ID, "waiting", "preparation", "selection_changed"),
		finishCall(ref.ID, "expired", "preparation", "workflow_deadline_exceeded"),
	})
	if !fixture.env.Now().Equal(ref.Deadline) {
		t.Fatal("operation did not wait until its fixed deadline", fixture.env.Now())
	}
}

func TestStationPreparationWorkflowReusesPublishedScriptWithoutComposition(t *testing.T) {
	ref := productionRef("published-station")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/publication": {{result: StepResult{State: "published"}}},
		ref.ID + "/recording":   {{result: StepResult{State: "recorded"}}},
	})
	fixture.run(StationPreparationName, ref, StepResult{State: "ready"}, []string{
		ref.ID + "/publication", ref.ID + "/recording", finishCall(ref.ID, "ready", "recording", ""),
	})
}

func TestStationPreparationWorkflowRejectedCompositionNeverPublishesOrRecords(t *testing.T) {
	parent, child := productionRef("rejected-station"), productionRef("rejected-composition")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		parent.ID + "/publication":    {{result: StepResult{State: "writing", CompositionID: child.ID}}},
		child.ID + "/draft":           {writtenResponse()},
		child.ID + "/review":          {reviewResponse(false)},
		child.ID + "/revision":        {writtenResponse()},
		child.ID + "/review_revision": {reviewResponse(false)},
	})
	fixture.run(StationPreparationName, parent, StepResult{State: "rejected", Code: "editorial_review_rejected"}, []string{
		parent.ID + "/publication", child.ID + "/child", child.ID + "/draft", child.ID + "/review",
		child.ID + "/revision", child.ID + "/review_revision",
		finishCall(child.ID, "rejected", "review_revision", "editorial_review_rejected"),
		finishCall(parent.ID, "rejected", "review", "editorial_review_rejected"),
	})
}

func TestStationPreparationRecordingBusyBacksOffAndSucceedsInSameGeneration(t *testing.T) {
	ref := productionRef("busy-recording")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/publication": {{result: StepResult{State: "published"}}},
		ref.ID + "/recording": {
			{err: temporal.NewApplicationErrorWithOptions("fixture 429", "ProviderBusy", temporal.ApplicationErrorOptions{NextRetryDelay: 37 * time.Second, Details: []any{"provider_busy"}})},
			{result: StepResult{State: "recorded"}},
		},
	})
	fixture.run(StationPreparationName, ref, StepResult{State: "ready"}, []string{
		ref.ID + "/publication", ref.ID + "/recording", finishCall(ref.ID, "waiting", "recording", "provider_busy"),
		ref.ID + "/recording", finishCall(ref.ID, "ready", "recording", ""),
	})
	if elapsed := fixture.env.Now().Sub(productionTestTime); elapsed != 37*time.Second {
		t.Fatal("recording did not honor Retry-After", elapsed)
	}
}

func TestStationPreparationBudgetAndPreemptionDeferralsResume(t *testing.T) {
	for _, code := range []string{"station_budget_exhausted", "preparation_preempted", "production_stopped"} {
		t.Run(code, func(t *testing.T) {
			ref := productionRef(code)
			fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
				ref.ID + "/publication": {{result: StepResult{State: "published"}}},
				ref.ID + "/recording": {
					{result: StepResult{State: "deferred", Code: code, RetryAfter: 90 * time.Second}},
					{result: StepResult{State: "recorded"}},
				},
			})
			fixture.run(StationPreparationName, ref, StepResult{State: "ready"}, []string{
				ref.ID + "/publication", ref.ID + "/recording", finishCall(ref.ID, "waiting", "recording", code),
				ref.ID + "/recording", finishCall(ref.ID, "ready", "recording", ""),
			})
			if elapsed := fixture.env.Now().Sub(productionTestTime); elapsed != 90*time.Second {
				t.Fatal("deferral did not use durable clock", elapsed)
			}
		})
	}
}

func TestDialogueInvalidDraftHasExactlyOneCorrection(t *testing.T) {
	for _, approved := range []bool{true, false} {
		t.Run(fmt.Sprint(approved), func(t *testing.T) {
			ref := productionRef("invalid-draft")
			state, code := "done", ""
			if !approved {
				state, code = "rejected", "editorial_review_rejected"
			}
			fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
				ref.ID + "/draft":           {{result: StepResult{Code: "dialogue_invalid"}}},
				ref.ID + "/revision":        {writtenResponse()},
				ref.ID + "/review_revision": {reviewResponse(approved)},
			})
			stage := "revision"
			if !approved {
				stage = "review_revision"
			}
			fixture.run(DialogueName, ref, StepResult{State: state, Code: code}, []string{
				ref.ID + "/draft", ref.ID + "/revision", ref.ID + "/review_revision", finishCall(ref.ID, state, stage, code),
			})
		})
	}
}

func TestFinishOperationRetryIsBounded(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprint(permanent), func(t *testing.T) {
			ref := productionRef("finish-failure")
			fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
				ref.ID + "/publication": {{result: StepResult{State: "published"}}},
				ref.ID + "/recording":   {{result: StepResult{State: "recorded"}}},
			})
			err := temporal.NewApplicationError("fixture persistence unavailable", "PersistenceUnavailable")
			want := 3
			if permanent {
				err = temporal.NewNonRetryableApplicationError("operation unavailable", "InvalidOperation", nil)
				want = 1
			}
			var attempts atomic.Int32
			fixture.env.OnActivity(FinishOperationName, mock.Anything, mock.Anything).Return(func(context.Context, FinishRef) (StepResult, error) {
				attempts.Add(1)
				return StepResult{}, err
			})
			fixture.env.ExecuteWorkflow(StationPreparationName, ref)
			if !fixture.env.IsWorkflowCompleted() || fixture.env.GetWorkflowError() == nil {
				t.Fatal("permanent finish failure did not close workflow")
			}
			fixture.env.AssertExpectations(t)
			if got := attempts.Load(); got != int32(want) {
				t.Fatalf("finish attempts escaped their bound: got %d want %d", got, want)
			}
		})
	}
}

func TestStationPreparationChildFailureWaitsAndReconcilesPublication(t *testing.T) {
	parent, child := productionRef("child-transport-parent"), productionRef("child-transport-dialogue")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		parent.ID + "/publication": {
			{result: StepResult{CompositionID: child.ID}},
			{result: StepResult{CompositionID: child.ID}},
			{result: StepResult{State: "published"}},
		},
		parent.ID + "/recording": {{result: StepResult{State: "recorded"}}},
	})
	fixture.env.OnWorkflow(DialogueName, mock.Anything, mock.Anything).Return(StepResult{}, temporal.NewApplicationError("fixture child unavailable", "Unavailable")).Once()
	fixture.run(StationPreparationName, parent, StepResult{State: "ready"}, []string{
		parent.ID + "/publication", child.ID + "/child",
		finishCall(parent.ID, "waiting", "review", "workflow_interrupted"), parent.ID + "/publication",
		finishCall(parent.ID, "waiting", "review", "workflow_interrupted"), parent.ID + "/publication",
		parent.ID + "/recording", finishCall(parent.ID, "ready", "recording", ""),
	})
	fixture.env.AssertExpectations(t)
	if elapsed := fixture.env.Now().Sub(productionTestTime); elapsed != 15*time.Second {
		t.Fatal("child failure did not back off while reconciling", elapsed)
	}
}

func TestLegacyWorkflowNewlyReachingFinishGetsBoundedRetries(t *testing.T) {
	ref := productionRef("legacy-finish-failure")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/publication": {{result: StepResult{State: "published"}}},
		ref.ID + "/recording":   {{result: StepResult{State: "recorded"}}},
	})
	fixture.env.OnGetVersion(productionWaitVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	var attempts atomic.Int32
	fixture.env.OnActivity(FinishOperationName, mock.Anything, mock.Anything).Return(func(context.Context, FinishRef) (StepResult, error) {
		attempts.Add(1)
		return StepResult{}, temporal.NewApplicationError("fixture persistence unavailable", "PersistenceUnavailable")
	})
	fixture.env.ExecuteWorkflow(StationPreparationName, ref)
	if !fixture.env.IsWorkflowCompleted() || fixture.env.GetWorkflowError() == nil || attempts.Load() != 3 {
		t.Fatalf("unfinished legacy execution kept unbounded finish retries: attempts=%d err=%v", attempts.Load(), fixture.env.GetWorkflowError())
	}
	fixture.env.AssertExpectations(t)
}

func TestWaitingReceiptDelayDoesNotExtendBackoff(t *testing.T) {
	ref := productionRef("waiting-receipt-delay")
	waitingCall := finishCall(ref.ID, "waiting", "recording", "provider_busy")
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/publication": {{result: StepResult{State: "published"}}},
		ref.ID + "/recording": {
			{result: StepResult{State: "deferred", Code: "provider_busy"}},
			{result: StepResult{State: "recorded"}},
		},
		waitingCall: {{result: StepResult{State: "waiting", Code: "provider_busy"}}},
	})
	fixture.env.OnActivity(FinishOperationName, mock.Anything, mock.MatchedBy(func(ref FinishRef) bool {
		return ref.State == "waiting"
	})).After(8 * time.Second).Return(func(_ context.Context, ref FinishRef) (StepResult, error) {
		return fixture.respond(waitingCall, ref)
	}).Once()
	fixture.env.OnActivity(FinishOperationName, mock.Anything, mock.MatchedBy(func(ref FinishRef) bool {
		return ref.State == "ready"
	})).Return(func(_ context.Context, ref FinishRef) (StepResult, error) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.calls = append(fixture.calls, finishCall(ref.ID, ref.State, ref.Stage, ref.Code))
		return StepResult{State: ref.State}, nil
	}).Once()
	fixture.run(StationPreparationName, ref, StepResult{State: "ready"}, []string{
		ref.ID + "/publication", ref.ID + "/recording", waitingCall,
		ref.ID + "/recording", finishCall(ref.ID, "ready", "recording", ""),
	})
	fixture.env.AssertExpectations(t)
	if elapsed := fixture.env.Now().Sub(productionTestTime); elapsed != 8*time.Second {
		t.Fatal("late waiting receipt extended the intended backoff", elapsed)
	}
}

func TestDialogueFormatsPolicyOverlapWaitsForCompatibleWorker(t *testing.T) {
	ref := productionRef("formats-policy-overlap")
	deferred := temporal.NewApplicationErrorWithOptions("production waiting", "ProductionDeferred", temporal.ApplicationErrorOptions{Details: []any{"configuration_changed"}})
	fixture := newProductionWorkflowFixture(t, map[string][]productionResponse{
		ref.ID + "/draft":  {{err: deferred}, writtenResponse()},
		ref.ID + "/review": {reviewResponse(true)},
	})
	fixture.run(DialogueName, ref, StepResult{State: "done"}, []string{
		ref.ID + "/draft", finishCall(ref.ID, "waiting", "draft", "configuration_changed"),
		ref.ID + "/draft", ref.ID + "/review", finishCall(ref.ID, "done", "draft", ""),
	})
	if !fixture.env.Now().After(productionTestTime) {
		t.Fatal("unsupported formats job did not wait before retrying")
	}
}
