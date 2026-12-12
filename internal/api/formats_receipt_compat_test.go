package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

type formatsReceiptFixture struct {
	Name    string                     `json:"name"`
	Spec    editorial.DialogueSpec     `json:"spec"`
	Outputs map[string]json.RawMessage `json:"outputs"`
}

// Generated offline by PR 3's storyDialogueSpec, DecodeGeneratedDialogue and
// json.Marshal in a disposable source copy. The original worktree was read-only.
func formatsReceiptFixtures(t *testing.T) []formatsReceiptFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/formats-v1-receipts.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []formatsReceiptFixture
	if err := json.Unmarshal(raw, &fixtures); err != nil || len(fixtures) != 3 {
		t.Fatal("invalid PR 3 fixtures", err)
	}
	for _, fixture := range fixtures {
		if fixture.Spec.WritingEvidenceVersion != "formats-v1" {
			t.Fatal("receipt fixture lost its frozen formats-v1 policy")
		}
	}
	return fixtures
}

func TestFormatsReceiptFinalizationPreservesPurchasedOutput(t *testing.T) {
	for _, fixture := range formatsReceiptFixtures(t) {
		for _, stage := range []string{"draft", "cut", "revision"} {
			t.Run(fixture.Name+"/"+stage, func(t *testing.T) {
				ctx, at := context.Background(), time.Now().UTC()
				db, err := store.Open(filepath.Join(t.TempDir(), "receipts.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				operation, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "pr3-finalization", Kind: "dialogue", StationID: fixture.Spec.Channel.ID, ResourceID: fixture.Spec.StoryID, CreatedAt: at, Deadline: at.Add(time.Hour), Input: workflowJSON(dialogueWorkflowInput{Spec: fixture.Spec})})
				if err != nil {
					t.Fatal(err)
				}
				// All three finalizable stages use the approved, bounded PR 3 result.
				raw := fixture.Outputs["cut"]
				dialogue, err := fixture.Spec.DecodeGeneratedDialogue(raw, true)
				if err != nil {
					t.Fatal(err)
				}
				requests := map[string]providers.JSONRequest{
					"draft":    fixture.Spec.DraftRequest(),
					"cut":      fixture.Spec.CutRequest(dialogue),
					"revision": fixture.Spec.RevisionRequest(dialogue, []string{"Clarify the supported limitation."}),
				}
				server := &Server{Store: db}
				completePolicyReceipt(t, server, operation.ID, stage, requests[stage], raw)
				reviewStage := "review"
				if stage == "revision" {
					reviewStage = "review_revision"
				}
				completePolicyReceipt(t, server, operation.ID, reviewStage, fixture.Spec.ReviewRequest(dialogue), fixture.Outputs[reviewStage])
				ref := workflows.FinishRef{OperationRef: workflows.OperationRef{ID: operation.ID}, State: "done", Stage: stage}
				for range 2 { // A lost final acknowledgment must be safe to redeliver.
					result, err := server.finishProductionWorkflow(ctx, ref)
					if err != nil || result.State != "done" {
						t.Fatal("PR 2 rejected a completed PR 3 receipt", result, err)
					}
				}
				saved, err := db.Workflow(ctx, operation.ID)
				if err != nil {
					t.Fatal(err)
				}
				var result struct {
					Dialogue json.RawMessage `json:"dialogue"`
					Review   string          `json:"review"`
				}
				if err := json.Unmarshal(saved.Result, &result); err != nil || result.Review != "model-reviewed" {
					t.Fatal("invalid saved composition", err)
				}
				assertReceiptJSONEqual(t, result.Dialogue, raw)
			})
		}
	}
}

func assertReceiptJSONEqual(t *testing.T, got, want json.RawMessage) {
	t.Helper()
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("purchased receipt lost fields:\ngot %s\nwant %s", got, want)
	}
}

func TestFormatsCompletedCutAndRevisionRedeliveryMakesNoProviderCall(t *testing.T) {
	for _, fixture := range formatsReceiptFixtures(t) {
		for _, stage := range []string{"cut", "revision"} {
			t.Run(fixture.Name+"/"+stage, func(t *testing.T) {
				ctx := context.Background()
				server, writer, original, previous, _, _ := frozenPolicyReceiptFixture(t, "formats-v1")
				var input dialogueWorkflowInput
				if err := json.Unmarshal(original.Input, &input); err != nil {
					t.Fatal(err)
				}
				// Rebind only fixture identities and evidence to this isolated store;
				// retain PR 3's frozen policy, cast, shortlist, limits and output shape.
				spec := fixture.Spec
				spec.Input, spec.PublicationInput = previous.Input, previous.Input
				spec.CitationIDs, spec.StoryID = previous.CitationIDs, previous.StoryID
				raw := json.RawMessage(bytes.ReplaceAll(fixture.Outputs[stage], []byte("compat-report"), []byte(spec.CitationIDs[0])))
				input.Spec = spec
				original.ID = domain.Hash("formats-compat", original.ID, fixture.Name, stage)
				original.Input = workflowJSON(input)
				child, _, err := server.Store.EnsureWorkflow(ctx, original)
				if err != nil {
					t.Fatal(err)
				}
				// The current worker knows formats-v1, so seed each prerequisite
				// with its real frozen request as well as the purchased result.
				draftRaw := fixture.Outputs["draft"]
				if stage == "revision" {
					draftRaw = fixture.Outputs["cut"]
				}
				draftRaw = bytes.ReplaceAll(draftRaw, []byte("compat-report"), []byte(spec.CitationIDs[0]))
				draft, err := spec.DecodeGeneratedDialogue(draftRaw, false)
				if err != nil {
					t.Fatal(err)
				}
				completePolicyReceipt(t, server, child.ID, "draft", spec.DraftRequest(), draftRaw)
				request := spec.CutRequest(draft)
				if stage == "revision" {
					rejection := editorial.DialogueReview{Approved: false, Issues: []string{"Clarify the supported limitation."}}
					completePolicyReceipt(t, server, child.ID, "review", spec.ReviewRequest(draft), rejection)
					request = spec.RevisionRequest(draft, rejection.Issues)
				}
				completePolicyReceipt(t, server, child.ID, stage, request, raw)
				before, err := server.Store.WorkflowStage(ctx, child.ID, stage)
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					result, err := server.runDialogueWorkflowStage(ctx, workflows.StageRef{OperationRef: workflows.OperationRef{ID: child.ID, Deadline: child.Deadline}, Stage: stage})
					if err != nil || result.Code != "" || result.State != "written" || result.OverBudget {
						t.Fatal("completed newer-policy stage could not be redelivered", result, err)
					}
				}
				after, err := server.Store.WorkflowStage(ctx, child.ID, stage)
				if err != nil || !reflect.DeepEqual(before, after) || writer.writes.Load() != 0 || writer.reviews.Load() != 0 {
					t.Fatal("redelivery changed or repurchased a receipt", after, err)
				}
				reviewStage := "review"
				if stage == "revision" {
					reviewStage = "review_revision"
				}
				dialogue, err := spec.DecodeGeneratedDialogue(raw, true)
				if err != nil {
					t.Fatal(err)
				}
				completePolicyReceipt(t, server, child.ID, reviewStage, spec.ReviewRequest(dialogue), fixture.Outputs[reviewStage])
				if result, err := server.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: child.ID}, State: "done", Stage: stage}); err != nil || result.State != "done" {
					t.Fatal("replayed stage did not finalize", result, err)
				}
				if err := server.Store.SetWorkflowState(ctx, input.ParentID, "running", "writing", "", workflowJSON(stationWorkflowResult{CompositionID: child.ID}), time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				result, err := server.prepareWorkflowPublication(ctx, workflows.OperationRef{ID: input.ParentID})
				if err != nil || result.State != "published" || result.Code != "" {
					t.Fatal("PR 2 could not publish the purchased PR 3 composition", result, err)
				}
				parent, err := server.Store.Workflow(ctx, input.ParentID)
				if err != nil {
					t.Fatal(err)
				}
				var saved stationWorkflowResult
				if err := json.Unmarshal(parent.Result, &saved); err != nil {
					t.Fatal(err)
				}
				segment, err := server.Store.Segment(ctx, saved.SegmentID)
				if err != nil || segment.Format != fixture.Name || segment.FormatReason == "" || !reflect.DeepEqual(segment.FormatShortlist, spec.Channel.CurationSettings().AllowedFormats) || segment.WritingEvidenceVersion != "formats-v1" {
					t.Fatal("published PR 3 format metadata was lost", segment, err)
				}
				if writer.writes.Load() != 0 || writer.reviews.Load() != 0 {
					t.Fatal("publication repurchased the completed PR 3 script")
				}
			})
		}
	}
}

