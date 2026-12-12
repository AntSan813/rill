// Package baseline runs research diagnostics without stores, providers or runtime changes.
package baseline

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

const SchemaVersion = "finalfm.research.timeline/v1"
const PolicyVersion = "direct-curation/v1"

// Fixture is one ordered evidence timeline. Independent synthetic scenarios use
// different streams; a stream starts with no prior story state.
type Fixture struct {
	SchemaVersion    string        `json:"schema_version"`
	ID               string        `json:"id"`
	Kind             string        `json:"kind"`
	FrozenAt         time.Time     `json:"frozen_at"`
	Protocol         string        `json:"protocol"`
	SamplingNote     string        `json:"sampling_note"`
	RightsNote       string        `json:"rights_note"`
	AnnotationStatus string        `json:"annotation_status"`
	Policy           Policy        `json:"policy"`
	Observations     []Observation `json:"observations"`
	Annotations      []Annotation  `json:"annotations"`
}

type Policy struct {
	Version    string         `json:"version"`
	InputOrder string         `json:"input_order"`
	StoryOrder string         `json:"story_order"`
	Topics     []domain.Topic `json:"topics"`
}

type Observation struct {
	ID              string         `json:"id"`
	Stream          string         `json:"stream"`
	AvailableAt     time.Time      `json:"available_at"`
	ReportVersion   int            `json:"report_version"`
	Report          domain.Article `json:"report"`
	InputTextSHA256 string         `json:"input_text_sha256"`
	SyntheticIntent string         `json:"synthetic_intent,omitempty"`
	Capture         *Capture       `json:"capture,omitempty"`
	FullText        *TextSnapshot  `json:"full_text,omitempty"`
}

// Capture keeps retained-body time distinct from this fetch's observation time.
// It contains only allowlisted public provenance, never connector configuration.
type Capture struct {
	SourceID             string    `json:"source_id"`
	SourceVersion        int       `json:"source_version"`
	SourceFamily         string    `json:"source_family"`
	SourceURL            string    `json:"source_url"`
	AccessScope          string    `json:"access_scope"`
	FetchID              int64     `json:"fetch_id"`
	FetchStartedAt       time.Time `json:"fetch_started_at"`
	FetchFinishedAt      time.Time `json:"fetch_finished_at"`
	RetainedReportSHA256 string    `json:"retained_report_sha256"`
	Transform            string    `json:"transform"`
}

// TextSnapshot is reserved for lawfully captured fuller evidence. It is not
// inferred from an excerpt and is not passed to the current curation functions.
type TextSnapshot struct {
	Text       string    `json:"text"`
	AcquiredAt time.Time `json:"acquired_at"`
	SHA256     string    `json:"sha256"`
	RightsNote string    `json:"rights_note"`
}

// Annotation is a manual worksheet entry, not a computed score or gold label.
// Assertion labels refer to supplied condition evidence. Reference key points
// share one case ID and full-reference evidence cutoff across E/F conditions.
type Annotation struct {
	Task             string       `json:"task"`
	ObservationIDs   []string     `json:"observation_ids"`
	Origin           string       `json:"origin"`
	ReviewerID       string       `json:"reviewer_id"`
	GuideVersion     string       `json:"guide_version"`
	ReviewedAt       time.Time    `json:"reviewed_at"`
	Label            string       `json:"label"`
	CaseID           string       `json:"case_id,omitempty"`
	Condition        string       `json:"condition,omitempty"`
	EvidenceCutoffAt *time.Time   `json:"evidence_cutoff_at,omitempty"`
	KeyPointID       string       `json:"key_point_id,omitempty"`
	Text             string       `json:"text,omitempty"`
	Passages         []PassageRef `json:"passages,omitempty"`
	Notes            string       `json:"notes,omitempty"`
}

type PassageRef struct {
	ObservationID string `json:"observation_id"`
	Field         string `json:"field"`
	Quote         string `json:"quote"`
}

func SHA256(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func InputTextHash(report domain.Article) string {
	return SHA256([]byte(report.Title + "\x00" + report.Excerpt))
}

func Load(data []byte) (Fixture, error) {
	var fixture Fixture
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fixture); err != nil {
		return fixture, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fixture, fmt.Errorf("fixture must contain exactly one JSON object")
	}
	return fixture, fixture.Validate()
}

