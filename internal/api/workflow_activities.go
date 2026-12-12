package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

func (s *Server) prepareWorkflowPublication(ctx context.Context, ref workflows.OperationRef) (workflows.StepResult, error) {
	defer workflowHeartbeat(ctx)()
	operation, err := s.Store.Workflow(ctx, ref.ID)
	if err != nil {
		return workflows.StepResult{}, err
	}
	if operation.Kind != "station_preparation" {
		return workflows.StepResult{Code: "preparation_failed"}, nil
	}
	if operation.Status == "ready" {
		return workflows.StepResult{State: "published"}, nil
	}
	ctx, producer, input, err := s.workflowProductionContext(ctx, operation)
	if err != nil {
		return s.workflowActivityFailure(ctx, operation, "", "", err)
	}
	var saved stationWorkflowResult
	if len(operation.Result) > 0 && json.Unmarshal(operation.Result, &saved) != nil {
		return workflows.StepResult{Code: "preparation_failed"}, nil
	}
	if saved.ShowID != "" && saved.SegmentID != "" {
		return workflows.StepResult{State: "published"}, nil
	}
	// Auxiliary grouping/advice can call providers too. Seal their receipt
	// before yielding to dialogue. A publication replay can use saved advice,
	// but this completed claim cannot admit a new auxiliary transport.
	planning, _, err := s.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: "planning", Input: workflowJSON(map[string]string{"coverage_id": input.ExpectedCoverageID}),
		MaxAttempts: max(1, 2*input.Models.Attempts[domain.RoleGrouping]+input.Models.Attempts[domain.RoleJudge])})
	if err != nil {
		return workflows.StepResult{}, err
	}
	if planning.Status == "done" && saved.CompositionID == "" {
		// The stage receipt can commit immediately before the operation state
		// acknowledgment is lost. Its frozen child still owns the paid work.
		if json.Unmarshal(planning.Output, &saved) != nil {
			return workflows.StepResult{}, store.ErrWorkflowInvalid
		}
	}
	composer := &pendingDialogueComposer{server: s, parent: operation, prior: saved.CompositionID}
	ctx = editorial.WithDialogueComposer(ctx, composer)
	claim := planning.Claim
	if planning.Status != "done" {
		claim = workflowClaim(ctx)
		var execute bool
		planning, execute, err = s.Store.ClaimWorkflowStage(ctx, operation.ID, "planning", claim, time.Now().UTC())
		if err != nil {
			return workflows.StepResult{}, err
		}
		if !execute {
			code := planning.Code
			if code == "" {
				code = "workflow_interrupted"
			}
			return workflows.StepResult{Code: code}, nil
		}
	}
	ctx = usage.WithWorkflowStage(ctx, operation.ID, "planning", claim)
	prepared, err := producer.PrepareListeningAtVersion(ctx, input.ExpectedCoverageID, input.Actor, input.Admin, input.SettingsVersion)
	var pending *editorial.CompositionPending
	if errors.As(err, &pending) {
		saved.CompositionID = pending.ID
		if planning.Status != "done" {
			if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, "planning", claim, workflowJSON(saved), time.Now().UTC()); err != nil {
				return workflows.StepResult{}, err
			}
		}
		if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "writing", "", workflowJSON(saved), time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
		return workflows.StepResult{State: "writing", CompositionID: pending.ID}, nil
	}
	if err != nil {
		stage := "planning"
		if planning.Status == "done" {
			stage = ""
		}
		return s.workflowActivityFailure(ctx, operation, stage, claim, err)
	}
	saved.ShowID, saved.SegmentID = prepared.Show.ID, prepared.Segment.ID
	if planning.Status != "done" {
		if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, "planning", claim, workflowJSON(saved), time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
	}
	if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "recording", "", workflowJSON(saved), time.Now().UTC()); err != nil {
		return workflows.StepResult{}, err
	}
	return workflows.StepResult{State: "published"}, nil
}

