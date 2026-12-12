package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

type workflowStarter interface {
	Status() workflows.Status
	Execute(context.Context, string, string, any) (client.WorkflowRun, error)
}

type stationWorkflowInput struct {
	ExpectedCoverageID string                   `json:"expected_coverage_id"`
	Actor              string                   `json:"actor"`
	Admin              bool                     `json:"admin"`
	HistoryID          string                   `json:"history_id"`
	SettingsVersion    int                      `json:"settings_version"`
	Models             providers.WorkflowModels `json:"models"`
	Developer          domain.DeveloperSettings `json:"developer"`
}

type stationWorkflowResult struct {
	CompositionID string `json:"composition_id,omitempty"`
	ShowID        string `json:"show_id,omitempty"`
	SegmentID     string `json:"segment_id,omitempty"`
	AudioKey      string `json:"audio_key,omitempty"`
}

type dialogueWorkflowInput struct {
	ParentID string                 `json:"parent_id"`
	Spec     editorial.DialogueSpec `json:"spec"`
}

type compositionResult struct {
	Dialogue providers.Dialogue `json:"dialogue"`
	Review   string             `json:"review"`
}

func workflowJSON(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

func (s *Server) durableWorkflowsEnabled() bool {
	return s.Workflows != nil && s.Workflows.Status().Enabled
}

func (s *Server) RegisterWorkflows(w worker.Registry) {
	w.RegisterWorkflowWithOptions(workflows.StationPreparation, workflow.RegisterOptions{Name: workflows.StationPreparationName})
	w.RegisterWorkflowWithOptions(workflows.Dialogue, workflow.RegisterOptions{Name: workflows.DialogueName})
	w.RegisterActivityWithOptions(s.prepareWorkflowPublication, activity.RegisterOptions{Name: workflows.PreparePublicationName})
	w.RegisterActivityWithOptions(s.recordWorkflowPublication, activity.RegisterOptions{Name: workflows.RecordPublicationName})
	w.RegisterActivityWithOptions(s.runDialogueWorkflowStage, activity.RegisterOptions{Name: workflows.DialogueStageName})
	w.RegisterActivityWithOptions(s.finishProductionWorkflow, activity.RegisterOptions{Name: workflows.FinishOperationName})
}

func (s *Server) currentWorkflowModels(ctx context.Context, producer *editorial.Producer) providers.WorkflowModels {
	if s.Models != nil {
		pair, ok := providers.SnapshotFromContext(ctx)
		if !ok {
			pair = s.Models.Current()
		}
		return s.Models.DescribeWorkflowModels(pair)
	}
	var speech providers.SpeechProvider
	if s.Audio != nil {
		speech = s.Audio.SpeechProvider(ctx)
	}
	return providers.DescribeWorkflowModels(providers.Snapshot{Text: producer.Text, Speech: speech})
}

func (s *Server) workflowProductionContext(ctx context.Context, operation domain.WorkflowOperation) (context.Context, *editorial.Producer, stationWorkflowInput, error) {
	var input stationWorkflowInput
	// A retained cancellation is terminal even if readiness is re-enabled or
	// settings/deadlines change before an activity acknowledgment is retried.
	if readinessPreemptedOperation(operation) {
		return ctx, nil, input, errReadinessPreempted
	}
	if json.Unmarshal(operation.Input, &input) != nil {
		return ctx, nil, input, store.ErrWorkflowInvalid
	}
	if !time.Now().Before(operation.Deadline) {
		return ctx, nil, input, context.DeadlineExceeded
	}
	// Optional work must close before an obsolete station/provider configuration
	// can leave it retrying. The atomic preemption check preserves a listener
	// promotion even when this activity read Background before the promotion.
	if operation.Background {
		ctx = usage.WithBackground(ctx)
		if err := s.recheckBackgroundReadiness(ctx, operation.StationID); err != nil {
			if !errors.Is(err, errReadinessPreempted) {
				return ctx, nil, input, err
			}
			preempted, closeErr := s.Store.PreemptBackgroundWorkflow(ctx, operation.ID, s.now())
			if closeErr != nil {
				return ctx, nil, input, closeErr
			}
			if preempted {
				return ctx, nil, input, err
			}
			usage.PromoteBackground(ctx)
		}
		if usage.IsBackground(ctx) {
			ctx = editorial.WithReadinessWindow(ctx)
		}
	}
	if s.Auth != nil && input.Actor != "" {
		principal, err := s.Store.ActiveListenerPrincipal(ctx, input.Actor)
		if err != nil {
			return ctx, nil, input, auth.ErrUnauthorized
		}
		input.Admin = principal.IsAdmin()
		ctx = auth.WithPrincipal(ctx, principal)
	}
	producer, err := s.channelProducer(ctx, operation.StationID)
	if err != nil {
		return ctx, nil, input, err
	}
	channel, err := s.Store.Channel(ctx, operation.StationID)
	if err != nil {
		return ctx, nil, input, err
	}
	if channel.SettingsVersion != input.SettingsVersion || producer.SnapshotChannel().SettingsVersion != input.SettingsVersion || input.Actor != stationProductionActor(channel) {
		return ctx, nil, input, editorial.ErrChannelChanged
	}
	if err := s.stationProductionCapability(ctx, channel.ID); err != nil {
		return ctx, nil, input, err
	}
	if channel.HiddenFrom(input.Actor) || channel.DeletedAt != nil || !(s.channelVisible(channel, input.Actor) || s.Auth == nil && channel.OwnerID == "") {
		return ctx, nil, input, store.ErrNotFound
	}
	var pair providers.Snapshot
	if s.Models != nil {
		pair, err = s.Models.RestoreWorkflowModels(input.Models)
		if err != nil {
			return ctx, nil, input, err
		}
	} else {
		pair = providers.Snapshot{Text: producer.Text}
		if s.Audio != nil {
			pair.Speech = s.Audio.SpeechProvider(ctx)
		}
		if !input.Models.Matches(pair) {
			return ctx, nil, input, providers.ErrWorkflowConfiguration
		}
	}
	ctx = providers.WithSnapshot(ctx, pair)
	ctx = editorial.WithDeveloperSettings(ctx, input.Developer)
	ctx = editorial.WithListeningHistory(ctx, input.HistoryID)
	ctx = usage.WithScope(ctx, channel.ID, operation.ResourceID, "")
	return ctx, producer, input, nil
}

type pendingDialogueComposer struct {
	server *Server
	parent domain.WorkflowOperation
	prior  string
}

func (c *pendingDialogueComposer) FrozenDialogueSpec(ctx context.Context) (*editorial.DialogueSpec, error) {
	if c.prior == "" {
		return nil, nil
	}
	prior, err := c.server.Store.LatestWorkflow(ctx, c.prior)
	if err != nil {
		return nil, err
	}
	var input dialogueWorkflowInput
	if prior.Kind != "dialogue" || json.Unmarshal(prior.Input, &input) != nil {
		return nil, store.ErrWorkflowInvalid
	}
	return &input.Spec, nil
}

func (c *pendingDialogueComposer) Compose(ctx context.Context, spec editorial.DialogueSpec) (providers.Dialogue, string, error) {
	receiptID := c.parent.ReceiptID
	if receiptID == "" {
		receiptID = c.parent.ID
	}
	id := domain.Hash("dialogue-workflow-v1", receiptID, domain.JSONHash(spec))
	if c.prior != "" {
		prior, err := c.server.Store.LatestWorkflow(ctx, c.prior)
		if err != nil {
			return providers.Dialogue{}, "", err
		}
		var frozen dialogueWorkflowInput
		if prior.Kind != "dialogue" || json.Unmarshal(prior.Input, &frozen) != nil {
			return providers.Dialogue{}, "", store.ErrWorkflowInvalid
		}
		// Related reporting can change while production waits. Current scope
		// checks still apply, but completed writing belongs to its frozen brief.
		id, spec = prior.BaseID, frozen.Spec
	}
	if inspector, ok := c.server.Workflows.(interface {
		ExecutionClosed(context.Context, string) (bool, error)
	}); ok {
		prior, err := c.server.Store.LatestWorkflow(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return providers.Dialogue{}, "", err
		}
		if err == nil && !domain.WorkflowStatusClosed(prior.Status) {
			closed, err := inspector.ExecutionClosed(ctx, "rill-dialogue-"+prior.ID)
			if err != nil {
				return providers.Dialogue{}, "", err
			}
			if closed {
				if err := c.server.Store.SetWorkflowState(ctx, prior.ID, domain.WorkflowStatusExpired, prior.Stage, "workflow_interrupted", prior.Result, time.Now().UTC()); err != nil {
					return providers.Dialogue{}, "", err
				}
			}
		}
	}
	retryRequestID := ""
	if c.parent.RetryRequestID != "" {
		retryRequestID = c.parent.ID
	}
	child, _, err := c.server.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{
		ID: id, Kind: "dialogue", StationID: c.parent.StationID, ResourceID: c.parent.ResourceID,
		SettingsVersion: c.parent.SettingsVersion,
		RetryRequestID:  retryRequestID,
		Background:      c.parent.Background,
		CreatedAt:       time.Now().UTC(), Deadline: c.parent.Deadline,
		Input: workflowJSON(dialogueWorkflowInput{ParentID: c.parent.ID, Spec: spec}),
	})
	if err != nil {
		return providers.Dialogue{}, "", err
	}
	if child.Status == "done" {
		var result compositionResult
		if json.Unmarshal(child.Result, &result) != nil || result.Review != "model-reviewed" {
			return result.Dialogue, "", providers.ErrMalformed
		}
		return result.Dialogue, result.Review, nil
	}
	if domain.WorkflowRejected(child.Status, child.Code) {
		return providers.Dialogue{}, "", editorial.ErrReviewRejected
	}
	if domain.WorkflowRetryable(child.Status, child.Code) {
		return providers.Dialogue{}, "", workflowFailure(child.Code)
	}
	return providers.Dialogue{}, "", &editorial.CompositionPending{ID: child.ID}
}

