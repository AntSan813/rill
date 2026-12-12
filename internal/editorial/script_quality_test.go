package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type qualityWriter struct {
	requests []providers.JSONRequest
	drafts   []providers.Dialogue
	reviews  []DialogueReview
}

func (*qualityWriter) Info() providers.Info {
	return providers.Info{Name: "script-quality-fixture", Mode: "generated"}
}

func (w *qualityWriter) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.requests = append(w.requests, request)
	if request.Task == "editorial_review" {
		result := w.reviews[0]
		w.reviews = w.reviews[1:]
		return json.Marshal(result)
	}
	result := w.drafts[0]
	w.drafts = w.drafts[1:]
	return json.Marshal(result)
}

func TestReviewerExcludesWritingLengthAndPreservesEvidence(t *testing.T) {
	for _, depth := range []string{"auto", "brief", "standard", "deep"} {
		t.Run(depth, func(t *testing.T) {
			writer := &qualityWriter{}
			spec, dialogue := privateDialogueFixture()
			writer.drafts = []providers.Dialogue{dialogue}
			writer.reviews = []DialogueReview{{Approved: true, Issues: []string{}}}
			policy := spec.Channel.CurationSettings()
			policy.PreferredDepth = depth
			spec.Channel.Curation = &policy
			spec.Channel.WritingInstructions = "Use a target of 440 words under the 450-word ceiling."
			p := &Producer{Text: writer}
			document := domain.StoryDocument{ID: spec.CitationIDs[0], Revision: 1, Content: domain.StoryDocumentContent{Title: "A fictional trial", Markdown: "The experiment enrolled twelve participants. Its findings remain disputed."}}
			if _, err := p.GenerateCreatorDocument(context.Background(), spec.Channel, document); err != nil {
				t.Fatal(err)
			}
			writing, review := writer.requests[0], writer.requests[1]
			if !strings.Contains(writing.Instructions, "max_words") || !strings.Contains(writing.Instructions, "Length policy v1:") {
				t.Fatal("writer lost its deterministic ceiling or length policy")
			}
			if !strings.Contains(review.Instructions, "Length is enforced separately; never reject or comment on length or word count.") {
				t.Fatal("reviewer has no explicit length exclusion")
			}
			for _, forbidden := range []string{"max_words", "Length policy v1", "ceiling", "440", "450", "max_segment_seconds", "preferred_depth"} {
				if strings.Contains(string(dialogueJSON(t, review)), forbidden) {
					t.Fatalf("reviewer received writer length policy %q", forbidden)
				}
			}
			for _, shared := range []string{"core statement", "reported response", "supporting details", "uncertainty"} {
				if !strings.Contains(writing.Instructions, shared) || !strings.Contains(review.Instructions, shared) {
					t.Fatalf("shared evidence checklist lost %q", shared)
				}
			}
			if !strings.Contains(string(dialogueJSON(t, review.Input)), document.Content.Markdown) || !strings.Contains(review.Instructions, "Flag any mention of how reporting was gathered") {
				t.Fatal("reviewer lost evidence or source narration rule")
			}
		})
	}
}

