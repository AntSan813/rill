package editorial

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestSourcingNarrationRequiresHostsInputContext(t *testing.T) {
	for _, test := range []struct {
		name      string
		text      string
		narration bool
	}{
		{"treaty article", "The full article of the treaty protects the disputed fishing grounds.", false},
		{"ruling excerpt", "The excerpt from the ruling explains the judge's reasoning.", false},
		{"episode reporting", "The episode description was updated after the interview aired.", false},
		{"third party retrieval", "Researchers couldn't retrieve the dataset after the archive failed.", false},
		{"third party limited input", "The court only had the original filing when it ruled.", false},
		{"juror summary", "The court said only a summary was available to jurors.", false},
		{"third party full article", "The full article wasn't available to the researchers.", false},
		{"different clause", "We discussed the ruling; only a summary was available to jurors.", false},
		{"different sentence", "We discussed the ruling. The full article wasn't available to jurors.", false},
		{"ordinary host statement", "We have a reported result with a large uncertainty interval.", false},
		{"host excerpt", "We only have the excerpt.", true},
		{"host summary", "We had the summary of the report.", true},
		{"host snippet", "We only got a snippet.", true},
		{"host saw article", "We saw the full article.", true},
		{"singular host summary", "I only had a summary.", true},
		{"host headline", "We only had the headline.", true},
		{"host retrieval", "We couldn't retrieve the report.", true},
		{"host retrieval normalized", "We couldn’t\nretrieve the report.", true},
		{"unavailable to hosts", "Those details weren't available to us.", true},
		{"unavailable article", "The full article was not available.", false},
		{"unavailable excerpt", "Only the excerpt was available.", false},
		{"unavailable summary", "Only a summary is available.", false},
		{"own sources", "Our sources don't include the outcome.", true},
		{"own reporting", "Our reporting didn't include the outcome.", true},
		{"own episode pointer", "Check our episode description.", true},
		{"episode pointer", "See the episode description.", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, dialogue := privateDialogueFixture()
			dialogue.Turns = append([]domain.Turn(nil), dialogue.Turns...)
			dialogue.Turns[0].Text = test.text
			review, err := CheckDialogueReview(json.RawMessage(`{"approved":true,"issues":[]}`), dialogue)
			if err != nil || review.Passed() == test.narration {
				t.Fatalf("own-input narration=%v, passed=%v, issues=%v, error=%v", test.narration, review.Passed(), review.Issues, err)
			}
		})
	}
}

func TestAccurateReportingNeedsNoPaidCorrection(t *testing.T) {
	for _, text := range []string{
		"The full article of the treaty protects the fishing grounds.",
		"The excerpt from the ruling explains the judge's reasoning.",
		"The court said only a summary was available to jurors.",
		"The full article wasn't available to the researchers.",
	} {
		t.Run(text, func(t *testing.T) {
			spec, draft := privateDialogueFixture()
			draft.Turns = append([]domain.Turn(nil), draft.Turns...)
			draft.Turns[0].Text = text
			writer := &qualityWriter{
				drafts:  []providers.Dialogue{draft, draft},
				reviews: []DialogueReview{{Approved: true, Issues: []string{}}, {Approved: true, Issues: []string{}}},
			}
			producer := &Producer{Text: writer}
			result, _, err := producer.composeDialogue(context.Background(), writer, spec.Channel, spec.Input, spec.CitationIDs, 100, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
			if err != nil || result.Turns[0].Text != text || len(writer.requests) != 2 {
				t.Fatalf("accurate approved reporting triggered correction: requests=%d, error=%v", len(writer.requests), err)
			}
		})
	}
}

func TestReviewerRuntimeDocumentationExcludesWritingGuidance(t *testing.T) {
	for _, role := range AIRoles() {
		if role.ID != domain.RoleReviewer {
			continue
		}
		for _, variant := range role.InstructionVariants {
			t.Run(variant.ID, func(t *testing.T) {
				if !strings.Contains(variant.RuntimeNote, "Length targets and saved station writing instructions are excluded.") ||
					!strings.Contains(variant.RuntimeNote, "evidence coverage checklist") ||
					strings.Contains(variant.RuntimeNote, "word target") {
					t.Fatal("reviewer documentation misstates the evidence-only runtime contract", variant.RuntimeNote)
				}
			})
		}
	}
}
