package editorial_test

import (
	"context"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func TestCreatorPrivateOriginalCannotBecomeSharedNewsOrRelatedMemory(t *testing.T) {
	ctx := context.Background()
	db, automatic := setup(t)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "original-owner-station", "alice", "private"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel.SourceIDs, channel.TopicIDs = []string{}, []string{}
	channel, err := db.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	content := domain.CreatorContent{Title: "Atlas model research measures inference tradeoffs", Context: "PRIVATE-CREATOR-CONTEXT must never become shared memory.", Turns: []domain.Turn{
		{HostID: "mara", Kind: "commentary", Text: "My own view of these inference tradeoffs."},
		{HostID: "jules", Kind: "question", Text: "What should this station's audience consider?"},
	}}
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "private-original", StationID: channel.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishCreatorDraft(ctx, channel.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "private-publication", ChangeKind: "style"}, now); err != nil {
		t.Fatal(err)
	}
	report := source("public-report", "Atlas model research measures performance limits")
	report.Labels = []string{"Technology", "Research"}
	importAll(t, db, report)
	all, _ := db.Stories(ctx)
	var reported domain.Story
	for _, story := range all {
		if domain.SharedReporting(story) {
			reported = story
		}
	}
	if reported.ID == "" || reported.ID == draft.StoryID {
		t.Fatal("shared report was attached to private original", all)
	}
	query := providers.MemoryQuery{Story: domain.Story{ID: "query", Title: content.Title, Labels: []string{"Research"}}, At: now, Limit: 1}
	memories, err := (editorial.LocalMemory{Reader: db}).Recall(ctx, query)
	if err != nil || len(memories) != 1 || memories[0].StoryID != reported.ID || strings.Contains(memories[0].Summary, "PRIVATE-CREATOR") {
		t.Fatal("private title displaced legitimate memory", memories, err)
	}
	eligible, err := automatic.EligibleStories(ctx)
	if err != nil || len(eligible) != 1 || eligible[0].ID != reported.ID {
		t.Fatal("nil-source automatic station admitted original", eligible, err)
	}
	show, err := prepareTestShow(automatic, ctx, 1)
	if err != nil || show.Items[0].StoryID != reported.ID {
		t.Fatal("automatic show used original", show, err)
	}
	segment, _ := db.Segment(ctx, show.Items[0].SegmentID)
	for _, memory := range segment.Memories {
		if memory.StoryID == draft.StoryID {
			t.Fatal("automatic script received private context")
		}
	}
}

func TestManualCreatorInspectionAndAssemblyUseOnlyExplicitPublications(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = "manual-empty", "alice", "community"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station.SourceIDs, station.TopicIDs = []string{}, []string{}
	station, err := db.CreateChannel(ctx, station)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(station)
	p.Text = nil // Every manual operation must be independent of provider info/calls.
	p.Memory = nil
	importAll(t, db, source("global-report", "Atlas launches a model research program"))
	preview, err := p.Preview(ctx)
	if err != nil || preview.EligibleStories != 0 || len(preview.Items) != 0 {
		t.Fatal("empty original station inherited automatic news", preview, err)
	}
	if _, err := p.ProduceManual(ctx, 2, nil, "bob", false); err == nil {
		t.Fatal("empty manual station produced global news")
	}
	content := domain.CreatorContent{Title: "Original station explanation", Context: "Authored context", Turns: []domain.Turn{
		{HostID: "mara", Kind: "commentary", Text: "The owner wrote this station explanation."},
		{HostID: "jules", Kind: "question", Text: "Which idea should we examine first?"},
	}}
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "explicit-draft", StationID: station.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "explicit-pub", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = p.Preview(ctx)
	if err != nil || preview.EligibleStories != 1 || preview.Items[0].StoryID != pub.Publication.StoryID {
		t.Fatal("preview omitted explicit publication", preview, err)
	}
	show, err := p.ProduceManual(ctx, 2, nil, "bob", false)
	if err != nil || len(show.Items) != 1 || show.Items[0].SegmentID != pub.Segment.ID {
		t.Fatal("assembly rewrote/omitted publication", show, err)
	}
	if _, err := p.ProduceManual(ctx, 2, []string{pub.Segment.StoryID}, "bob", false); err == nil {
		t.Fatal("manual exhausted cycle silently replayed excluded story")
	}
}
