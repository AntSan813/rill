// Package storyjudgeeval compares frozen stories with human airtime ratings.
package storyjudgeeval

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
)

type Story struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Publisher   string        `json:"publisher"`
	PublishedAt time.Time     `json:"published_at"`
	Summary     string        `json:"summary"`
	URL         string        `json:"url"`
	Reports     []ReportInput `json:"reports,omitempty"`
}

// ReportInput preserves each station-permitted feed excerpt beside its optional
// captured article body. The production judge applies its own evidence budget.
type ReportInput struct {
	Publisher   string    `json:"publisher"`
	Title       string    `json:"title"`
	Excerpt     string    `json:"excerpt"`
	ArticleText string    `json:"article_text,omitempty"`
	URL         string    `json:"url"`
	PublishedAt time.Time `json:"published_at"`
}

const (
	// EvaluationTitleMaxRunes matches the existing frozen headline allowance.
	EvaluationTitleMaxRunes = 500
	// EvaluationPublisherMaxRunes keeps publisher metadata bounded for local inputs.
	EvaluationPublisherMaxRunes = 200
	// EvaluationExcerptMaxRunes preserves the production feed excerpt allowance.
	EvaluationExcerptMaxRunes = 4000
	// EvaluationURLMaxBytes permits ordinary article URLs without unbounded metadata.
	EvaluationURLMaxBytes = 2000
)

func validReport(publisher, title, excerpt, url string, published time.Time) error {
	if strings.TrimSpace(title) == "" || strings.TrimSpace(publisher) == "" || utf8.RuneCountInString(title) > EvaluationTitleMaxRunes || utf8.RuneCountInString(publisher) > EvaluationPublisherMaxRunes || utf8.RuneCountInString(excerpt) > EvaluationExcerptMaxRunes || len(url) > EvaluationURLMaxBytes || published.IsZero() {
		return fmt.Errorf("needs a title, publisher, publication time and bounded excerpt")
	}
	_, err := domain.CanonicalURL(url)
	return err
}

func LoadStories(data []byte) ([]Story, error) {
	var stories []Story
	if err := json.Unmarshal(data, &stories); err != nil {
		return nil, err
	}
	if len(stories) < 1 || len(stories) > 1000 {
		return nil, fmt.Errorf("stories requires an array of 1–1000 stories")
	}
	seen := map[string]bool{}
	for _, story := range stories {
		if story.ID == "" || len(story.ID) > 160 || strings.TrimSpace(story.ID) != story.ID || seen[story.ID] {
			return nil, fmt.Errorf("invalid or duplicate story ID %q", story.ID)
		}
		if len(story.Reports) == 0 {
			if err := validReport(story.Publisher, story.Title, story.Summary, story.URL, story.PublishedAt); err != nil {
				return nil, fmt.Errorf("story %q: %w", story.ID, err)
			}
		} else {
			if strings.TrimSpace(story.Title) == "" || utf8.RuneCountInString(story.Title) > EvaluationTitleMaxRunes || utf8.RuneCountInString(story.Summary) > EvaluationExcerptMaxRunes || story.PublishedAt.IsZero() {
				return nil, fmt.Errorf("story %q needs a title, publication time and bounded summary", story.ID)
			}
			for i, report := range story.Reports {
				if err := validReport(report.Publisher, report.Title, report.Excerpt, report.URL, report.PublishedAt); err != nil {
					return nil, fmt.Errorf("story %q report %d: %w", story.ID, i+1, err)
				}
				if utf8.RuneCountInString(report.ArticleText) > domain.FullerEvidenceTextLimit {
					return nil, fmt.Errorf("story %q report %d: article_text exceeds the captured evidence limit", story.ID, i+1)
				}
			}
		}
		seen[story.ID] = true
	}
	return stories, nil
}

func (story Story) Domain() domain.Story {
	sources := []domain.Article{{ID: story.ID, Title: story.Title, Publisher: story.Publisher, URL: story.URL, Excerpt: story.Summary, PublishedAt: story.PublishedAt, RetrievedAt: story.PublishedAt}}
	if len(story.Reports) > 0 {
		sources = make([]domain.Article, 0, len(story.Reports))
		for i, report := range story.Reports {
			article := domain.Article{ID: fmt.Sprintf("%s-report-%d", story.ID, i+1), Title: report.Title, Publisher: report.Publisher, URL: report.URL, Excerpt: report.Excerpt, PublishedAt: report.PublishedAt, RetrievedAt: report.PublishedAt}
			if report.ArticleText != "" {
				article.FullerEvidence = &domain.FullerEvidence{Status: "acquired", URL: report.URL, CheckedAt: report.PublishedAt, AcquiredAt: report.PublishedAt, Text: report.ArticleText}
			}
			sources = append(sources, article)
		}
	}
	return domain.Story{
		ID: story.ID, Title: story.Title, Summary: story.Summary,
		Version: 1, DevelopmentVersion: 1, ChangeKind: "new", Importance: 0.5,
		FirstSeen: story.PublishedAt, UpdatedAt: story.PublishedAt, LatestPublishedAt: story.PublishedAt,
		Sources: sources,
	}
}

func LoadRatings(data []byte, stories []Story) (map[string]string, error) {
	var ratings map[string]string
	if err := json.Unmarshal(data, &ratings); err != nil {
		return nil, err
	}
	if ratings == nil {
		return nil, fmt.Errorf("ratings requires an object mapping story ID to skip, mention, segment or deep")
	}
	known := map[string]bool{}
	for _, story := range stories {
		known[story.ID] = true
	}
	for id, rating := range ratings {
		if !known[id] {
			return nil, fmt.Errorf("rating references unknown story ID %q", id)
		}
		rating = strings.ToLower(strings.TrimSpace(rating))
		if rating == "deep dive" {
			rating = "deep"
		}
		if !validWeight(rating) {
			return nil, fmt.Errorf("rating for %q must be skip, mention, segment or deep", id)
		}
		ratings[id] = rating
	}
	return ratings, nil
}

func validWeight(weight string) bool {
	return weight == "skip" || weight == "mention" || weight == "segment" || weight == "deep"
}
