package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func TestDurableRecording429UsesSharedMapperAndDurableRetryAdvice(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	speech := &delayedSpeech{failure: &providers.RequestError{Status: 429, RetryAfter: 12750 * time.Millisecond}}
	s.Audio.Speech = speech
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
	operation, _ := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	s.RegisterWorkflows(env)
	busy := false
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, err error) {
		if info.ActivityType.Name != workflows.RecordPublicationName || err == nil {
			return
		}
		var application *temporal.ApplicationError
		if !errors.As(err, &application) || application.Type() != "ProviderBusy" || application.NonRetryable() || application.NextRetryDelay() != 12750*time.Millisecond {
			t.Errorf("recording did not use the retryable shared mapping: %v", err)
		}
		busy = true
	})
	started := env.Now()
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	_ = env.GetWorkflowResult(&result)
	after, _ := s.Store.LatestWorkflow(context.Background(), operation.ID)
	if !busy || result.State != "ready" || speech.calls != 2 || after.ID != operation.ID || after.Generation != 1 || env.Now().Sub(started) < 12750*time.Millisecond {
		t.Fatalf("429 did not wait and resume the same generation: result=%+v calls=%d operation=%+v elapsed=%v", result, speech.calls, after, env.Now().Sub(started))
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 {
		t.Fatal("recording retry repeated completed text")
	}
}

func TestDurableRejectedPreparationRequiresAdministratorRetry(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.rejectReviews = 2
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	body := map[string]any{"expected_coverage_id": selected.CoverageID}
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", body, 202).Body.Bytes(), &pending)
	operation, _ := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	if result := runStationWorkflow(t, s, operation); result.State != "rejected" {
		t.Fatal("review rejection was not retained", result)
	}
	request(t, h, "POST", path+"/prepare", body, 422)
	url := "/v1/admin/production/operations/" + operation.ID + "/retry"
	request(t, h, "POST", url, nil, 403)
	r := httptest.NewRequest("POST", "http://127.0.0.1:8768"+url, nil)
	r.Header.Set("X-FinalFM-Admin", "true")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, r)
	if response.Code != 202 {
		t.Fatal("administrator retry was denied", response.Code, response.Body.String())
	}
	var retried struct {
		Operation struct {
			ID         string
			Generation int
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &retried); err != nil || retried.Operation.ID == operation.ID || retried.Operation.Generation != 2 {
		t.Fatal("administrator retry did not create a new generation", response.Body.String(), err)
	}
	newOperation, _ := s.Store.Workflow(context.Background(), retried.Operation.ID)
	if result := runStationWorkflow(t, s, newOperation); result.State != "ready" {
		t.Fatal("administrator retry reused the rejected editorial lineage", result)
	}
	if f.dialogue.Load() != 3 || f.review.Load() != 3 || f.speech.Load() != 1 {
		t.Fatal("unexpected editorial retry work", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	if old, _ := s.Store.Workflow(context.Background(), operation.ID); old.Status != domain.WorkflowStatusRejected || strings.Contains(response.Body.String(), "Fixture objection") {
		t.Fatal("retry changed history or exposed private review")
	}
}

func TestDurableExpiredPreparationReopensAndReusesPaidDialogueReceipts(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	body := map[string]any{"expected_coverage_id": selected.CoverageID}
	var first, second preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", body, 202).Body.Bytes(), &first)
	operation, _ := s.Store.Workflow(ctx, first.Preparation.ID)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	s.RegisterWorkflows(capacityFixtureRegistry{TestWorkflowEnvironment: env, record: func(context.Context, func() (workflows.StepResult, error)) (workflows.StepResult, error) {
		return workflows.StepResult{Code: "workflow_attempts_exhausted"}, nil
	}})
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Store.UsageEvents(ctx, time.Time{}, "ai-tech")
	request(t, h, "GET", first.Preparation.StatusURL, nil, 409)
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", body, 202).Body.Bytes(), &second)
	resumed, _ := s.Store.Workflow(ctx, second.Preparation.ID)
	if resumed.ID == operation.ID || resumed.Generation != 2 {
		t.Fatal("explicit Play did not reopen the expired generation", resumed)
	}
	if result := runStationWorkflow(t, s, resumed); result.State != "ready" {
		t.Fatal("saved dialogue could not resume", result)
	}
	after, _ := s.Store.UsageEvents(ctx, time.Time{}, "ai-tech")
	if len(after) != len(before)+1 || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("new generation repurchased completed work", len(before), len(after), f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
}

func TestDurableBudgetWaitResumesAfterClockReachesWeeklyWindow(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	f, gate, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
	operation, _ := s.Store.Workflow(ctx, pending.Preparation.ID)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	reset := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	gate.Now = func() time.Time { return reset.Add(-time.Minute).Add(env.Now().Sub(operation.CreatedAt)) }
	policy, _ := s.Store.ProductionPolicy(ctx)
	policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 20_000_000, SharedMicroUSD: 20_000_000}
	policy, err := s.Store.SaveProductionPolicy(ctx, policy, policy.Version)
	if err != nil {
		t.Fatal(err)
	}
	// A real reservation fills the old window. It remains spent after the
	// workflow advances the admission clock into the next weekly window.
	info := s.Audio.Speech.Info()
	if _, err := s.Store.ReserveAttempt(usage.WithScope(ctx, "ai-tech", selected.StoryID, "story_audio"), usage.Operation{StationID: "ai-tech", ResourceID: selected.StoryID, Stage: "story_audio", Provider: info.Name, Model: info.Model, Namespace: info.Namespace, RequestTokens: &usage.Tokens{Input: 1_000_000, Output: 1_000_000}}, 1, reset.Add(-time.Minute), false, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	// Use an exact station cap matching the existing conservative reservation.
	state, err := s.Store.AdmissionState(ctx, "ai-tech", reset.Add(-time.Minute), false)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly.Stations = []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: state.StationUsed}}
	if _, err := s.Store.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	waited := false
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, _ error) {
		if info.ActivityType.Name == workflows.FinishOperationName {
			current, _ := s.Store.Workflow(ctx, operation.ID)
			if current.Status == "waiting" && current.Code == "station_budget_exhausted" {
				waited = true
				if current.Generation != 1 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
					t.Error("budget wait changed generation or dispatched a provider before admission", current, f.dialogue.Load(), f.review.Load(), f.speech.Load())
				}
			}
		}
	})
	s.RegisterWorkflows(env)
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	_ = env.GetWorkflowResult(&result)
	after, _ := s.Store.LatestWorkflow(ctx, operation.ID)
	if !waited || result.State != "ready" || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 || gate.Now().Before(reset) || after.ID != operation.ID || after.Generation != 1 {
		t.Fatal("budget exhaustion did not wait in the same generation without repeating completed work", waited, result, f.dialogue.Load(), f.review.Load(), f.speech.Load(), gate.Now(), after)
	}
}

