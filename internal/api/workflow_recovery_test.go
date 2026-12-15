package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

func TestDurableFrozenDialogueDoesNotCacheUnderNewReporting(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	stories, _ := s.Store.Stories(ctx)
	old := stories[0].Sources[0]
	updated := old
	updated.Excerpt = "The fictional university now reports a corrected evaluation: the robot succeeds in outdoor navigation using a new sensor, with different measured limits."
	sources, _ := stationCatalog(t, s)
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202).Body.Bytes(), &pending)
	operation, _ := s.Store.Workflow(ctx, pending.Preparation.ID)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	changed := false
	s.RegisterWorkflows(recoveryWorkflowRegistry{TestWorkflowEnvironment: env, afterPrepare: func(result workflows.StepResult) {
		if result.CompositionID != "" && !changed {
			changed = true
			importStationReports(t, s, sources[0], []domain.Article{updated})
		}
	}})
	env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	first := finitePreparedResult(t, request(t, h, "GET", pending.Preparation.StatusURL, nil, 200))
	if first.Segment.Sources[0].Excerpt != old.Excerpt {
		t.Fatal("first publication lost its paid frozen evidence", first.Segment.Sources)
	}
	finished, err := s.Store.Workflow(ctx, operation.ID)
	var saved struct {
		CompositionID string `json:"composition_id"`
	}
	if err != nil || json.Unmarshal(finished.Result, &saved) != nil || saved.CompositionID == "" {
		t.Fatal("frozen publication lost its composition receipt", finished, err)
	}
	child, err := s.Store.Workflow(ctx, saved.CompositionID)
	var input struct {
		Spec editorial.DialogueSpec `json:"spec"`
	}
	if err != nil || json.Unmarshal(child.Input, &input) != nil || len(input.Spec.PublicationInput) == 0 {
		t.Fatal("frozen publication lost the full evidence snapshot", child, err)
	}
	if first.Segment.Length == nil || input.Spec.Length == nil || first.Segment.Length.WordCeiling != input.Spec.MaxWords || first.Segment.Length.WordCeiling != input.Spec.Length.WordCeiling || first.Segment.WritingEvidenceVersion != input.Spec.WritingEvidenceVersion {
		t.Fatal("new publication changed its frozen writing policy", first.Segment.Length, input.Spec.Length, input.Spec.MaxWords)
	}
	next := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	if next == nil || next.CoverageID == selected.CoverageID || next.ScriptReady {
		t.Fatal("updated report did not yield unprepared update coverage", next)
	}
	// Directly exercise the same publication boundary so a poisoned cache
	// fails immediately rather than hiding behind six hours of durable waits.
	prepared, err := s.Producer.PrepareListening(ctx, next.CoverageID, "alice", false)
	if err != nil || prepared.Candidate.CoverageID != next.CoverageID || prepared.Segment.ID == first.Segment.ID {
		t.Fatal("new evidence reused the earlier cached coverage", prepared.Candidate, err)
	}
	if prepared.Segment.Sources[0].Excerpt != updated.Excerpt || prepared.Segment.EvidenceFingerprint == first.Segment.EvidenceFingerprint || f.dialogue.Load() != 2 || f.review.Load() != 2 {
		t.Fatal("update did not retain its own script/evidence identity", prepared.Segment, f.dialogue.Load(), f.review.Load())
	}
}

type exhaustedDialogueRegistry struct {
	*testsuite.TestWorkflowEnvironment
}

func (r exhaustedDialogueRegistry) RegisterActivityWithOptions(fn any, options activity.RegisterOptions) {
	if options.Name == workflows.DialogueStageName {
		stage := fn.(func(context.Context, workflows.StageRef) (workflows.StepResult, error))
		fn = func(ctx context.Context, ref workflows.StageRef) (workflows.StepResult, error) {
			if ref.Stage == "review" {
				return workflows.StepResult{Code: "workflow_attempts_exhausted"}, nil
			}
			return stage(ctx, ref)
		}
	}
	r.TestWorkflowEnvironment.RegisterActivityWithOptions(fn, options)
}