func (fixture Fixture) Validate() error {
	if fixture.SchemaVersion != SchemaVersion || fixture.ID == "" || fixture.FrozenAt.IsZero() || fixture.Protocol == "" {
		return fmt.Errorf("fixture needs the supported schema, ID, frozen time and protocol")
	}
	if fixture.Kind != "synthetic" && fixture.Kind != "local-public-report-capture" {
		return fmt.Errorf("fixture kind must distinguish synthetic from local public captures")
	}
	if fixture.SamplingNote == "" || fixture.RightsNote == "" || len(fixture.Observations) == 0 {
		return fmt.Errorf("fixture needs sampling/rights limits and observations")
	}
	if fixture.Policy.Version != PolicyVersion || fixture.Policy.InputOrder != "file-order; nondecreasing available_at" || fixture.Policy.StoryOrder != "first observed within stream" {
		return fmt.Errorf("unsupported replay policy or ordering")
	}
	if fixture.AnnotationStatus != "unlabeled" && fixture.AnnotationStatus != "human-pilot" {
		return fmt.Errorf("annotation status must be unlabeled or human-pilot")
	}
	if fixture.AnnotationStatus == "unlabeled" && len(fixture.Annotations) > 0 {
		return fmt.Errorf("unlabeled fixtures cannot contain human annotations")
	}
	if fixture.AnnotationStatus == "human-pilot" && len(fixture.Annotations) == 0 {
		return fmt.Errorf("human-pilot needs actual manual annotations")
	}
	seen := map[string]Observation{}
	var previous time.Time
	for _, observation := range fixture.Observations {
		if _, exists := seen[observation.ID]; exists || observation.ID == "" || observation.Stream == "" {
			return fmt.Errorf("observation needs a unique ID and stream")
		}
		if observation.AvailableAt.IsZero() || observation.AvailableAt.Before(previous) || observation.AvailableAt.After(fixture.FrozenAt) {
			return fmt.Errorf("observation %s violates frozen chronological order", observation.ID)
		}
		previous = observation.AvailableAt
		if observation.ReportVersion < 1 || observation.Report.ID == "" || observation.Report.Title == "" || observation.Report.PublishedAt.IsZero() || observation.Report.RetrievedAt.IsZero() || observation.Report.RetrievedAt.After(observation.AvailableAt) {
			return fmt.Errorf("observation %s needs exact report identity/version/timestamps", observation.ID)
		}
		if observation.InputTextSHA256 != InputTextHash(observation.Report) {
			return fmt.Errorf("observation %s input text hash mismatch", observation.ID)
		}
		if fixture.Kind == "synthetic" && (observation.SyntheticIntent == "" || observation.Capture != nil) {
			return fmt.Errorf("synthetic observation %s needs authored intent and no real capture", observation.ID)
		}
		if fixture.Kind == "local-public-report-capture" {
			capture := observation.Capture
			if capture == nil || observation.SyntheticIntent != "" || capture.AccessScope != "public" || capture.SourceID == "" || capture.SourceVersion < 1 || capture.SourceFamily == "" || capture.FetchID < 1 || capture.FetchStartedAt.IsZero() || capture.FetchStartedAt.After(capture.FetchFinishedAt) || !capture.FetchFinishedAt.Equal(observation.AvailableAt) || !validHash(capture.RetainedReportSHA256) {
				return fmt.Errorf("observation %s needs public recorded fetch provenance", observation.ID)
			}
			if capture.Transform != "exact-retained-report" && capture.Transform != "passage-projection" {
				return fmt.Errorf("observation %s must declare the retained-input transformation", observation.ID)
			}
			if _, err := domain.CanonicalURL(observation.Report.URL); err != nil {
				return fmt.Errorf("observation %s has an invalid public reference URL", observation.ID)
			}
			if _, err := domain.CanonicalURL(capture.SourceURL); err != nil {
				return fmt.Errorf("observation %s has an invalid captured source URL", observation.ID)
			}
		}
		if full := observation.FullText; full != nil {
			if full.Text == "" || full.AcquiredAt.IsZero() || full.AcquiredAt.After(observation.AvailableAt) || full.SHA256 != SHA256([]byte(full.Text)) || full.RightsNote == "" {
				return fmt.Errorf("observation %s has invalid fuller-evidence provenance", observation.ID)
			}
		}
		seen[observation.ID] = observation
	}
	for _, annotation := range fixture.Annotations {
		if annotation.Task == "" || annotation.Label == "" || annotation.Origin != "human" || annotation.ReviewerID == "" || annotation.GuideVersion == "" || annotation.ReviewedAt.IsZero() || len(annotation.ObservationIDs) == 0 {
			return fmt.Errorf("annotations need actual declared human provenance and observation references")
		}
		for _, id := range annotation.ObservationIDs {
			if _, exists := seen[id]; !exists {
				return fmt.Errorf("annotation references absent observation %s", id)
			}
		}
		for _, passage := range annotation.Passages {
			observation, exists := seen[passage.ObservationID]
			if !exists || (annotation.EvidenceCutoffAt != nil && observation.AvailableAt.After(*annotation.EvidenceCutoffAt)) {
				return fmt.Errorf("annotation passage is absent or beyond its evidence cutoff")
			}
			var text string
			switch passage.Field {
			case "title":
				text = observation.Report.Title
			case "excerpt":
				text = observation.Report.Excerpt
			case "full_text":
				if observation.FullText != nil {
					text = observation.FullText.Text
				}
			default:
				return fmt.Errorf("annotation passage field must be title, excerpt or full_text")
			}
			if passage.Quote == "" || !strings.Contains(text, passage.Quote) {
				return fmt.Errorf("annotation passage must quote available captured text")
			}
		}
	}
	return nil
}

func validHash(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}
