package editorial_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type formatsHistoryProbe struct{ briefs []providers.Brief }

func (*formatsHistoryProbe) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}
func (p *formatsHistoryProbe) GenerateJSON(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	if r.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	b := r.Input.(providers.Brief)
	p.briefs = append(p.briefs, b)
	format := b.Channel.CurationSettings().AllowedFormats[0]
	turns := []domain.Turn{{HostID: b.Channel.Narrator().ID, Kind: "fact", SourceIDs: []string{b.Story.Sources[0].ID}, Text: "A fictional experiment reports one limited result."}, {HostID: b.Channel.Narrator().ID, Kind: "commentary", Text: "The implications remain uncertain."}}
	return json.Marshal(providers.Dialogue{Format: format, FormatReason: "  " + strings.Repeat("界", 400) + "\n ", Turns: turns})
}
func TestFormatsV1FreezesRecentFormatsAndSavesReasonAndShortlist(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	station := p.SnapshotChannel()
	policy := station.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatQuickTake, domain.FormatExplainer, domain.FormatDiscussion}
	policy.NarratorHostID = station.Hosts[1].ID
	station.Curation = &policy
	var err error
	station, err = db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(station)
	historyReport := source("format-history-old", "A fictional prior history trial")
	historyReport.PublishedAt = now.Add(-30 * 24 * time.Hour)
	importAll(t, db, historyReport)
	histories, err := db.Stories(ctx)
	if err != nil || len(histories) != 1 {
		t.Fatal("missing history story", err)
	}
	historyStory := histories[0]
	formats := []string{domain.FormatDiscussion, domain.FormatExplainer, domain.FormatCritique, domain.FormatQuickTake}
	for i, format := range formats {
		segment := domain.Segment{ID: domain.Hash("history", format), ChannelID: station.ID, StoryID: historyStory.ID, StoryVersion: historyStory.Version, CacheKey: domain.Hash("history", format), Mode: "new", Format: format, CreatedAt: now.Add(time.Duration(i-5) * time.Minute), Turns: []domain.Turn{}}
		show := domain.Show{ID: segment.ID, ChannelID: station.ID, CreatedAt: segment.CreatedAt, Items: []domain.ShowItem{{StoryID: segment.StoryID, SegmentID: segment.ID}}}
		if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
	}
	importAll(t, db, source("format-history-source", "A fictional experiment reports a limited result"))
	probe := &formatsHistoryProbe{}
	p.Text = probe
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(probe.briefs) != 1 || !reflect.DeepEqual(probe.briefs[0].RecentFormats, []string{domain.FormatQuickTake, domain.FormatCritique, domain.FormatExplainer}) {
		t.Fatal("recent formats missing, out of order or unbounded", probe.briefs)
	}
	segment, err := db.Segment(ctx, show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	if segment.Format != domain.FormatQuickTake || utf8.RuneCountInString(segment.FormatReason) != 300 || !reflect.DeepEqual(segment.FormatShortlist, []string{domain.FormatQuickTake}) {
		t.Fatal("immutable format metadata lost", segment.Format, segment.FormatReason, segment.FormatShortlist)
	}
	for _, turn := range segment.Turns {
		if turn.HostID != station.Hosts[1].ID {
			t.Fatal("configured narrator not published", segment.Turns)
		}
	}
}
