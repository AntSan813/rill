package domain

import "time"

// CreatorGenerationRequest names one immutable document revision and the
// station settings the creator deliberately reviewed before requesting work.
type CreatorGenerationRequest struct {
	RequestID        string `json:"request_id"`
	DocumentID       string `json:"document_id"`
	DocumentRevision int    `json:"document_revision"`
	SettingsVersion  int    `json:"settings_version"`
}

type CreatorGenerationError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// CreatorGeneration is an exact operation receipt, not a mutable draft view.
// A completed receipt retains revision one even after its draft is edited.
type CreatorGeneration struct {
	ID               string                  `json:"id"`
	StationID        string                  `json:"station_id"`
	RequestID        string                  `json:"request_id"`
	Status           string                  `json:"status"`
	DocumentID       string                  `json:"document_id"`
	DocumentRevision int                     `json:"document_revision"`
	SettingsVersion  int                     `json:"settings_version"`
	CreatedAt        time.Time               `json:"created_at"`
	UpdatedAt        time.Time               `json:"updated_at"`
	Draft            *CreatorDraft           `json:"draft,omitempty"`
	Error            *CreatorGenerationError `json:"error,omitempty"`
}

type CreatorGenerationProvenance struct {
	Length           *SegmentLength `json:"length,omitempty"`
	GenerationID     string         `json:"generation_id"`
	DocumentID       string         `json:"document_id"`
	DocumentRevision int            `json:"document_revision"`
	SettingsVersion  int            `json:"settings_version"`
	Writer           ProviderInfo   `json:"writer"`
	GeneratedAt      time.Time      `json:"generated_at"`
}
