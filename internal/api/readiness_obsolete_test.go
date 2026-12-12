package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/testsuite"
)

type readinessWorkflowWriter struct{ *developerPreparationWriter }

func (p readinessWorkflowWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	// Durable requests retain the brief as JSON; the local preview fixture
	// expects the decoded value used by direct preparation.
	if raw, ok := request.Input.(json.RawMessage); ok && request.Task == "dialogue" {
		var brief providers.Brief
		if err := json.Unmarshal(raw, &brief); err != nil {
			return nil, err
		}
		request.Input = brief
	}
	return p.developerPreparationWriter.GenerateJSON(ctx, request)
}

func readinessDescriptionEdit(t *testing.T, s *Server) {
	t.Helper()
	channel := s.Producer.SnapshotChannel()
	raw, err := json.Marshal(map[string]any{"settings_version": channel.SettingsVersion, "description": "Updated station description."})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PATCH", "/v1/channels/"+channel.ID, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-FinalFM-Admin", "true")
	r.SetPathValue("id", channel.ID)
	w := httptest.NewRecorder()
	s.updateChannel(w, r)
	if w.Code != 200 || s.Producer.SnapshotChannel().SettingsVersion != channel.SettingsVersion+1 {
		t.Fatalf("description edit failed: %d %s", w.Code, w.Body.String())
	}
}

func readinessExecuteWorkflow(t *testing.T, s *Server, operation domain.WorkflowOperation) workflows.StepResult {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	s.RegisterWorkflows(env)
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

func TestReadinessDescriptionEditRetiresObsoletePreparationsAndRefills(t *testing.T) {
	s, writer, speech := developerReadinessFixture(t, 6)
	s.Producer.Text = readinessWorkflowWriter{writer}
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	obsolete, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(obsolete) != 3 {
		t.Fatal("initial target was not filled", len(obsolete), err)
	}
	for _, operation := range obsolete {
		if err := s.Store.SetWorkflowWaiting(ctx, operation.ID, "planning", "selection_changed", operation.Deadline.Add(-time.Minute), s.now()); err != nil {
			t.Fatal(err)
		}
	}
	readinessDescriptionEdit(t, s)
	if _, err := s.Producer.JudgeNewStories(editorial.WithStoryJudgePass(usage.WithBackground(ctx)), "", false, 20, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	state, err := s.readinessPolicyState(ctx, "ai-tech", s.now())
	if err != nil {
		t.Fatal(err)
	}
	pool, ready, progress, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || len(pool) != 6 || ready != 0 || progress != 0 {
		t.Fatalf("obsolete work occupies target: candidates=%d ready=%d in_progress=%d err=%v", len(pool), ready, progress, err)
	}
	// Projection is read-only; retirement belongs to the preparation pass.
	if open, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now()); err != nil || len(open) != 3 {
		t.Fatal("status read mutated open preparations", len(open), err)
	}
	s.prepareDeveloperStories(ctx)
	for _, operation := range obsolete {
		retired, err := s.Store.Workflow(ctx, operation.ID)
		if err != nil || retired.Status != domain.WorkflowStatusCanceled || retired.Code != "background_preempted" || !retired.RetryAt.IsZero() {
			t.Fatal("obsolete retry was not retired", retired, err)
		}
	}
	current, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(current) != state.Target || writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("description edit did not refill current intents", len(current), err)
	}
	for _, operation := range current {
		if operation.SettingsVersion != s.Producer.SnapshotChannel().SettingsVersion {
			t.Fatal("replacement retained obsolete settings", operation)
		}
		if result := readinessExecuteWorkflow(t, s, operation); result.State != domain.WorkflowStatusReady {
			t.Fatal("replacement did not become ready", result)
		}
	}
	_, ready, progress, err = s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || ready != state.Target || progress != 0 || writer.writes.Load() != 3 || speech.calls.Load() != 3 {
		t.Fatalf("target did not become ready: ready=%d progress=%d writes=%d speech=%d err=%v", ready, progress, writer.writes.Load(), speech.calls.Load(), err)
	}
}

