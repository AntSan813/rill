package api

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type developerGroupedPreparationWriter struct {
	*developerPreparationWriter
}

func (p developerGroupedPreparationWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task == "dialogue" {
		raw, err := json.Marshal(request.Input)
		if err != nil {
			return nil, err
		}
		var input struct {
			Channel domain.Channel     `json:"channel"`
			Target  domain.FrameTarget `json:"target"`
		}
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		request.Input = providers.Brief{Channel: input.Channel, Story: input.Target.Story}
	}
	return p.developerPreparationWriter.GenerateJSON(ctx, request)
}

func TestDeveloperPreparationPinsUnheardGroupedVariantForSharedListener(t *testing.T) {
	synctest.Test(t, developerPreparationPinsUnheardGroupedVariantForSharedListener)
}

func developerPreparationPinsUnheardGroupedVariantForSharedListener(t *testing.T) {
	ctx := context.Background()
	s, writer, speech := developerPreparationFixture(t)
	s.Producer.JudgeTextProvider = nil // Stored frame approval is already authoritative.
	s.Producer.Text = developerGroupedPreparationWriter{writer}
	channel := s.Producer.SnapshotChannel()
	channel.OwnerID = "station-owner"
	channel.Labels = []string{"Models"}
	channel, err := s.Store.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	s.Producer.SetChannel(channel)
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")

	approve := func(material bool) domain.FrameTarget {
		t.Helper()
		stories, err := s.Store.Stories(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var event domain.Story
		for _, story := range stories {
			if story.Title == "Atlas AI model weights released" && domain.SharedReporting(story) {
				event = story
			}
		}
		if event.ID == "" {
			t.Fatal("missing grouped-story fixture report")
		}
		member := domain.FrameMember{StoryID: event.ID, Development: event.Development(), EvidenceRevision: event.Version, AcquisitionScope: event.AcquisitionScope, Relationship: "The same fictional model evaluation"}
		for _, report := range event.Sources {
			member.ReportIDs = append(member.ReportIDs, report.ID)
		}
		target := domain.FrameTarget{
			Frame:             domain.StoryFrame{ID: "developer-group", StationID: channel.ID, AcquisitionScope: event.AcquisitionScope, Question: "What does the fictional model evaluation establish?", Members: []domain.FrameMember{member}},
			Story:             event,
			PromisedPoints:    []string{"current fictional evaluation result"},
			OrientationPoints: []string{"the original fictional evaluation question"},
			EvidenceHash:      domain.JSONHash(event.Sources),
		}
		target, err = s.Store.ApproveFrameTarget(ctx, target, material, channel.SettingsVersion, channel.OwnerID, false, developerPreparationAt)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	baseline := approve(false)
	prepared, err := s.Producer.PrepareListening(ctx, baseline.Coverage.ID(), channel.OwnerID, false)
	if err != nil || prepared.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatal("fixture did not publish an original full explanation", prepared.Candidate, err)
	}
	_, err = s.Store.CompletePublication(ctx, channel.OwnerID, channel.OwnerID, false, domain.ExactCompletion{
		CompletionID: "owner-group-baseline", StationID: channel.ID, PublicationID: prepared.Candidate.PublicationID, SegmentID: prepared.Segment.ID, Coverage: baseline.Coverage,
	}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	// Every current regular knows the baseline, but background preparation
	// must retain the shared full variant for a listener without that history.
	_, err = s.Store.CompletePublication(ctx, "fixture-listener", "fixture-listener", false, domain.ExactCompletion{CompletionID: "regular-group-baseline", StationID: channel.ID, PublicationID: prepared.Candidate.PublicationID, SegmentID: prepared.Segment.ID, Coverage: baseline.Coverage}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Store.Import(ctx, []domain.Article{{URL: "https://fixture.example/model", Publisher: "Fixture", Title: "Atlas AI model weights released", Excerpt: "A new fictional evaluation establishes a different measured result.", PublishedAt: developerPreparationAt.Add(-time.Minute)}}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	target := approve(true)
	if target.Sequence != 2 {
		t.Fatal("fixture needs a meaningful second grouped development", target.Sequence)
	}
	owner, err := s.resolveListeningSelection(ctx, s.Producer, channel.OwnerID, channel.OwnerID, false, editorial.ListeningOptions{})
	if err != nil || owner.Selected == nil || owner.Selected.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatal("owner history did not select a follow-up", owner.Selected, err)
	}
	unheardCtx := editorial.WithListeningHistory(ctx, "unheard-listener")
	unheard, err := s.resolveListeningSelection(unheardCtx, s.Producer, "unheard-listener", "unheard-listener", false, editorial.ListeningOptions{})
	if err != nil || unheard.Selected == nil || unheard.Selected.ExplanationKind != domain.ExplanationFull || unheard.Selected.PreparationID == owner.Selected.PreparationID {
		t.Fatal("unheard listener needs its distinct full variant", unheard.Selected, err)
	}
	writer.started = make(chan struct{})
	release := make(chan struct{})
	writer.release = release
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(finish)
	backgroundDone := make(chan struct{})
	go func() { s.prepareDeveloperStories(ctx); close(backgroundDone) }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("background grouped writing did not start")
	}
	identity := s.stationRecordingIdentity(unheardCtx, channel, s.Producer, *unheard.Selected)
	s.developerPreparationMu.Lock()
	backgroundIdentity := s.developerPreparationIdentity
	s.developerPreparationMu.Unlock()
	if backgroundIdentity != identity {
		t.Fatal("background work does not match the unheard listener's shared identity")
	}
	type joinedResult struct {
		recording audio.StationRecording
		joined    bool
		err       error
	}
	listenerDone := make(chan joinedResult, 1)
	go func() {
		recording, joined, err := s.Audio.JoinStationRecording(unheardCtx, identity)
		listenerDone <- joinedResult{recording, joined, err}
	}()
	synctest.Wait()
	finish()
	result := <-listenerDone
	<-backgroundDone
	if result.err != nil || !result.joined || result.recording.RecordingError != nil {
		t.Fatal("unheard listener did not receive shared grouped preparation", result.joined, result.err, result.recording.RecordingError)
	}
	variant, err := s.Store.FrameVariantForSegment(ctx, result.recording.Segment.ID)
	if err != nil || variant.TargetID != target.ID() || variant.Explanation.Kind != domain.ExplanationFull || variant.PreparationID != unheard.Selected.PreparationID {
		t.Fatal("shared unheard identity returned the owner's follow-up instead of the selected full explanation", variant, err)
	}
	cached, err := s.cachedStationRecording(unheardCtx, s.Producer, *unheard.Selected, "unheard-listener", false)
	if err != nil || cached.Segment.ID != result.recording.Segment.ID {
		t.Fatal("prepared full explanation cannot be read by the unheard listener", cached.Segment.ID, err)
	}
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 2 || writer.reviews.Load() != 2 || speech.calls.Load() != 1 {
		t.Fatal("grouped preparation duplicated work or skipped review/speech", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load())
	}
}
