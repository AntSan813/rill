package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/usage"
)

func TestFormatsRolloutKeepsV2ScriptsAndPrefersCurrentCachedPolicies(t *testing.T) {
	for _, test := range []struct {
		name     string
		versions []string
		want     string
		prepare  bool
	}{
		{"retained_v2", []string{"reporting-input-v2"}, "reporting-input-v2", false},
		{"v2_before_late_legacy", []string{"reporting-input-v2", "reporting-input-v1"}, "reporting-input-v2", false},
		{"formats_before_v2", []string{"formats-v1", "reporting-input-v2", "reporting-input-v1"}, "formats-v1", false},
		{"legacy_still_needs_replacement", []string{"reporting-input-v1"}, "reporting-input-v1", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			s, h := setup(t, testSpeech{})
			f, _, _ := finitePreparationFixture(t, s, 20)
			f.finishReview()
			f.finishSpeech()
			importFinitePreparationReport(t, s)
			s.Workflows = &fixtureWorkflows{connected: true}
			channel := s.Producer.SnapshotChannel()
			stories, err := s.Store.Stories(ctx)
			if err != nil || len(stories) != 1 {
				t.Fatal("missing policy rollout story", err)
			}
			story := stories[0]
			var wanted domain.Segment
			for index, version := range test.versions {
				at := now.Add(time.Duration(index) * time.Second)
				segment := domain.Segment{ID: "policy-" + version, CacheKey: "policy-" + version, ChannelID: channel.ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Mode: "new", Format: domain.FormatDiscussion, Sources: story.Sources, Hosts: channel.Hosts, CreatedAt: at, Writer: "fixture", Review: "model-reviewed", WritingEvidenceVersion: version, Turns: []domain.Turn{
					{HostID: channel.Hosts[0].ID, Kind: "fact", Text: "The fictional report describes a research evaluation.", SourceIDs: []string{story.Sources[0].ID}},
					{HostID: channel.Hosts[1].ID, Kind: "commentary", Text: "The practical implications remain uncertain for " + version + "."},
				}}
				coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
				coverage.SegmentID, coverage.PublicationID, coverage.AssociatedAt = segment.ID, domain.AutomaticPublicationID(channel.ID, segment.ID), at
				show := domain.Show{ID: domain.Hash("listening-show-v1", channel.ID, coverage.PublicationID), ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: at, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: story.ID, Title: story.Title, Mode: "new", Coverage: &coverage}}}
				if err = s.Store.PublishPrepared(ctx, show, []domain.Segment{segment}, channel.SettingsVersion, "alice", false); err != nil {
					t.Fatal(err)
				}
				if _, err = s.Audio.RenderSegment(usage.WithScope(ctx, channel.ID, story.ID, "story_audio"), segment, segment.Hosts); err != nil {
					t.Fatal(err)
				}
				if version == test.want {
					wanted = segment
				}
			}
			path := "/v1/listeners/alice/stations/ai-tech"
			selection := readSelection(t, request(t, h, "POST", path+"/selection", editorial.ListeningOptions{}, 200).Body.Bytes())
			if selection.Selected == nil || selection.Selected.SegmentID != wanted.ID || !selection.Selected.AudioReady || selection.Selected.PreparationNeeded != test.prepare {
				t.Fatalf("wrong retained policy/readiness: %+v, want %s preparation=%t", selection.Selected, wanted.ID, test.prepare)
			}
			if !test.prepare {
				prepared := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]string{"expected_coverage_id": selection.Selected.CoverageID}, 200))
				if prepared.Segment.ID != wanted.ID {
					t.Fatal("explicit play replaced a retained current-policy script", prepared.Segment.ID)
				}
				pending, err := s.Store.ListPendingWorkflows(ctx, "station_preparation", 20)
				if err != nil || len(pending) != 0 || f.dialogue.Load() != 0 || f.review.Load() != 0 {
					t.Fatal("retained v2/formats script purchased replacement work", pending, err)
				}
			}
		})
	}
}
