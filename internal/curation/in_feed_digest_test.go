package curation

import (
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestInFeedMigrationDigestMatchesOnlyExactFormerExcerpt(t *testing.T) {
	body := strings.TrimSpace(strings.Repeat("Synthetic article detail. ", 180))
	before := domain.Article{ID: "report", URL: "https://news.example/article", Title: "Fictional report", Excerpt: string([]rune(body)[:4000]), PublishedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	for _, scenario := range []string{"matching", "mismatched-digest", "established-in-feed", "title", "date", "url", "empty-former-excerpt"} {
		t.Run(scenario, func(t *testing.T) {
			previous, current := before, before
			current.Excerpt = "Publisher summary."
			current.FullerEvidence = &domain.FullerEvidence{Status: "in_feed", Text: body, FeedExcerptSHA256: domain.SHA256Bytes([]byte(previous.Excerpt))}
			wantDevelopment := true
			switch scenario {
			case "matching":
				wantDevelopment = false
			case "mismatched-digest":
				current.FullerEvidence.FeedExcerptSHA256 = domain.SHA256Bytes([]byte("a different former excerpt"))
			case "established-in-feed":
				previous.FullerEvidence = &domain.FullerEvidence{Status: "in_feed"}
			case "title":
				current.Title += " corrected"
			case "date":
				current.PublishedAt = current.PublishedAt.Add(time.Hour)
			case "url":
				current.URL += "/replaced"
			case "empty-former-excerpt":
				previous.Excerpt = ""
				current.FullerEvidence.FeedExcerptSHA256 = domain.SHA256Bytes(nil)
				wantDevelopment = false
			}
			if development, _ := Development(current, domain.Story{Sources: []domain.Article{previous}}); development != wantDevelopment {
				t.Fatal("migration digest overrode exact identity/text guards", scenario, development)
			}
		})
	}
}
