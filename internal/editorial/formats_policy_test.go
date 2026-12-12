package editorial

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestFormatsV1StoryShortlist(t *testing.T) {
	for _, tc := range []struct {
		name, depth, weight, evidence string
		allowed, want                 []string
	}{
		{"mention", "auto", "mention", "rich", nil, []string{"quick_take"}},
		{"thin segment", "auto", "segment", "thin", nil, []string{"quick_take"}},
		{"thin deep", "auto", "deep", "thin", nil, []string{"solo_reporter"}},
		{"normal segment", "auto", "segment", "normal", nil, []string{"solo_reporter", "two_host", "host_critique"}},
		{"rich deep", "auto", "deep", "rich", nil, []string{"two_host", "solo_reporter", "host_critique"}},
		{"brief segment", "brief", "segment", "rich", nil, []string{"quick_take", "solo_reporter"}},
		{"brief deep", "brief", "deep", "rich", nil, []string{"solo_reporter", "quick_take"}},
		{"unjudged", "auto", "", "normal", nil, []string{"solo_reporter", "two_host", "host_critique"}},
		{"station filter", "auto", "segment", "rich", []string{"two_host"}, []string{"two_host"}},
		{"quick only fallback", "auto", "deep", "rich", []string{"quick_take"}, []string{"quick_take"}},
		{"nonquick fallback", "auto", "mention", "thin", []string{"host_critique", "two_host"}, []string{"host_critique"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			station := planStation(tc.depth)
			if tc.allowed != nil {
				station.Curation.AllowedFormats = tc.allowed
			}
			var judgment *domain.StoryJudgment
			if tc.weight != "" {
				judgment = &domain.StoryJudgment{Fit: true, Weight: tc.weight}
			}
			spec, _, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "story", Sources: planEvidence(tc.evidence)}, Judgment: judgment}, false)
			if err != nil {
				t.Fatal(err)
			}
			got := spec.Channel.CurationSettings().AllowedFormats
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("shortlist %v, want %v", got, tc.want)
			}
			var schema struct {
				Required   []string
				Properties struct {
					Format       struct{ Enum []string }
					FormatReason map[string]any `json:"format_reason"`
				}
			}
			if json.Unmarshal(spec.DraftRequest().Schema, &schema) != nil || !reflect.DeepEqual(schema.Properties.Format.Enum, tc.want) || schema.Properties.FormatReason["type"] != "string" {
				t.Fatal("schema did not freeze shortlist and format_reason", string(spec.DraftRequest().Schema))
			}
			if !strings.Contains(strings.Join(schema.Required, ","), "format_reason") || spec.WritingEvidenceVersion != "formats-v1" {
				t.Fatal("new contract not active", spec.WritingEvidenceVersion)
			}
		})
	}
}

type quickTakeCutWriter struct{ requests []providers.JSONRequest }

func (*quickTakeCutWriter) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}
func (w *quickTakeCutWriter) GenerateJSON(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	w.requests = append(w.requests, r)
	if r.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	words := 130
	if len(w.requests) > 1 {
		words = 90
	}
	return json.RawMessage(`{"format":"quick_take","format_reason":"One narrow supported point.","turns":[{"host_id":"mara","kind":"commentary","source_ids":[],"text":"` + strings.Repeat("point ", words) + `"},{"host_id":"mara","kind":"commentary","source_ids":[],"text":"` + strings.Repeat("detail ", words) + `"}]}`), nil
}
func TestFormatsV1QuickTakeOneCut(t *testing.T) {
	station := planStation("auto")
	station.Curation.AllowedFormats = []string{"quick_take"}
	spec := DialogueSpec{Channel: station, MaxWords: 500, WritingEvidenceVersion: "formats-v1"}
	writer := &quickTakeCutWriter{}
	p := Producer{Text: writer}
	result, _, err := p.ComposeStoredDialogue(context.Background(), spec)
	if err != nil || dialogueWords(result.Turns) > 190 || len(writer.requests) != 3 {
		t.Fatal("overlong quick take did not receive exactly one cut then review", err, len(writer.requests), dialogueWords(result.Turns))
	}
	cut := writer.requests[1]
	if !strings.Contains(cut.Instructions, "hard ceiling is 190") || !strings.Contains(cut.Instructions, "about 174") || !strings.Contains(string(cut.Schema), "format_reason") {
		t.Fatal("cut not format-aware", cut.Instructions, string(cut.Schema))
	}
}

