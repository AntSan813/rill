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

func TestDialogueRejectsSpokenCitationArtifacts(t *testing.T) {
	channel := domain.DefaultChannel()
	id := "7dc91e2623da987c0af04aa8"
	for _, text := range []string{
		"The finding is supported by [" + id + "].",
		"The report " + id + " describes the finding.",
		"The result appeared in [report: report-exact].",
		"The result appeared in [report-exact].",
		"The result appeared in [document].",
		"The result appeared in [AI].",
		"The result appeared in 【" + id + "†source】.",
		`The identifier is "[` + id + `]".`,
		"Another source 2dc91e2623da987c0af04aa9 supports this.",
	} {
		t.Run(text, func(t *testing.T) {
			turns := []domain.Turn{
				{HostID: channel.Hosts[0].ID, Text: text, Kind: "fact", SourceIDs: []string{id}},
				{HostID: channel.Hosts[1].ID, Text: "The claim still needs careful interpretation.", Kind: "commentary"},
			}
			err := validateDialogueCitations(turns, channel.Hosts, []string{id, "report-exact", "document", "AI"})
			var rejection providers.Rejection
			if !errors.As(err, &rejection) || !strings.Contains(err.Error(), "spoken") {
				t.Fatalf("spoken citation was not a typed invalid draft: %v", err)
			}
		})
	}
}

func TestDialogueAllowsCitationMetadataAndOrdinarySpokenNumbers(t *testing.T) {
	channel := domain.DefaultChannel()
	turns := []domain.Turn{
		{HostID: channel.Hosts[0].ID, Text: "The report says 24 participants completed phase 2 in 2026. Their reporter described an array [a, b] in the demonstration.", Kind: "fact", SourceIDs: []string{"7dc91e2623da987c0af04aa8"}},
		{HostID: channel.Hosts[1].ID, Text: "The word report-exactly is ordinary speech, even with a short citation ID such as AI in the metadata.", Kind: "commentary"},
	}
	if err := validateDialogueCitations(turns, channel.Hosts, []string{"7dc91e2623da987c0af04aa8", "report-exact", "AI"}); err != nil {
		t.Fatal("clean speech or structured citation metadata was refused", err)
	}
}

// The writer contract puts exact report IDs in source_ids; it does not assign
// numeric footnotes or reserve ordinary brackets in the spoken text.
func TestOrdinaryBracketedSpeechDoesNotRequestCitationCorrection(t *testing.T) {
	for _, text := range []string{
		"The example array contains [1, 2].",
		`The example string is "[1]".`,
		"The heading uses 【text】 as punctuation.",
		`The example label is "[source: documentation]".`,
		"The example uses 【1†source】 as notation.",
		"The example ranges are [1, 2–4].",
	} {
		t.Run(text, func(t *testing.T) {
			spec, draft := privateDialogueFixture()
			spec.MaxWords = 100
			spec.CitationIDs = append(spec.CitationIDs, "1")
			draft.Turns[0].Text = text
			if err := validateDialogueCitations(draft.Turns, spec.Channel.Hosts, spec.CitationIDs); err != nil {
				t.Errorf("ordinary bracketed speech was refused: %v", err)
			}
			// Supply a second identical draft so an unwanted correction fails
			// normally instead of exhausting the fixture's draft responses.
			writer := &qualityWriter{drafts: []providers.Dialogue{draft, draft}, reviews: []DialogueReview{{Approved: true, Issues: []string{}}}}
			producer := Producer{Text: writer, Channel: spec.Channel}
			_, _, err := producer.composeDialogue(context.Background(), writer, spec.Channel, spec.Input, spec.CitationIDs, spec.MaxWords, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
			if err != nil {
				t.Errorf("ordinary speech failed composition: %v", err)
			}
			if len(writer.requests) != 2 || writer.requests[0].Task != "dialogue" || writer.requests[1].Task != "editorial_review" {
				tasks := make([]string, len(writer.requests))
				for i, request := range writer.requests {
					tasks[i] = request.Task
				}
				t.Fatalf("ordinary speech caused a correction request: %v", tasks)
			}
		})
	}
}

func TestSpokenCitationDraftReceivesOneCorrectionBeforeReview(t *testing.T) {
	spec, draft := privateDialogueFixture()
	draft.Turns[0].Text += " [report-exact]"
	clean := draft
	clean.Turns = append([]domain.Turn{}, draft.Turns...)
	clean.Turns[0].Text = "The experiment enrolled twelve participants."
	writer := &qualityWriter{drafts: []providers.Dialogue{draft, clean}, reviews: []DialogueReview{{Approved: true, Issues: []string{}}}}
	producer := Producer{Text: writer, Channel: spec.Channel}
	_, _, err := producer.composeDialogue(context.Background(), writer, spec.Channel, spec.Input, spec.CitationIDs, spec.MaxWords, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
	if err != nil {
		t.Fatal("a bounded correction could not remove spoken citation artifacts", err)
	}
	if len(writer.requests) != 3 || writer.requests[1].Task != "dialogue" || writer.requests[2].Task != "editorial_review" {
		t.Fatalf("invalid speech bypassed or expanded the correction path: %+v", writer.requests)
	}
	var correction struct {
		Issues []string `json:"issues"`
	}
	raw, _ := json.Marshal(writer.requests[1].Input)
	if json.Unmarshal(raw, &correction) != nil || len(correction.Issues) == 0 || !strings.Contains(correction.Issues[0], "spoken") {
		t.Fatal("correction omitted the fixed local validation issue", string(raw))
	}
}

func TestSpokenCitationCorrectionIsBoundedAndNeverReachesCheckerIfInvalid(t *testing.T) {
	spec, draft := privateDialogueFixture()
	draft.Turns[0].Text += " [report-exact]"
	writer := &qualityWriter{drafts: []providers.Dialogue{draft, draft}}
	producer := Producer{Text: writer, Channel: spec.Channel}
	_, _, err := producer.composeDialogue(context.Background(), writer, spec.Channel, spec.Input, spec.CitationIDs, spec.MaxWords, spec.Instructions, spec.ReviewInstructions, spec.StoryID)
	if !errors.Is(err, errSpokenCitation) || len(writer.requests) != 2 {
		t.Fatal("repeated spoken citation did not stop after one correction", err, writer.requests)
	}
}

func TestDialogueOutputBudgetsAreFrozenAndLegacyRequestsRetainZero(t *testing.T) {
	spec, draft := privateDialogueFixture()
	legacy := spec
	for _, request := range []providers.JSONRequest{legacy.DraftRequest(), legacy.CutRequest(draft), legacy.RevisionRequest(draft, []string{"Correct the claim."})} {
		if request.MaxOutputTokens != 0 {
			t.Fatal("an old stored spec changed its request allocation", request.MaxOutputTokens)
		}
	}
	for _, words := range []int{150, 450, 1500} {
		spec.MaxWords = words
		frozen := spec.WithCurrentOutputBudget()
		for _, request := range []providers.JSONRequest{frozen.DraftRequest(), frozen.CutRequest(draft), frozen.RevisionRequest(draft, []string{"Correct the claim."})} {
			if request.MaxOutputTokens != words*2+1024 || frozen.MaxWords != words {
				t.Fatal("visible allocation omitted JSON overhead or changed spoken ceiling", request.MaxOutputTokens, frozen.MaxWords)
			}
		}
	}
}