func (s *Server) dialogueStageRequest(ctx context.Context, child domain.WorkflowOperation, stage string) (context.Context, domain.WorkflowOperation, editorial.DialogueSpec, providers.JSONRequest, domain.AIRole, int, error) {
	var input dialogueWorkflowInput
	if child.Kind != "dialogue" || json.Unmarshal(child.Input, &input) != nil {
		return ctx, child, input.Spec, providers.JSONRequest{}, "", 0, store.ErrWorkflowInvalid
	}
	parent, err := s.Store.Workflow(ctx, input.ParentID)
	if err != nil {
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, err
	}
	ctx, producer, parentInput, err := s.workflowProductionContext(ctx, parent)
	if err != nil {
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, err
	}
	// A changed source scope or withdrawn target cannot authorize another call
	// merely because its old input is still stored privately.
	pool, err := producer.ListeningPool(ctx, parentInput.Actor, parentInput.Admin, s.now())
	if err != nil {
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, err
	}
	eligible := false
	for _, candidate := range pool {
		if candidate.CoverageID == parentInput.ExpectedCoverageID {
			eligible = true
			break
		}
	}
	if !eligible {
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, editorial.ErrListeningSelectionChanged
	}
	if err := producer.CheckWorkflowDialogueEvidence(ctx, input.Spec); err != nil {
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, err
	}
	if !input.Spec.SupportsWritingPolicy() {
		// Authorization and evidence checks still apply, but an unknown frozen
		// policy must never be compared with a different builder's request.
		return ctx, parent, input.Spec, providers.JSONRequest{}, "", 0, nil
	}
	role := domain.RoleWriter
	request := input.Spec.DraftRequest()
	if stage == "draft" {
		return ctx, parent, input.Spec, request, role, parentInput.Models.Attempts[role], nil
	}
	loadDraft := func(name string) (providers.Dialogue, error) {
		record, err := s.Store.WorkflowStage(ctx, child.ID, name)
		if err != nil || record.Status != "done" {
			if err == nil {
				err = store.ErrWorkflowChanged
			}
			return providers.Dialogue{}, err
		}
		dialogue, err := input.Spec.DecodeGeneratedDialogue(record.Output, name != "draft")
		if stage == "revision" {
			// The bounded correction can recover a malformed first draft from
			// the frozen brief without treating that draft as evidence.
			return dialogue, nil
		}
		return dialogue, err
	}
	draftName := "draft"
	if stage == "review_revision" {
		draftName = "revision"
	} else if stage != "cut" {
		if record, readErr := s.Store.WorkflowStage(ctx, child.ID, "cut"); readErr == nil && record.Status == "done" {
			draftName = "cut"
		} else if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
			return ctx, parent, input.Spec, request, role, 0, readErr
		}
	}
	draft, err := loadDraft(draftName)
	if err != nil {
		return ctx, parent, input.Spec, request, role, 0, err
	}
	switch stage {
	case "cut":
		request = input.Spec.CutRequest(draft)
	case "review", "review_revision":
		role, request = domain.RoleReviewer, input.Spec.ReviewRequest(draft)
	case "revision":
		record, err := s.Store.WorkflowStage(ctx, child.ID, "review")
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return ctx, parent, input.Spec, request, role, 0, err
		}
		review, err := editorial.DecodeDialogueReview(record.Output)
		if err != nil {
			review.Issues = []string{"The saved draft or review did not satisfy the script format, hosts or evidence requirements. Produce a valid script from the original brief."}
		} else if review.Passed() {
			return ctx, parent, input.Spec, request, role, 0, store.ErrWorkflowChanged
		}
		request = input.Spec.RevisionRequest(draft, review.Issues)
	default:
		return ctx, parent, input.Spec, request, role, 0, store.ErrWorkflowInvalid
	}
	return ctx, parent, input.Spec, request, role, parentInput.Models.Attempts[role], nil
}