func workflowFailure(code string) error {
	if code == "editorial_review_rejected" {
		return editorial.ErrReviewRejected
	}
	if code == "selection_changed" {
		return editorial.ErrListeningSelectionChanged
	}
	return &usage.AdmissionError{Code: code, Message: workflowFailureMessage(code)}
}

func workflowFailureMessage(code string) string {
	switch code {
	case "editorial_review_rejected":
		return "This story did not pass editorial review after a correction. Other ready unheard stories can still play."
	case "workflow_interrupted", "preparation_interrupted":
		return "Story preparation was interrupted. Saved work is retained; other ready stories can still play."
	case "configuration_changed":
		return "This story's saved production configuration is unavailable. Other ready stories can still play."
	case "dialogue_invalid":
		return "The generated script did not meet the story requirements. Other ready stories can still play."
	case "provider_busy":
		return "The production provider is temporarily unavailable. Other ready stories can still play."
	case "workflow_deadline_exceeded":
		return "This story could not finish within its preparation time. Other ready stories can still play."
	default:
		return "This story could not be prepared. Other ready unheard stories can still play."
	}
}

func workflowClaim(ctx context.Context) string {
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		return fmt.Sprintf("%s:%s:%d", info.WorkflowExecution.RunID, info.ActivityID, info.Attempt)
	}
	return "local-fixture"
}