func TestCutTargetsNinetyTwoPercent(t *testing.T) {
	spec, draft := privateDialogueFixture()
	spec.MaxWords = 450
	request := spec.CutRequest(draft)
	if !strings.Contains(request.Instructions, "hard ceiling is 450 words") || !strings.Contains(request.Instructions, "aim for about 414") || strings.Contains(request.Instructions, "aim for about 360") {
		t.Fatal("cut does not preserve the ceiling and target 92%", request.Instructions)
	}
	writer := &qualityWriter{drafts: []providers.Dialogue{draft}}
	draft.Turns = append([]domain.Turn(nil), draft.Turns...)
	draft.Turns[0].Text = strings.Repeat("w ", 500)
	if _, err := spec.CutRevision(context.Background(), writer, dialogueJSON(t, draft)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(writer.requests[0].Instructions, "aim for about 414") {
		t.Fatal("legacy cut uses another target")
	}
}

func TestCorrectiveCutRetainsFrozenPolicyTarget(t *testing.T) {
	for _, version := range []string{"", "reporting-input-v1", WritingPolicyVersion} {
		t.Run(version, func(t *testing.T) {
			spec, cut := privateDialogueFixture()
			spec.WritingEvidenceVersion = version
			spec.MaxWords = 100
			draft := cut
			draft.Turns = append([]domain.Turn(nil), cut.Turns...)
			draft.Turns[1].Text = strings.Repeat("detail ", 101)
			writer := &qualityWriter{drafts: []providers.Dialogue{cut}}
			if _, err := spec.CutRevision(context.Background(), writer, dialogueJSON(t, draft)); err != nil || len(writer.requests) != 1 {
				t.Fatal("corrective cut did not execute once", err)
			}
			want := "aim for about 80."
			if version == WritingPolicyVersion {
				want = "aim for about 92."
			}
			if !strings.Contains(writer.requests[0].Instructions, want) {
				t.Fatal("corrective cut used another policy's builder", writer.requests[0].Instructions)
			}
		})
	}
}

func TestCorrectiveCutPreservesDraftFormat(t *testing.T) {
	for _, format := range []string{domain.FormatDiscussion, domain.FormatSolo} {
		t.Run(format, func(t *testing.T) {
			spec, original := privateDialogueFixture()
			draft, cut := original, original
			draft.Turns = append([]domain.Turn(nil), original.Turns...)
			cut.Turns = append([]domain.Turn(nil), original.Turns...)
			draft.Format = format
			draft.Turns[0].Text = strings.Repeat("detail ", spec.MaxWords+1)
			if format == domain.FormatDiscussion {
				cut.Format = domain.FormatSolo
				cut.Turns[1].HostID = cut.Turns[0].HostID
			} else {
				draft.Turns[1].HostID = draft.Turns[0].HostID
			}
			if _, err := spec.DecodeDialogue(dialogueJSON(t, draft), false); err != nil {
				t.Fatal("invalid overlong input fixture", err)
			}
			if _, err := spec.DecodeDialogue(dialogueJSON(t, cut), true); err != nil {
				t.Fatal("changed-format cut must satisfy the broader station policy", err)
			}
			writer := &qualityWriter{drafts: []providers.Dialogue{cut}}
			if _, err := spec.CutRevision(context.Background(), writer, dialogueJSON(t, draft)); err == nil {
				t.Fatal("corrective cut accepted a different format from its frozen draft")
			}
			if len(writer.requests) != 1 {
				t.Fatal("format validation did not reach the corrective cut", len(writer.requests))
			}
		})
	}
}

func TestReviewBriefStripsNestedLengthPolicy(t *testing.T) {
	spec, dialogue := privateDialogueFixture()
	spec.Input = json.RawMessage(`{"max_words":450,"channel":{"curation":{"long_form_seconds":420},"writing_instructions":"LENGTH_METADATA target 440 words"},"judgment":{"weight":"deep","reason":"LENGTH_METADATA target"},"story":{"sources":[{"id":"report-exact","excerpt":"The trial result remains disputed."}]},"previous_coverage":{"length":{"reason":"LENGTH_METADATA ceiling"},"estimated_seconds":180,"turns":[{"text":"The earlier trial used a different method."}]}}`)
	request := spec.ReviewRequest(dialogue)
	raw := dialogueJSON(t, request.Input)
	for _, forbidden := range []string{"max_words", "long_form_seconds", "LENGTH_METADATA", "estimated_seconds", "judgment", "writing_instructions"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatal("nested writing policy leaked into the evidence-only review", forbidden)
		}
	}
	for _, evidence := range []string{"The trial result remains disputed.", "The earlier trial used a different method.", "report-exact"} {
		if !strings.Contains(string(raw), evidence) {
			t.Fatal("removing length policy changed evidence", evidence)
		}
	}
	if !strings.Contains(string(spec.Input), "LENGTH_METADATA") {
		t.Fatal("review projection mutated the writer's frozen input")
	}
}