func TestReadinessCountsOnlyCurrentRecordingIdentity(t *testing.T) {
	s, _, _ := developerReadinessFixture(t, 6)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(operations) != 3 {
		t.Fatal(len(operations), err)
	}
	// Same story and station revision, but a different recording identity
	// (for example, a replaced provider or writing-length policy).
	for _, background := range []bool{true, false} {
		other := operations[0]
		other.ID = "obsolete-background-identity"
		if !background {
			other.ID = "obsolete-listener-identity"
		}
		other.BaseID, other.ReceiptID = "", ""
		other.Background = background
		if _, _, err := s.Store.EnsureWorkflow(ctx, other); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.readinessPolicyState(ctx, "ai-tech", s.now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, progress, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || progress != state.Target {
		t.Fatal("obsolete recording identities occupy current target", progress, err)
	}
}

func TestReadinessSwitchOffClosesObsoletePreparations(t *testing.T) {
	for _, mode := range []string{"developer_on_play", "station_on_play"} {
		t.Run(mode, func(t *testing.T) {
			s, writer, speech := developerReadinessFixture(t, 3)
			s.Workflows = developerJudgeWorkflows{}
			ctx := context.Background()
			s.prepareDeveloperStories(ctx)
			operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
			if err != nil || len(operations) != 3 {
				t.Fatal("missing initial preparations", len(operations), err)
			}
			readinessDescriptionEdit(t, s)
			if mode == "developer_on_play" {
				developerSetPreparation(t, s, "on_play")
			} else {
				revision, err := s.Store.StationReadiness(ctx, "ai-tech")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Store.SaveReadinessRevision(ctx, "ai-tech", revision.Revision, domain.ReadinessSettings{Preset: domain.ReadinessOnPlay}, store.ReadinessRevision{SavedAt: s.now(), SavedBy: "fixture", Origin: "owner"}); err != nil {
					t.Fatal(err)
				}
			}
			r := httptest.NewRequest("GET", "/v1/stations/ai-tech/readiness", nil)
			r.SetPathValue("id", "ai-tech")
			w := httptest.NewRecorder()
			s.writeStationReadiness(w, r, store.ReadinessRevision{})
			var status stationReadinessResponse
			if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || w.Code != 200 || status.InProgress == nil || *status.InProgress != 0 {
				t.Fatal("status counts obsolete work after switch-off", w.Body.String(), err)
			}
			for _, operation := range operations {
				_, _, _, err := s.workflowProductionContext(ctx, operation)
				if !errors.Is(err, errReadinessPreempted) {
					t.Fatal("obsolete settings masked readiness preemption", err)
				}
				if result := readinessExecuteWorkflow(t, s, operation); result.State != domain.WorkflowStatusCanceled || result.Code != "background_preempted" {
					t.Fatal("workflow lost terminal cancellation", result)
				}
			}
			if open, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now()); err != nil || len(open) != 0 || writer.writes.Load() != 0 || speech.calls.Load() != 0 {
				t.Fatal("switch-off left optional work open or dispatched providers", len(open), err)
			}
		})
	}
}

func TestReadinessPromotionWinsObsoletePreparationRetirement(t *testing.T) {
	s, _, _ := developerReadinessFixture(t, 6)
	s.Workflows = developerJudgeWorkflows{}
	ctx := context.Background()
	s.prepareDeveloperStories(ctx)
	operations, err := s.Store.ReadinessWorkflows(ctx, "ai-tech", s.now())
	if err != nil || len(operations) != 3 {
		t.Fatal(len(operations), err)
	}
	// The activity has already read Background=true when the listener joins.
	stale := operations[0]
	state, err := s.readinessPolicyState(ctx, "ai-tech", s.now())
	if err != nil {
		t.Fatal(err)
	}
	pool, _, _, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil {
		t.Fatal(err)
	}
	var selected editorial.ListeningCandidate
	for _, candidate := range pool {
		if candidate.StoryID == stale.ResourceID {
			selected = candidate
			break
		}
	}
	promoted, err := s.startStationWorkflow(ctx, s.Producer, selected, "", false)
	if err != nil || promoted.Background || promoted.ID != stale.ID {
		t.Fatal(promoted, err)
	}
	readinessDescriptionEdit(t, s)
	// Retirement scanned Background=true before the listener joined. Its
	// atomic claim must observe the promotion instead of canceling that work.
	if err := s.retireObsoleteReadinessWorkflows(ctx, s.Producer.SnapshotChannel(), operations); err != nil {
		t.Fatal(err)
	}
	developerSetPreparation(t, s, "on_play")
	work, _, _, err := s.workflowProductionContext(ctx, stale)
	if !errors.Is(err, editorial.ErrChannelChanged) || usage.IsBackground(work) {
		t.Fatal("stale activity ignored promotion before configuration check", err, usage.IsBackground(work))
	}
	developerSetPreparation(t, s, "ahead_of_time")
	s.prepareDeveloperStories(ctx)
	after, err := s.Store.Workflow(ctx, stale.ID)
	if err != nil || after.Background || domain.WorkflowStatusClosed(after.Status) || string(after.Input) != string(promoted.Input) || !after.Deadline.Equal(promoted.Deadline) {
		t.Fatal("retirement canceled or rewrote promoted work", after, err)
	}
	for _, operation := range operations[1:] {
		after, err := s.Store.Workflow(ctx, operation.ID)
		if err != nil || !readinessPreemptedOperation(after) {
			t.Fatal("unpromoted obsolete work survived", after, err)
		}
	}
	state, err = s.readinessPolicyState(ctx, "ai-tech", s.now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, progress, err := s.readinessCandidates(ctx, s.Producer, state, "")
	if err != nil || progress != state.Target {
		t.Fatal("obsolete listener work displaced current target", progress, err)
	}
}