func workflowHeartbeat(ctx context.Context) func() {
	if !activity.IsActivity(ctx) {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		timer := time.NewTicker(10 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-timer.C:
				activity.RecordHeartbeat(ctx)
			}
		}
	}()
	return func() { close(done) }
}

// API code uses this safe projection, never WorkflowOperation's private input.
type preparationStatus struct {
	ID                string     `json:"id"`
	State             string     `json:"state"`
	Stage             string     `json:"stage"`
	Code              string     `json:"code,omitempty"`
	Message           string     `json:"message"`
	StatusURL         string     `json:"status_url"`
	RetryAfterSeconds int        `json:"retry_after_seconds"`
	Generation        int        `json:"generation,omitempty"`
	RetryAt           *time.Time `json:"retry_at,omitempty"`
}

func (s *Server) writePreparationStatus(w http.ResponseWriter, r *http.Request, operation domain.WorkflowOperation) {
	if domain.WorkflowRejected(operation.Status, operation.Code) {
		code := operation.Code
		if code == "" {
			code = "preparation_failed"
		}
		apiError(w, http.StatusUnprocessableEntity, code, workflowFailureMessage(code))
		return
	}
	if domain.WorkflowRetryable(operation.Status, operation.Code) || !time.Now().Before(operation.Deadline) {
		apiError(w, http.StatusConflict, "preparation_expired", "This preparation window ended. Play the story again to resume saved work, or ask an administrator to retry it if its automatic retry limit was reached.")
		return
	}
	message := "This story is being prepared. Other ready unheard stories can play while it finishes."
	if s.Workflows == nil || !s.Workflows.Status().Connected {
		message = "Production is reconnecting. Saved recordings remain available."
	}
	projection, err := s.workflowPreparationProjection(r.Context(), operation)
	if err != nil {
		s.fail(w, err)
		return
	}
	if domain.WorkflowWaiting(projection.State) {
		message = projection.Message
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Retry-After", "2")
	var retryAt *time.Time
	if !projection.RetryAt.IsZero() {
		retryAt = &projection.RetryAt
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"preparation": preparationStatus{ID: operation.ID, State: projection.State, Stage: projection.Stage, Code: projection.Code, Message: message,
		StatusURL: "/v1/listeners/" + r.PathValue("id") + "/stations/" + operation.StationID + "/preparations/" + operation.ID, RetryAfterSeconds: 2, Generation: operation.Generation, RetryAt: retryAt}})
}

