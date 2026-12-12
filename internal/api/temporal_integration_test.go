package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
	enumspb "go.temporal.io/api/enums/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
)

func setBackgroundReadinessModeForTest(t *testing.T, s *api.Server, mode string) {
	t.Helper()
	settings, err := s.Store.DeveloperSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.SaveDeveloperSettings(context.Background(), domain.DeveloperSettingsPatch{Revision: settings.Revision, PrepareStories: &mode}, "", true, now); err != nil {
		t.Fatal(err)
	}
}

// Call before replacing Preview with the generated transport. Audible history
// keeps this station awake without purchasing an initial provider attempt.
func enableBackgroundReadiness(t *testing.T, s *api.Server, h http.Handler) {
	t.Helper()
	show := importedShow(t, s, h)
	if len(show.Items) == 0 {
		t.Fatal("awake-station fixture has no published segment")
	}
	station := "ai-tech"
	heartbeat := store.ListeningHeartbeat{StationID: &station, Segments: []store.ListeningSegment{{SegmentID: show.Items[0].SegmentID}}}
	if _, err := s.Store.RecordListening(context.Background(), "alice", "background-readiness", heartbeat, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	heartbeat.ListenedMS, heartbeat.Segments[0].ListenedMS = 500, 500
	if _, err := s.Store.RecordListening(context.Background(), "alice", "background-readiness", heartbeat, now); err != nil {
		t.Fatal(err)
	}
	coverage, err := s.Store.StationCoverage(context.Background(), station, show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CompletePublication(context.Background(), "alice", "alice", false, domain.ExactCompletion{CompletionID: "readiness-history", StationID: station, PublicationID: coverage.PublicationID, SegmentID: coverage.SegmentID, Coverage: coverage.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	setBackgroundReadinessModeForTest(t, s, "ahead_of_time")
}

type readinessWorkflowJudge struct{}

func (readinessWorkflowJudge) Info() providers.Info {
	return providers.Info{Name: "readiness-workflow-fixture", Mode: "generated", Model: "local"}
}

func (readinessWorkflowJudge) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	return json.RawMessage(`{"fit":true,"weight":"segment","kind":"research","reason":"A substantive fictional experiment."}`), nil
}

func judgeBackgroundReadinessStories(t *testing.T, s *api.Server) {
	t.Helper()
	s.Producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return readinessWorkflowJudge{} }
	// Cache fake advice during setup even in the one-slot fixture whose
	// optional production is deliberately blocked by listener reservation.
	ctx := context.Background()
	if judged, err := s.Producer.JudgeNewStories(ctx, "", false, editorial.JudgeBatchPerPass, func(context.Context) error { return nil }); err != nil || judged == 0 {
		t.Fatal("background fixture has no approved fresh reporting", judged, err)
	}
}

func TestTemporalBackgroundSwitchOffClosesOperationWithoutProviderDispatch(t *testing.T) {
	s, h := setup(t, testSpeech{})
	enableBackgroundReadiness(t, s, h)
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	judgeBackgroundReadinessStories(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	operation, err := s.StartBackgroundWorkflowForTest(context.Background(), "ai-tech", "alice")
	if err != nil || !operation.Background {
		t.Fatal("background intent was not persisted", operation, err)
	}
	setBackgroundReadinessModeForTest(t, s, "on_play")
	result := runStationWorkflow(t, s, operation)
	if result.State != domain.WorkflowStatusCanceled || result.Code != "background_preempted" {
		t.Fatal("workflow did not return its terminal readiness cancellation", result)
	}
	closed, err := s.Store.Workflow(context.Background(), operation.ID)
	if err != nil || closed.Status != domain.WorkflowStatusCanceled || closed.Code != "background_preempted" {
		t.Fatal("switch-off did not close the persisted operation", closed, err)
	}
	if f.assessment.Load() != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
		t.Fatal("disabled background workflow dispatched a provider attempt")
	}
	// Re-enabling future readiness cannot reopen this closed occurrence during
	// an orchestration redelivery.
	setBackgroundReadinessModeForTest(t, s, "ahead_of_time")
	if replayed := runStationWorkflow(t, s, operation); replayed.State != result.State || replayed.Code != result.Code {
		t.Fatal("closed background cancellation changed during redelivery", replayed)
	}
	if f.assessment.Load() != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
		t.Fatal("re-enabling readiness reopened a closed occurrence")
	}
}

func TestTemporalPromotedListenerPreparationSurvivesBackgroundSwitchOff(t *testing.T) {
	s, h := setup(t, testSpeech{})
	enableBackgroundReadiness(t, s, h)
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	judgeBackgroundReadinessStories(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	operation, err := s.StartBackgroundWorkflowForTest(context.Background(), "ai-tech", "alice")
	if err != nil || !operation.Background {
		t.Fatal("background intent was not persisted", operation, err)
	}
	// Exercise the listener's ordinary join path, which promotes the exact
	// frozen operation rather than replacing it after the switch changes.
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, h, http.MethodPost, path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
	if selection.Selected == nil {
		t.Fatal("no exact listener candidate")
	}
	var joined preparationEnvelope
	if err := json.Unmarshal(request(t, h, http.MethodPost, path+"/prepare", map[string]string{"expected_coverage_id": selection.Selected.CoverageID}, 202).Body.Bytes(), &joined); err != nil || joined.Preparation.ID != operation.ID {
		t.Fatal("listener did not join exact background operation", joined, err)
	}
	setBackgroundReadinessModeForTest(t, s, "on_play")
	result := runStationWorkflow(t, s, operation)
	if result.State != domain.WorkflowStatusReady || result.Code != "" {
		t.Fatal("background switch canceled listener-requested work", result)
	}
	completed, err := s.Store.Workflow(context.Background(), operation.ID)
	if err != nil || completed.Status != domain.WorkflowStatusReady || completed.Background {
		t.Fatal("promoted exact operation was not retained", completed, err)
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("promoted operation did not reuse one exact production", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
}

type readinessDraftBoundaryRegistry struct {
	*testsuite.TestWorkflowEnvironment
	afterDraft func(workflows.StageRef)
}

func (r readinessDraftBoundaryRegistry) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name == workflows.DialogueStageName {
		original := fn.(func(context.Context, workflows.StageRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.StageRef) (workflows.StepResult, error) {
			result, err := original(ctx, ref)
			if ref.Stage == "draft" && err == nil && result.Code == "" {
				r.afterDraft(ref)
			}
			return result, err
		}
	}
	r.TestWorkflowEnvironment.RegisterActivityWithOptions(fn, options)
}

func TestTemporalBackgroundSwitchOffAfterDraftClosesParentAndChild(t *testing.T) {
	s, h := setup(t, testSpeech{})
	enableBackgroundReadiness(t, s, h)
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	// One optional job may run while the second slot remains available to a
	// listener. The original one-slot fixture intentionally forbids that work.
	policy, err := s.Store.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Limits.ConcurrentJobs, policy.Limits.ConcurrentAttempts = 2, 2
	policy.Limits.Payers[0].ConcurrentJobs, policy.Limits.Payers[0].ConcurrentAttempts = 2, 2
	if _, err := s.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	importFinitePreparationReport(t, s)
	judgeBackgroundReadinessStories(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	operation, err := s.StartBackgroundWorkflowForTest(context.Background(), "ai-tech", "alice")
	if err != nil || !operation.Background {
		t.Fatal(operation, err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	drafted := make(chan workflows.StageRef, 1)
	s.RegisterWorkflows(readinessDraftBoundaryRegistry{TestWorkflowEnvironment: env, afterDraft: func(ref workflows.StageRef) {
		drafted <- ref
		setBackgroundReadinessModeForTest(t, s, "on_play")
	}})
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	if err := env.GetWorkflowResult(&result); err != nil || result.State != domain.WorkflowStatusCanceled || result.Code != "background_preempted" {
		t.Fatal("running background workflow did not close after switch-off", result, err)
	}
	var child workflows.StageRef
	select {
	case child = <-drafted:
	default:
		t.Fatal("fixture did not reach a completed draft before switch-off")
	}
	for _, id := range []string{operation.ID, child.ID} {
		closed, err := s.Store.Workflow(context.Background(), id)
		if err != nil || closed.Status != domain.WorkflowStatusCanceled || closed.Code != "background_preempted" {
			t.Fatal("parent or child remained open after switch-off", closed, err)
		}
	}
	stage, err := s.Store.WorkflowStage(context.Background(), child.ID, "draft")
	if err != nil || stage.Status != "done" || len(stage.Output) == 0 {
		t.Fatal("completed immutable draft was discarded", stage, err)
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 0 || f.speech.Load() != 0 {
		t.Fatal("switch-off admitted more work after the completed draft", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
}

type temporalBoundary struct {
	ref  workflows.StageRef
	info activity.Info
}

// The real Activity saves its result before this test-only boundary. Draining
// the first worker then fails only its acknowledgment, not the paid result.
type temporalBoundaryWorker struct {
	worker.Worker
	reached chan<- temporalBoundary
}

func (w temporalBoundaryWorker) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name != workflows.DialogueStageName {
		w.Worker.RegisterActivityWithOptions(fn, options)
		return
	}
	stage := fn.(func(context.Context, workflows.StageRef) (workflows.StepResult, error))
	w.Worker.RegisterActivityWithOptions(func(ctx context.Context, ref workflows.StageRef) (workflows.StepResult, error) {
		result, err := stage(ctx, ref)
		if ref.Stage == "review" && err == nil && result.Code == "" {
			w.reached <- temporalBoundary{ref: ref, info: activity.GetInfo(ctx)}
			select {
			case <-activity.GetWorkerStopChannel(ctx):
				return workflows.StepResult{}, errors.New("fixture lost saved review acknowledgment")
			case <-ctx.Done():
				return workflows.StepResult{}, ctx.Err()
			}
		}
		return result, err
	}, options)
}

type temporalFixtureLogger struct{}

func (temporalFixtureLogger) Debug(string, ...any) {}
func (temporalFixtureLogger) Info(string, ...any)  {}
func (temporalFixtureLogger) Warn(string, ...any)  {}
func (temporalFixtureLogger) Error(string, ...any) {}

func temporalIntegrationWait(t *testing.T, label string, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + label)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func temporalIntegrationRuntime(t *testing.T, cfg workflows.Config, register func(worker.Worker)) (*workflows.Runtime, func()) {
	t.Helper()
	runtime := workflows.New(cfg, register, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runtime.Run(ctx, ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("workflow runtime stopped with an error: %v", err)
				}
			case <-time.After(40 * time.Second):
				t.Error("workflow runtime did not drain before fixture cleanup")
			}
		})
	}
	t.Cleanup(stop)
	temporalIntegrationWait(t, "real workflow worker readiness", 20*time.Second, runtime.Ready)
	return runtime, stop
}

// Run with deployment/temporal/application-check.sh. Ordinary CI skips before
// creating app fixtures or dialing anything. The explicit fresh local namespace
// prevents an older retained execution from masking an operation's missing work.
func TestTemporalApplicationPreparationResumesAfterWorkerRestart(t *testing.T) {
	address, namespace := os.Getenv("FINALFM_TEST_TEMPORAL_ADDRESS"), os.Getenv("FINALFM_TEST_TEMPORAL_NAMESPACE")
	if address == "" && namespace == "" {
		t.Skip("requires an explicitly provisioned local Temporal fixture")
	}
	host, _, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	if err != nil || !(host == "localhost" || ip != nil && ip.IsLoopback()) || !strings.HasPrefix(namespace, "rill-application-fixture-") {
		t.Fatal("use an explicit loopback address and a fresh rill-application-fixture-* namespace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	observer, err := client.DialContext(ctx, client.Options{HostPort: address, Namespace: namespace, Logger: temporalFixtureLogger{}})
	if err != nil {
		t.Fatalf("local Temporal fixture is unavailable: %v", err)
	}
	t.Cleanup(observer.Close)
	count, err := observer.CountWorkflow(ctx, &workflowservice.CountWorkflowExecutionsRequest{Namespace: namespace})
	if err != nil || count.GetCount() != 0 {
		t.Fatal("provision a fresh empty namespace for each application integration run")
	}

	fixture := invitedFixture(t)
	s, h := fixture.server, fixture.handler
	f, _, _ := finitePreparationFixture(t, s, 30)
	f.rejectReviews = 1
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	cfg := workflows.Config{Enabled: true, Address: address, Namespace: namespace,
		TaskQueue: "rill-application-fixture-" + domain.Hash(t.Name(), time.Now().UTC().String())}
	boundary := make(chan temporalBoundary, 1)
	first, stopFirst := temporalIntegrationRuntime(t, cfg, func(w worker.Worker) {
		s.RegisterWorkflows(temporalBoundaryWorker{Worker: w, reached: boundary})
	})
	s.Workflows = first
	path := "/v1/listeners/" + fixture.alice.ListenerID + "/stations/ai-tech"
	selection := readSelection(t, secureRequest(t, h, fixture.aliceCookie, http.MethodPost, path+"/selection", editorial.ListeningOptions{}, 200, nil).Body.Bytes())
	if selection.Selected == nil || selection.Selected.ScriptReady {
		t.Fatal("fixture did not select the new unprepared story")
	}
	body := map[string]string{"expected_coverage_id": selection.Selected.CoverageID}
	var pending preparationEnvelope
	initial := secureRequest(t, h, fixture.aliceCookie, http.MethodPost, path+"/prepare", body, http.StatusAccepted, nil)
	if json.Unmarshal(initial.Body.Bytes(), &pending) != nil || pending.Preparation.ID == "" {
		t.Fatal("preparation did not return a durable operation receipt")
	}
	parentID := "rill-station-" + pending.Preparation.ID
	var held temporalBoundary
	select {
	case held = <-boundary:
	case <-time.After(30 * time.Second):
		t.Fatal("real workflow did not reach its saved review boundary")
	}
	parentBefore, err := observer.DescribeWorkflowExecution(ctx, parentID, "")
	if err != nil {
		t.Fatal(err)
	}
	parentRun := parentBefore.GetWorkflowExecutionInfo().GetExecution().GetRunId()
	childID, childRun := held.info.WorkflowExecution.ID, held.info.WorkflowExecution.RunID
	if childID != "rill-dialogue-"+held.ref.ID || childRun == "" || parentRun == "" {
		t.Fatal("real parent and child execution identities are missing")
	}
	draftBefore, err := s.Store.WorkflowStage(ctx, held.ref.ID, "draft")
	if err != nil || draftBefore.Status != "done" || len(draftBefore.Output) == 0 {
		t.Fatal("draft effect was not retained before the worker boundary")
	}
	reviewBefore, err := s.Store.WorkflowStage(ctx, held.ref.ID, "review")
	if err != nil || reviewBefore.Status != "done" || !bytes.Contains(reviewBefore.Output, []byte("Fixture objection")) {
		t.Fatal("rejected review was not saved privately before acknowledgment")
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 0 {
		t.Fatal("worker boundary did not follow one settled draft/review")
	}
	for range 2 {
		var joined preparationEnvelope
		response := secureRequest(t, h, fixture.aliceCookie, http.MethodPost, path+"/prepare", body, 202, nil)
		if json.Unmarshal(response.Body.Bytes(), &joined) != nil || joined.Preparation.ID != pending.Preparation.ID {
			t.Fatal("repeated Play replaced the pending operation")
		}
		secureRequest(t, h, fixture.aliceCookie, http.MethodGet, pending.Preparation.StatusURL, nil, 202, nil)
	}
	stopFirst()
	if first.Ready() {
		t.Fatal("departed worker remained ready")
	}
	second, stopSecond := temporalIntegrationRuntime(t, cfg, func(w worker.Worker) { s.RegisterWorkflows(w) })
	s.Workflows = second
	var outcome workflows.StepResult
	if err := observer.GetWorkflow(ctx, parentID, parentRun).Get(ctx, &outcome); err != nil || outcome.State != "ready" || outcome.Code != "" {
		t.Fatalf("same real workflow failed to resume: outcome=%+v err=%v", outcome, err)
	}
	parentAfter, err := observer.DescribeWorkflowExecution(ctx, parentID, "")
	if err != nil || parentAfter.GetWorkflowExecutionInfo().GetExecution().GetRunId() != parentRun {
		t.Fatal("worker restart replaced the parent workflow run")
	}
	childAfter, err := observer.DescribeWorkflowExecution(ctx, childID, "")
	if err != nil || childAfter.GetWorkflowExecutionInfo().GetExecution().GetRunId() != childRun {
		t.Fatal("worker restart replaced the shared dialogue workflow run")
	}
	draftAfter, err := s.Store.WorkflowStage(ctx, held.ref.ID, "draft")
	if err != nil || draftAfter.Claim != draftBefore.Claim || !bytes.Equal(draftAfter.Output, draftBefore.Output) {
		t.Fatal("worker restart rewrote the completed original draft")
	}
	reviewAfter, err := s.Store.WorkflowStage(ctx, held.ref.ID, "review")
	if err != nil || reviewAfter.Claim != reviewBefore.Claim || !bytes.Equal(reviewAfter.Output, reviewBefore.Output) {
		t.Fatal("logical retry overwrote the completed review or its objections")
	}
	var savedReviewScheduledID, retryReviewScheduledID int64
	retryStarted := false
	retryTimerFired := false
	history := observer.GetWorkflowHistory(ctx, childID, childRun, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for history.HasNext() {
		event, err := history.Next()
		if err != nil {
			t.Fatal(err)
		}
		if scheduled := event.GetActivityTaskScheduledEventAttributes(); scheduled != nil && scheduled.GetActivityType().GetName() == workflows.DialogueStageName {
			var ref workflows.StageRef
			if err := converter.GetDefaultDataConverter().FromPayloads(scheduled.GetInput(), &ref); err != nil {
				t.Fatal(err)
			}
			if ref.ID == held.ref.ID && ref.Stage == "review" {
				if scheduled.GetActivityId() == held.info.ActivityID {
					savedReviewScheduledID = event.GetEventId()
				} else {
					retryReviewScheduledID = event.GetEventId()
				}
			}
		}
		if savedReviewScheduledID != 0 && retryReviewScheduledID == 0 && event.GetTimerFiredEventAttributes() != nil {
			retryTimerFired = true
		}
		started := event.GetActivityTaskStartedEventAttributes()
		if retryReviewScheduledID != 0 && started.GetScheduledEventId() == retryReviewScheduledID && started.GetAttempt() == 1 {
			retryStarted = true
		}
	}
	if savedReviewScheduledID == 0 || retryReviewScheduledID == 0 || !retryStarted || !retryTimerFired {
		t.Fatal("worker restart did not recover the saved review through a new Activity after a durable retry timer")
	}
	readyResponse := secureRequest(t, h, fixture.aliceCookie, http.MethodGet, pending.Preparation.StatusURL, nil, 200, nil)
	ready := finitePreparedResult(t, readyResponse)
	if ready.Audio == nil || !ready.Candidate.AudioReady || ready.Segment.Review != "model-reviewed" || ready.Candidate.CoverageID != selection.Selected.CoverageID {
		t.Fatal("resumed workflow did not return its exact approved publication/audio")
	}
	if f.dialogue.Load() != 2 || f.review.Load() != 2 || f.speech.Load() != 1 {
		t.Fatalf("logical retry duplicated paid stages: writer=%d review=%d speech=%d", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	report, err := s.Store.ProductionReport(ctx)
	expectedCharges := int64(f.assessment.Load() + f.dialogue.Load() + f.review.Load() + f.speech.Load())
	if err != nil || report.Totals.Charged != expectedCharges || report.Totals.Settled != expectedCharges || report.Totals.Unresolved != 0 {
		t.Fatal("fixture attempts were duplicated or left unsettled", report.Totals, err)
	}
	var media struct {
		URL string `json:"audio_url"`
	}
	if json.Unmarshal(readyResponse.Body.Bytes(), &media) != nil || media.URL == "" {
		t.Fatal("ready result omitted its protected exact recording URL")
	}
	stopSecond()
	for range 3 {
		secureRequest(t, h, fixture.aliceCookie, http.MethodGet, pending.Preparation.StatusURL, nil, 200, nil)
		cached := finitePreparedResult(t, secureRequest(t, h, fixture.aliceCookie, http.MethodPost, path+"/prepare", body, 200, nil))
		if cached.Audio == nil || cached.Audio.Key != ready.Audio.Key || cached.Segment.ID != ready.Segment.ID || cached.Candidate.PublicationID != ready.Candidate.PublicationID {
			t.Fatal("cached Play replaced the exact publication or recording")
		}
		recording := secureRequest(t, h, fixture.aliceCookie, http.MethodGet, media.URL, nil, 200, nil)
		if !expectedRecordingContainer(recording.Body.Bytes(), 24000) {
			t.Fatal("cached recording has the wrong fixture format")
		}
	}
	secureRequest(t, h, nil, http.MethodGet, pending.Preparation.StatusURL, nil, 401, nil)
	secureRequest(t, h, fixture.bobCookie, http.MethodGet, pending.Preparation.StatusURL, nil, 403, nil)
	secureRequest(t, h, nil, http.MethodGet, media.URL, nil, 401, nil)
	afterReads, err := s.Store.ProductionReport(ctx)
	if err != nil || afterReads.Totals != report.Totals || f.dialogue.Load() != 2 || f.review.Load() != 2 || f.speech.Load() != 1 {
		t.Fatal("status/cached reads or repeated Play purchased another attempt")
	}
	t.Logf("real Temporal parent/child runs resumed through a new review Activity reusing saved receipts; settled fixture attempts=%d", expectedCharges)
}
