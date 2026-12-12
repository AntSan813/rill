package editorial

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// PR 2 readers accept every script PR 3 may publish.
func rollbackReaderTurnCheck(turns []domain.Turn, hosts []domain.Host) error {
	if len(turns) > 48 {
		return fmt.Errorf("rollback reader accepts at most 48 turns")
	}
	return ValidateDialogue(turns, hosts, nil)
}

func rolloutDialogue(station domain.Channel, count int) providers.Dialogue {
	dialogue := providers.Dialogue{Format: domain.FormatDiscussion}
	for i := 0; i < count; i++ {
		dialogue.Turns = append(dialogue.Turns, domain.Turn{HostID: station.Hosts[i%2].ID, Kind: "commentary", Text: "Supported limitation."})
	}
	return dialogue
}

func TestTurnRolloutGenerationUsesDeployedReaderLimit(t *testing.T) {
	station := planStation("auto")
	spec, _, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "rollout", Sources: []domain.Article{{ID: "report", Excerpt: evidenceWords(400)}}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if spec.MaxTurns != 48 {
		t.Fatal("new spec did not pin the deployed reader limit", spec.MaxTurns)
	}
	for count := 2; count <= 48; count++ {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			writer := &qualityWriter{drafts: []providers.Dialogue{rolloutDialogue(station, count)}, reviews: []DialogueReview{{Approved: true, Issues: []string{}}}}
			p := &Producer{Text: writer}
			dialogue, _, err := p.ComposeStoredDialogue(context.Background(), spec)

			if err != nil || rollbackReaderTurnCheck(dialogue.Turns, station.Hosts) != nil {
				t.Fatalf("generated dialogue cannot be reviewed/finalized by old worker: %v", err)
			}
		})
	}
	if !strings.Contains(spec.Instructions, "(2–48)") {
		t.Fatal("generation prompt does not enable the deployed reader limit")
	}
}

func TestTurnRolloutLegacyGenerationKeepsOldLimitWithoutChangingFrozenRequests(t *testing.T) {
	station := planStation("auto")
	spec := DialogueSpec{Channel: station, WritingEvidenceVersion: "reporting-input-v2"}
	request := dialogueJSON(t, spec.DraftRequest())
	writer := &qualityWriter{drafts: []providers.Dialogue{rolloutDialogue(station, 25)}, reviews: []DialogueReview{{Approved: true, Issues: []string{}}}}
	if _, _, err := (&Producer{Text: writer}).ComposeStoredDialogue(context.Background(), spec); err == nil {
		t.Fatal("legacy frozen spec generated more turns than the overlapping worker supports")
	}
	if string(request) != string(dialogueJSON(t, spec.DraftRequest())) || strings.Contains(string(request), "maxItems") {
		t.Fatal("legacy frozen request bytes changed")
	}
	if _, err := spec.DecodeDialogue(dialogueJSON(t, rolloutDialogue(station, 48)), true); err != nil {
		t.Fatal("reader cannot resume a longer receipt from the next release", err)
	}
}

func TestTurnRolloutRequestsRemainCompatibleWithPreviousWorkers(t *testing.T) {
	station := planStation("auto")
	spec, _, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "rollout", Sources: []domain.Article{{ID: "report", Excerpt: evidenceWords(400)}}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Turn metadata never changes requests from an already frozen v2 job.
	spec.WritingEvidenceVersion = "reporting-input-v2"
	previous := spec
	previous.MaxTurns = 0
	draft := rolloutDialogue(station, 2)
	for name, pair := range map[string][2]providers.JSONRequest{
		"draft":    {spec.DraftRequest(), previous.DraftRequest()},
		"cut":      {spec.CutRequest(draft), previous.CutRequest(draft)},
		"revision": {spec.RevisionRequest(draft, []string{"Fixture issue"}), previous.RevisionRequest(draft, []string{"Fixture issue"})},
		"review":   {spec.ReviewRequest(draft), previous.ReviewRequest(draft)},
	} {
		t.Run(name, func(t *testing.T) {
			if string(dialogueJSON(t, pair[0])) != string(dialogueJSON(t, pair[1])) {
				t.Fatal("previous worker reconstructs a different frozen stage request")
			}
		})
	}
}

func TestTurnRolloutReadersAcceptTwentyFiveThroughFortyEight(t *testing.T) {
	station := planStation("auto")
	reader := DialogueSpec{Channel: station}
	for count := 25; count <= 49; count++ {
		dialogue := rolloutDialogue(station, count)
		_, decoded := reader.DecodeDialogue(dialogueJSON(t, dialogue), true)
		validated := ValidateDialogue(dialogue.Turns, station.Hosts, nil)
		if count <= 48 && (decoded != nil || validated != nil) || count > 48 && (decoded == nil || validated == nil) {
			t.Fatalf("reader bounds at %d turns: decode=%v validate=%v", count, decoded, validated)
		}
	}
}

func TestTurnRolloutCutsAndCorrectionsCannotExpandGeneration(t *testing.T) {
	station := planStation("auto")
	for _, path := range []string{"cut", "revision", "revision_cut"} {
		t.Run(path, func(t *testing.T) {
			spec, _, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "rollout", Sources: []domain.Article{{ID: "report", Excerpt: evidenceWords(400)}}}}, false)
			if err != nil {
				t.Fatal(err)
			}
			spec.MaxWords = 100
			short, long, expanded := rolloutDialogue(station, 2), rolloutDialogue(station, 2), rolloutDialogue(station, 49)
			long.Turns[0].Text = strings.Repeat("w ", 101)
			writer := &qualityWriter{reviews: []DialogueReview{{Approved: false, Issues: []string{"unsupported claim"}}, {Approved: true, Issues: []string{}}}}
			switch path {
			case "cut":
				writer.drafts = []providers.Dialogue{long, expanded}
				writer.reviews = []DialogueReview{{Approved: true, Issues: []string{}}}
			case "revision":
				writer.drafts = []providers.Dialogue{short, expanded}
			case "revision_cut":
				writer.drafts = []providers.Dialogue{short, long, expanded}
			}
			if dialogue, _, err := (&Producer{Text: writer}).ComposeStoredDialogue(context.Background(), spec); err == nil {
				t.Fatalf("%s emitted %d turns incompatible with old workers", path, len(dialogue.Turns))
			}

		})
	}
}
