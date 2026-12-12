package api

import (
	"github.com/AntSan813/rill/internal/domain"
	"net/http"
	"strings"
)

func (s *Server) stories(w http.ResponseWriter, r *http.Request) {
	if s.Auth != nil && !localAdmin(r) {
		s.publishedStories(w, r)
		return
	}
	if channelID := r.URL.Query().Get("channel_id"); channelID != "" {
		if channel, err := s.Store.Channel(r.Context(), channelID); err == nil && channel.ManualPublication() {
			s.publishedStories(w, r)
			return
		}
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	actor = requestActor(r)
	channelID := r.URL.Query().Get("channel_id")
	var values []domain.Story
	var err error
	if channelID != "" {
		producer, ok := s.requestChannel(w, r, channelID, false)
		if !ok {
			return
		}
		values, err = producer.EligibleStories(r.Context())
	} else {
		values, err = s.Store.Stories(r.Context())
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	label, q := r.URL.Query().Get("label"), strings.ToLower(r.URL.Query().Get("q"))
	var coverage map[string]domain.Segment
	if channelID != "" {
		coverage, err = s.Store.StoryCoverageForChannel(r.Context(), channelID)
	} else {
		coverage, err = s.Store.StoryCoverage(r.Context())
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	type libraryStory struct {
		domain.Story
		LatestSegmentID      string `json:"latest_segment_id,omitempty"`
		LatestSegmentVersion int    `json:"latest_segment_version,omitempty"`
	}
	result := []libraryStory{}
	for _, story := range values {
		if !domain.SharedReporting(story) {
			segments, err := s.publicationSegments(r.Context(), r, story.ID, channelID)
			if err != nil {
				s.fail(w, err)
				return
			}
			if len(segments) == 0 {
				continue
			}
			story, err = s.publicationSnapshot(r.Context(), segments[0])
			if err != nil {
				s.fail(w, err)
				return
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(story.Title+" "+story.Summary), q) {
			continue
		}
		if label != "" {
			found := false
			for _, tag := range story.Labels {
				if strings.EqualFold(tag, label) {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		segment := coverage[story.ID]
		if channelID == "" && segment.ID != "" {
			visible, err := s.visibleSegment(r.Context(), segment, actor, localAdmin(r))
			if err != nil {
				s.fail(w, err)
				return
			}
			if !visible {
				segment = domain.Segment{}
			}
		}
		if segment.ID != "" && segment.StoryVersion == story.Version {
			story.Sources = segment.ReportSources()
		}
		result = append(result, libraryStory{Story: story, LatestSegmentID: segment.ID, LatestSegmentVersion: segment.StoryVersion})
	}
	writeJSON(w, 200, result)
}
func (s *Server) story(w http.ResponseWriter, r *http.Request) {
	if s.Auth != nil && !localAdmin(r) {
		s.publishedStory(w, r)
		return
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	actor = requestActor(r)
	id := r.PathValue("id")
	value, err := s.Store.Story(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !domain.SharedReporting(value) {
		s.publishedStory(w, r)
		return
	}
	channelID := r.URL.Query().Get("channel_id")
	if channelID != "" {
		producer, ok := s.requestChannel(w, r, channelID, false)
		if !ok {
			return
		}
		values, err := producer.EligibleStories(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		found := false
		for _, story := range values {
			if story.ID == id {
				value, found = story, true
				break
			}
		}
		if !found {
			apiError(w, 404, "not_found", "This story is outside the station's current selection.")
			return
		}
	}
	versions, err := s.Store.Versions(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	segments, err := s.Store.StorySegments(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	visible := []domain.Segment{}
	for _, segment := range segments {
		if channelID != "" && s.segmentStationID(r.Context(), segment) != channelID {
			continue
		}
		allowed, err := s.visibleSegment(r.Context(), segment, actor, localAdmin(r))
		if err != nil {
			s.fail(w, err)
			return
		}
		if allowed {
			visible = append(visible, s.publishedSegment(segment, r))
		}
	}
	writeJSON(w, 200, map[string]any{"story": value, "versions": versions, "segments": visible})
}
func (s *Server) editorial(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Importance *float64 `json:"importance"`
		Breaking   *bool    `json:"breaking"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Importance == nil && body.Breaking == nil {
		apiError(w, 400, "empty_change", "Provide importance or breaking")
		return
	}
	value, err := s.Store.Story(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Importance != nil {
		value.Importance = *body.Importance
	}
	if body.Breaking != nil {
		value.Breaking = *body.Breaking
	}
	if value.Importance < 0 || value.Importance > 1 {
		apiError(w, 400, "invalid_importance", "Importance must be between 0 and 1")
		return
	}
	value, err = s.Store.SetEditorial(r.Context(), value.ID, value.Importance, value.Breaking)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}
