package store_test

import (
	"context"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"testing"
)

func TestCreatorStorylinePrivateDraftRetainsExactEvidenceAndPublication(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "group-station")
	station.SourceMode = domain.SourcesCatalog
	station.SourceIDs = nil
	station, err := db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	a := article("https://example.com/group-a", "Atlas publishes specified deployment safeguards")
	b := article("https://example.com/group-b", "Boreal researchers examine different failure modes")
	if _, err = db.Import(ctx, []domain.Article{a, b}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	ids := []string{}
	for _, story := range stories {
		ids = append(ids, story.ID)
	}
	if len(ids) != 2 {
		t.Fatal("independent event fixture did not retain identities")
	}
	if _, err = db.CreatorFrameDraft(ctx, station.ID, "other-owner-group", "Which safeguards differ?", ids, station.SettingsVersion, "bob", true, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("operator inspected another owner's grouping inputs: %v", err)
	}
	draft, err := db.CreatorFrameDraft(ctx, station.ID, "private-group", "Which safeguards differ?", ids, station.SettingsVersion, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Group == nil || len(draft.Group.Members) != 2 || len(draft.Evidence) != 2 || draft.Review != "creator-authored-unreviewed" {
		t.Fatal("private grouped provenance missing")
	}
	if pubs, _ := db.StationPublications(ctx, station.ID); len(pubs) != 0 {
		t.Fatal("saving explicit group published a segment")
	}
	if _, err = db.CreatorDraft(ctx, station.ID, draft.ID, "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another listener read private group")
	}
	content := creatorContent()
	content.Title = draft.Content.Title
	saved, err := db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, draft.Revision, content, now)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.PublishCreatorDraft(ctx, station.ID, saved.ID, "alice", "alice", false, store.CreatorPublishRequest{Revision: saved.Revision, SettingsVersion: station.SettingsVersion, RequestID: "publish-group", ChangeKind: "style", Audience: "private"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if first.Publication.Group == nil || len(first.Publication.Group.Members) != 2 || len(first.Publication.StorySnapshot.Sources) != 2 || len(first.Segment.Sources) != 2 {
		t.Fatal("publication lost frozen group evidence")
	}
	original := domain.JSONHash(first.Publication)
	content.Turns[0].Text = "Changed authored wording for the same question."
	saved, err = db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, saved.Revision, content, now)
	if err != nil {
		t.Fatal(err)
	}
	styled, err := db.PublishCreatorDraft(ctx, station.ID, saved.ID, "alice", "alice", false, store.CreatorPublishRequest{Revision: saved.Revision, SettingsVersion: station.SettingsVersion, RequestID: "style-group", ChangeKind: "style", Audience: "private"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if first.Publication.Coverage() != styled.Publication.Coverage() {
		t.Fatal("group style edit manufactured new coverage")
	}
	retained, err := db.Publication(ctx, station.ID, first.Publication.ID)
	if err != nil {
		t.Fatal(err)
	}
	retained.SupersededAt = first.Publication.SupersededAt
	if domain.JSONHash(retained) != original {
		t.Fatal("later authored group edit changed immutable historical publication")
	}
}
