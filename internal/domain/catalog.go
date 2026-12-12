package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
)

var SourceKinds = map[string]bool{"rss": true, "website": true, "bluesky": true}

// SourceNameLimit keeps labels compact and preserves the existing UTF-8 byte bound.
const SourceNameLimit = 120

// Source is a reusable acquisition configuration. A Report is the Article
// wire format retained for compatibility, not a feed configuration.
type Source struct {
	ID             string                `json:"id"`
	OwnerID        string                `json:"owner_id,omitempty"`
	Version        int                   `json:"version"`
	Name           string                `json:"name"`
	Publisher      string                `json:"publisher,omitempty"`
	Kind           string                `json:"kind"`
	URL            string                `json:"url"`
	Categories     []string              `json:"categories"`
	Access         string                `json:"access"`
	Enabled        bool                  `json:"enabled"`
	FullerEvidence *FullerEvidencePolicy `json:"fuller_evidence,omitempty"`
	Website        *WebsiteConfig        `json:"website,omitempty"`
	Bluesky        *BlueskyConfig        `json:"bluesky,omitempty"`
}

// PublisherName identifies the outlet independently of its configuration name.
// Omitted publisher settings preserve the existing source-name identity.
func (value Source) PublisherName() string {
	if publisher := strings.TrimSpace(value.Publisher); publisher != "" {
		return publisher
	}
	return value.Name
}

type Topic struct {
	ID          string   `json:"id"`
	Version     int      `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Keywords    []string `json:"keywords"`
	Enabled     bool     `json:"enabled"`
}
type Connection struct {
	SourceID        string    `json:"source_id"`
	TopicID         string    `json:"topic_id"`
	Version         int       `json:"version"`
	IntervalMinutes int       `json:"interval_minutes"`
	Enabled         bool      `json:"enabled"`
	LastAttempt     time.Time `json:"last_attempt,omitzero"`
	LastSuccess     time.Time `json:"last_success,omitzero"`
	NextDue         time.Time `json:"next_due,omitzero"`
	Error           string    `json:"error,omitempty"`
}
type FetchRun struct {
	ID                  int64        `json:"id"`
	SourceID            string       `json:"source_id"`
	SourceName          string       `json:"source_name"`
	SourceVersion       int          `json:"source_version"`
	SourceSnapshot      Source       `json:"source_snapshot"`
	TopicIDs            []string     `json:"topic_ids"`
	ConnectionSnapshots []Connection `json:"connection_snapshots"`
	StartedAt           time.Time    `json:"started_at"`
	FinishedAt          time.Time    `json:"finished_at,omitzero"`
	Status              string       `json:"status"`
	Reports             int          `json:"reports"`
	DroppedDates        *int         `json:"dropped_dates,omitempty"`
	Error               string       `json:"error,omitempty"`
}
type PipelineEvent struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
	SourceID  string    `json:"source_id,omitempty"`
	TopicID   string    `json:"topic_id,omitempty"`
	ReportID  string    `json:"report_id,omitempty"`
	StoryID   string    `json:"story_id,omitempty"`
	SegmentID string    `json:"segment_id,omitempty"`
	ShowID    string    `json:"show_id,omitempty"`
	FetchID   int64     `json:"fetch_id,omitempty"`
}

func (value Source) Validate() error {
	if strings.TrimSpace(value.Name) == "" || len(value.Name) > SourceNameLimit {
		return fmt.Errorf("give the source a nonempty name of at most %d characters", SourceNameLimit)
	}
	if len(value.Publisher) > SourceNameLimit {
		return fmt.Errorf("give the publisher a name of at most %d characters", SourceNameLimit)
	}
	if !SourceKinds[value.Kind] {
		return fmt.Errorf("choose an available source connector")
	}
	if err := acquisitionurl.Validate(value.URL); err != nil {
		return fmt.Errorf("use a public HTTP(S) source URL on port 80 or 443 without credentials: %w", err)
	}
	if value.Access != "public" && value.Access != "paid" {
		return fmt.Errorf("choose public or paid access")
	}
	if value.Kind == "website" && value.Access != "public" {
		return fmt.Errorf("website sources require public anonymous access")
	}
	if value.Kind == "bluesky" {
		if value.Access != "public" {
			return fmt.Errorf("bluesky sources require public anonymous access")
		}
		did, ok := BlueskyDID(value.URL)
		if !ok || value.URL != BlueskyProfileURL(did) {
			return fmt.Errorf("bluesky sources require a canonical DID profile URL")
		}
	}
	if value.Bluesky != nil {
		if value.Kind != "bluesky" {
			return fmt.Errorf("bluesky settings require a bluesky source")
		}
		if !ValidBlueskyHandle(value.Bluesky.Handle) {
			return fmt.Errorf("bluesky settings require a valid account handle")
		}
	}
	if value.Website != nil {
		if value.Kind != "website" {
			return fmt.Errorf("website settings require a website source")
		}
		if err := ValidateWebsiteLinkPattern(value.Website.LinkPattern); err != nil {
			return err
		}
	}
	if value.FullerEvidence != nil {
		if _, err := NormalizeFullerEvidencePolicy(*value.FullerEvidence); err != nil {
			return err
		}
		if value.FullerEvidence.Enabled && !value.CapturesArticles() {
			return fmt.Errorf("fuller article evidence requires a public anonymous source")
		}
	}
	return validateTerms(value.Categories, 12, 60)
}
func (value Topic) Validate() error {
	if strings.TrimSpace(value.Name) == "" || len(value.Name) > 60 || len(value.Description) > 500 {
		return fmt.Errorf("give the topic a name of 1–60 characters and a description up to 500 characters")
	}
	return validateTerms(value.Keywords, 32, 80)
}
func validateTerms(terms []string, count, width int) error {
	if len(terms) > count {
		return fmt.Errorf("too many terms")
	}
	for _, term := range terms {
		if strings.TrimSpace(term) == "" || len(term) > width {
			return fmt.Errorf("terms must be nonempty and at most %d characters", width)
		}
	}
	return nil
}
