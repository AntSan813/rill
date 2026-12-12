package domain

import (
	"fmt"
	"strings"
	"time"
)

// StoryDocument is an owner-maintained reference, separate from acquired news
// and the primary story identity used by station coverage. OriginStationID is
// immutable credential scope; it does not make a document station coverage.
type StoryDocument struct {
	ID              string               `json:"id"`
	OwnerID         string               `json:"-"`
	OriginStationID string               `json:"origin_station_id"`
	ExternalID      string               `json:"external_id"`
	Revision        int                  `json:"revision"`
	Content         StoryDocumentContent `json:"content"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
}

type StoryDocumentContent struct {
	Title            string      `json:"title"`
	Markdown         string      `json:"markdown"`
	References       []Reference `json:"references"`
	Categories       []string    `json:"categories"`
	SourceIdentifier string      `json:"source_identifier,omitempty"`
	Audience         string      `json:"audience"`
}

// StoryDocumentReference pins reading material, never a completion obligation
// or an additional primary story/development identity.
type StoryDocumentReference struct {
	DocumentID string `json:"document_id"`
	Revision   int    `json:"revision"`
}

// StoryDocumentSnapshot contains only intentionally published reading content.
// Pipeline ownership, routing and external identifiers never enter generic
// publication/segment responses.
type StoryDocumentSnapshot struct {
	ID         string      `json:"id"`
	Revision   int         `json:"revision"`
	Title      string      `json:"title"`
	Markdown   string      `json:"markdown"`
	References []Reference `json:"references"`
	Categories []string    `json:"categories"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

func FreezeStoryDocument(value StoryDocument) StoryDocumentSnapshot {
	return StoryDocumentSnapshot{
		ID: value.ID, Revision: value.Revision, Title: value.Content.Title,
		Markdown:   value.Content.Markdown,
		References: append([]Reference{}, value.Content.References...),
		Categories: append([]string{}, value.Content.Categories...),
		CreatedAt:  value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func NormalizeStoryDocumentContent(value StoryDocumentContent) (StoryDocumentContent, error) {
	normalized, err := NormalizeCreatorContent(CreatorContent{Title: value.Title, References: value.References})
	if err != nil {
		return value, err
	}
	value.Title, value.References = normalized.Title, normalized.References
	value.SourceIdentifier = strings.TrimSpace(value.SourceIdentifier)
	if value.Title == "" || len([]rune(value.Markdown)) > 24000 || len(value.Categories) > 16 || len([]rune(value.SourceIdentifier)) > 128 {
		return value, fmt.Errorf("give the story a title and keep Markdown within 24,000 characters, categories within 16 and the source identifier within 128")
	}
	if value.Audience == "" {
		value.Audience = "private"
	}
	if value.Audience != "private" && value.Audience != "community" {
		return value, fmt.Errorf("choose private or community story audience")
	}
	categories, seen := []string{}, map[string]bool{}
	for _, category := range value.Categories {
		category = strings.TrimSpace(category)
		if category == "" || len([]rune(category)) > 80 {
			return value, fmt.Errorf("give each category a name within 80 characters")
		}
		if !seen[category] {
			categories = append(categories, category)
			seen[category] = true
		}
	}
	value.Categories = categories
	return value, nil
}

func normalizeStoryDocumentReferences(values []StoryDocumentReference) ([]StoryDocumentReference, error) {
	if len(values) > 16 {
		return nil, fmt.Errorf("keep story references within 16")
	}
	result, seen := []StoryDocumentReference{}, map[string]bool{}
	for _, value := range values {
		if value.DocumentID == "" || len(value.DocumentID) > 128 || strings.TrimSpace(value.DocumentID) != value.DocumentID || value.Revision < 1 || seen[value.DocumentID] {
			return nil, fmt.Errorf("pin one exact positive revision of each distinct story document")
		}
		seen[value.DocumentID] = true
		result = append(result, value)
	}
	return result, nil
}
