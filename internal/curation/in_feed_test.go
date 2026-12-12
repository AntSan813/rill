package curation

import (
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestInFeedRepresentationMigrationDoesNotManufactureDevelopment(t *testing.T) {
	body := strings.TrimSpace(strings.Repeat("Synthetic article detail. ", 300))
	before := domain.Article{ID: "report", URL: "https://news.example/article", Title: "Fictional research", PublishedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC), Excerpt: string([]rune(body)[:4000])}
	after := before
	after.Excerpt = "Publisher summary."
	after.FullerEvidence = &domain.FullerEvidence{Status: "in_feed", Text: body}
	for _, status := range []string{"", "acquired"} {
		previous := before
		if status != "" {
			previous.FullerEvidence = &domain.FullerEvidence{Status: status, Text: "Frozen web capture"}
		}
		story := domain.Story{Sources: []domain.Article{previous}, Summary: previous.Excerpt, LatestPublishedAt: previous.PublishedAt}
		if development, _ := Development(after, story); development {
			t.Fatal("parser representation change became a development", status)
		}
		attached := AttachReport(story, after, false)
		if attached.Summary != after.Excerpt || attached.LatestPublishedAt != story.LatestPublishedAt || story.Summary != before.Excerpt {
			t.Fatal("display summary did not migrate without freshness/history changes", attached, story)
		}
	}
	for _, scenario := range []string{"title", "date", "url", "body", "short-old-excerpt", "established-in-feed-summary"} {
		t.Run(scenario, func(t *testing.T) {
			previous, current := before, after
			copy := *after.FullerEvidence
			current.FullerEvidence = &copy
			switch scenario {
			case "title":
				current.Title += " corrected"
			case "date":
				current.PublishedAt = current.PublishedAt.Add(time.Hour)
			case "url":
				current.URL += "/replaced"
			case "body":
				current.FullerEvidence.Text = "Changed evidence. " + body
			case "short-old-excerpt":
				previous.Excerpt = "Synthetic article detail."
			case "established-in-feed-summary":
				previous = after
				current.Excerpt = "A genuinely corrected publisher summary."
			}
			if development, _ := Development(current, domain.Story{Sources: []domain.Article{previous}}); !development {
				t.Fatal("real report change was hidden by migration exception", scenario)
			}
		})
	}
}
