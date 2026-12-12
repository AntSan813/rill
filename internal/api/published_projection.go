package api

import (
	"net/http"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/store"
)

// Acquisition scope contains an internal owner identity. Sharing a transcript
// shares its frozen evidence and citations, not the connector owner's login ID.
func publishedArticles(values []domain.Article) []domain.Article {
	if values == nil {
		return nil
	}
	result := append([]domain.Article{}, values...)
	for i := range result {
		result[i].AcquisitionScope = ""
		if result[i].FullerEvidence != nil {
			copy := *result[i].FullerEvidence
			copy.SourceID, copy.SourceVersion, copy.PolicySHA256 = "", 0, ""
			result[i].FullerEvidence = &copy
		}
	}
	return result
}

func publishedFrame(frame *domain.StoryFrame) *domain.StoryFrame {
	if frame == nil {
		return nil
	}
	copy := *frame
	copy.AcquisitionScope = ""
	copy.Members = append([]domain.FrameMember{}, frame.Members...)
	for i := range copy.Members {
		copy.Members[i].AcquisitionScope = ""
	}
	return &copy
}

func publishedStory(value domain.Story) domain.Story {
	value.AcquisitionScope = ""
	value.Sources = publishedArticles(value.Sources)
	return value
}

func (s *Server) publishedSegment(value domain.Segment, r *http.Request) domain.Segment {
	reporting := value.ReportSources()
	value.ReportingSources = &reporting
	if s.Auth == nil || localAdmin(r) {
		return value
	}
	value.Sources = publishedArticles(value.Sources)
	reporting = publishedArticles(reporting)
	if value.Memories != nil {
		value.Memories = append([]domain.Memory{}, value.Memories...)
		for i := range value.Memories {
			value.Memories[i].AcquisitionScope = ""
			value.Memories[i].Sources = publishedArticles(value.Memories[i].Sources)
		}
	}
	return value
}

func (s *Server) publishedPublication(value domain.Publication, r *http.Request) domain.Publication {
	if s.Auth != nil && !localAdmin(r) {
		value.Group = publishedFrame(value.Group)
		value.StorySnapshot = publishedStory(value.StorySnapshot)
	}
	return value
}

func (s *Server) publishedResult(value store.CreatorPublishResult, r *http.Request) store.CreatorPublishResult {
	value.Publication = s.publishedPublication(value.Publication, r)
	value.Segment = s.publishedSegment(value.Segment, r)
	return value
}

func (s *Server) draftView(value domain.CreatorDraft, r *http.Request) domain.CreatorDraft {
	value.WordCeiling = limits.ScriptWordCeiling
	value.TurnCeiling = limits.MaxGeneratedScriptTurns
	if s.Auth != nil && !localAdmin(r) {
		value.Group = publishedFrame(value.Group)
		value.StorySnapshot = publishedStory(value.StorySnapshot)
		value.Evidence = publishedArticles(value.Evidence)
	}
	return value
}
