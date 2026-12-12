package api

import (
	"github.com/AntSan813/rill/internal/domain"
	"net/http"
)

// Connector URLs and acquisition state belong to the owner/operator. Published
// report snapshots use the publication audience independently of this view.
type publicSource struct {
	ID             string                       `json:"id"`
	Version        int                          `json:"version"`
	Name           string                       `json:"name"`
	Publisher      string                       `json:"publisher,omitempty"`
	Kind           string                       `json:"kind"`
	Categories     []string                     `json:"categories"`
	Access         string                       `json:"access"`
	Enabled        bool                         `json:"enabled"`
	URL            string                       `json:"url,omitempty"`
	Scope          string                       `json:"scope"`
	Owned          bool                         `json:"owned"`
	CanEdit        bool                         `json:"can_edit"`
	FullerEvidence *domain.FullerEvidencePolicy `json:"fuller_evidence,omitempty"`
	Website        *domain.WebsiteConfig        `json:"website,omitempty"`
	Bluesky        *domain.BlueskyConfig        `json:"bluesky,omitempty"`
}

func sourceTemplates(values []domain.Source) []publicSource {
	result := []publicSource{}
	for _, value := range values {
		result = append(result, publicSource{ID: value.ID, Version: value.Version, Name: value.Name, Publisher: value.Publisher, Kind: value.Kind, Categories: value.Categories, Access: value.Access, Enabled: value.Enabled, Scope: "catalog"})
	}
	return result
}

func (s *Server) sourceView(value domain.Source, r *http.Request) publicSource {
	result := sourceTemplates([]domain.Source{value})[0]
	actor, operator := requestActor(r), localAdmin(r) || s.Auth == nil
	result.Owned = value.OwnerID != "" && value.OwnerID == actor
	result.CanEdit = domain.SourceEditable(value, actor, operator)
	if value.OwnerID != "" {
		result.Scope = "owned"
	}
	if operator || result.Owned {
		result.URL = value.URL
		result.FullerEvidence = value.FullerEvidence
		result.Website = value.Website
		result.Bluesky = value.Bluesky
	}
	return result
}

func (s *Server) visibleSources(values []domain.Source, r *http.Request) []publicSource {
	result := []publicSource{}
	for _, value := range values {
		if domain.SourceVisible(value, requestActor(r)) {
			result = append(result, s.sourceView(value, r))
		}
	}
	return result
}

type publicConnection struct {
	SourceID        string `json:"source_id"`
	TopicID         string `json:"topic_id"`
	Version         int    `json:"version"`
	IntervalMinutes int    `json:"interval_minutes"`
	Enabled         bool   `json:"enabled"`
}

func connectionTemplates(values []domain.Connection) []publicConnection {
	result := []publicConnection{}
	for _, value := range values {
		result = append(result, publicConnection{SourceID: value.SourceID, TopicID: value.TopicID, Version: value.Version, IntervalMinutes: value.IntervalMinutes, Enabled: value.Enabled})
	}
	return result
}

func (s *Server) staticSourceTemplates() []publicSource {
	result := []publicSource{}
	for _, value := range s.Feeds {
		result = append(result, publicSource{ID: domain.Hash("feed", value.Name), Version: 1, Name: value.Name, Kind: "rss", Categories: []string{}, Access: "public", Enabled: true, Scope: "catalog"})
	}
	return result
}
