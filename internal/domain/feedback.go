package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type FeedbackInput struct {
	RequestID string `json:"request_id"`
	SegmentID string `json:"segment_id"`
	Category  string `json:"category"`
	Text      string `json:"text,omitempty"`
}

var feedbackRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func NormalizeFeedback(value FeedbackInput) (FeedbackInput, error) {
	value.Text = strings.TrimSpace(value.Text)
	if !feedbackRequestID.MatchString(value.RequestID) || value.SegmentID == "" || len(value.SegmentID) > 200 || len([]rune(value.Text)) > 2000 {
		return value, fmt.Errorf("use a stable request ID, an exact segment ID and at most 2,000 characters of optional text")
	}
	switch value.Category {
	case "content", "audio", "playback", "other":
		return value, nil
	default:
		return value, fmt.Errorf("choose content, audio, playback or other")
	}
}

// FeedbackAnchor contains immutable identity only. Titles, transcripts, drafts,
// prompts, evidence bodies and connector settings are deliberately absent.
type FeedbackAnchor struct {
	StationID      string `json:"station_id"`
	SegmentID      string `json:"segment_id"`
	StoryID        string `json:"story_id"`
	StoryVersion   int    `json:"story_version"`
	Development    int    `json:"development"`
	PublicationID  string `json:"publication_id,omitempty"`
	ScriptRevision int    `json:"script_revision,omitempty"`
}

type FeedbackReport struct {
	ID string `json:"id"`
	FeedbackAnchor
	Category   string    `json:"category"`
	Text       string    `json:"text,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	Revision   int       `json:"revision"`
	Status     string    `json:"status"`
	ResolvedAt time.Time `json:"resolved_at,omitzero"`
}

type FeedbackReceipt struct {
	ID         string    `json:"id"`
	StationID  string    `json:"station_id"`
	SegmentID  string    `json:"segment_id"`
	ReceivedAt time.Time `json:"received_at"`
}

func (value FeedbackReport) Receipt() FeedbackReceipt {
	return FeedbackReceipt{value.ID, value.StationID, value.SegmentID, value.CreatedAt}
}

// OwnerWindow deliberately has one fixed period. Calendar boundaries are UTC;
// the upper bound is the explicit server observation time.
func OwnerWindow(now time.Time) (time.Time, time.Time) {
	now = now.UTC()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -29)
	return from, now
}

type TreatmentIntroduction struct {
	Coverage    CoverageKey
	PublishedAt time.Time
	Verified    bool
}

// IntroducedTreatments considers the first publication across all history
// before filtering the window. Corrections advance heard coverage separately;
// neither a correction nor a style revision introduces a treatment here.
func IntroducedTreatments(values []TreatmentIntroduction, from, to time.Time) (int, bool) {
	first := map[CoverageKey]time.Time{}
	complete := true
	for _, value := range values {
		if !value.Verified {
			complete = false
			continue
		}
		key := value.Coverage
		key.CorrectionEpoch = 0
		if previous, ok := first[key]; !ok || value.PublishedAt.Before(previous) {
			first[key] = value.PublishedAt
		}
	}
	count := 0
	for _, at := range first {
		if !at.Before(from) && !at.After(to) {
			count++
		}
	}
	return count, complete
}

type OwnerInsights struct {
	StationID                   string    `json:"station_id"`
	Days                        int       `json:"days"`
	From                        time.Time `json:"from"`
	To                          time.Time `json:"to"`
	AuthenticatedListeners      int       `json:"authenticated_listeners"`
	ListenedMS                  int64     `json:"listened_ms"`
	ListeningMinutes            float64   `json:"listening_minutes"`
	PublishedTreatments         *int      `json:"published_treatments"`
	AudienceAttributionComplete bool      `json:"audience_attribution_complete"`
	PublicationLineageComplete  bool      `json:"publication_lineage_complete"`
	PublicationIncompleteReason string    `json:"publication_incomplete_reason,omitempty"`
}
