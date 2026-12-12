package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

func TestCreatorAutomaticToManualStyleKeepsHeardCoverageAndTreatmentIndependence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "creator-coverage.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "automatic-to-manual", "alice", "community"
	channel, err = db.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/creator-coverage", "A fictional exact reporting publication")}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	story := stories[0]
	// The fixture represents a shared story with many earlier global updates
	// that this station never published. Its first station lineage is still 1.
	story.DevelopmentVersion = 87
	raw, err := json.Marshal(story)
	if err != nil {
		t.Fatal(err)
	}
	fixtureDB, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fixtureDB.ExecContext(ctx, "UPDATE stories SET data=? WHERE id=?", raw, story.ID); err != nil {
		t.Fatal(err)
	}
	if err := fixtureDB.Close(); err != nil {
		t.Fatal(err)
	}
	segment := domain.Segment{ID: "original-automatic-script", CacheKey: "original-automatic-cache", StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: 87, Title: story.Title, Sources: story.Sources, Turns: creatorContent().Turns, Hosts: channel.Hosts, Review: "source-excerpt-preview", CreatedAt: now.Add(-time.Minute)}
	coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
	show := domain.Show{ID: "automatic-original-show", ChannelID: channel.ID, CreatedAt: segment.CreatedAt, Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, StoryID: story.ID, Coverage: &coverage}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	mapping, err := db.StationCoverage(ctx, channel.ID, segment.ID)
	if err != nil || mapping.Coverage.Development != 1 || mapping.GlobalDevelopment != 87 {
		t.Fatal("incorrect automatic fixture mapping", mapping, err)
	}
	completion := domain.ExactCompletion{CompletionID: "heard-original", StationID: channel.ID, PublicationID: mapping.PublicationID, SegmentID: segment.ID, Coverage: mapping.Coverage}
	if _, err := db.CompletePublication(ctx, "bob", "bob", false, completion, now); err != nil {
		t.Fatal(err)
	}
	channel.PublicationMode = domain.PublicationManual
	channel, err = db.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	copyDraft := func(id, target string) domain.CreatorDraft {
		t.Helper()
		draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: id, StationID: target, FromSegmentID: segment.ID}, "alice", false, now)
		if err != nil || draft.SourceCoverage == nil || draft.SourceCoverage.Coverage != mapping.Coverage || draft.StorySnapshot.Development() != 87 {
			t.Fatal("source coverage or exact factual provenance was not pinned", draft, err)
		}
		return draft
	}
	publish := func(draft domain.CreatorDraft, station domain.Channel, kind string) store.CreatorPublishResult {
		t.Helper()
		result, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "alice-on-air", false, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: draft.ID + "-publish", ChangeKind: kind}, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := publish(copyDraft("style-bridge", channel.ID), channel, "style")
	if first.Publication.Coverage() != mapping.Coverage || first.Publication.Development != 87 || first.Segment.Development() != 87 || first.Publication.CoverageDevelopment != 1 || !first.Publication.FirstEligibleAt.Equal(mapping.FirstEligibleAt) || first.Publication.PredecessorID != mapping.PublicationID {
		t.Fatal("style bridge republished heard global development", first)
	}
	selectFor := func(station domain.Channel) editorial.ListeningSelection {
		t.Helper()
		producer := editorial.Producer{Store: db, Channel: station}
		pool, err := producer.ListeningPool(ctx, "bob", false, now.Add(2*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		heard, err := db.HeardCoverage(ctx, "bob", station.ID)
		if err != nil {
			t.Fatal(err)
		}
		return editorial.SelectListening(station, pool, editorial.ListeningOptions{Heard: heard}, now.Add(2*time.Minute))
	}
	if selection := selectFor(channel); selection.State != "caught_up" || selection.Selected != nil {
		t.Fatal("same-station style repeated heard coverage", selection)
	}
	treatment := publish(copyDraft("distinct-treatment", channel.ID), channel, "treatment")
	if treatment.Publication.Coverage().Development != 1 || treatment.Publication.TreatmentEpoch != 1 || !treatment.Publication.FirstEligibleAt.Equal(mapping.FirstEligibleAt) {
		t.Fatal("explicit treatment changed factual development or age", treatment)
	}
	if selection := selectFor(channel); selection.Selected == nil || selection.Selected.PublicationID != treatment.Publication.ID {
		t.Fatal("distinct authored treatment did not become available", selection)
	}
	// An old source copy is a style of the current treatment, rather than a
	// rollback to the automatic source's older treatment epoch.
	style := publish(copyDraft("old-source-style", channel.ID), channel, "style")
	if style.Publication.Coverage() != treatment.Publication.Coverage() || style.Publication.PredecessorID != treatment.Publication.ID {
		t.Fatal("old source copy rolled the current treatment backwards", style)
	}
	other := domain.DefaultChannel()
	other.ID, other.OwnerID, other.Visibility, other.PublicationMode = "independent-manual", "alice", "community", domain.PublicationManual
	other, err = db.CreateChannel(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	independent := publish(copyDraft("cross-station-copy", other.ID), other, "style")
	if independent.Publication.CoverageDevelopment != 0 || independent.Publication.Coverage().StationID != other.ID || independent.Publication.Coverage().Development != 87 || independent.Publication.PredecessorID != "" {
		t.Fatal("cross-station copy inherited another station's lineage", independent)
	}
	if selection := selectFor(other); selection.Selected == nil || selection.Selected.PublicationID != independent.Publication.ID {
		t.Fatal("hearing the source station suppressed another station", selection)
	}
	facts, err := db.CompletionFacts(ctx, "bob")
	if err != nil || len(facts) != 1 || facts[0].SegmentID != segment.ID || facts[0].PublicationID != mapping.PublicationID || facts[0].Coverage != mapping.Coverage {
		t.Fatal("publication rewrote exact old completion evidence", facts, err)
	}
	latest, err := db.LatestShow(ctx, channel.ID)
	if err != nil || latest.ID != show.ID {
		t.Fatal("manual publication replaced existing playout", latest, err)
	}
}