func dialogueStageOutcome(spec editorial.DialogueSpec, stage string, raw json.RawMessage) workflows.StepResult {
	if stage == "review" || stage == "review_revision" {
		review, err := editorial.DecodeDialogueReview(raw)
		if err != nil {
			return workflows.StepResult{Code: "dialogue_invalid"}
		}
		return workflows.StepResult{State: "reviewed", Approved: review.Passed()}
	}
	dialogue, err := spec.DecodeGeneratedDialogue(raw, stage != "draft")
	if err != nil {
		return workflows.StepResult{Code: "dialogue_invalid"}
	}
	return workflows.StepResult{State: "written", OverBudget: spec.OverBudget(dialogue)}
}

func (s *Server) runDialogueWorkflowStage(ctx context.Context, ref workflows.StageRef) (workflows.StepResult, error) {
	defer workflowHeartbeat(ctx)()
	operation, err := s.Store.Workflow(ctx, ref.ID)
	if err != nil {
		return workflows.StepResult{}, err
	}
	ctx, _, spec, request, role, attempts, err := s.dialogueStageRequest(ctx, operation, ref.Stage)
	if err != nil {
		return s.workflowActivityFailure(ctx, operation, "", "", err)
	}
	if !spec.SupportsWritingPolicy() {
		// The immutable operation input and stage name identify this purchased
		// result, including receipts copied into a later generation.
		record, err := s.Store.WorkflowStage(ctx, operation.ID, ref.Stage)
		if err == nil && record.Status == "done" {
			return dialogueStageOutcome(spec, ref.Stage, record.Output), nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return workflows.StepResult{}, err
		}
		return s.workflowActivityFailure(ctx, operation, "", "", providers.ErrWorkflowConfiguration)
	}
	if attempts < 1 {
		attempts = 3
	}
	if ref.Stage == "revision" {
		// One correction can also need one length cut, each with the pinned
		// transport's bounded retries and the same production admission.
		attempts *= 2
	}
	record, _, err := s.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: ref.Stage, MaxAttempts: attempts, Input: workflowJSON(request)})
	if err != nil {
		return workflows.StepResult{}, err
	}
	if record.Status == "done" {
		return dialogueStageOutcome(spec, ref.Stage, record.Output), nil
	}
	claim := workflowClaim(ctx)
	record, execute, err := s.Store.ClaimWorkflowStage(ctx, operation.ID, ref.Stage, claim, time.Now().UTC())
	if err != nil {
		return workflows.StepResult{}, err
	}
	if !execute {
		code := record.Code
		if code == "" {
			code = "workflow_interrupted"
		}
		return workflows.StepResult{Code: code}, nil
	}
	ctx = usage.WithWorkflowStage(ctx, operation.ID, ref.Stage, claim)
	ctx = usage.WithScope(ctx, operation.StationID, operation.ResourceID, request.Task)
	producer, err := s.channelProducer(ctx, operation.StationID)
	if err != nil {
		return s.workflowActivityFailure(ctx, operation, ref.Stage, claim, err)
	}
	provider := producer.TextProviderFor(ctx, role)
	if provider == nil {
		return s.workflowActivityFailure(ctx, operation, ref.Stage, claim, providers.ErrWorkflowConfiguration)
	}
	if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", ref.Stage, "", nil, time.Now().UTC()); err != nil {
		return workflows.StepResult{}, err
	}
	if s.Production != nil {
		var release func()
		ctx, release, err = s.Production.BeginJob(ctx)
		if err != nil {
			return s.workflowActivityFailure(ctx, operation, ref.Stage, claim, err)
		}
		defer release()
	}
	var raw json.RawMessage
	if ref.Stage == "revision" {
		raw, err = s.workflowRevisionCorrection(ctx, operation.ID, claim, provider, request, spec)
		if err == nil {
			raw, err = spec.CutRevision(ctx, provider, raw)
		}
	} else {
		raw, err = provider.GenerateJSON(ctx, request)
	}
	if err != nil {
		var invalid providers.Rejection
		if !errors.As(err, &invalid) {
			return s.workflowActivityFailure(ctx, operation, ref.Stage, claim, err)
		}
		// Adapters can reject a received payload before returning raw JSON.
		// Retain that acknowledgment so the one correction has a saved input.
		raw = workflowJSON(map[string]string{"invalid_output": "invalid_provider_response"})
	}
	if ref.Stage == "review" || ref.Stage == "review_revision" {
		draft := request.Input.(map[string]any)["dialogue"].(providers.Dialogue)
		if review, reviewErr := editorial.CheckDialogueReview(raw, draft); reviewErr == nil {
			raw = workflowJSON(review)
		}
	} else {
		raw = workflowGeneratedDialogueOutput(spec, raw)
	}
	// Save even an editorial rejection privately before returning its outcome.
	if !json.Valid(raw) {
		raw = workflowJSON(map[string]string{"invalid_output": "malformed_json"})
	}
	if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, ref.Stage, claim, raw, time.Now().UTC()); err != nil {
		return workflows.StepResult{}, err
	}
	return dialogueStageOutcome(spec, ref.Stage, raw), nil
}

