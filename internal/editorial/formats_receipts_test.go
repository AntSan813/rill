package editorial

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
)

func TestStoredFormatSpeakerRules(t *testing.T) {
	for _, tc := range []struct {
		name, format, narrator string
		speakers               []string
		valid                  bool
	}{
		{"quick first host", domain.FormatQuickTake, "jules", []string{"mara", "mara"}, true},
		{"quick second host", domain.FormatQuickTake, "mara", []string{"jules", "jules"}, true},
		{"quick two voices", domain.FormatQuickTake, "", []string{"mara", "jules"}, false},
		{"quick outside cast", domain.FormatQuickTake, "", []string{"guest", "guest"}, false},
		{"explainer narrator", domain.FormatExplainer, "jules", []string{"jules", "jules"}, true},
		{"explainer wrong host", domain.FormatExplainer, "jules", []string{"mara", "mara"}, false},
		{"explainer default", domain.FormatExplainer, "", []string{"mara", "mara"}, true},
		{"explainer stale narrator", domain.FormatExplainer, "removed", []string{"mara", "mara"}, true},
		{"explainer two voices", domain.FormatExplainer, "jules", []string{"jules", "mara"}, false},
		{"discussion", domain.FormatDiscussion, "jules", []string{"mara", "jules"}, true},
		{"discussion missing host", domain.FormatDiscussion, "jules", []string{"jules", "jules"}, false},
		{"critique", domain.FormatCritique, "jules", []string{"mara", "jules"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := planStation("auto")
			channel.Curation.AllowedFormats = []string{tc.format}
			channel.Curation.NarratorHostID = tc.narrator
			spec := DialogueSpec{Channel: channel, WritingEvidenceVersion: "formats-v1"}
			dialogue := providers.Dialogue{Format: tc.format}
			for _, host := range tc.speakers {
				dialogue.Turns = append(dialogue.Turns, domain.Turn{HostID: host, Kind: "commentary", Text: "A supported limitation."})
			}
			for _, decode := range []func(json.RawMessage, bool) (providers.Dialogue, error){spec.DecodeDialogue, spec.DecodeGeneratedDialogue} {
				if _, err := decode(dialogueJSON(t, dialogue), true); (err == nil) != tc.valid {
					t.Fatalf("valid=%t, err=%v", tc.valid, err)
				}
			}
		})
	}
}

func TestStoredQuickTakeWordBudget(t *testing.T) {
	const quickTakeCeiling = 190 // PR 3's frozen formats-v1 contract.
	for _, ceiling := range []int{0, -1, 120, quickTakeCeiling, 800} {
		budget := quickTakeCeiling
		if ceiling > 0 && ceiling < budget {
			budget = ceiling
		}
		channel := planStation("auto")
		channel.Curation.AllowedFormats = []string{domain.FormatQuickTake}
		spec := DialogueSpec{Channel: channel, MaxWords: ceiling, WritingEvidenceVersion: "formats-v1"}
		for _, words := range []int{budget, budget + 1} {
			dialogue := providers.Dialogue{Format: domain.FormatQuickTake, Turns: []domain.Turn{
				{HostID: "jules", Kind: "commentary", Text: strings.Repeat("detail ", words-1)},
				{HostID: "jules", Kind: "commentary", Text: "Uncertain."},
			}}
			raw := dialogueJSON(t, dialogue)
			if _, err := spec.DecodeGeneratedDialogue(raw, false); err != nil {
				t.Fatal("overlong draft cannot reach bounded cut", err)
			}
			if got := spec.OverBudget(dialogue); got != (words > budget) {
				t.Fatalf("ceiling %d, words %d: OverBudget=%t", ceiling, words, got)
			}
			if _, err := spec.DecodeGeneratedDialogue(raw, true); (err == nil) != (words <= budget) {
				t.Fatalf("ceiling %d, words %d: strict validation err=%v", ceiling, words, err)
			}
		}
	}
}

