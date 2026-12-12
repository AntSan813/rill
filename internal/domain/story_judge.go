package domain

import "time"

// StoryJudgment is station guidance, never evidence or a development version.
type StoryJudgment struct {
	Fit           bool      `json:"fit"`
	Weight        string    `json:"weight"`
	Kind          string    `json:"kind"`
	Reason        string    `json:"reason"`
	Provider      string    `json:"provider,omitempty"`
	Model         string    `json:"model,omitempty"`
	CacheKey      string    `json:"cache_key,omitempty"`
	EvidenceHash  string    `json:"evidence_hash,omitempty"`
	BriefHash     string    `json:"brief_hash,omitempty"`
	PromptVersion string    `json:"prompt_version,omitempty"`
	At            time.Time `json:"at,omitzero"`
}

func (judgment StoryJudgment) Importance() float64 {
	switch judgment.Weight {
	case "mention":
		return .25
	case "segment":
		return .65
	case "deep":
		return 1
	}
	return 0
}

func (story Story) HasEditorialOverride() bool {
	// Older edits predate the explicit marker; the acquisition default is .5.
	return story.EditorialOverride || story.Importance != .5 && (story.Origin != OriginFrame || story.Importance != 0)
}