func TestAdministratorRetryReopensExhaustedDialogueAndReusesDraft(t *testing.T) {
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
	var originalChild string
	var operation domain.WorkflowOperation
	for generation := 1; generation <= domain.MaxWorkflowGenerations; generation++ {
		var pending preparationEnvelope
		_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", body, 202).Body.Bytes(), &pending)
		operation, _ = s.Store.Workflow(ctx, pending.Preparation.ID)
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		s.RegisterWorkflows(exhaustedDialogueRegistry{env})
		env.ExecuteWorkflow(workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		operation, _ = s.Store.Workflow(ctx, operation.ID)
		var saved struct {
			CompositionID string `json:"composition_id"`
		}
		_ = json.Unmarshal(operation.Result, &saved)
		child, err := s.Store.Workflow(ctx, saved.CompositionID)
		if err != nil || child.Generation != generation || child.Status != "expired" || operation.Status != "expired" {
			t.Fatal("fixture did not exhaust both generations", operation, child, err)
		}
		if originalChild == "" {
			originalChild = child.ID
		}
	}
	request(t, h, "POST", path+"/prepare", body, 409)
	url := "/v1/admin/production/operations/" + operation.ID + "/retry"
	retry := func() domain.WorkflowOperation {
		t.Helper()
		r := httptest.NewRequest("POST", "http://127.0.0.1:8768"+url, nil)
		r.Header.Set("X-FinalFM-Admin", "true")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var response struct{ Operation domain.WorkflowOperation }
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatal("administrator could not retry exhausted preparation", w.Code, w.Body.String())
		}
		value, err := s.Store.Workflow(ctx, response.Operation.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	resumed := retry()
	if resumed.Generation != 4 || retry().ID != resumed.ID {
		t.Fatal("administrator retry did not join one new generation", resumed)
	}
	if result := runStationWorkflow(t, s, resumed); result.State != "ready" {
		t.Fatal("administrator retry remained bound to the exhausted child", result)
	}
	child, _ := s.Store.LatestWorkflow(ctx, originalChild)
	if child.Generation != 4 || child.Status != "done" || child.ReceiptID != originalChild || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("administrator retry repurchased completed work or failed to resume", child, f.dialogue.Load(), f.review.Load(), f.speech.Load())
	}
	originalDraft, err := s.Store.WorkflowStage(ctx, originalChild, "draft")
	reusedDraft, readErr := s.Store.WorkflowStage(ctx, child.ID, "draft")
	if err != nil || readErr != nil || originalDraft.Status != "done" || reusedDraft.Status != "done" || string(originalDraft.Output) != string(reusedDraft.Output) || reusedDraft.Attempts != originalDraft.Attempts {
		t.Fatal("new generation changed a successful paid draft receipt", originalDraft, reusedDraft, err, readErr)
	}
	before, _ := s.Store.UsageEvents(ctx, time.Time{}, "ai-tech")
	if result := runStationWorkflow(t, s, resumed); result.State != "ready" {
		t.Fatal("completed administrator retry could not be redelivered", result)
	}
	after, _ := s.Store.UsageEvents(ctx, time.Time{}, "ai-tech")
	if len(before) != len(after) {
		t.Fatal("redelivery repeated provider work")
	}
}

func TestFinitePlayMovesPastExhaustedLeaderToHealthyPendingStory(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	leader := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes()).Selected
	for generation := 1; generation <= domain.MaxWorkflowGenerations; generation++ {
		var pending preparationEnvelope
		_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": leader.CoverageID}, 202).Body.Bytes(), &pending)
		operation, _ := s.Store.Workflow(ctx, pending.Preparation.ID)
		if err := s.Store.SetWorkflowState(ctx, operation.ID, "expired", "writing", "workflow_attempts_exhausted", nil, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	sources, _ := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/healthy-pending", Publisher: sources[0].Name, Title: "A fictional chip factory expands manufacturing capacity", Excerpt: "A separate fictional report details new chip equipment and staffing.", PublishedAt: now.Add(-2 * time.Hour)}})
	selected := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
	if selected.Selected == nil || selected.Selected.CoverageID == leader.CoverageID || len(selected.Upcoming) != 1 || selected.Upcoming[0].CoverageID != leader.CoverageID || selected.Upcoming[0].Preparation.State != "expired" {
		t.Fatal("exhausted leader still blocks ordinary Play or disappears from the unheard list", selected)
	}
	var pending preparationEnvelope
	_ = json.Unmarshal(request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 202).Body.Bytes(), &pending)
	operation, _ := s.Store.Workflow(ctx, pending.Preparation.ID)
	if result := runStationWorkflow(t, s, operation); result.State != "ready" {
		t.Fatal("healthy pending story did not become playable", result)
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("Play spent work on the exhausted story")
	}
}