type changedWorkflowMemory struct {
	memories []domain.Memory
	changed  atomic.Bool
	calls    atomic.Int32
}

func (m *changedWorkflowMemory) Recall(context.Context, providers.MemoryQuery) ([]domain.Memory, error) {
	m.calls.Add(1)
	if m.changed.Load() {
		return []domain.Memory{}, nil
	}
	return m.memories, nil
}

type recoveryWorkflowRegistry struct {
	*testsuite.TestWorkflowEnvironment
	afterPrepare func(workflows.StepResult)
}

func (r recoveryWorkflowRegistry) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name == workflows.PreparePublicationName {
		prepare := fn.(func(context.Context, workflows.OperationRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.OperationRef) (workflows.StepResult, error) {
			result, err := prepare(ctx, ref)
			if err == nil {
				r.afterPrepare(result)
			}
			return result, err
		}
	}
	r.TestWorkflowEnvironment.RegisterActivityWithOptions(fn, options)
}

func TestDurablePublicationRetainsFrozenEvidenceAfterRelatedNewsChanges(t *testing.T) {
	for _, lostState := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved_operation", true: "planning_receipt_only"}[lostState], func(t *testing.T) {
			ctx := context.Background()
			s, h := setup(t, testSpeech{})
			f, _, _ := finitePreparationFixture(t, s, 20)
			f.finishReview()
			f.finishSpeech()
			importFinitePreparationReport(t, s)
			sources, _ := stationCatalog(t, s)
			importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/prior-research", Publisher: sources[0].Name, Title: "A fictional robot navigation study publishes methods", Excerpt: "A separate prior invented study documented its method.", PublishedAt: now.Add(-3 * time.Hour)}})
			s.Workflows = &fixtureWorkflows{}
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
			stories, _ := s.Store.Stories(ctx)
			memory := &changedWorkflowMemory{}
			for _, story := range stories {
				if story.ID != selected.StoryID {
					memory.memories = []domain.Memory{{StoryID: story.ID, AcquisitionScope: story.AcquisitionScope, Title: story.Title, Summary: story.Summary, AsOf: story.LatestPublishedAt, Sources: story.Sources}}
					break
				}
			}
			if len(memory.memories) != 1 {
				t.Fatal("missing prior context fixture")
			}
			s.Producer.Memory = memory
			var pending preparationEnvelope
			_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
			operation, _ := s.Store.Workflow(ctx, pending.Preparation.ID)
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			s.RegisterWorkflows(recoveryWorkflowRegistry{TestWorkflowEnvironment: env, afterPrepare: func(result workflows.StepResult) {
				if result.CompositionID == "" || memory.changed.Swap(true) {
					return
				}
				if lostState {
					if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "writing", "", nil, time.Now().UTC()); err != nil {
						t.Error(err)
					}
				}
			}})
			env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var result workflows.StepResult
			_ = env.GetWorkflowResult(&result)
			if result.State != "ready" {
				t.Fatal("related context drift stranded saved work", result)
			}
			ready := finitePreparedResult(t, request(t, h, "GET", pending.Preparation.StatusURL, nil, 200))
			if memory.calls.Load() != 1 || len(ready.Segment.Memories) != 1 || ready.Segment.Memories[0].StoryID != memory.memories[0].StoryID || f.dialogue.Load() != 1 || f.review.Load() != 1 {
				t.Fatal("publication no longer matches its paid frozen brief", memory.calls.Load(), ready.Segment.Memories, f.dialogue.Load(), f.review.Load())
			}
		})
	}
}