func (s *Server) workflowPreparationProjection(ctx context.Context, operation domain.WorkflowOperation) (*editorial.ListeningPreparation, error) {
	value := &editorial.ListeningPreparation{ID: operation.ID, State: operation.Status, Stage: operation.Stage, Code: operation.Code, Message: "This story is being prepared.", RetryAt: operation.RetryAt, Generation: operation.Generation}
	if !domain.WorkflowStatusClosed(operation.Status) {
		var saved stationWorkflowResult
		if len(operation.Result) > 0 && json.Unmarshal(operation.Result, &saved) != nil {
			return nil, store.ErrWorkflowInvalid
		}
		if saved.CompositionID != "" {
			child, err := s.Store.Workflow(ctx, saved.CompositionID)
			if err != nil {
				return nil, err
			}
			if child.Status == "running" || domain.WorkflowWaiting(child.Status) {
				value.Stage = child.Stage
				if domain.WorkflowWaiting(child.Status) {
					value.State, value.Code, value.RetryAt = child.Status, child.Code, child.RetryAt
				}
			}
		}
		if !time.Now().Before(operation.Deadline) {
			value.State, value.Code = domain.WorkflowStatusExpired, "workflow_deadline_exceeded"
		}
	}
	if domain.WorkflowRetryable(value.State, value.Code) {
		value.State = domain.WorkflowStatusExpired
	}
	if domain.WorkflowWaiting(value.State) {
		value.Message = workflowWaitingMessage(value.Code)
	} else if domain.WorkflowStatusClosed(value.State) && value.State != "ready" && value.State != "done" {
		value.Message = workflowFailureMessage(value.Code)
	}
	return value, nil
}

func workflowWaitingMessage(code string) string {
	switch code {
	case "provider_busy":
		return "Waiting for the recording or writing provider. Other ready stories can play."
	case "station_budget_exhausted", "shared_budget_exhausted", "owner_budget_exhausted", "allowance_exhausted", "platform_cap":
		return "Waiting for room in the production budget. Other ready stories can play."
	case "production_stopped":
		return "Waiting for an administrator to release Production Stop. Saved recordings can play."
	case "background_preempted", "generation_busy":
		return "Waiting for production capacity. Other ready stories can play."
	case "configuration_changed", "selection_changed":
		return "Waiting for the saved story settings or selection to become available. Other ready stories can play."
	default:
		return "Waiting for production to resume. Saved work is retained and other ready stories can play."
	}
}

func (s *Server) workflowProductionDeadline() time.Duration {
	if configured, ok := s.Workflows.(interface{ ProductionDeadline() time.Duration }); ok {
		return configured.ProductionDeadline()
	}
	return workflows.DefaultProductionDeadline
}

