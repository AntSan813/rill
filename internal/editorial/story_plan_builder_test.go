package editorial

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
)

func TestCurrentDialogueSpecUsesProductionBuilder(t *testing.T) {
	station := planStation("deep")
	sources := planEvidence("rich")
	sources[0].FullerEvidence = &domain.FullerEvidence{Status: "acquired", Text: evidenceWords(800)}
	brief := providers.Brief{Channel: station, Story: domain.Story{ID: "story", Sources: sources}, Judgment: &domain.StoryJudgment{Fit: true, Weight: "segment"}, Mode: "new"}
	production, submitted, err := storyDialogueSpec(brief, false)
	if err != nil {
		t.Fatal(err)
	}
	old := DialogueSpec{Channel: station, Input: dialogueJSON(t, brief), MaxWords: 450, Instructions: "frozen writer", ReviewInstructions: "frozen checker", WritingEvidenceVersion: "reporting-input-v2"}
	rebuilt, err := CurrentDialogueSpec(old)
	if err != nil || !reflect.DeepEqual(production, rebuilt) {
		t.Fatalf("current diverges from production: %+v vs %+v: %v", production, rebuilt, err)
	}
	if submitted.MaxWords != production.MaxWords || production.MaxWords != limits.ScriptWordCeiling || production.Length.LongForm != "preferred" || production.Length.Depth != "deep" {
		t.Fatal("production ceiling/depth differs from writer", production.Length, submitted.MaxWords)
	}
	if old.MaxWords != 450 || old.Instructions != "frozen writer" {
		t.Fatal("conversion mutated original spec")
	}
	raw := string(production.Input)
	for _, field := range []string{"max_segment_seconds", "long_form_seconds", "narrator_host_id"} {
		if strings.Contains(raw, field) {
			t.Fatal("obsolete setting visible to writer", raw)
		}
	}
	if strings.Contains(string(dialogueJSON(t, production.ReviewRequest(providers.Dialogue{}).Input)), "max_words") || strings.Contains(string(dialogueJSON(t, production.ReviewRequest(providers.Dialogue{}).Input)), "curation") {
		t.Fatal("checker received writing controls")
	}
	for _, raw := range []string{`{"target":{}}`, `{"document":{}}`} {
		old.Input = json.RawMessage(raw)
		if _, err := CurrentDialogueSpec(old); !errors.Is(err, ErrUnsupportedDialogueInput) {
			t.Fatal("unsupported input not typed", raw, err)
		}
	}
}

func TestGeneratedTurnLimitAndQuickTakeActivation(t *testing.T) {
	station := planStation("auto")
	station.Curation.AllowedFormats = []string{domain.FormatQuickTake}
	station.Curation.NarratorHostID = station.Hosts[1].ID
	spec, brief, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "story", Sources: []domain.Article{{ID: "report", Excerpt: evidenceWords(400)}}}}, false)
	if err != nil || !station.Curation.ValidPresentation() || !station.Curation.ValidPresentationForWrite() {
		t.Fatal("stored settings must remain readable and writable", err)
	}
	if !reflect.DeepEqual(brief.Channel.Curation.AllowedFormats, []string{domain.FormatQuickTake}) || !strings.Contains(string(spec.DraftRequest().Schema), domain.FormatQuickTake) {
		t.Fatal("writer omitted quick takes", string(spec.DraftRequest().Schema))
	}
	turns := make([]domain.Turn, limits.MaxScriptTurns)
	for i := range turns {
		turns[i] = domain.Turn{HostID: station.Hosts[i%2].ID, Kind: "commentary", Text: "A supported limitation remains."}
	}
	if err := ValidateDialogue(turns, station.Hosts, nil); err != nil {
		t.Fatal("48 readable turns rejected", err)
	}
	if err := ValidateDialogue(append(turns, turns[0]), station.Hosts, nil); err == nil {
		t.Fatal("unbounded generated turns")
	}
	if !strings.Contains(spec.Instructions, "(2–48)") {
		t.Fatal("generation did not enable the deployed reader limit")
	}
	if !(DialogueSpec{WritingEvidenceVersion: "formats-v1"}).SupportsWritingPolicy() {
		t.Fatal("worker does not accept formats jobs")
	}
}
