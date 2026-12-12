package curation_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

func TestLinkedArticleMatchAndDevelopmentBothArrivalOrders(t *testing.T) {
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	article := domain.Article{ID: "article", URL: "https://news.example/announcement", AcquisitionScope: "owner", Title: "A synthetic laboratory unveils a battery", Excerpt: "A detailed original announcement about battery research.", PublishedAt: at.Add(-30 * 24 * time.Hour)}
	post := domain.Article{ID: "post", URL: "https://bsky.app/profile/did:web:news.example/post/3synthetic", AcquisitionScope: "owner", Type: "post", LinkedURL: article.URL, Title: "Storage breakthrough reaches production", Excerpt: "New independently worded promotion uses entirely distinct terms.", PublishedAt: at}
	for _, test := range []struct {
		name               string
		incoming, existing domain.Article
	}{
		{"article first", post, article},
		{"post first", article, post},
	} {
		t.Run(test.name, func(t *testing.T) {
			story := domain.Story{ID: "existing", AcquisitionScope: "owner", Title: test.existing.Title, LatestPublishedAt: test.existing.PublishedAt, Sources: []domain.Article{test.existing}}
			if got := curation.Match(test.incoming, []domain.Story{story}); got != 0 {
				t.Fatal("same article should match without title or age heuristics", got)
			}
			development, reason := curation.Development(test.incoming, story)
			if development || reason != "Shares the same linked article as an existing report" {
				t.Fatal("article promotion manufactured a development", development, reason)
			}
		})
	}
}

func TestLinkedArticleMatchScopeAndIdentityGuards(t *testing.T) {
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	post := domain.Article{ID: "post", AcquisitionScope: "alice", Type: "post", URL: "https://bsky.app/profile/did:web:alice.example/post/3synthetic", LinkedURL: "https://news.example/announcement", Title: "Completely distinct headline", Excerpt: "One two three four five", PublishedAt: at}
	article := domain.Article{ID: "article", AcquisitionScope: "alice", URL: post.LinkedURL, Title: "Fictional observatory discovers a planet", Excerpt: "Six seven eight nine ten", PublishedAt: at}
	for _, test := range []struct {
		name string
		edit func(*domain.Story)
	}{
		{"other story scope", func(s *domain.Story) { s.AcquisitionScope = "bob" }},
		{"other report scope", func(s *domain.Story) { s.Sources[0].AcquisitionScope = "bob" }},
		{"creator", func(s *domain.Story) { s.Origin = domain.OriginCreator }},
		{"merged", func(s *domain.Story) { s.MergedIntoStoryID = "replacement" }},
		{"different capture", func(s *domain.Story) { s.Sources[0].URL += "-other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			story := domain.Story{ID: "existing", AcquisitionScope: "alice", Title: article.Title, LatestPublishedAt: at, Sources: []domain.Article{article}}
			test.edit(&story)
			if got := curation.Match(post, []domain.Story{story}); got != -1 {
				t.Fatal("capture URL bypassed story eligibility or scope", got)
			}
			if test.name == "other story scope" || test.name == "other report scope" {
				if development, reason := curation.Development(post, story); !development || reason == "Shares the same linked article as an existing report" {
					t.Fatal("capture URL crossed scope in development decision", development, reason)
				}
			}
		})
	}
	text := post
	text.LinkedURL = ""
	otherText := text
	otherText.ID, otherText.URL, otherText.Title = "other", "https://bsky.app/profile/did:web:alice.example/post/other", article.Title
	if got := curation.Match(text, []domain.Story{{AcquisitionScope: "alice", Sources: []domain.Article{otherText}}}); got != -1 {
		t.Fatal("two empty capture URLs joined text posts", got)
	}
}

func TestLinkedArticleRulePreservesExactReportCorrectionAndMatch(t *testing.T) {
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for _, kind := range []string{"", "post"} {
		t.Run("type="+kind, func(t *testing.T) {
			previous := domain.Article{ID: "same-report", Type: kind, URL: "https://news.example/report", LinkedURL: "https://news.example/article", Title: "An original report", Excerpt: "Original publication text", PublishedAt: at}
			if kind == "" {
				previous.LinkedURL = ""
			}
			current := previous
			current.Excerpt = "Corrected publication text includes the actual release date."
			story := domain.Story{ID: "assigned", Sources: []domain.Article{previous}, LatestPublishedAt: at}
			if development, _ := curation.Development(current, story); !development {
				t.Fatal("same report correction was suppressed by its capture URL")
			}
			other := previous
			other.ID = "other-report"
			corroboration := domain.Story{ID: "earlier", Sources: []domain.Article{other}}
			if got := curation.Match(current, []domain.Story{corroboration, story}); got != 1 {
				t.Fatal("capture match replaced exact report assignment", got)
			}
		})
	}
}
