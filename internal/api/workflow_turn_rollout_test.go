package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

type turnRolloutWriter struct {
	raw   json.RawMessage
	calls int
}

func (*turnRolloutWriter) Info() providers.Info {
	return providers.Info{Mode: "generated", Name: "turn-rollout-fixture"}
}
func (w *turnRolloutWriter) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	return w.raw, nil
}

func workflowTurnRolloutScript(spec editorial.DialogueSpec, count int) json.RawMessage {
	d := providers.Dialogue{Format: domain.FormatDiscussion}
	for i := 0; i < count; i++ {
		d.Turns = append(d.Turns, domain.Turn{HostID: spec.Channel.Hosts[i%2].ID, Kind: "commentary", Text: "A supported limitation."})
	}
	return workflowJSON(d)
}

func TestWorkflowTurnRolloutEnforcesFrozenLimitOnNewAndReplayedOutput(t *testing.T) {
	for _, limit := range []int{0, limits.MaxGeneratedScriptTurns, limits.MaxScriptTurns} {
		spec := editorial.DialogueSpec{Channel: domain.DefaultChannel(), MaxTurns: limit}
		effective := limit
		if effective == 0 {
			effective = limits.MaxGeneratedScriptTurns
		}
		for _, stage := range []string{"draft", "cut", "revision"} {
			for _, count := range []int{limits.MaxGeneratedScriptTurns, limits.MaxGeneratedScriptTurns + 1, limits.MaxScriptTurns} {
				raw := workflowTurnRolloutScript(spec, count)
				if _, err := spec.DecodeDialogue(raw, true); err != nil {
					t.Fatal("general reader rejected stored dialogue", err)
				}
				for _, output := range []json.RawMessage{raw, workflowGeneratedDialogueOutput(spec, raw)} {
					outcome := dialogueStageOutcome(spec, stage, output)
					if count <= effective && outcome.Code != "" || count > effective && outcome.Code != "dialogue_invalid" {
						t.Fatalf("%s at %d turns with frozen limit %d: %+v", stage, count, limit, outcome)
					}
				}
			}
		}
	}
}

func TestWorkflowTurnRolloutProgressionEnforcesFrozenLimit(t *testing.T) {
	ctx := context.Background()
	server, _, _, _ := workflowRecordingFixture(t)
	channel := server.Producer.SnapshotChannel()
	pool, err := server.Producer.ListeningPool(ctx, stationProductionActor(channel), false, server.now())
	if err != nil || len(pool) == 0 {
		t.Fatal("missing eligible workflow fixture", pool, err)
	}
	stories, err := server.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	parent, _, err := server.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "turn-progression-parent", Kind: "station_preparation", StationID: channel.ID, ResourceID: stories[0].ID, CreatedAt: at, Deadline: at.Add(time.Hour), Input: workflowJSON(stationWorkflowInput{Actor: stationProductionActor(channel), SettingsVersion: channel.SettingsVersion, ExpectedCoverageID: pool[0].CoverageID, Models: server.currentWorkflowModels(ctx, server.Producer)})})
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{0, limits.MaxGeneratedScriptTurns, limits.MaxScriptTurns} {
		for _, pair := range [][2]string{{"draft", "review"}, {"cut", "review"}, {"revision", "review_revision"}, {"draft", "cut"}, {"draft", "revision"}} {
			t.Run(fmt.Sprintf("%d/%s/%s", limit, pair[0], pair[1]), func(t *testing.T) {
				spec := editorial.DialogueSpec{Channel: channel, MaxTurns: limit, Input: workflowJSON(providers.Brief{Channel: channel, Story: stories[0]})}
				child, _, err := server.Store.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "turn-progression-" + t.Name(), Kind: "dialogue", StationID: channel.ID, ResourceID: stories[0].ID, CreatedAt: at, Deadline: at.Add(time.Hour), Input: workflowJSON(dialogueWorkflowInput{ParentID: parent.ID, Spec: spec})})
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := server.Store.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: child.ID, Name: pair[0], MaxAttempts: 1}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := server.Store.ClaimWorkflowStage(ctx, child.ID, pair[0], "legacy-worker", at); err != nil {
					t.Fatal(err)
				}
				if err := server.Store.CompleteWorkflowStage(ctx, child.ID, pair[0], "legacy-worker", workflowTurnRolloutScript(spec, limits.MaxGeneratedScriptTurns+1), at); err != nil {
					t.Fatal(err)
				}
				_, _, _, request, _, _, err := server.dialogueStageRequest(ctx, child, pair[1])
				if limit == limits.MaxScriptTurns || pair[1] == "revision" {
					if err != nil || request.Task == "" {
						t.Fatal("explicit larger limit or bounded correction was rejected", request, err)
					}
				} else if !errors.Is(err, editorial.ErrGenerationTurnLimit) {
					t.Fatal("oversized legacy receipt progressed to cut/review", request, err)
				}
			})
		}
	}
}