func TestLegacyCorrectionCutsOnceBeforeReview(t *testing.T) {
	for _, scenario := range []string{"within", "over", "cut still over", "rejected twice"} {
		t.Run(scenario, func(t *testing.T) {
			spec, draft := privateDialogueFixture()
			revised, cut := draft, draft
			revised.Turns = append([]domain.Turn{}, draft.Turns...)
			cut.Turns = append([]domain.Turn{}, draft.Turns...)
			if scenario == "over" || scenario == "cut still over" {
				revised.Turns[0].Text = strings.Repeat("detail ", 30)
			}
			if scenario == "cut still over" {
				cut = revised
			}
			writer := &qualityWriter{drafts: []providers.Dialogue{draft, revised, cut}, reviews: []DialogueReview{{Issues: []string{"Correct the claim."}}, {Approved: scenario != "rejected twice", Issues: []string{}}}}
			p := &Producer{Text: writer}
			_, _, err := p.composeDialogue(context.Background(), writer, spec.Channel, json.RawMessage(spec.Input), spec.CitationIDs, spec.MaxWords, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
			wantError := scenario == "cut still over" || scenario == "rejected twice"
			if (err != nil) != wantError {
				t.Fatal("wrong bounded correction outcome", err)
			}
			writes, reviews := 0, 0
			for _, request := range writer.requests {
				if request.Task == "dialogue" {
					writes++
				} else {
					reviews++
					if dialogueWords(request.Input.(map[string]any)["dialogue"].(providers.Dialogue).Turns) > spec.MaxWords {
						t.Fatal("reviewer received an uncut revision")
					}
				}
			}
			wantWrites, wantReviews := 2, 2
			if scenario == "over" || scenario == "cut still over" {
				wantWrites = 3
			}
			if scenario == "cut still over" {
				wantReviews = 1
				if !errors.Is(err, errOverWordBudget) {
					t.Fatal("failed cut lost its deterministic rejection", err)
				}
			}
			if writes != wantWrites || reviews != wantReviews {
				t.Fatalf("wrong correction/cut count: %d/%d, want %d/%d", writes, reviews, wantWrites, wantReviews)
			}
		})
	}
}

func TestSourceNarrationUsesOneCorrection(t *testing.T) {
	for _, phrase := range []string{"", "The full article wasn't available to us.", "We only have THE EXCERPT.", "We only had the headline.", "We couldn't retrieve the report.", "That wasn't available to us.", "See our episode description.", "Our sources don't include the outcome.", "We couldn’t\nretrieve the report."} {
		t.Run(phrase, func(t *testing.T) {
			spec, draft := privateDialogueFixture()
			clean := draft
			draft.Turns = append([]domain.Turn{}, draft.Turns...)
			draft.Turns[1].Text = phrase
			if phrase == "" {
				draft = clean
			}
			writer := &qualityWriter{drafts: []providers.Dialogue{draft, clean}, reviews: []DialogueReview{{Approved: true, Issues: []string{}}, {Approved: true, Issues: []string{}}}}
			p := &Producer{Text: writer}
			result, _, err := p.composeDialogue(context.Background(), writer, spec.Channel, spec.Input, spec.CitationIDs, 100, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
			if err != nil || result.Turns[1].Text != clean.Turns[1].Text {
				t.Fatal("source narration was rejected or escaped correction", err)
			}
			want := 4
			if phrase == "" {
				want = 2
			}
			if len(writer.requests) != want {
				t.Fatal("phrase did not use the single corrective branch", len(writer.requests), want)
			}
		})
	}
}

func TestWriterDoesNotExplainCaptureStatus(t *testing.T) {
	if strings.Contains(dialogueInstructions, "absent or failed capture means") || strings.Contains(dialogueInstructions, "frozen permitted article capture") || !strings.Contains(dialogueInstructions, "Hosts must never mention how reporting was gathered") || !strings.Contains(dialogueInstructions, "When evidence is thin, say less.") || !strings.Contains(dialogueInstructions, "Attribute uncertain/disputed claims") {
		t.Fatal("writer narrates capture status or lost news uncertainty")
	}
}
