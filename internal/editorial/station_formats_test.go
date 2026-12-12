package editorial

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type formatWriter struct {
	format   string
	host     string
	requests []providers.JSONRequest
}

func (*formatWriter) Info() providers.Info { return providers.Info{Name: "fixture", Mode: "generated"} }
func (w *formatWriter) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.requests = append(w.requests, request)
	if request.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	return json.Marshal(providers.Dialogue{Format: w.format, Turns: []domain.Turn{
		{HostID: "mara", Kind: "fact", Text: "The document describes a limited experiment.", SourceIDs: []string{"document"}},
		{HostID: w.host, Kind: "commentary", Text: "Its limitations remain unresolved.", SourceIDs: []string{"document"}},
	}})
}

func TestGenerationFormatsEnforceSelectionAndSpeakersBeforeReview(t *testing.T) {
	for _, tc := range []struct {
		name, format, host string
		formats            []string
		valid              bool
	}{
		{"solo", domain.FormatSolo, "mara", []string{domain.FormatSolo}, true},
		{"discussion", domain.FormatDiscussion, "jules", []string{domain.FormatDiscussion}, true},
		{"critique chosen from multiple", domain.FormatCritique, "jules", []string{domain.FormatDiscussion, domain.FormatSolo, domain.FormatCritique}, true},
		{"solo wrong host", domain.FormatSolo, "jules", []string{domain.FormatSolo}, false},
		{"discussion missing cohost", domain.FormatDiscussion, "mara", []string{domain.FormatDiscussion}, false},
		{"disallowed format", domain.FormatCritique, "jules", []string{domain.FormatDiscussion}, false},
		{"ambiguous missing choice", "", "jules", []string{domain.FormatDiscussion, domain.FormatCritique}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := domain.DefaultChannel()
			policy := channel.CurationSettings()
			policy.AllowedFormats = tc.formats
			channel.Curation = &policy
			writer := &formatWriter{format: tc.format, host: tc.host}
			p := &Producer{Text: writer}
			dialogue, _, err := p.composeDialogue(context.Background(), writer, channel, struct{}{}, []string{"document"}, 150, presentationInstructions(channel), "review", "")
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
			wantCalls := 1
			if tc.valid {
				wantCalls = 2
				if dialogue.Format != tc.format {
					t.Fatal("format lost")
				}
			}
			if len(writer.requests) != wantCalls {
				t.Fatal("invalid format reached review")
			}
			if !strings.Contains(string(writer.requests[0].Schema), `"format"`) {
				t.Fatal("schema omitted format")
			}
		})
	}
}

func TestCreatorDocumentGenerationUsesSavedFormatDepthAndExactInput(t *testing.T) {
	channel := domain.DefaultChannel()
	policy := channel.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatSolo}
	policy.PreferredDepth = "deep"
	policy.MaxSegmentSeconds = 60
	channel.Curation = &policy
	writer := &formatWriter{format: domain.FormatSolo, host: "mara"}
	p := &Producer{Text: writer}
	document := domain.StoryDocument{ID: "document", Revision: 7, Content: domain.StoryDocumentContent{Title: "Authored context", Markdown: "# A limited experiment\n\nIts limitations remain unresolved."}}
	content, err := p.GenerateCreatorDocument(context.Background(), channel, document)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Turns) != 2 || content.Turns[1].HostID != "mara" || content.StoryReferences[0].Revision != 7 {
		t.Fatal("solo document result lost saved evidence", content)
	}
	for _, request := range writer.requests {
		writing := request.Task == "dialogue"
		if strings.Contains(request.Instructions, "Station depth: Deep:") != writing || strings.Contains(request.Instructions, "max_words (120)") != writing || !strings.Contains(request.Instructions, "solo_reporter") {
			t.Fatal("request did not pin depth/format/cap", request.Instructions)
		}
	}
}

func TestDepthChangesDialogueIdentityButSelectionPreferencesDoNot(t *testing.T) {
	channel := domain.DefaultChannel()
	writer := providers.Info{Name: "fixture", Mode: "generated"}
	original := dialogueFingerprint(channel, writer)
	policy := channel.CurationSettings()
	policy.StoriesPerShow = 12
	policy.Diversity = "priority"
	channel.Curation = &policy
	if dialogueFingerprint(channel, writer) != original {
		t.Fatal("selection preferences changed script identity")
	}
	policy.PreferredDepth = "deep"
	if dialogueFingerprint(channel, writer) == original {
		t.Fatal("depth omitted from script identity")
	}
	policy.PreferredDepth = "auto"
	policy.AllowedFormats = []string{domain.FormatSolo}
	if dialogueFingerprint(channel, writer) == original {
		t.Fatal("format omitted from script identity")
	}
}

func TestDeprecatedTimeLimitsDoNotChangeDialogueIdentity(t *testing.T) {
	channel := domain.DefaultChannel()
	writer := providers.Info{Name: "fixture", Mode: "generated"}
	original := dialogueFingerprint(channel, writer)
	policy := channel.CurationSettings()
	policy.LongFormSeconds = 540
	channel.Curation = &policy
	if dialogueFingerprint(channel, writer) != original {
		t.Fatal("deprecated long-form limit invalidated dialogue")
	}
	policy.LongFormSeconds = 420
	if dialogueFingerprint(channel, writer) != original {
		t.Fatal("explicit default changed the effective script identity")
	}
}
