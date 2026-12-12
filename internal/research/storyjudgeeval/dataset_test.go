package storyjudgeeval

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func testStories() []Story {
	at := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	return []Story{
		{ID: "s1", Title: "Research result", Publisher: "Example Press", Summary: "Researchers reported a bounded result.", URL: "https://example.invalid/research", PublishedAt: at},
		{ID: "s2", Title: "Event tickets", Publisher: "Example Press", Summary: "Register now.", URL: "https://example.invalid/tickets", PublishedAt: at},
	}
}

func TestLoadStoriesPreservesFrozenReporting(t *testing.T) {
	input := testStories()
	raw, _ := json.Marshal(input)
	stories, err := LoadStories(raw)
	if err != nil {
		t.Fatal(err)
	}
	story := stories[0].Domain()
	if len(stories) != 2 || story.ID != input[0].ID || story.Title != input[0].Title || story.Summary != input[0].Summary || story.LatestPublishedAt != input[0].PublishedAt || story.Development() != 1 || len(story.Sources) != 1 || story.Sources[0].Publisher != input[0].Publisher || story.Sources[0].URL != input[0].URL || story.Sources[0].Excerpt != input[0].Summary || story.Importance != 0.5 {
		t.Fatalf("frozen report changed: %+v", story)
	}
}

func TestLoadStoriesBuildsFrozenMultiReportEvidence(t *testing.T) {
	raw := []byte(`[{"id":"multi","title":"A new court rule","published_at":"2026-10-13T12:00:00Z","summary":"The rule takes effect next year.","reports":[{"publisher":"Example Press","title":"Court approves rule","excerpt":"The court approved a rule.","article_text":"The rule takes effect in January, according to the court.","url":"https://example.invalid/court","published_at":"2026-10-13T10:00:00Z"},{"publisher":"Other Press","title":"Who the rule affects","excerpt":"Small companies are affected.","url":"https://other.invalid/rule","published_at":"2026-10-13T11:00:00Z"}]}]`)
	stories, err := LoadStories(raw)
	if err != nil {
		t.Fatal(err)
	}
	story := stories[0].Domain()
	if len(story.Sources) != 2 || story.Sources[0].Publisher != "Example Press" || story.Sources[1].Publisher != "Other Press" || story.Sources[0].ID == story.Sources[1].ID {
		t.Fatalf("frozen reports lost their identities: %+v", story.Sources)
	}
	first := story.Sources[0]
	if first.Excerpt != "The court approved a rule." || first.PublishedAt.Format(time.RFC3339) != "2026-10-13T10:00:00Z" || first.FullerEvidence == nil || !first.FullerEvidence.HasText() || first.FullerEvidence.Text != "The rule takes effect in January, according to the court." || first.FullerEvidence.URL != first.URL {
		t.Fatalf("full article replaced or lost the original feed evidence: %+v", first)
	}
	if story.Sources[1].FullerEvidence != nil {
		t.Fatal("excerpt-only report gained article evidence")
	}
}

func TestMultiReportInputValidatesEvidenceWithoutTruncatingIt(t *testing.T) {
	for _, item := range []struct {
		name string
		edit func(*ReportInput)
	}{
		{"missing publisher", func(report *ReportInput) { report.Publisher = " " }},
		{"missing title", func(report *ReportInput) { report.Title = " " }},
		{"missing publication", func(report *ReportInput) { report.PublishedAt = time.Time{} }},
		{"invalid URL", func(report *ReportInput) { report.URL = "file:///private" }},
		{"long excerpt", func(report *ReportInput) { report.Excerpt = strings.Repeat("x", EvaluationExcerptMaxRunes+1) }},
		{"long article", func(report *ReportInput) { report.ArticleText = strings.Repeat("x", domain.FullerEvidenceTextLimit+1) }},
	} {
		t.Run(item.name, func(t *testing.T) {
			stories := testStories()
			stories[0].Reports = []ReportInput{{Publisher: "Frozen Press", Title: "Full report", Excerpt: "Feed excerpt", ArticleText: "Captured evidence", URL: "https://example.invalid/report", PublishedAt: stories[0].PublishedAt}}
			item.edit(&stories[0].Reports[0])
			raw, _ := json.Marshal(stories)
			if _, err := LoadStories(raw); err == nil {
				t.Fatal("invalid multi-report evidence was accepted")
			}
		})
	}
	stories := testStories()
	stories[0].Reports = []ReportInput{{Publisher: "Frozen Press", Title: "Full report", Excerpt: strings.Repeat("é", EvaluationExcerptMaxRunes), ArticleText: strings.Repeat("é", domain.FullerEvidenceTextLimit), URL: "https://example.invalid/report", PublishedAt: stories[0].PublishedAt}}
	raw, _ := json.Marshal(stories)
	loaded, err := LoadStories(raw)
	if err != nil || loaded[0].Domain().Sources[0].FullerEvidence.Text != stories[0].Reports[0].ArticleText {
		t.Fatal("evidence at the existing capture limit was truncated or refused", err)
	}
}

func TestLoadStoriesRejectsInvalidOrDuplicateReporting(t *testing.T) {
	for _, item := range []struct {
		name string
		edit func([]Story) []Story
	}{
		{"empty array", func(stories []Story) []Story { return nil }},
		{"duplicate IDs", func(stories []Story) []Story { stories[1].ID = stories[0].ID; return stories }},
		{"blank title", func(stories []Story) []Story { stories[0].Title = " "; return stories }},
		{"blank publisher", func(stories []Story) []Story { stories[0].Publisher = ""; return stories }},
		{"missing publication", func(stories []Story) []Story { stories[0].PublishedAt = time.Time{}; return stories }},
		{"invalid URL", func(stories []Story) []Story { stories[0].URL = "file:///private"; return stories }},
		{"oversized summary", func(stories []Story) []Story { stories[0].Summary = strings.Repeat("x", 4001); return stories }},
	} {
		t.Run(item.name, func(t *testing.T) {
			raw, _ := json.Marshal(item.edit(testStories()))
			if _, err := LoadStories(raw); err == nil {
				t.Fatal("invalid story dataset was accepted")
			}
		})
	}
	if _, err := LoadStories([]byte(`{"stories":[]}`)); err == nil {
		t.Fatal("accepted the wrong dataset shape")
	}
}

func TestRatingsNormalizeNamedLevelsAndRejectInvalidLabels(t *testing.T) {
	ratings, err := LoadRatings([]byte(`{"s1":" Deep Dive ","s2":"SKIP"}`), testStories())
	if err != nil || ratings["s1"] != "deep" || ratings["s2"] != "skip" {
		t.Fatal("human labels changed", ratings, err)
	}
	for _, raw := range []string{`null`, `[]`, `{"unknown":"skip"}`, `{"s1":"maybe"}`, `{"s1":3}`} {
		if _, err := LoadRatings([]byte(raw), testStories()); err == nil {
			t.Fatal("invalid ratings were accepted", raw)
		}
	}
}