func (s *Server) stationWorkflowID(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate) string {
	return domain.Hash("station-workflow-v1", s.stationRecordingIdentity(ctx, producer.SnapshotChannel(), producer, candidate), fmt.Sprint(candidate.Story.Version))
}

func stationProductionActor(channel domain.Channel) string {
	if channel.OwnerID == "system" {
		return ""
	}
	return channel.OwnerID
}

// The receipt is also an outbox. If Temporal is offline or an HTTP waiter
// leaves after this commit, the dispatcher starts the same immutable operation.
func (s *Server) startStationWorkflow(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate, actor string, admin bool) (domain.WorkflowOperation, error) {
	var empty domain.WorkflowOperation
	ctx, err := producer.PinDeveloperSettings(s.pinModels(ctx))
	if err != nil {
		return empty, err
	}
	developer, err := producer.WorkflowDeveloperSettings(ctx)
	if err != nil {
		return empty, err
	}
	channel := producer.SnapshotChannel()
	now := time.Now().UTC()
	// Production belongs to the station. A revoked/departed waiter cannot
	// poison a shared operation that the current owner still authorizes.
	input := stationWorkflowInput{ExpectedCoverageID: candidate.CoverageID, Actor: stationProductionActor(channel), Admin: s.Auth == nil && admin,
		HistoryID: editorial.ListeningHistoryID(ctx, actor), SettingsVersion: channel.SettingsVersion,
		Models: s.currentWorkflowModels(ctx, producer), Developer: developer}
	operation, _, err := s.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{
		ID: s.stationWorkflowID(ctx, producer, candidate), Kind: "station_preparation", StationID: channel.ID,
		ResourceID: candidate.StoryID, SettingsVersion: channel.SettingsVersion, CreatedAt: now, Deadline: now.Add(s.workflowProductionDeadline()), Input: workflowJSON(input),
		Background: usage.IsBackground(ctx),
	})
	if err != nil {
		return empty, err
	}
	if usage.IsBackground(ctx) {
		if err := s.recordReadinessPreparation(ctx, operation.ID); err != nil {
			return empty, err
		}
	}
	if !usage.IsBackground(ctx) && operation.Background {
		operation, err = s.Store.PromoteWorkflow(ctx, operation.ID, now)
		if err != nil {
			return empty, err
		}
	}
	// A status GET never dispatches. POST may attempt delivery, and a single
	// lifecycle dispatcher covers lost acknowledgments and service outages.
	if !domain.WorkflowStatusClosed(operation.Status) && s.Workflows != nil && s.Workflows.Status().Connected {
		_, _ = s.Workflows.Execute(ctx, "rill-station-"+operation.ID, workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	}
	return operation, nil
}

