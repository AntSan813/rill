package editorial

import (
	"bytes"
	"encoding/json"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"os"
	"path/filepath"
	"testing"
)

// Goldens captured before the length-plan change from a literal frozen v2
// receipt. New instruction text must never enter a resumed paid operation.
func TestFrozenV2RequestGoldenBytes(t *testing.T) {
	channel := domain.DefaultChannel()
	settings := channel.CurationSettings()
	settings.AllowedFormats = []string{domain.FormatDiscussion, domain.FormatSolo}
	channel.Curation = &settings
	spec := DialogueSpec{Channel: channel, Input: json.RawMessage(`{"max_words":450,"channel":{"curation":{"max_segment_seconds":180,"long_form_seconds":420,"preferred_depth":"deep"}},"story":{"id":"frozen-story","sources":[{"id":"report-a","excerpt":"Frozen reporting."}]},"judgment":{"fit":true,"weight":"deep"}}`), CitationIDs: []string{"report-a"}, MaxWords: 450, VisibleOutputTokens: 1924, Instructions: "Frozen writer instructions: 2-24 turns.", ReviewInstructions: "Frozen review instructions.", StoryID: "frozen-story", WritingEvidenceVersion: "reporting-input-v2"}
	draft := providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "Frozen reporting.", Kind: "fact", SourceIDs: []string{"report-a"}}, {HostID: channel.Hosts[1].ID, Text: "The outcome remains uncertain.", Kind: "commentary", SourceIDs: []string{}}}}
	requests := map[string]providers.JSONRequest{"draft": spec.DraftRequest(), "cut": spec.CutRequest(draft), "revision": spec.RevisionRequest(draft, []string{"Preserve the reported uncertainty."}), "review": spec.ReviewRequest(draft)}
	for name, request := range requests {
		got, err := json.MarshalIndent(request, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, '\n')
		path := filepath.Join("testdata", "frozen-v2-"+name+".json")
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("frozen %s request bytes changed", name)
		}
	}
}
