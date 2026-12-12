package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) stationRecordingIdentity(ctx context.Context, channel domain.Channel, producer *editorial.Producer, candidate editorial.ListeningCandidate) string {
	speech := providers.Info{Name: "none", Mode: "unavailable"}
	if provider := s.Audio.SpeechProvider(ctx); provider != nil {
		speech = provider.Info()
	}
	identity := domain.Hash("station-preparation-v1", channel.ID, candidate.CoverageID, domain.JSONHash(channel), producer.TextProviderFor(ctx, domain.RoleWriter).Info().Fingerprint(), speech.Fingerprint(), editorial.WritingPolicyVersion)
	for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer, domain.RoleGrouping} {
		identity = domain.Hash(identity, producer.RoleFingerprint(ctx, role))
	}
	if candidate.PreparationID != "" {
		identity = domain.Hash(identity, "frame-variant-v1", candidate.PreparationID)
	}
	if cap := producer.LengthFingerprint(ctx); cap != "" {
		identity = domain.Hash(identity, cap)
	}
	return identity
}

// cachedStationPublication uses current eligibility before reusing an exact
// reviewed manifest. Recording retries must not wait for another story's writer.
func (s *Server) cachedStationPublication(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate, actor string, admin bool) (audio.StationRecording, error) {
	var result audio.StationRecording
	heard, err := s.Store.HeardCoverage(ctx, editorial.ListeningHistoryID(ctx, actor), producer.SnapshotChannel().ID)
	if err != nil {
		return result, err
	}
	pool, err := producer.ListeningPoolWithHistory(ctx, actor, admin, s.now(), heard)
	if err != nil {
		return result, err
	}
	var current *editorial.ListeningCandidate
	for i := range pool {
		if pool[i].CoverageID == candidate.CoverageID && pool[i].PreparationID == candidate.PreparationID && pool[i].ScriptReady {
			current = &pool[i]
			break
		}
	}
	if current == nil {
		return result, audio.ErrNotReady
	}
	segment, err := s.Store.Segment(ctx, current.SegmentID)
	if err != nil {
		return result, err
	}
	coverage, err := s.Store.StationCoverage(ctx, candidate.Coverage.StationID, segment.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (coverage.CoverageID != candidate.CoverageID || coverage.PublicationID != current.PublicationID) {
		return result, audio.ErrNotReady
	}
	if err != nil {
		return result, err
	}
	show, err := s.Store.Show(ctx, domain.Hash("listening-show-v1", coverage.StationID, coverage.PublicationID))
	if errors.Is(err, store.ErrNotFound) {
		return result, audio.ErrNotReady
	}
	if err != nil {
		return result, err
	}
	return audio.StationRecording{Show: show, Segment: segment, Story: store.SegmentStorySnapshot(segment)}, nil
}

// Completed cache reads stay outside the producer mutex and jobsMu.
func (s *Server) cachedStationRecording(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate, actor string, admin bool) (audio.StationRecording, error) {
	result, err := s.cachedStationPublication(ctx, producer, candidate, actor, admin)
	if err != nil {
		return result, err
	}
	result.Asset, err = s.Audio.SegmentAssetContext(ctx, result.Segment, s.segmentCast(result.Segment), "")
	return result, err
}

// prepareMissingStationRecording owns only the exact preparation requested by
// this listener. The existing recording manager retains it through review and
// speech, while each HTTP request waits and checks response access separately.
func (s *Server) prepareMissingStationRecording(ctx context.Context, r *http.Request, producer *editorial.Producer, candidate editorial.ListeningCandidate) (audio.StationRecording, error) {
	actor, admin := requestActor(r), localAdmin(r)
	ctx = editorial.WithListeningHistory(ctx, r.PathValue("id"))
	return s.prepareStationRecording(ctx, producer, candidate, actor, admin, func(jobCtx context.Context) error {
		if s.Auth != nil {
			_, err := s.Auth.Resolve(r.WithContext(jobCtx))
			return err
		}
		return nil
	})
}

// Both explicit listening and optional preparation share one immutable result,
// admission scope, recording identity and cache. The caller supplies its live
// authorization check rather than manufacturing an administrator request.
func (s *Server) prepareStationRecording(ctx context.Context, producer *editorial.Producer, candidate editorial.ListeningCandidate, actor string, admin bool, recheck func(context.Context) error) (audio.StationRecording, error) {
	var err error
	ctx, err = producer.PinDeveloperSettings(ctx)
	if err != nil {
		return audio.StationRecording{}, err
	}
	channel := producer.SnapshotChannel()
	if s.durableWorkflowsEnabled() {
		if cached, err := s.cachedStationRecording(ctx, producer, candidate, actor, admin); err == nil {
			return cached, nil
		} else if !errors.Is(err, audio.ErrNotReady) {
			return audio.StationRecording{}, err
		}
		if err := recheck(ctx); err != nil {
			return audio.StationRecording{}, err
		}
		operation, err := s.startStationWorkflow(ctx, producer, candidate, actor, admin)
		if err != nil {
			return audio.StationRecording{}, err
		}
		if operation.Status == "ready" {
			return s.workflowRecording(ctx, operation)
		}
		if domain.WorkflowStatusClosed(operation.Status) {
			return audio.StationRecording{}, workflowFailure(operation.Code)
		}
		return audio.StationRecording{}, audio.ErrNotReady
	}
	identity := s.stationRecordingIdentity(ctx, channel, producer, candidate)
	ctx = usage.WithScope(ctx, channel.ID, candidate.StoryID, "")
	return s.Audio.PrepareStationRecording(ctx, identity, func(cacheCtx context.Context) (audio.StationRecording, error) {
		return s.cachedStationRecording(cacheCtx, producer, candidate, actor, admin)
	}, func(jobCtx context.Context) (audio.StationRecording, error) {
		if err := recheck(jobCtx); err != nil {
			return audio.StationRecording{}, err
		}
		prepared, err := producer.PrepareListeningAtVersion(jobCtx, candidate.CoverageID, actor, admin, channel.SettingsVersion, func(started context.Context) error { return s.recordReadinessPreparation(started, identity) })
		if err != nil {
			return audio.StationRecording{}, err
		}
		result := audio.StationRecording{Show: prepared.Show, Segment: prepared.Segment, Story: prepared.Candidate.Story, RecordingError: providers.ErrUnavailable}
		// Recheck the originating request and live publication audience before
		// starting speech. A departed connection itself does not revoke access.
		if err := recheck(jobCtx); err != nil {
			result.RecordingError = err
			return result, nil
		}
		allowed, err := s.canReadStationSegment(jobCtx, channel.ID, prepared.Segment.ID, actor, admin)
		if err != nil || !allowed {
			if err == nil {
				err = store.ErrNotFound
			}
			result.RecordingError = err
			return result, nil
		}
		if s.Audio.SpeechProvider(jobCtx) != nil {
			result.Asset, result.RecordingError = s.Audio.RenderSegment(usage.WithScope(jobCtx, channel.ID, prepared.Segment.StoryID, ""), prepared.Segment, s.segmentCast(prepared.Segment))
		}
		return result, nil
	})
}
