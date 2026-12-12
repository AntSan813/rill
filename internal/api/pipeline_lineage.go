package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) lineageAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	if !localAdmin(r) && !auth.IsOperator(r.Context()) {
		apiError(w, 403, "admin_required", "Only an administrator can inspect the pipeline.")
		return false
	}
	return true
}
func (s *Server) pipelineLineage(w http.ResponseWriter, r *http.Request) {
	if !s.lineageAdmin(w, r) {
		return
	}
	if _, ok := s.listenerActor(w, r); !ok {
		return
	}
	query := r.URL.Query()
	to := s.now()
	var err error
	if raw := query.Get("to"); raw != "" {
		to, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			apiError(w, 400, "invalid_range", "Use valid dates for the map.")
			return
		}
	}
	from := to.Add(-24 * time.Hour)
	if raw := query.Get("from"); raw != "" {
		from, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			apiError(w, 400, "invalid_range", "Use valid dates for the map.")
			return
		}
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		apiError(w, 400, "invalid_range", "Choose a date range of up to one year.")
		return
	}
	status := query.Get("status")
	if status != "" && status != "aired" && status != "waiting" && status != "ignored" {
		apiError(w, 400, "invalid_status", "Choose aired, waiting or ignored.")
		return
	}
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > 10000000 {
			apiError(w, 400, "invalid_offset", "Use a valid map page.")
			return
		}
	}
	filter := store.LineageFilter{From: from.UTC(), To: to.UTC(), StationID: query.Get("station_id"), SourceID: query.Get("source_id"), Status: status, Offset: offset}
	if filter.StationID != "" {
		producer, ok := s.requestChannel(w, r, filter.StationID, false)
		if !ok {
			return
		}
		preview, e := producer.Preview(r.Context())
		if e != nil {
			s.fail(w, e)
			return
		}
		filter.Judgments = map[string]store.LineageJudgeState{}
		for _, item := range preview.Judgments {
			filter.Judgments[item.StoryID] = store.LineageJudgeState{Excluded: item.Excluded, Reason: item.Judgment.Reason}
		}
	}
	value, err := s.Store.PipelineLineage(r.Context(), filter, requestActor(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}
func (s *Server) pipelineNode(w http.ResponseWriter, r *http.Request) {
	if !s.lineageAdmin(w, r) {
		return
	}
	if _, ok := s.listenerActor(w, r); !ok {
		return
	}
	value, err := s.Store.PipelineNode(r.Context(), r.PathValue("kind"), r.PathValue("id"), requestActor(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	if value.Segment != nil {
		recordings := []audio.Asset{}
		if s.Audio != nil {
			asset, e := s.Audio.SegmentAssetContext(r.Context(), value.Segment.Script, s.segmentCast(value.Segment.Script), "")
			if e == nil {
				recordings = append(recordings, asset)
			} else if !errors.Is(e, audio.ErrNotReady) {
				s.fail(w, e)
				return
			}
		}
		writeJSON(w, 200, struct {
			store.LineageDetail
			Segment any `json:"segment"`
		}{value, struct {
			*store.LineageSegmentDetail
			Recordings []audio.Asset `json:"recordings"`
		}{value.Segment, recordings}})
		return
	}
	writeJSON(w, 200, value)
}
