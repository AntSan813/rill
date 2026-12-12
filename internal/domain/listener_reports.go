package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// ReportsPerHour bounds manual submissions and new rating reports per account, independently of sign-in.
	ReportsPerHour = 20
	// ReportDescriptionMax keeps listener-authored reports concise without redacting them.
	ReportDescriptionMax = 2000
	// ReportNoteMax bounds administrator triage annotations.
	ReportNoteMax = 2000
	// ReportRecentErrorsMax retains a short incident-time error trail.
	ReportRecentErrorsMax = 10
	// ReportIdentifierMax matches the existing feedback anchor bound.
	ReportIdentifierMax = 200
	// ReportsPageMax bounds the unified administrator inbox.
	ReportsPageMax = 100
	// RatingNoteMax bounds optional listener-authored rating notes.
	RatingNoteMax = 500
)

type ReportContext struct {
	Build        string   `json:"build,omitempty"`
	Route        string   `json:"route,omitempty"`
	Client       string   `json:"client,omitempty"`
	PlayerStyle  string   `json:"player_style,omitempty"`
	PlayState    string   `json:"play_state,omitempty"`
	PositionMS   int64    `json:"position_ms"`
	PlayID       string   `json:"play_id,omitempty"`
	RecentErrors []string `json:"recent_errors"`
	Format       string   `json:"format,omitempty"`
}

type ListenerReportData struct {
	Description string        `json:"description"`
	Context     ReportContext `json:"context"`
}

type ListenerReportInput struct {
	RequestID     string `json:"request_id"`
	Kind          string `json:"kind"`
	Category      string `json:"category,omitempty"`
	StationID     string `json:"station_id,omitempty"`
	SegmentID     string `json:"segment_id,omitempty"`
	PublicationID string `json:"publication_id,omitempty"`
	ListenerReportData
}

func ValidReportStatus(status string) bool {
	return slices.Contains([]string{"new", "triaged", "planned", "fixed", "wont_fix"}, status)
}

func NormalizeListenerReport(input ListenerReportInput) (ListenerReportInput, error) {
	input.Description = strings.TrimSpace(input.Description)
	if !feedbackRequestID.MatchString(input.RequestID) || input.Description == "" || utf8.RuneCountInString(input.Description) > ReportDescriptionMax ||
		len(input.StationID) > ReportIdentifierMax || len(input.SegmentID) > ReportIdentifierMax || len(input.PublicationID) > ReportIdentifierMax {
		return input, fmt.Errorf("supply a stable request ID, bounded identities and a description of 1–2,000 characters")
	}
	if input.Kind != "problem" && input.Kind != "idea" {
		return input, fmt.Errorf("choose problem or idea")
	}
	if !slices.Contains([]string{"playback", "audio", "content", "account", "other"}, input.Category) && !(input.Kind == "idea" && input.Category == "") {
		return input, fmt.Errorf("choose playback, audio, content, account or other; ideas may omit category")
	}
	return input, nil
}

type ListenerReport struct {
	ID            string             `json:"id"`
	Kind          string             `json:"kind"`
	Category      string             `json:"category,omitempty"`
	Status        string             `json:"status"`
	StationID     string             `json:"station_id,omitempty"`
	SegmentID     string             `json:"segment_id,omitempty"`
	PublicationID string             `json:"publication_id,omitempty"`
	CreatedAt     time.Time          `json:"created_at"`
	Revision      int                `json:"revision"`
	Legacy        bool               `json:"legacy"`
	Data          ListenerReportData `json:"data"`
}

type ListenerReportReceipt struct {
	ID         string    `json:"id"`
	ReceivedAt time.Time `json:"received_at"`
}

func (r ListenerReport) Receipt() ListenerReportReceipt {
	return ListenerReportReceipt{ID: r.ID, ReceivedAt: r.CreatedAt}
}

type ListenerReportRevision struct {
	ReportID string    `json:"report_id"`
	Revision int       `json:"revision"`
	Legacy   bool      `json:"legacy"`
	Status   string    `json:"status"`
	ActorID  string    `json:"actor_id"`
	At       time.Time `json:"at"`
	Note     string    `json:"note,omitempty"`
}

type ReportPage struct {
	Reports []ListenerReport `json:"reports"`
	Next    string           `json:"next_cursor,omitempty"`
}

type RatingReason struct {
	ID     string
	Rating string // empty means either up or down
}

// SegmentRatingReasons is the single catalog for validation and presentation.
func SegmentRatingReasons() []RatingReason {
	return []RatingReason{
		{"clear_explanation", "up"}, {"relevant_story", "up"}, {"good_depth", "up"}, {"good_length", "up"}, {"natural_voices", "up"},
		{"fact_wrong", "down"}, {"missing_context", "down"}, {"repetitive_stale", "down"}, {"not_relevant", "down"},
		{"too_long", "down"}, {"too_shallow", "down"}, {"hard_to_follow", "down"}, {"voice_pronunciation", "down"}, {"audio_problem", "down"}, {"other", ""},
	}
}

type SegmentRatingInput struct {
	Rating     string   `json:"rating"`
	Reasons    []string `json:"reasons,omitempty"`
	Note       string   `json:"note,omitempty"`
	PlayID     string   `json:"play_id,omitempty"`
	PositionMS int64    `json:"position_ms,omitempty"`
}

func NormalizeSegmentRating(input SegmentRatingInput) (SegmentRatingInput, error) {
	input.Note = strings.TrimSpace(input.Note)
	if input.Rating != "up" && input.Rating != "down" && input.Rating != "none" || utf8.RuneCountInString(input.Note) > RatingNoteMax {
		return input, fmt.Errorf("choose up, down or none and a note of at most 500 characters")
	}
	for _, reason := range input.Reasons {
		valid := false
		for _, allowed := range SegmentRatingReasons() {
			if allowed.ID == reason && input.Rating != "none" && (allowed.Rating == "" || allowed.Rating == input.Rating) {
				valid = true
				break
			}
		}
		if !valid {
			return input, fmt.Errorf("reason %q does not fit this rating", reason)
		}
	}
	input.Reasons = slices.Clone(input.Reasons)
	slices.Sort(input.Reasons)
	input.Reasons = slices.Compact(input.Reasons)
	if input.Reasons == nil {
		input.Reasons = []string{}
	}
	return input, nil
}

type SegmentRating struct {
	ListenerID    string `json:"listener_id"`
	PublicationID string `json:"publication_id"`
	StationID     string `json:"station_id"`
	SegmentID     string `json:"segment_id"`
	SegmentRatingInput
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Revision  int       `json:"revision"`
}