func TestDurableMalformedProviderResponsesRespectEditorialBoundary(t *testing.T) {
	for _, test := range []struct {
		name                                string
		drafts, speech                      int
		wantState                           string
		wantDrafts, wantReviews, wantSpeech int32
	}{
		{"draft_corrected", 1, 0, "ready", 2, 1, 1},
		{"correction_invalid", 2, 0, "rejected", 2, 0, 0},
		{"speech_retried", 0, 1, "ready", 1, 1, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, h := setup(t, testSpeech{})
			f, _, _ := finitePreparationFixture(t, s, 20)
			f.malformedDrafts, f.malformedSpeech = test.drafts, test.speech
			f.finishReview()
			f.finishSpeech()
			importFinitePreparationReport(t, s)
			s.Workflows = &fixtureWorkflows{}
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
			var pending preparationEnvelope
			_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
			operation, _ := s.Store.Workflow(context.Background(), pending.Preparation.ID)
			result := runStationWorkflow(t, s, operation)
			if result.State != test.wantState || f.dialogue.Load() != test.wantDrafts || f.review.Load() != test.wantReviews || f.speech.Load() != test.wantSpeech {
				t.Fatal("malformed provider response crossed the editorial outcome boundary", result, f.dialogue.Load(), f.review.Load(), f.speech.Load())
			}
			if test.drafts > 0 {
				ctx := context.Background()
				finished, err := s.Store.Workflow(ctx, operation.ID)
				var saved struct {
					CompositionID string `json:"composition_id"`
				}
				if err != nil || json.Unmarshal(finished.Result, &saved) != nil || saved.CompositionID == "" {
					t.Fatal("malformed recovery lost its frozen composition identity", finished, err)
				}
				child, err := s.Store.Workflow(ctx, saved.CompositionID)
				var input struct {
					Spec editorial.DialogueSpec `json:"spec"`
				}
				if err != nil || json.Unmarshal(child.Input, &input) != nil || len(input.Spec.PublicationInput) == 0 {
					t.Fatal("malformed recovery lost its frozen publication input", child, err)
				}
				draft, err := s.Store.WorkflowStage(ctx, child.ID, "draft")
				if err != nil || draft.Status != "done" {
					t.Fatal("malformed initial payload was not retained as a receipt", draft, err)
				}
				if _, err = input.Spec.DecodeDialogue(draft.Output, false); err == nil {
					t.Fatal("malformed recovery fixture unexpectedly has a valid draft")
				}
				revision, err := s.Store.WorkflowStage(ctx, child.ID, "revision")
				if err != nil || revision.Status != "done" {
					t.Fatal("malformed recovery lost its one corrective receipt", revision, err)
				}
				_, invalid := input.Spec.DecodeDialogue(revision.Output, true)
				if (invalid == nil) != (test.wantState == "ready") {
					t.Fatal("malformed correction bypassed frozen validation", test.wantState, invalid)
				}
			}
		})
	}
}

type closedWorkflowFixture struct {
	fixtureWorkflows
	closedID string
}

func (f *closedWorkflowFixture) ExecutionClosed(_ context.Context, id string) (bool, error) {
	return id == "rill-station-"+f.closedID, nil
}

func TestDurableDispatcherReconcilesClosedExecutionAndStartsUnsubmittedIntent(t *testing.T) {
	s, _ := setup(t, testSpeech{})
	ctx := context.Background()
	created := time.Now().UTC()
	makeOperation := func(id, state string, deadline time.Time) domain.WorkflowOperation {
		op, _, err := s.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: id, Kind: "station_preparation", StationID: "ai-tech", ResourceID: "story", Status: state, CreatedAt: created.Add(-time.Hour), Deadline: deadline})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	closed := makeOperation(domain.Hash("closed-execution"), "running", created.Add(time.Hour))
	expired := makeOperation(domain.Hash("expired-execution"), "pending", created.Add(-time.Minute))
	live := makeOperation(domain.Hash("new-intent"), "pending", created.Add(time.Hour))
	runtime := &closedWorkflowFixture{fixtureWorkflows: fixtureWorkflows{connected: true}, closedID: closed.ID}
	s.Workflows = runtime
	s.DispatchPendingWorkflowsForTest(ctx)
	if len(runtime.starts) != 1 || runtime.starts[0].ID != live.ID {
		t.Fatal("dispatcher restarted closed/expired work or lost new intent", runtime.starts, expired.ID)
	}
	retained, _ := s.Store.Workflow(ctx, closed.ID)
	if retained.Status != "expired" || retained.Code != "workflow_interrupted" {
		t.Fatal("closed execution was not made reopenable", retained)
	}
}