// RunWorkflowDispatch delivers committed intents, not provider calls. Temporal
// owns execution, ordering and retries; SQLite retains business effects.
func (s *Server) RunWorkflowDispatch(ctx context.Context) {
	if !s.durableWorkflowsEnabled() {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if s.Workflows.Status().Connected {
			s.dispatchPendingWorkflows(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) dispatchPendingWorkflows(ctx context.Context) {
	cursor := ""
	for ctx.Err() == nil {
		operations, err := s.Store.ListPendingWorkflowsAfter(ctx, "station_preparation", 100, time.Now().UTC(), cursor)
		if err != nil || len(operations) == 0 {
			return
		}
		for _, operation := range operations {
			if ctx.Err() != nil {
				return
			}
			id := "rill-station-" + operation.ID
			if inspector, ok := s.Workflows.(interface {
				ExecutionClosed(context.Context, string) (bool, error)
			}); ok {
				closed, err := inspector.ExecutionClosed(ctx, id)
				if err != nil {
					continue
				}
				if closed {
					// A workflow may close before its final local acknowledgment.
					// Retain its effects and allow a later intent to resume them.
					_ = s.Store.SetWorkflowState(ctx, operation.ID, domain.WorkflowStatusExpired, operation.Stage, "workflow_interrupted", operation.Result, time.Now().UTC())
					continue
				}
			}
			_, _ = s.Workflows.Execute(ctx, id, workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
		}
		if len(operations) < 100 {
			return
		}
		cursor = operations[len(operations)-1].ID
	}
}

func (s *Server) retryProductionWorkflow(w http.ResponseWriter, r *http.Request) {
	if !productionAdmin(w, r) {
		return
	}
	if !s.durableWorkflowsEnabled() {
		apiError(w, http.StatusConflict, "workflows_disabled", "Durable production is not enabled.")
		return
	}
	id := r.PathValue("operation")
	if !coverageIdentifier.MatchString(id) {
		apiError(w, http.StatusNotFound, "not_found", "Story preparation was not found.")
		return
	}
	operation, err := s.Store.Workflow(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && operation.Kind != "station_preparation" {
		apiError(w, http.StatusNotFound, "not_found", "Story preparation was not found.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now().UTC()
	operation, _, err = s.Store.RetryWorkflow(r.Context(), operation.ID, now, now.Add(s.workflowProductionDeadline()))
	if errors.Is(err, store.ErrWorkflowChanged) {
		apiError(w, http.StatusConflict, "preparation_active", "This preparation is already active or complete.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.Workflows.Status().Connected {
		_, _ = s.Workflows.Execute(r.Context(), "rill-station-"+operation.ID, workflows.StationPreparationName, workflows.OperationRef{ID: operation.ID, Deadline: operation.Deadline})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": map[string]any{"id": operation.ID, "state": operation.Status, "generation": operation.Generation}})
}

func (s *Server) stationPreparationStatus(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	if _, ok := s.requestChannel(w, r, r.PathValue("station"), false); !ok {
		return
	}
	if !coverageIdentifier.MatchString(r.PathValue("operation")) {
		apiError(w, 404, "not_found", "Story preparation was not found.")
		return
	}
	operation, err := s.Store.Workflow(r.Context(), r.PathValue("operation"))
	if errors.Is(err, store.ErrNotFound) || err == nil && (operation.Kind != "station_preparation" || operation.StationID != r.PathValue("station")) {
		apiError(w, 404, "not_found", "Story preparation was not found.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if operation.Status == "ready" {
		s.respondWorkflowPreparation(w, r, operation)
		return
	}
	s.writePreparationStatus(w, r, operation)
}

func (s *Server) workflowRecording(ctx context.Context, operation domain.WorkflowOperation) (audio.StationRecording, error) {
	var result audio.StationRecording
	var saved stationWorkflowResult
	if operation.Status != "ready" || json.Unmarshal(operation.Result, &saved) != nil || saved.ShowID == "" || saved.SegmentID == "" || saved.AudioKey == "" {
		return result, audio.ErrNotReady
	}
	var err error
	result.Show, err = s.Store.Show(ctx, saved.ShowID)
	if err != nil {
		return result, err
	}
	result.Segment, err = s.Store.Segment(ctx, saved.SegmentID)
	if err != nil {
		return result, err
	}
	result.Story = store.SegmentStorySnapshot(result.Segment)
	result.Asset, err = s.Audio.SegmentAssetContext(ctx, result.Segment, s.segmentCast(result.Segment), saved.AudioKey)
	return result, err
}

func (s *Server) respondWorkflowPreparation(w http.ResponseWriter, r *http.Request, operation domain.WorkflowOperation) {
	var saved stationWorkflowResult
	if json.Unmarshal(operation.Result, &saved) != nil || saved.SegmentID == "" {
		s.fail(w, store.ErrWorkflowInvalid)
		return
	}
	if !s.requireStationSegment(w, r, operation.StationID, saved.SegmentID) {
		return
	}
	recorded, err := s.workflowRecording(r.Context(), operation)
	if errors.Is(err, audio.ErrNotReady) {
		apiError(w, 409, "recording_unavailable", "This saved recording is unavailable. Other ready stories can still play.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	prepared, err := editorial.ListeningPreparedFromSnapshot(recorded.Show, recorded.Segment, recorded.Story)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, operation.StationID, false) {
		return
	}
	s.writePreparedListening(w, r, prepared, recorded.Asset, nil)
}