// workflowRevisionCorrection checkpoints the correction before its optional
// cut. This is a private receipt within the existing activity, so workflow
// histories keep their command sequence. Transport admission and the shared
// correction/cut attempt budget remain on the enclosing revision stage.
func (s *Server) workflowRevisionCorrection(ctx context.Context, operationID, claim string, writer providers.TextProvider, request providers.JSONRequest, spec editorial.DialogueSpec) (json.RawMessage, error) {
	const stage = "revision_correction"
	record, _, err := s.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operationID, Name: stage, MaxAttempts: 1, Input: workflowJSON(request)})
	if err != nil {
		return nil, err
	}
	if record.Status == "done" {
		return record.Output, nil
	}
	record, execute, err := s.Store.ClaimWorkflowStage(ctx, operationID, stage, claim, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if !execute {
		code := record.Code
		if code == "" {
			code = "workflow_interrupted"
		}
		return nil, workflowFailure(code)
	}
	raw, err := writer.GenerateJSON(ctx, request)
	if err != nil {
		return nil, err
	}
	raw = workflowGeneratedDialogueOutput(spec, raw)
	if !json.Valid(raw) {
		raw = workflowJSON(map[string]string{"invalid_output": "malformed_json"})
	}
	if err := s.Store.CompleteWorkflowStage(ctx, operationID, stage, claim, raw, time.Now().UTC()); err != nil {
		return nil, err
	}
	return raw, nil
}

// Reject newly purchased over-turn output before saving its acknowledgment,
// including the correction checkpoint that can be replayed after a lost outer
// acknowledgment. Replays independently enforce the same frozen ceiling.
func workflowGeneratedDialogueOutput(spec editorial.DialogueSpec, raw json.RawMessage) json.RawMessage {
	if _, err := spec.DecodeGeneratedDialogue(raw, false); errors.Is(err, editorial.ErrGenerationTurnLimit) {
		return workflowJSON(map[string]string{"invalid_output": "generation_turn_limit"})
	}
	return raw
}

