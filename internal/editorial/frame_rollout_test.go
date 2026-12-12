package editorial_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
)

func TestFrameRolloutReusesPreviousFingerprintPublication(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	importAll(t, db, source("frame-rollout", "Fictional control evaluation changes a measured limit"))
	station := p.SnapshotChannel()
	target := approvedFixtureFrame(t, db, station, "frame-rollout", false, now.Add(-time.Hour))
	explanation := domain.FrameExplanation{Kind: domain.ExplanationFull, DeliveredPoints: append(append([]string{}, target.PromisedPoints...), target.OrientationPoints...)}
	// A real immutable variant with the same reporting policy, prepared before
	// this release changed its dialogue prompt/fingerprint and length plan.
	key := domain.FramePreparationKey(target, explanation, fmt.Sprint(station.SettingsVersion), domain.JSONHash(station.Hosts), "previous-release-dialogue-fingerprint")
	segment := domain.Segment{ID: domain.Hash("segment", key), CacheKey: key, ChannelID: station.ID, StoryID: target.Frame.ID, StoryVersion: target.Story.Version, DevelopmentVersion: target.Sequence, Origin: domain.OriginFrame, Title: target.Story.Title, Mode: "new", Format: domain.FormatDiscussion, Hosts: station.Hosts, Sources: target.Story.Sources, EvidenceFingerprint: target.EvidenceHash, Review: "model-reviewed", WritingEvidenceVersion: editorial.WritingPolicyVersion, CreatedAt: now.Add(-time.Minute), Turns: []domain.Turn{
		{HostID: station.Hosts[0].ID, Kind: "fact", Text: "A fictional evaluation changes a measured limit.", SourceIDs: []string{target.Story.Sources[0].ID}},
		{HostID: station.Hosts[1].ID, Kind: "commentary", Text: "The implications remain uncertain."},
	}}
	coverage := target.StationCoverage()
	coverage.SegmentID, coverage.PublicationID, coverage.AssociatedAt = segment.ID, domain.AutomaticPublicationID(station.ID, segment.ID), segment.CreatedAt
	show := domain.Show{ID: "previous-frame-show", ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: segment.CreatedAt, Items: []domain.ShowItem{{StoryID: segment.StoryID, SegmentID: segment.ID, Title: segment.Title, Coverage: &coverage}}}
	variant := domain.FrameVariant{ID: domain.Hash("frame-variant-v1", key), PreparationID: key, TargetID: target.ID(), Explanation: explanation, SegmentID: segment.ID, SettingsVersion: station.SettingsVersion}
	if err := db.SaveFrameVariant(ctx, variant, show, []domain.Segment{segment}, station.SettingsVersion, "alice", false); err != nil {
		t.Fatal(err)
	}
	writer := &storylineWriter{}
	p.Text = writer
	pool, err := p.ListeningPool(ctx, "bob", false, now)
	if err != nil || len(pool) != 1 || !pool[0].ScriptReady || pool[0].SegmentID != segment.ID || pool[0].PreparationID != key {
		t.Fatalf("previous-fingerprint frame lost readiness during rollout: %+v, %v", pool, err)
	}
	prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "bob", false)
	if err != nil || prepared.Segment.ID != segment.ID || prepared.Candidate.PreparationID != key || writer.calls != 0 {
		t.Fatalf("rollout repurchased prepared frame: segment=%s calls=%d error=%v", prepared.Segment.ID, writer.calls, err)
	}
	saved, err := db.Segment(ctx, segment.ID)
	if err != nil || domain.JSONHash(saved) != domain.JSONHash(segment) || prepared.Segment.Length != nil {
		t.Fatal("reuse rewrote the immutable pre-rollout script or its length", err)
	}
	savedShow, err := db.Show(ctx, show.ID)
	if err != nil || domain.JSONHash(savedShow) != domain.JSONHash(show) {
		t.Fatal("reuse rewrote the immutable pre-rollout publication", err)
	}
}
