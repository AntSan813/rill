package api

import (
	"context"
	"errors"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) validChannel(w http.ResponseWriter, r *http.Request) bool {
	_, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	return ok
}
func (s *Server) produce(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	var body struct {
		Count           *int     `json:"count"`
		ExcludeStoryIDs []string `json:"exclude_story_ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	count := 0
	if body.Count != nil {
		count = *body.Count
	}
	if body.Count != nil && (count < 1 || count > 15) {
		apiError(w, 400, "invalid_count", "Choose 1-15 stories")
		return
	}
	if len(body.ExcludeStoryIDs) > 200 || len(domain.Unique(body.ExcludeStoryIDs)) != len(body.ExcludeStoryIDs) {
		apiError(w, 400, "invalid_queue", "Provide at most 200 unique story IDs for the listening cycle.")
		return
	}
	for _, id := range body.ExcludeStoryIDs {
		if len(id) > 128 {
			apiError(w, 400, "invalid_queue", "Invalid story ID.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	var show domain.Show
	var err error
	if producer.SnapshotChannel().ManualPublication() {
		show, err = producer.ProduceManual(ctx, count, body.ExcludeStoryIDs, requestActor(r), localAdmin(r))
	} else if len(body.ExcludeStoryIDs) > 0 {
		show, err = producer.Continue(ctx, count, body.ExcludeStoryIDs)
	} else if body.Count == nil {
		show, err = producer.ProduceConfigured(ctx)
	} else {
		show, err = producer.Produce(ctx, count)
	}
	if err != nil {
		if _, blocked := usage.Blocked(err); blocked {
			s.fail(w, err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			s.fail(w, err)
		} else if providers.IsTransient(err) {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(providers.RetryAfter(err).Seconds()))))
			apiError(w, 503, "producer_busy", "The hosts are temporarily delayed. Your current edition is still available; try again shortly.")
		} else {
			apiError(w, 422, "production_failed", "The station could not prepare this segment. Try again or report the request reference.")
		}
		return
	}
	if !s.recheckAccess(w, r, show.ChannelID, false) {
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	writeJSON(w, 200, show)
}
func (s *Server) latestShow(w http.ResponseWriter, r *http.Request) {
	if !s.validChannel(w, r) {
		return
	}
	value, err := s.Store.LatestShow(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.requireShow(w, r, value) {
		return
	}
	writeJSON(w, 200, value)
}
func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	value, err := s.Store.Show(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.requireShow(w, r, value) {
		return
	}
	writeJSON(w, 200, value)
}
func (s *Server) segment(w http.ResponseWriter, r *http.Request) {
	value, err := s.Store.Segment(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if value.ChannelID == "" {
		// Older immutable snapshots predate station identity. Add the known
		// original show station to this response without rewriting the snapshot
		// or substituting the currently configured station when history is absent.
		value.ChannelID, _ = s.Store.SegmentChannel(r.Context(), value.ID)
	}
	stationID, ok := s.segmentChannel(w, r, value)
	if !ok {
		return
	}
	if s.Auth != nil {
		value.ChannelID = stationID
	}
	writeJSON(w, 200, s.publishedSegment(value, r))
}
