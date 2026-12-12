package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

func requestActor(r *http.Request) string {
	if auth.IsOperator(r.Context()) {
		// Synthetic audit identity must never inherit a legacy listener's evidence scope.
		return ""
	}
	if principal, ok := auth.FromContext(r.Context()); ok {
		return principal.ListenerID
	}
	actor := r.Header.Get("X-FinalFM-Listener")
	// Native audio elements use the same trusted-local convention as listenerActor.
	transitionAudio := strings.HasPrefix(r.URL.Path, "/v1/channels/") && strings.Contains(r.URL.Path, "/transitions/")
	if actor == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasSuffix(r.URL.Path, "/audio") && (strings.HasPrefix(r.URL.Path, "/v1/segments/") || strings.HasPrefix(r.URL.Path, "/v1/shows/") || strings.HasPrefix(r.URL.Path, "/v1/voice-auditions/") || transitionAudio) {
		actor = r.URL.Query().Get("listener")
	}
	return actor
}

// canReadStationSegment is shared by transcript, story, show and media access.
// A legacy immutable show association grants only the live station audience;
// a creator publication additionally pins its own audience and withdrawal.
func (s *Server) canReadStationSegment(ctx context.Context, stationID, segmentID, actor string, admin bool) (bool, error) {
	channel, err := s.Store.Channel(ctx, stationID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !s.channelVisible(channel, actor) {
		return false, nil
	}
	value, err := s.Store.PublicationForSegment(ctx, stationID, segmentID)
	if err == nil {
		return domain.CanReadPublication(channel, value, actor, admin), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	segment, _, err := s.Store.PublishedStationSegment(ctx, stationID, segmentID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A creator transcript missing its explicit publication mapping fails closed.
	if segment.PublicationID != "" {
		return false, nil
	}
	variant, err := s.Store.FrameVariantForSegment(ctx, segment.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	if err == nil && variant.Explanation.Kind == domain.ExplanationFollowUp {
		heard, err := s.Store.HeardCoverage(ctx, editorial.ListeningHistoryID(ctx, actor), stationID)
		if err != nil {
			return false, err
		}
		for _, baseline := range variant.Explanation.Baselines {
			if heard[baseline.Coverage.ID()] {
				return true, nil
			}
		}
		return false, nil
	}
	return true, nil
}

func (s *Server) requireStationSegment(w http.ResponseWriter, r *http.Request, stationID, segmentID string) bool {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return false
	}
	actor = requestActor(r)
	allowed, err := s.canReadStationSegment(r.Context(), stationID, segmentID, actor, localAdmin(r))
	if err != nil {
		s.fail(w, err)
		return false
	}
	if !allowed {
		apiError(w, 404, "not_found", "This publication is unavailable to your account.")
		return false
	}
	return true
}

func (s *Server) requireShow(w http.ResponseWriter, r *http.Request, show domain.Show) bool {
	if _, ok := s.requestChannel(w, r, show.ChannelID, false); !ok {
		return false
	}
	for _, item := range show.Items {
		if !s.requireStationSegment(w, r, show.ChannelID, item.SegmentID) {
			return false
		}
	}
	return true
}

func (s *Server) publicationSnapshot(ctx context.Context, segment domain.Segment) (domain.Story, error) {
	if segment.PublicationID != "" {
		value, err := s.Store.Publication(ctx, segment.ChannelID, segment.PublicationID)
		return value.StorySnapshot, err
	}
	return store.SegmentStorySnapshot(segment), nil
}