func TestFormatsReceiptFinalizationKeepsUnknownFields(t *testing.T) {
	ctx := context.Background()
	server, _, child, spec, _, _ := frozenPolicyReceiptFixture(t, "formats-v1")
	raw := json.RawMessage(`{"format":"two_host","format_reason":"The evidence supports a conversation.","future_metadata":{"count":9007199254740993,"tags":["kept"]},"turns":[{"host_id":"mara","kind":"commentary","text":"A supported limitation.","source_ids":[],"future_turn":{"kept":true}},{"host_id":"jules","kind":"commentary","text":"Its significance remains uncertain.","source_ids":[]}]}`)
	completePolicyReceipt(t, server, child.ID, "cut", spec.DraftRequest(), raw)
	completePolicyReceipt(t, server, child.ID, "review", spec.ReviewRequest(providers.Dialogue{}), editorial.DialogueReview{Approved: true, Issues: []string{}})
	if result, err := server.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: child.ID}, State: "done", Stage: "cut"}); err != nil || result.State != "done" {
		t.Fatal(result, err)
	}
	saved, err := server.Store.Workflow(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Dialogue json.RawMessage `json:"dialogue"`
	}
	if err := json.Unmarshal(saved.Result, &result); err != nil {
		t.Fatal(err)
	}
	assertReceiptJSONEqual(t, result.Dialogue, raw)
	if !bytes.Contains(result.Dialogue, []byte("9007199254740993")) {
		t.Fatal("unknown metadata lost integer precision")
	}
}

func TestFormatsReceiptFinalizationStillRejectsUnapprovedWork(t *testing.T) {
	ctx := context.Background()
	server, _, child, spec, _, cut := frozenPolicyReceiptFixture(t, "formats-v1")
	completePolicyReceipt(t, server, child.ID, "cut", spec.DraftRequest(), cut)
	completePolicyReceipt(t, server, child.ID, "review", spec.ReviewRequest(cut), editorial.DialogueReview{Approved: false, Issues: []string{"Unsupported assertion."}})
	_, err := server.finishProductionWorkflow(ctx, workflows.FinishRef{OperationRef: workflows.OperationRef{ID: child.ID}, State: "done", Stage: "cut"})
	var invalid *temporal.ApplicationError
	if !errors.As(err, &invalid) || invalid.Type() != "InvalidOperation" || !invalid.NonRetryable() {
		t.Fatal("unapproved newer-policy work was finalized", err)
	}
}