func TestFormatsV1NarratorIdentityAndGenerationTurns(t *testing.T) {
	station := planStation("auto")
	writer := providers.Info{Name: "fixture", Mode: "generated"}
	before := dialogueFingerprint(station, writer)
	station.Curation.NarratorHostID = "jules"
	if before == dialogueFingerprint(station, writer) {
		t.Fatal("narrator omitted from identity")
	}
	station.Curation.AllowedFormats = []string{"two_host"}
	spec, _, err := storyDialogueSpec(providers.Brief{Channel: station, Story: domain.Story{ID: "story", Sources: planEvidence("rich")}}, false)
	if err != nil || spec.MaxTurns != 48 || !strings.Contains(spec.Instructions, "(2–48)") {
		t.Fatal("48-turn writing not enabled", spec.MaxTurns, err)
	}
	turns := make([]domain.Turn, 48)
	for i := range turns {
		turns[i] = domain.Turn{HostID: station.Hosts[i%2].ID, Kind: "commentary", Text: "A supported point."}
	}
	if _, err := spec.DecodeGeneratedDialogue(dialogueJSON(t, providers.Dialogue{Format: "two_host", Turns: turns}), false); err != nil {
		t.Fatal("48 turns not accepted", err)
	}
}

func TestFormatsV1CompleteExplanationShortlists(t *testing.T) {
	for _, allowed := range [][]string{{"quick_take"}, {"quick_take", "host_critique", "solo_reporter"}, {"two_host"}} {
		station := planStation("auto")
		station.Curation.AllowedFormats = allowed
		plan := planStory(planInput{Channel: station, Sources: planEvidence("thin"), CompleteExplanation: true})
		want := []string{"two_host"}
		if len(allowed) == 3 {
			want = []string{"host_critique", "solo_reporter"}
		}
		if !reflect.DeepEqual(plan.Shortlist, want) || !reflect.DeepEqual(plan.writingChannel(station).CurationSettings().AllowedFormats, want) {
			t.Fatal("incomplete format offered to frame/creator", plan.Shortlist)
		}
	}
}

func TestFormatsV1PolicyOverlapSupport(t *testing.T) {
	spec := DialogueSpec{WritingEvidenceVersion: "formats-v1"}
	if !spec.SupportsWritingPolicy() {
		t.Fatal("new worker cannot run formats")
	}
	policy := writingPolicies["formats-v1"]
	delete(writingPolicies, "formats-v1")
	defer func() { writingPolicies["formats-v1"] = policy }()
	if spec.SupportsWritingPolicy() {
		t.Fatal("v2-only worker cannot identify unsupported policy")
	}
	for _, version := range []string{"", "reporting-input-v1", "reporting-input-v2"} {
		if !(DialogueSpec{WritingEvidenceVersion: version}).SupportsWritingPolicy() {
			t.Fatal("old support changed", version)
		}
	}
}

func TestFormatsV1RecentFormatsFrozenInSpec(t *testing.T) {
	brief := providers.Brief{Channel: planStation("auto"), Story: domain.Story{ID: "story", Sources: planEvidence("thin")}, RecentFormats: []string{"two_host", "solo_reporter", "quick_take"}}
	spec, _, err := storyDialogueSpec(brief, false)
	if err != nil {
		t.Fatal(err)
	}
	brief.RecentFormats[0] = "host_critique"
	var frozen providers.Brief
	if json.Unmarshal(spec.Input, &frozen) != nil || !reflect.DeepEqual(frozen.RecentFormats, []string{"two_host", "solo_reporter", "quick_take"}) {
		t.Fatal("recent-format context not frozen", string(spec.Input))
	}
	for _, request := range []providers.JSONRequest{spec.DraftRequest(), spec.CutRequest(providers.Dialogue{Format: "quick_take"}), spec.RevisionRequest(providers.Dialogue{Format: "quick_take"}, []string{"Preserve the evidence."})} {
		var schema struct {
			Required   []string
			Properties map[string]json.RawMessage
		}
		if json.Unmarshal(request.Schema, &schema) != nil || !strings.Contains(strings.Join(schema.Required, ","), "format_reason") {
			t.Fatal("writer stage omitted format reason contract", string(request.Schema))
		}
		var reason map[string]any
		if json.Unmarshal(schema.Properties["format_reason"], &reason) != nil || len(reason) != 1 || reason["type"] != "string" {
			t.Fatal("provider-specific length constraints entered reason schema", reason)
		}
	}
}
