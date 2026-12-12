package api

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
)

func (s *Server) publicationSegments(ctx context.Context, r *http.Request, storyID, channelID string) ([]domain.Segment, error) {
	segments, err := s.Store.StorySegments(ctx, storyID)
	if err != nil {
		return nil, err
	}
	actor := requestActor(r)
	visible := []domain.Segment{}
	for _, segment := range segments {
		if channelID != "" {
			if _, _, err := s.Store.PublishedStationSegment(ctx, channelID, segment.ID); err != nil {
				continue
			}
		}
		station, err := s.visiblePublicationStation(ctx, segment, actor, localAdmin(r))
		if err != nil {
			return nil, err
		}
		if station != "" {
			segment.ChannelID = station
			if channelID != "" {
				segment.ChannelID = channelID
			}
			visible = append(visible, s.publishedSegment(segment, r))
		}
	}
	return visible, nil
}

func (s *Server) publishedStories(w http.ResponseWriter, r *http.Request) {
	channelID := r.URL.Query().Get("channel_id")
	if channelID != "" {
		if _, ok := s.requestChannel(w, r, channelID, false); !ok {
			return
		}
	}
	values, err := s.Store.Stories(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	type libraryStory struct {
		domain.Story
		LatestSegmentID      string `json:"latest_segment_id"`
		LatestSegmentVersion int    `json:"latest_segment_version"`
	}
	result := []libraryStory{}
	q, label := strings.ToLower(r.URL.Query().Get("q")), r.URL.Query().Get("label")
	for _, current := range values {
		segments, err := s.publicationSegments(r.Context(), r, current.ID, channelID)
		if err != nil {
			s.fail(w, err)
			return
		}
		if len(segments) == 0 {
			continue
		}
		segment := segments[0]
		story, err := s.publicationSnapshot(r.Context(), segment)
		if err != nil {
			s.fail(w, err)
			return
		}
		if q != "" && !strings.Contains(strings.ToLower(story.Title+" "+story.Summary), q) {
			continue
		}
		if label != "" {
			matches := false
			for _, value := range story.Labels {
				if strings.EqualFold(value, label) {
					matches = true
				}
			}
			if !matches {
				continue
			}
		}
		if s.Auth != nil && !localAdmin(r) {
			story = publishedStory(story)
		}
		result = append(result, libraryStory{Story: story, LatestSegmentID: segment.ID, LatestSegmentVersion: segment.StoryVersion})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].UpdatedAt.After(result[j].UpdatedAt) })
	writeJSON(w, 200, result)
}

func (s *Server) publishedStory(w http.ResponseWriter, r *http.Request) {
	channelID := r.URL.Query().Get("channel_id")
	if channelID != "" {
		if _, ok := s.requestChannel(w, r, channelID, false); !ok {
			return
		}
	}
	segments, err := s.publicationSegments(r.Context(), r, r.PathValue("id"), channelID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(segments) == 0 {
		apiError(w, 404, "not_found", "This story has no publication available to your account.")
		return
	}
	versions := []domain.Story{}
	seen := map[string]bool{}
	for _, segment := range segments {
		snapshot, err := s.publicationSnapshot(r.Context(), segment)
		if err != nil {
			s.fail(w, err)
			return
		}
		if s.Auth != nil && !localAdmin(r) {
			snapshot = publishedStory(snapshot)
		}
		key := domain.JSONHash(snapshot)
		if !seen[key] {
			versions = append(versions, snapshot)
			seen[key] = true
		}
	}
	writeJSON(w, 200, map[string]any{"story": versions[0], "versions": versions, "segments": segments})
}
