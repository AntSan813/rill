package editorial_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type completeFormatProbe struct {
	input   json.RawMessage
	allowed []string
}

func (*completeFormatProbe) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}
func (p *completeFormatProbe) GenerateJSON(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	if r.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	p.input, _ = json.Marshal(r.Input)
	var input struct {
		Channel  domain.Channel
		Target   domain.FrameTarget
		Document domain.StoryDocumentSnapshot
	}
	if err := json.Unmarshal(p.input, &input); err != nil {
		return nil, err
	}
	p.allowed = input.Channel.CurationSettings().AllowedFormats
	id := input.Document.ID
	if len(input.Target.Story.Sources) > 0 {
		id = input.Target.Story.Sources[0].ID
	}
	format := p.allowed[0]
	hosts := input.Channel.Hosts
	if format == domain.FormatExplainer {
		hosts = []domain.Host{input.Channel.Narrator(), input.Channel.Narrator()}
	}
	return json.Marshal(providers.Dialogue{Format: format, FormatReason: "The complete explanation needs supported context.", Turns: []domain.Turn{{HostID: hosts[0].ID, Kind: "fact", SourceIDs: []string{id}, Text: "A fictional test describes a supported limit."}, {HostID: hosts[1].ID, Kind: "commentary", Text: "Its implications remain uncertain."}}})
}
func TestFormatsV1FrameRetainsCompleteContractAndFormatMetadata(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	station := p.SnapshotChannel()
	policy := station.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatQuickTake}
	station.Curation = &policy
	var err error
	station, err = db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(station)
	importAll(t, db, source("complete-frame", "A fictional control has a measured limit"))
	target := approvedFixtureFrame(t, db, station, "formats-complete-frame", false, now)
	probe := &completeFormatProbe{}
	p.Text = probe
	prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(probe.input), "recent_formats") || !reflect.DeepEqual(probe.allowed, []string{domain.FormatDiscussion}) {
		t.Fatal("frame received story-only format context", string(probe.input), probe.allowed)
	}
	if prepared.Segment.FormatReason != "The complete explanation needs supported context." || !reflect.DeepEqual(prepared.Segment.FormatShortlist, probe.allowed) {
		t.Fatal("frame lost frozen format metadata", prepared.Segment.FormatShortlist, prepared.Segment.FormatReason)
	}
}
func TestFormatsV1CreatorExcludesQuickTakeAndRecentFormats(t *testing.T) {
	_, p := setup(t)
	station := p.SnapshotChannel()
	policy := station.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatQuickTake, domain.FormatExplainer}
	policy.NarratorHostID = station.Hosts[1].ID
	station.Curation = &policy
	probe := &completeFormatProbe{}
	p.Text = probe
	content, err := p.GenerateCreatorDocument(context.Background(), station, domain.StoryDocument{ID: "document", Revision: 1, Content: domain.StoryDocumentContent{Title: "A complete authored explanation", Markdown: "A fictional test describes a supported limit. Its implications remain uncertain."}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(probe.input), "recent_formats") || !reflect.DeepEqual(probe.allowed, []string{domain.FormatExplainer}) {
		t.Fatal("creator received story-only format context", string(probe.input), probe.allowed)
	}
	for _, turn := range content.Turns {
		if turn.HostID != station.Hosts[1].ID {
			t.Fatal("creator explainer lost narrator")
		}
	}
}
