package domain

import (
	"fmt"
	"strings"
	"time"
)

// StationSetupRequest pins a saved station; it is a single question, not a chat.
type StationSetupRequest struct {
	RequestID       string `json:"request_id"`
	SettingsVersion int    `json:"settings_version"`
	Prompt          string `json:"prompt"`
}

type StationSetupProposal struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Brief          *string  `json:"brief,omitempty"`
	SourceIDs      []string `json:"source_ids"`
	TopicIDs       []string `json:"topic_ids"`
	AllowedFormats []string `json:"allowed_formats"`
	PreferredDepth string   `json:"preferred_depth"`
	// Deprecated: retain the pinned legacy setting for old browsers and rollback readers.
	MaxSegmentSeconds int    `json:"max_segment_seconds,omitempty"`
	Explanation       string `json:"explanation"`
}

type StationSetupSuggestion struct {
	ID        string `json:"id"`
	StationID string `json:"station_id"`
	StationSetupRequest
	Status    string                  `json:"status"`
	Writer    ProviderInfo            `json:"writer"`
	Proposal  *StationSetupProposal   `json:"proposal,omitempty"`
	Error     *CreatorGenerationError `json:"error,omitempty"`
	CreatedAt time.Time               `json:"created_at"`
	UpdatedAt time.Time               `json:"updated_at"`
}

// ValidateStationSetupProposal enforces supplied IDs and the saved source mode.
// Application may edit suggestions, but cannot widen the operation's catalog.
func ValidateStationSetupProposal(value StationSetupProposal, channel Channel, sources []Source, topics []Topic) error {
	if value.Brief != nil && len([]rune(*value.Brief)) > 1000 {
		return fmt.Errorf("invalid station brief")
	}
	if strings.TrimSpace(value.Name) == "" || len([]rune(value.Name)) > 100 || len([]rune(value.Description)) > 800 || len([]rune(value.Explanation)) > 2000 {
		return fmt.Errorf("invalid setup text")
	}
	policy := channel.CurationSettings()
	policy.AllowedFormats = value.AllowedFormats
	policy.PreferredDepth = value.PreferredDepth
	if value.AllowedFormats == nil || value.PreferredDepth == "" || !policy.Valid() || !policy.ValidPresentationForWrite() {
		return fmt.Errorf("invalid presentation suggestion")
	}
	if len(value.SourceIDs) > 64 || len(value.TopicIDs) > 64 || len(Unique(value.SourceIDs)) != len(value.SourceIDs) || len(Unique(value.TopicIDs)) != len(value.TopicIDs) {
		return fmt.Errorf("invalid setup selection")
	}
	if channel.SourceMode == SourcesOriginalOnly {
		if len(value.SourceIDs) > 0 || len(value.TopicIDs) > 0 {
			return fmt.Errorf("original-only stations retain empty selections")
		}
		return nil
	}
	if len(value.TopicIDs) == 0 {
		return fmt.Errorf("choose at least one supplied topic")
	}
	knownSources := map[string]bool{}
	knownTopics := map[string]bool{}
	for _, s := range sources {
		knownSources[s.ID] = SourceUsable(s, channel.OwnerID)
	}
	for _, t := range topics {
		knownTopics[t.ID] = t.Enabled
	}
	for _, id := range value.SourceIDs {
		if !knownSources[id] {
			return fmt.Errorf("source was not supplied")
		}
	}
	for _, id := range value.TopicIDs {
		if !knownTopics[id] {
			return fmt.Errorf("topic was not supplied")
		}
	}
	return nil
}
