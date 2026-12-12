package api

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

// A rollout can replace a script before its speech is available. Search only
// real station publications of this exact coverage; a newer development or a
// revoked source/context must never inherit an old recording's readiness.
func (s *Server) cachedPolicyFallback(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate, actor string, admin bool) (audio.StationRecording, error) {
	var result audio.StationRecording
	if s.Audio == nil || s.Audio.SpeechProvider(ctx) == nil || producer.SnapshotChannel().ManualPublication() {
		return result, audio.ErrNotReady
	}
	segments, err := s.Store.StorySegments(ctx, candidate.StoryID)
	if err != nil {
		return result, err
	}
	channel := producer.SnapshotChannel()
	// An older in-flight operation can finish after its replacement. Prefer
	// formats-v1, then reusable v2 audio, even when an older-policy show is
	// published last. Other policies remain available for rollout replacement.
	policyOrder := editorial.CurrentScriptPolicies()
	slices.SortStableFunc(segments, func(a, b domain.Segment) int {
		current := func(segment domain.Segment) int {
			for rank, version := range policyOrder {
				if segment.WritingEvidenceVersion == version {
					return rank
				}
			}
			return len(policyOrder)
		}
		return current(a) - current(b)
	})
	for _, segment := range segments {
		coverage, err := s.Store.StationCoverage(ctx, channel.ID, segment.ID)
		if errors.Is(err, store.ErrNotFound) || err == nil && coverage.CoverageID != candidate.CoverageID {
			continue
		}
		if err != nil {
			return result, err
		}
		usable, err := producer.ListeningFallbackUsable(ctx, candidate.Story, segment)
		if err != nil {
			return result, err
		}
		if !usable {
			continue
		}
		allowed, err := s.canReadStationSegment(ctx, channel.ID, segment.ID, actor, admin)
		if err != nil {
			return result, err
		}
		if !allowed {
			continue
		}
		asset, err := s.Audio.SegmentAssetContext(ctx, segment, s.segmentCast(segment), "")
		if errors.Is(err, audio.ErrNotReady) {
			continue
		}
		if err != nil {
			return result, err
		}
		show, err := s.Store.Show(ctx, domain.Hash("listening-show-v1", channel.ID, coverage.PublicationID))
		if errors.Is(err, store.ErrNotFound) {
			// Legacy queues may predate exact finite manifests. This projection
			// stays read-only; the explicit prepare POST saves it before delivery.
			show = domain.Show{ID: domain.Hash("listening-show-v1", channel.ID, coverage.PublicationID), ChannelID: channel.ID, Hosts: segment.Hosts, CreatedAt: coverage.AssociatedAt, Writer: segment.Writer, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: segment.StoryID, Title: segment.Title, Mode: candidate.Mode, Coverage: &coverage, Selection: &candidate.Selection}}}
		} else if err != nil {
			return result, err
		}
		return audio.StationRecording{Show: show, Segment: segment, Story: store.SegmentStorySnapshot(segment), Asset: asset}, nil
	}
	return result, audio.ErrNotReady
}

// Explicit Play serves the retained audio immediately. Funded replacement
// work uses the durable outbox so rejected work retains a terminal receipt.
func (s *Server) preparePolicyFallback(w http.ResponseWriter, r *http.Request, producer *editorial.Producer, candidate editorial.ListeningCandidate, blocked bool) {
	ctx := editorial.WithListeningHistory(r.Context(), r.PathValue("id"))
	recorded, err := s.cachedPolicyFallback(ctx, producer, candidate, requestActor(r), localAdmin(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	channel := producer.SnapshotChannel()
	if _, err := s.Store.Show(ctx, recorded.Show.ID); errors.Is(err, store.ErrNotFound) {
		if err := s.Store.PublishPrepared(ctx, recorded.Show, nil, channel.SettingsVersion, requestActor(r), localAdmin(r)); err != nil {
			s.fail(w, err)
			return
		}
	} else if err != nil {
		s.fail(w, err)
		return
	}
	prepared, err := editorial.ListeningPreparedFromSnapshot(recorded.Show, recorded.Segment, recorded.Story)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, channel.ID, false) || !s.requireStationSegment(w, r, channel.ID, recorded.Segment.ID) {
		return
	}
	if !blocked && candidate.PreparationNeeded && s.durableWorkflowsEnabled() {
		_, err = s.startStationWorkflow(ctx, producer, candidate, requestActor(r), localAdmin(r))
		if err != nil && s.Logger != nil {
			s.Logger.Debug("script policy replacement deferred", "station_id", channel.ID)
		}
	}
	s.writePreparedListening(w, r, prepared, recorded.Asset, nil)
}
