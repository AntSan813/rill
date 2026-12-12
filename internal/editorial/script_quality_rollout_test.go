package editorial_test

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
)

func TestScriptPolicyRewritesOldAutomaticScriptOnceWithoutNewCoverage(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	importAll(t, db, source("old-policy", "A fictional research experiment is reported"))
	station, err := db.EnsureChannel(ctx, p.SnapshotChannel())
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(station)
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing fixture evidence", err)
	}
	story := stories[0]
	old := domain.Segment{ID: "legacy-reviewed-script", CacheKey: "legacy-reviewed-script", ChannelID: station.ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Mode: "new", Sources: story.Sources, Hosts: station.Hosts, CreatedAt: now, Writer: "fixture", Review: "model-reviewed", Turns: []domain.Turn{
		{HostID: station.Hosts[0].ID, Kind: "fact", Text: "The fictional experiment was reported.", SourceIDs: []string{story.Sources[0].ID}},
		{HostID: station.Hosts[1].ID, Kind: "commentary", Text: "Its practical implications remain uncertain."},
	}}
	show := domain.Show{ID: "legacy-script-policy-show", ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: now, Items: []domain.ShowItem{{StoryID: story.ID, SegmentID: old.ID}}}
	if err = db.Publish(ctx, show, []domain.Segment{old}); err != nil {
		t.Fatal(err)
	}
	writer := &generated{}
	p.Text = writer
	pool, err := p.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 || pool[0].ScriptReady || writer.calls != 0 {
		t.Fatal("old prompt policy was advertised ready or rewritten by a read", pool, err, writer.calls)
	}
	baseline := pool[0]
	prepared, err := p.PrepareListening(ctx, baseline.CoverageID, "listener", false)
	if err != nil || prepared.Segment.ID == old.ID || prepared.Segment.WritingEvidenceVersion == "" || writer.calls != 2 {
		t.Fatal("explicit preparation did not replace the old prompt policy once", prepared.Segment, err, writer.calls)
	}
	if prepared.Candidate.CoverageID != baseline.CoverageID || !prepared.Candidate.FirstEligibleAt.Equal(baseline.FirstEligibleAt) {
		t.Fatal("prompt migration manufactured development or freshness", baseline, prepared.Candidate)
	}
	oldAfter, err := db.Segment(ctx, old.ID)
	if err != nil || domain.JSONHash(oldAfter) != domain.JSONHash(old) {
		t.Fatal("prompt migration rewrote the historical transcript", err)
	}
	oldShow, err := db.Show(ctx, show.ID)
	if err != nil || domain.JSONHash(oldShow) != domain.JSONHash(show) {
		t.Fatal("prompt migration rewrote the historical show", err)
	}
	pool, err = p.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 || !pool[0].ScriptReady || pool[0].PublicationID != prepared.Candidate.PublicationID {
		t.Fatal("replacement script was not reusable", pool, err)
	}
	again, err := p.PrepareListening(ctx, baseline.CoverageID, "listener", false)
	if err != nil || again.Segment.ID != prepared.Segment.ID || writer.calls != 2 {
		t.Fatal("unchanged new-policy script was rewritten again", again.Segment.ID, err, writer.calls)
	}
	heard := editorial.SelectListening(station, pool, editorial.ListeningOptions{CompletedCoverageIDs: []string{baseline.CoverageID}}, now)
	if heard.Selected != nil {
		t.Fatal("prompt migration replayed already-heard coverage", heard.Selected)
	}
}