func TestWorkflowTurnRolloutFinalizationEnforcesFrozenLimit(t *testing.T) {
	for _, limit := range []int{0, limits.MaxGeneratedScriptTurns, limits.MaxScriptTurns} {
		for _, stage := range []string{"draft", "cut", "revision"} {
			t.Run(fmt.Sprintf("%d/%s", limit, stage), func(t *testing.T) {
				ctx := context.Background()
				db, err := store.Open(filepath.Join(t.TempDir(), "finalize.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				at := time.Now().UTC()
				spec := editorial.DialogueSpec{Channel: domain.DefaultChannel(), MaxTurns: limit}
				operation, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "turn-finalization", Kind: "dialogue", StationID: "fixture-station", ResourceID: "fixture-story", CreatedAt: at, Deadline: at.Add(time.Hour), Input: workflowJSON(dialogueWorkflowInput{Spec: spec})})
				if err != nil {
					t.Fatal(err)
				}
				reviewStage := "review"
				if stage == "revision" {
					reviewStage = "review_revision"
				}
				for name, output := range map[string]json.RawMessage{stage: workflowTurnRolloutScript(spec, limits.MaxGeneratedScriptTurns+1), reviewStage: workflowJSON(editorial.DialogueReview{Approved: true, Issues: []string{}})} {
					if _, _, err := db.EnsureWorkflowStage(ctx, domain.WorkflowStage{OperationID: operation.ID, Name: name, MaxAttempts: 1}); err != nil {
						t.Fatal(err)
					}
					if _, _, err := db.ClaimWorkflowStage(ctx, operation.ID, name, "fixture-claim", at); err != nil {
						t.Fatal(err)
					}
					if err := db.CompleteWorkflowStage(ctx, operation.ID, name, "fixture-claim", output, at); err != nil {
						t.Fatal(err)
					}
				}
				result, err := (&Server{Store: db}).finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: operation.ID}, State: "done", Stage: stage})
				if limit == limits.MaxScriptTurns {
					if err != nil || result.State != "done" {
						t.Fatal("explicit larger frozen limit was not honored", result, err)
					}
				} else {
					var invalid *temporal.ApplicationError
					if !errors.As(err, &invalid) || !invalid.NonRetryable() || invalid.Type() != "InvalidOperation" {
						t.Fatal("oversized legacy receipt finalized", result, err)
					}
					saved, err := db.Workflow(ctx, operation.ID)
					if err != nil || saved.Status == "done" || len(saved.Result) != 0 {
						t.Fatal("rejected finalization persisted a composition", saved, err)
					}
				}
			})
		}
	}
}

func TestWorkflowTurnRolloutCorrectionCheckpointRetainsRejectionAfterLostAcknowledgment(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "turn-rollout.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	at := time.Now().UTC()
	operation, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "legacy-turn-rollout", Kind: "dialogue", StationID: "fixture-station", ResourceID: "fixture-story", CreatedAt: at, Deadline: at.Add(time.Hour), Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	spec := editorial.DialogueSpec{Channel: domain.DefaultChannel()}
	writer := &turnRolloutWriter{raw: workflowTurnRolloutScript(spec, 25)}
	server := &Server{Store: db}
	for range 2 {
		raw, err := server.workflowRevisionCorrection(ctx, operation.ID, "fixture-claim", writer, spec.RevisionRequest(providers.Dialogue{}, []string{"Fixture correction"}), spec)
		if err != nil || !strings.Contains(string(raw), "generation_turn_limit") {
			t.Fatalf("rejected legacy correction became readable after replay: %s, %v", raw, err)
		}
	}
	if writer.calls != 1 {
		t.Fatal("replayed acknowledgment purchased another correction", writer.calls)
	}
}