func TestStoredFormatsRetainCitationAndTurnBounds(t *testing.T) {
	channel := planStation("auto")
	channel.Curation.AllowedFormats = []string{domain.FormatQuickTake}
	spec := DialogueSpec{Channel: channel, CitationIDs: []string{"report"}, WritingEvidenceVersion: "formats-v1"}
	for _, tc := range []struct {
		name string
		turn domain.Turn
	}{
		{"missing citation", domain.Turn{HostID: "jules", Kind: "fact", Text: "A reported limit."}},
		{"unknown citation", domain.Turn{HostID: "jules", Kind: "fact", Text: "A reported limit.", SourceIDs: []string{"other"}}},
		{"oversized speech", domain.Turn{HostID: "jules", Kind: "commentary", Text: strings.Repeat("x", 2001)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dialogue := providers.Dialogue{Format: domain.FormatQuickTake, Turns: []domain.Turn{tc.turn, {HostID: "jules", Kind: "commentary", Text: "It remains uncertain."}}}
			if _, err := spec.DecodeDialogue(dialogueJSON(t, dialogue), true); err == nil {
				t.Fatal("invalid one-voice receipt was accepted")
			}
		})
	}
}

type receiptCutWriter struct{ raw json.RawMessage }

func (receiptCutWriter) Info() providers.Info {
	return providers.Info{Mode: "generated", Name: "fixture"}
}
func (w receiptCutWriter) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	return w.raw, nil
}

func TestDialogueCutReceiptKeepsNewAndUnknownFields(t *testing.T) {
	channel := planStation("auto")
	channel.Curation.AllowedFormats = []string{domain.FormatDiscussion}
	spec := DialogueSpec{Channel: channel, MaxWords: 8, WritingEvidenceVersion: WritingPolicyVersion}
	draft := providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{{HostID: "mara", Kind: "commentary", Text: "The first fictional statement needs to be shortened."}, {HostID: "jules", Kind: "commentary", Text: "Its implications remain unresolved."}}}
	cut := json.RawMessage(`{"format":"two_host","format_reason":"Two perspectives fit.","future":{"count":9007199254740993},"turns":[{"host_id":"mara","kind":"commentary","text":"A supported limit.","future_turn":true},{"host_id":"jules","kind":"commentary","text":"It remains uncertain."}]}`)
	raw, err := spec.CutRevision(context.Background(), receiptCutWriter{raw: cut}, dialogueJSON(t, draft))
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]json.RawMessage
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal(cut, &want) != nil || string(got["format_reason"]) != string(want["format_reason"]) || string(got["future"]) != string(want["future"]) || !strings.Contains(string(got["turns"]), `"future_turn":true`) {
		t.Fatal("cut reserialization lost receipt fields", string(raw))
	}
	if _, err := spec.DecodeGeneratedDialogue(raw, true); err != nil {
		t.Fatal(err)
	}
}

func TestStoredFormatReasonNormalizationRetainsReceiptExtensions(t *testing.T) {
	channel := planStation("auto")
	channel.Curation.AllowedFormats = []string{domain.FormatDiscussion}
	for _, tc := range []struct {
		name, version, reason, want string
		present                     bool
	}{
		{"omitted", "formats-v1", "", "", false},
		{"legacy omitted", "reporting-input-v2", "", "", false},
		{"whitespace", "formats-v1", "  One\n supported\tpoint.  ", "One supported point.", true},
		{"bounded unicode", "formats-v1", strings.Repeat("界", limits.FormatReasonMaxRunes+1), strings.Repeat("界", limits.FormatReasonMaxRunes), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := DialogueSpec{Channel: channel, WritingEvidenceVersion: tc.version}
			dialogue := providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{{HostID: "mara", Kind: "commentary", Text: "A supported limitation."}, {HostID: "jules", Kind: "commentary", Text: "Its significance remains uncertain."}}}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(dialogueJSON(t, dialogue), &fields); err != nil {
				t.Fatal(err)
			}
			if tc.present {
				fields["format_reason"] = dialogueJSON(t, tc.reason)
			}
			fields["extension"] = json.RawMessage(`{"large":9007199254740993}`)
			raw, err := spec.NormalizeGeneratedDialogueReceipt(dialogueJSON(t, fields), true)
			if err != nil {
				t.Fatal(err)
			}
			var result map[string]json.RawMessage
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			var reason string
			if tc.present && json.Unmarshal(result["format_reason"], &reason) != nil || reason != tc.want || utf8.RuneCountInString(reason) > limits.FormatReasonMaxRunes {
				t.Fatal("reason was not normalized within its stored bound", reason)
			}
			if !tc.present && result["format_reason"] != nil || string(result["extension"]) != string(fields["extension"]) {
				t.Fatal("receipt metadata changed", string(raw))
			}
		})
	}
}
