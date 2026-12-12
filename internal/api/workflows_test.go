package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
)

type fixtureWorkflows struct {
	mu        sync.Mutex
	connected bool
	starts    []workflows.OperationRef
}

func (f *fixtureWorkflows) Status() workflows.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return workflows.Status{Enabled: true, Connected: f.connected}
}

func (f *fixtureWorkflows) Execute(_ context.Context, _ string, _ string, value any) (client.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, value.(workflows.OperationRef))
	return nil, nil
}

type preparationEnvelope struct {
	Preparation struct {
		ID, State, Stage, Code, Message string
		StatusURL                       string `json:"status_url"`
	} `json:"preparation"`
}

func runStationWorkflow(t *testing.T, server *api.Server, operation domain.WorkflowOperation) workflows.StepResult {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	server.RegisterWorkflows(env)
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDurablePreparationCorrectsReviewOnceAndReusesEverySavedStage(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.rejectReviews = 1
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	runtime := &fixtureWorkflows{}
	s.Workflows = runtime
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	if selected == nil {
		t.Fatal("no selected story")
	}
	var pending preparationEnvelope
	response := request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, http.StatusAccepted)
	if err := json.Unmarshal(response.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Preparation.ID == "" || pending.Preparation.StatusURL != path+"/preparations/"+pending.Preparation.ID {
		t.Fatalf("bad status: %s", response.Body.String())
	}
	for i := 0; i < 3; i++ {
		request(t, h, "GET", pending.Preparation.StatusURL, nil, http.StatusAccepted)
	}
	if f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 || len(runtime.starts) != 0 {
		t.Fatal("offline intent/status performed provider work")
	}
	operation, err := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result := runStationWorkflow(t, s, operation); result.State != "ready" || result.Code != "" {
		t.Fatalf("preparation failed: %+v", result)
	}
	ready := finitePreparedResult(t, request(t, h, "GET", pending.Preparation.StatusURL, nil, 200))
	if ready.Audio == nil || !ready.Candidate.AudioReady || ready.Segment.Review != "model-reviewed" {
		t.Fatalf("not an approved exact recording: %+v", ready)
	}
	if f.dialogue.Load() != 2 || f.review.Load() != 2 || f.speech.Load() != 1 {
		t.Fatalf("wrong work: writer=%d review=%d speech=%d", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	// Activities replay from private receipts after an orchestration redelivery.
	if result := runStationWorkflow(t, s, operation); result.State != "ready" {
		t.Fatalf("saved result not reusable: %+v", result)
	}
	request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 200)
	for i := 0; i < 3; i++ {
		request(t, h, "GET", pending.Preparation.StatusURL, nil, 200)
	}
	if f.dialogue.Load() != 2 || f.review.Load() != 2 || f.speech.Load() != 1 {
		t.Fatal("replay purchased another provider attempt")
	}
	parent, _ := s.Store.Workflow(context.Background(), operation.ID)
	var ids struct {
		CompositionID string `json:"composition_id"`
	}
	if json.Unmarshal(parent.Result, &ids) != nil || ids.CompositionID == "" {
		t.Fatal("missing saved dialogue")
	}
	review, err := s.Store.WorkflowStage(context.Background(), ids.CompositionID, "review")
	if err != nil || !strings.Contains(string(review.Output), "Fixture objection") {
		t.Fatal("review objections not retained privately", err)
	}
	if strings.Contains(response.Body.String(), "Fixture objection") || strings.Contains(response.Body.String(), "local-fixture-only") {
		t.Fatal("private workflow data leaked")
	}
}

func TestDurablePreparationRejectsAfterOneCorrectionWithoutRepeatedCharges(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.rejectReviews = 2
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
	body := map[string]any{"expected_coverage_id": selection.Selected.CoverageID}
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", body, 202).Body.Bytes(), &pending)
	operation, err := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	if err != nil {
		t.Fatal(err)
	}
	result := runStationWorkflow(t, s, operation)
	if result.Code != "editorial_review_rejected" {
		t.Fatalf("wrong domain outcome: %+v", result)
	}
	for i := 0; i < 3; i++ {
		response := request(t, h, "POST", path+"/prepare", body, 422)
		if !strings.Contains(response.Body.String(), "editorial_review_rejected") || strings.Contains(response.Body.String(), "Fixture objection") {
			t.Fatal("unsafe rejection response", response.Body.String())
		}
		request(t, h, "GET", pending.Preparation.StatusURL, nil, 422)
	}
	if f.dialogue.Load() != 2 || f.review.Load() != 2 || f.speech.Load() != 0 {
		t.Fatalf("rejected story was repurchased or recorded: %d/%d/%d", f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	selection = readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
	if selection.Selected == nil || selection.Selected.ScriptReady {
		t.Fatal("rejected script was published")
	}
}

func TestDurablePreparationOutboxSurvivesOfflineSubmissionAndStatusReadsDoNotDispatch(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	runtime := &fixtureWorkflows{}
	s.Workflows = runtime
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
	var first, second preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 202).Body.Bytes(), &first)
	operation, _ := s.Store.Workflow(context.Background(), first.Preparation.ID)
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 202).Body.Bytes(), &second)
	if first.Preparation.ID != second.Preparation.ID {
		t.Fatal("retry made another operation")
	}
	request(t, h, "GET", first.Preparation.StatusURL, nil, 202)
	if len(runtime.starts) != 0 {
		t.Fatal("read dispatched offline work")
	}
	runtime.mu.Lock()
	runtime.connected = true
	runtime.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.RunWorkflowDispatch(ctx) }()
	deadline := time.Now().Add(time.Second)
	for {
		runtime.mu.Lock()
		starts := append([]workflows.OperationRef{}, runtime.starts...)
		runtime.mu.Unlock()
		if len(starts) > 0 {
			if starts[0].ID != operation.ID || !starts[0].Deadline.Equal(operation.Deadline) {
				t.Fatal("dispatch changed frozen intent")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("outbox not dispatched")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if f.dialogue.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
		t.Fatal("outbox called providers directly")
	}
}

func TestDurableSharedPreparationSurvivesWaiterRevocationAndKeepsReadsAuthorized(t *testing.T) {
	s, _ := setup(t, testSpeech{})
	service, err := auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	t.Cleanup(service.Close)
	alice, err := service.CreateAccount(context.Background(), "workflow-alice", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := service.CreateAccount(context.Background(), "workflow-bob", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	s.Auth = service
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	h := s.Handler()
	aliceCookie, bobCookie := loginCookie(t, s, h, alice), loginCookie(t, s, h, bob)
	alicePath := "/v1/listeners/" + alice.ListenerID + "/stations/ai-tech"
	bobPath := "/v1/listeners/" + bob.ListenerID + "/stations/ai-tech"
	selection := readSelection(t, secureRequest(t, h, aliceCookie, "POST", alicePath+"/selection", editorial.ListeningOptions{}, 200, nil).Body.Bytes())
	body := map[string]any{"expected_coverage_id": selection.Selected.CoverageID}
	var a, b preparationEnvelope
	_ = json.Unmarshal(secureRequest(t, h, aliceCookie, "POST", alicePath+"/prepare", body, 202, nil).Body.Bytes(), &a)
	if err := s.Store.RevokeAccount(context.Background(), alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(secureRequest(t, h, bobCookie, "POST", bobPath+"/prepare", body, 202, nil).Body.Bytes(), &b)
	if a.Preparation.ID != b.Preparation.ID {
		t.Fatal("shared request was not joined")
	}
	operation, err := s.Store.Workflow(context.Background(), a.Preparation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result := runStationWorkflow(t, s, operation); result.State != "ready" {
		t.Fatalf("one revoked waiter poisoned station production: %+v", result)
	}
	secureRequest(t, h, aliceCookie, "GET", a.Preparation.StatusURL, nil, 401, nil)
	secureRequest(t, h, bobCookie, "GET", a.Preparation.StatusURL, nil, 403, nil)
	secureRequest(t, h, nil, "GET", b.Preparation.StatusURL, nil, 401, nil)
	ready := finitePreparedResult(t, secureRequest(t, h, bobCookie, "GET", b.Preparation.StatusURL, nil, 200, nil))
	secureRequest(t, h, aliceCookie, "GET", "/v1/segments/"+ready.Segment.ID+"/audio", nil, 401, nil)
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("shared preparation repeated work")
	}
}

type capacityFixtureRegistry struct {
	*testsuite.TestWorkflowEnvironment
	prepared func(workflows.StepResult)
	record   func(context.Context, func() (workflows.StepResult, error)) (workflows.StepResult, error)
}

func (r capacityFixtureRegistry) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name == workflows.PreparePublicationName {
		original := fn.(func(context.Context, workflows.OperationRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.OperationRef) (workflows.StepResult, error) {
			result, err := original(ctx, ref)
			if err == nil && r.prepared != nil {
				r.prepared(result)
			}
			return result, err
		}
	}
	if options.Name == workflows.RecordPublicationName && r.record != nil {
		original := fn.(func(context.Context, workflows.OperationRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.OperationRef) (workflows.StepResult, error) {
			return r.record(ctx, func() (workflows.StepResult, error) { return original(ctx, ref) })
		}
	}
	r.TestWorkflowEnvironment.RegisterActivityWithOptions(fn, options)
}

func TestDurableBackgroundDefersWithoutChargesAndExplicitJoinPromotesWithinOriginalBudget(t *testing.T) {
	s, h := setup(t, testSpeech{})
	enableBackgroundReadiness(t, s, h)
	f, gate, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	judgeBackgroundReadinessStories(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	operation, err := s.StartBackgroundWorkflowForTest(context.Background(), "ai-tech", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !operation.Background {
		t.Fatal("optional work lost background priority")
	}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	promoted, recordDeferred := false, false
	s.RegisterWorkflows(capacityFixtureRegistry{TestWorkflowEnvironment: env, prepared: func(result workflows.StepResult) {
		if promoted || result.State != "deferred" {
			return
		}
		if f.dialogue.Load() != 0 || f.assessment.Load() != 0 || f.review.Load() != 0 || f.speech.Load() != 0 {
			t.Fatal("optional job consumed the listener's only slot")
		}
		var pending preparationEnvelope
		_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
		if pending.Preparation.ID != operation.ID {
			t.Fatal("explicit join replaced optional workflow")
		}
		current, _ := s.Store.Workflow(context.Background(), operation.ID)
		if current.Background || !current.Deadline.Equal(operation.Deadline) {
			t.Fatal("promotion reset policy or failed")
		}
		promoted = true
	}, record: func(ctx context.Context, run func() (workflows.StepResult, error)) (workflows.StepResult, error) {
		if recordDeferred {
			return run()
		}
		_, release, err := gate.BeginJob(usage.WithScope(ctx, "ai-tech", "other-story", "dialogue"))
		if err != nil {
			t.Fatal(err)
		}
		result, err := run()
		release()
		if err != nil || result.State != "deferred" || f.speech.Load() != 0 {
			t.Fatalf("temporary recording contention was not deferred: %+v %v", result, err)
		}
		recordDeferred = true
		return result, err
	}})
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result workflows.StepResult
	if err := env.GetWorkflowResult(&result); err != nil || result.State != "ready" || !promoted || !recordDeferred {
		t.Fatalf("did not recover admitted production: %+v %v", result, err)
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("capacity deferral repurchased completed work")
	}
}