func (s *Server) recordWorkflowPublication(ctx context.Context, ref workflows.OperationRef) (workflows.StepResult, error) {
	defer workflowHeartbeat(ctx)()
	operation, err := s.Store.Workflow(ctx, ref.ID)
	if err != nil {
		return workflows.StepResult{}, err
	}
	if readinessPreemptedOperation(operation) {
		return s.workflowActivityFailure(ctx, operation, "", "", errReadinessPreempted)
	}
	if operation.Status == "ready" {
		return workflows.StepResult{State: "recorded"}, nil
	}
	var saved stationWorkflowResult
	if json.Unmarshal(operation.Result, &saved) != nil || saved.SegmentID == "" {
		return workflows.StepResult{Code: "preparation_failed"}, nil
	}
	record, stageErr := s.Store.WorkflowStage(ctx, operation.ID, "recording")
	if stageErr != nil && !errors.Is(stageErr, store.ErrNotFound) {
		return workflows.StepResult{}, stageErr
	}
	if stageErr == nil && record.Status == "done" {
		var key string
		if json.Unmarshal(record.Output, &key) != nil {
			return workflows.StepResult{Code: "preparation_failed"}, nil
		}
		saved.AudioKey = key
		if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "recording", "", workflowJSON(saved), time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
		return workflows.StepResult{State: "recorded"}, nil
	}
	ctx, _, input, err := s.workflowProductionContext(ctx, operation)
	if err != nil {
		return s.workflowActivityFailure(ctx, operation, "", "", err)
	}
	segment, err := s.Store.Segment(ctx, saved.SegmentID)
	if err != nil {
		return workflows.StepResult{}, err
	}
	allowed, err := s.canReadStationSegment(ctx, operation.StationID, segment.ID, input.Actor, input.Admin)
	if err != nil || !allowed {
		return workflows.StepResult{Code: "selection_changed"}, nil
	}
	// A stage's request grouping and transport allowance are one policy. Old
	// stages have no rendering_policy and must keep their single-request path,
	// including after an attempt was consumed by a previous worker.
	policy := audio.DialogueChunksV1
	if stageErr == nil {
		policy = audio.DialogueRenderingPolicy(record.RenderingPolicy)
	}
	maxAttempts := max(1, input.Models.SpeechAttempts)
	if _, ok := s.Audio.SpeechProvider(ctx).(providers.DialogueSpeechProvider); ok {
		maxAttempts *= audio.DialogueSpeechRequests(segment.Turns, policy)
	} else {
		maxAttempts *= max(1, len(segment.Turns))
	}
	record, _, err = s.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: "recording", Input: workflowJSON(map[string]string{"segment_id": segment.ID, "speech": input.Models.SpeechInfo.Fingerprint()}), MaxAttempts: maxAttempts, RenderingPolicy: string(policy)})
	if err != nil {
		return workflows.StepResult{}, err
	}
	policy = audio.DialogueRenderingPolicy(record.RenderingPolicy)
	if !policy.Valid() {
		return workflows.StepResult{}, store.ErrWorkflowChanged
	}
	claim := workflowClaim(ctx)
	// The file can be published immediately before an Activity acknowledgment
	// is lost. Adopt that exact proof before considering an uncertain dispatch.
	if asset, cacheErr := s.Audio.SegmentAssetContext(ctx, segment, s.segmentCast(segment), ""); cacheErr == nil {
		if record.Claim == "" {
			var execute bool
			record, execute, err = s.Store.ClaimWorkflowStage(ctx, operation.ID, "recording", claim, time.Now().UTC())
			if err != nil {
				return workflows.StepResult{}, err
			}
			if !execute {
				return workflows.StepResult{Code: "workflow_interrupted"}, nil
			}
		} else {
			claim = record.Claim
		}
		if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, "recording", claim, workflowJSON(asset.Key), time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
		saved.AudioKey = asset.Key
		if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "recording", "", workflowJSON(saved), time.Now().UTC()); err != nil {
			return workflows.StepResult{}, err
		}
		return workflows.StepResult{State: "recorded"}, nil
	} else if !errors.Is(cacheErr, audio.ErrNotReady) {
		return workflows.StepResult{}, cacheErr
	}
	record, execute, err := s.Store.ClaimWorkflowStage(ctx, operation.ID, "recording", claim, time.Now().UTC())
	if err != nil {
		return workflows.StepResult{}, err
	}
	if !execute {
		code := record.Code
		if code == "" {
			code = "workflow_interrupted"
		}
		return workflows.StepResult{Code: code}, nil
	}
	ctx = usage.WithWorkflowStage(ctx, operation.ID, "recording", claim)
	ctx = usage.WithScope(ctx, operation.StationID, segment.StoryID, "story_audio")
	ctx = audio.WithDialogueRenderingPolicy(ctx, policy)
	asset, err := s.Audio.RenderSegment(ctx, segment, s.segmentCast(segment))
	if err != nil {
		return s.workflowActivityFailure(ctx, operation, "recording", claim, err)
	}
	if err := s.Store.CompleteWorkflowStage(ctx, operation.ID, "recording", claim, workflowJSON(asset.Key), time.Now().UTC()); err != nil {
		return workflows.StepResult{}, err
	}
	saved.AudioKey = asset.Key
	if err := s.Store.SetWorkflowState(ctx, operation.ID, "running", "recording", "", workflowJSON(saved), time.Now().UTC()); err != nil {
		return workflows.StepResult{}, err
	}
	return workflows.StepResult{State: "recorded"}, nil
}

