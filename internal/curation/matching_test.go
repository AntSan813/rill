package curation_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

func TestMatchCandidatesRealPairs(t *testing.T) {
	var fixture struct {
		Articles map[string]domain.Article `json:"articles"`
		Pairs    []struct {
			Event string   `json:"event"`
			IDs   []string `json:"article_ids"`
		} `json:"pairs"`
	}
	raw, err := os.ReadFile("testdata/story_matching.json")
	if err != nil || json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("cannot read frozen local fixture", err)
	}
	for _, pair := range fixture.Pairs {
		t.Run(pair.Event, func(t *testing.T) {
			for direction := range 2 {
				incoming := fixture.Articles[pair.IDs[direction]]
				other := fixture.Articles[pair.IDs[1-direction]]
				pool := []domain.Story{}
				for id, article := range fixture.Articles {
					if id != incoming.ID {
						pool = append(pool, domain.Story{ID: id, Title: article.Title, Summary: article.Excerpt, LatestPublishedAt: article.PublishedAt, Sources: []domain.Article{article}})
					}
				}
				if curation.Match(incoming, pool) != -1 {
					t.Fatal("fixture does not reproduce today's matching gap")
				}
				candidates := curation.MatchCandidates(incoming, pool)
				found := false
				for _, candidate := range candidates {
					found = found || candidate.ID == other.ID
				}
				if !found || len(candidates) > 8 {
					t.Fatalf("direction %d: same-event candidate missing from bounded shortlist: %+v", direction, candidates)
				}
			}
		})
	}
}

func TestMatchCandidatesScopeTimeOriginAndStableRanking(t *testing.T) {
	at := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
	article := domain.Article{ID: "new", Title: "Atlas robotics rollout", Excerpt: "Atlas releases Nighthawk for surgical simulation", PublishedAt: at, AcquisitionScope: "alice"}
	pool := []domain.Story{}
	for _, test := range []struct {
		id, scope, origin string
		age               time.Duration
	}{
		{"valid", "alice", "", 24 * time.Hour},
		{"edge", "alice", domain.OriginReported, 7 * 24 * time.Hour},
		{"old", "alice", "", 7*24*time.Hour + time.Second},
		{"future", "alice", "", -7*24*time.Hour - time.Second},
		{"catalog", "", "", 0},
		{"bob", "bob", "", 0},
		{"creator", "alice", domain.OriginCreator, 0},
		{"frame", "alice", domain.OriginFrame, 0},
	} {
		pool = append(pool, domain.Story{ID: test.id, AcquisitionScope: test.scope, Origin: test.origin, Title: article.Title, Summary: article.Excerpt, LatestPublishedAt: at.Add(-test.age)})
	}
	ids := func(stories []domain.Story) []string {
		result := []string{}
		for _, story := range stories {
			result = append(result, story.ID)
		}
		return result
	}
	want := []string{"valid", "edge"}
	if got := ids(curation.MatchCandidates(article, pool)); !reflect.DeepEqual(got, want) {
		t.Fatalf("scope, time or origin escaped: %v", got)
	}
	for i, j := 0, len(pool)-1; i < j; i, j = i+1, j-1 {
		pool[i], pool[j] = pool[j], pool[i]
	}
	if got := ids(curation.MatchCandidates(article, pool)); !reflect.DeepEqual(got, want) {
		t.Fatalf("input order changed candidates: %v", got)
	}
}

func TestMatchCandidatesRareProductOutranksBrandAndLinks(t *testing.T) {
	at := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
	article := domain.Article{Title: "Google unveils Nighthawk", Excerpt: "https://launch.example/announcement?utm_source=rss", PublishedAt: at}
	pool := []domain.Story{}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		pool = append(pool, domain.Story{ID: id, Title: "Google releases products", LatestPublishedAt: at})
	}
	pool = append(pool, domain.Story{ID: "product", Title: "Nighthawk arrives for developers", LatestPublishedAt: at})
	pool = append(pool, domain.Story{ID: "link", Title: "Private notes", Sources: []domain.Article{{URL: "https://launch.example/announcement"}}, LatestPublishedAt: at})
	candidates := curation.MatchCandidates(article, pool)
	if len(candidates) != domain.StoryMatchCandidateLimit || candidates[0].ID != "link" || candidates[1].ID != "product" {
		t.Fatalf("distinctive product/link lost behind common brand: %+v", candidates)
	}
	if got := curation.MatchCandidates(domain.Article{Title: "Underwater archaeology artifacts", PublishedAt: at}, pool); len(got) != 0 {
		t.Fatalf("unrelated reporting acquired candidates: %+v", got)
	}
}

func TestSavedMatchRevalidatesDecision(t *testing.T) {
	at := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
	confidence := .95
	article := domain.Article{ID: "report", AcquisitionScope: "alice", PublishedAt: at}
	story := domain.Story{ID: "candidate", AcquisitionScope: "alice", LatestPublishedAt: at}
	decision := domain.StoryMatchDecision{ArticleID: article.ID, EvidenceKey: curation.MatchEvidenceKey(article), AcquisitionScope: "alice", CandidateIDs: []string{story.ID}, StoryID: story.ID, Status: "matched", Confidence: &confidence}
	if curation.SavedMatchIndex(article, []domain.Story{story}, decision) != 0 {
		t.Fatal("valid decision rejected")
	}
	for _, test := range []struct {
		name string
		edit func(*domain.Story, *domain.StoryMatchDecision)
	}{
		{"other report", func(_ *domain.Story, d *domain.StoryMatchDecision) { d.ArticleID = "other" }},
		{"changed report", func(_ *domain.Story, d *domain.StoryMatchDecision) { d.EvidenceKey = "obsolete" }},
		{"other receipt scope", func(_ *domain.Story, d *domain.StoryMatchDecision) { d.AcquisitionScope = "bob" }},
		{"other story scope", func(s *domain.Story, _ *domain.StoryMatchDecision) { s.AcquisitionScope = "bob" }},
		{"old candidate", func(s *domain.Story, _ *domain.StoryMatchDecision) { s.LatestPublishedAt = at.Add(-8 * 24 * time.Hour) }},
		{"creator", func(s *domain.Story, _ *domain.StoryMatchDecision) { s.Origin = domain.OriginCreator }},
		{"missing candidate", func(_ *domain.Story, d *domain.StoryMatchDecision) { d.CandidateIDs = nil }},
		{"low confidence", func(_ *domain.Story, d *domain.StoryMatchDecision) { low := .84; d.Confidence = &low }},
		{"pending", func(_ *domain.Story, d *domain.StoryMatchDecision) { d.Status = "pending" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, d := story, decision
			test.edit(&s, &d)
			if curation.SavedMatchIndex(article, []domain.Story{s}, d) != -1 {
				t.Fatal("unsafe receipt applied")
			}
		})
	}
}
