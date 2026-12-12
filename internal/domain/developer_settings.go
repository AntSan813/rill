package domain

import "time"

// DeveloperSettings controls new preparation without changing published work.
type DeveloperSettings struct {
	Revision              int64     `json:"revision"`
	PrepareStories        string    `json:"prepare_stories"`
	PreparationDepth      int       `json:"preparation_depth"`
	StoryLength           string    `json:"story_length"`
	ShowStoryDetails      bool      `json:"show_story_details"`
	SegmentRatings        bool      `json:"segment_ratings"`
	CatalogRefreshSeconds int       `json:"catalog_refresh_seconds,omitempty"`
	UpdatedAt             time.Time `json:"updated_at,omitzero"`
}

type DeveloperSettingsPatch struct {
	Revision              int64   `json:"revision"`
	PrepareStories        *string `json:"prepare_stories,omitempty"`
	PreparationDepth      *int    `json:"preparation_depth,omitempty"`
	StoryLength           *string `json:"story_length,omitempty"`
	ShowStoryDetails      *bool   `json:"show_story_details,omitempty"`
	SegmentRatings        *bool   `json:"segment_ratings,omitempty"`
	CatalogRefreshSeconds *int    `json:"catalog_refresh_seconds,omitempty"`
}

func DefaultDeveloperSettings() DeveloperSettings {
	return DeveloperSettings{Revision: 1, PrepareStories: "on_play", PreparationDepth: 2, StoryLength: "normal", ShowStoryDetails: true, CatalogRefreshSeconds: 120}
}

func (s DeveloperSettings) Valid() bool {
	return (s.PrepareStories == "on_play" || s.PrepareStories == "ahead_of_time") &&
		s.PreparationDepth >= 0 && s.PreparationDepth <= 2 &&
		(s.StoryLength == "short" || s.StoryLength == "normal") &&
		s.CatalogRefreshSeconds >= 30 && s.CatalogRefreshSeconds <= 600
}

func (p DeveloperSettingsPatch) Apply(s DeveloperSettings) DeveloperSettings {
	if p.PrepareStories != nil {
		s.PrepareStories = *p.PrepareStories
	}
	if p.PreparationDepth != nil {
		s.PreparationDepth = *p.PreparationDepth
	}
	if p.StoryLength != nil {
		s.StoryLength = *p.StoryLength
	}
	if p.ShowStoryDetails != nil {
		s.ShowStoryDetails = *p.ShowStoryDetails
	}
	if p.SegmentRatings != nil {
		s.SegmentRatings = *p.SegmentRatings
	}
	if p.CatalogRefreshSeconds != nil {
		s.CatalogRefreshSeconds = *p.CatalogRefreshSeconds
	}
	return s
}