func (s *Server) finishProductionWorkflow(ctx context.Context, ref workflows.FinishRef) (workflows.StepResult, error) {
	operation, err := s.Store.Workflow(ctx, ref.ID)
	if err != nil {
		return workflows.StepResult{}, finishWorkflowError(err)
	}
	if domain.WorkflowStatusClosed(operation.Status) {
		if operation.Kind == "station_preparation" && readinessPreemptedOperation(operation) {
			// Child creation can commit before the parent acknowledges its ID.
			// Retirement and a retried parent finish both close those receipts,
			// including a child created just after the retirement scan.
			children, err := s.Store.DialogueWorkflowChildren(ctx, operation)
			if err != nil {
				return workflows.StepResult{}, finishWorkflowError(err)
			}
			for _, child := range children {
				if _, err := s.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: child.ID}, State: domain.WorkflowStatusCanceled, Stage: child.Stage, Code: operation.Code}); err != nil {
					return workflows.StepResult{}, err
				}
			}
		}
		return workflows.StepResult{State: operation.Status, Code: operation.Code}, nil
	}
	if ref.State == domain.WorkflowStatusWaiting {
		if err := s.Store.SetWorkflowWaiting(ctx, operation.ID, ref.Stage, ref.Code, ref.RetryAt, time.Now().UTC()); err != nil {
			return workflows.StepResult{}, finishWorkflowError(err)
		}
		return workflows.StepResult{State: ref.State, Code: ref.Code}, nil
	}
	result := operation.Result
	if operation.Kind == "dialogue" && ref.State == "done" {
		var input dialogueWorkflowInput
		if json.Unmarshal(operation.Input, &input) != nil {
			return workflows.StepResult{}, finishWorkflowError(store.ErrWorkflowInvalid)
		}
		draft, err := s.Store.WorkflowStage(ctx, operation.ID, ref.Stage)
		if err != nil {
			return workflows.StepResult{}, finishWorkflowError(err)
		}
		dialogue, err := input.Spec.NormalizeGeneratedDialogueReceipt(draft.Output, true)
		if err != nil {
			return workflows.StepResult{}, finishWorkflowError(store.ErrWorkflowInvalid)
		}
		reviewStage := "review"
		if ref.Stage == "revision" {
			reviewStage = "review_revision"
		}
		reviewRecord, err := s.Store.WorkflowStage(ctx, operation.ID, reviewStage)
		if err != nil {
			return workflows.StepResult{}, finishWorkflowError(err)
		}
		review, err := editorial.DecodeDialogueReview(reviewRecord.Output)
		if err != nil || !review.Passed() {
			return workflows.StepResult{}, finishWorkflowError(store.ErrWorkflowChanged)
		}
		result = workflowJSON(struct {
			Dialogue json.RawMessage `json:"dialogue"`
			Review   string          `json:"review"`
		}{Dialogue: dialogue, Review: "model-reviewed"})
	}
	if err := s.Store.SetWorkflowState(ctx, operation.ID, ref.State, ref.Stage, ref.Code, result, time.Now().UTC()); err != nil {
		if errors.Is(err, store.ErrWorkflowChanged) {
			// A concurrent finish or preemption won. Return that immutable
			// outcome and perform any remaining child cleanup.
			return s.finishProductionWorkflow(ctx, ref)
		}
		return workflows.StepResult{}, finishWorkflowError(err)
	}
	return workflows.StepResult{State: ref.State, Code: ref.Code}, nil
}

func finishWorkflowError(err error) error {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrWorkflowInvalid) || errors.Is(err, store.ErrWorkflowChanged) {
		return temporal.NewNonRetryableApplicationError("operation cannot be finalized", "InvalidOperation", nil)
	}
	return err
}
