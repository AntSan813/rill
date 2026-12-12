package curation

import (
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/AntSan813/rill/internal/domain"
)

func BestMatch(candidates []domain.StoryMatchCandidate) int {
	best := -1
	for i, candidate := range candidates {
		if candidate.PSameEvent != nil && (best < 0 || *candidate.PSameEvent > *candidates[best].PSameEvent) {
			best = i
		}
	}
	return best
}

func MatchStatus(p, threshold float64) string {
	if p >= threshold {
		return "matched"
	}
	if p >= domain.StoryMatchShadowThreshold {
		return "low_confidence"
	}
	return "none"
}

var matchingLinks = regexp.MustCompile(`https?://[^\s<>"\[\]]+`)

// MatchCandidateEligible shares the scope/time guard between shortlisting and
// applying a saved decision; authored stories and narrative frames stay out.
func MatchCandidateEligible(article domain.Article, story domain.Story) bool {
	delta := article.PublishedAt.Sub(story.LatestPublishedAt)
	return domain.SharedReporting(story) && story.MergedIntoStoryID == "" && story.AcquisitionScope == article.AcquisitionScope && delta >= -7*24*time.Hour && delta <= 7*24*time.Hour
}

type matchingTerms struct {
	tokens map[string]bool
	names  map[string]bool
	links  map[string]bool
}

func reportMatchingTerms(title, excerpt, link string) matchingTerms {
	text := title + " " + excerpt
	terms := matchingTerms{tokens: Tokens(text), names: map[string]bool{}, links: map[string]bool{}}
	for _, word := range words.FindAllString(text, -1) {
		key := strings.ToLower(word)
		if terms.tokens[key] && len([]rune(word)) >= 3 && unicode.IsUpper([]rune(word)[0]) {
			terms.names[key] = true
		}
	}
	for _, raw := range append(matchingLinks.FindAllString(excerpt, -1), link) {
		canonical, err := domain.CanonicalURL(strings.TrimRight(raw, ".,;:!?)"))
		if err != nil {
			continue
		}
		u, _ := url.Parse(canonical)
		if u.Path != "" && u.Path != "/" {
			terms.links[canonical] = true
			// Product names may appear only in an announcement's URL (SynthID).
			for token := range Tokens(u.Path) {
				if len([]rune(token)) >= 4 {
					terms.tokens[token] = true
				}
			}
		}
	}
	return terms
}

func storyMatchingTerms(story domain.Story) matchingTerms {
	terms := reportMatchingTerms(story.Title, story.Summary, "")
	for _, report := range story.Sources {
		if report.AcquisitionScope != story.AcquisitionScope {
			continue
		}
		part := reportMatchingTerms(report.Title, report.Excerpt, report.URL)
		for token := range part.tokens {
			terms.tokens[token] = true
		}
		for token := range part.names {
			terms.names[token] = true
		}
		for link := range part.links {
			terms.links[link] = true
		}
	}
	return terms
}

// MatchCandidates is a recall shortlist, never an event-identity decision.
// Rare shared terms outrank a common company name; the model must distinguish
// two announcements by that company even when both reach the shortlist.
func MatchCandidates(article domain.Article, stories []domain.Story) []domain.Story {
	terms := reportMatchingTerms(article.Title, article.Excerpt, article.URL)
	type scored struct {
		story domain.Story
		terms matchingTerms
		score float64
	}
	pool := []scored{}
	frequency := map[string]int{}
	for _, story := range stories {
		if !MatchCandidateEligible(article, story) {
			continue
		}
		candidate := scored{story: story, terms: storyMatchingTerms(story)}
		pool = append(pool, candidate)
		for token := range candidate.terms.tokens {
			frequency[token]++
		}
	}
	eligible := []scored{}
	for _, candidate := range pool {
		plausible := false
		for token := range terms.tokens {
			named := terms.names[token] || candidate.terms.names[token]
			if !candidate.terms.tokens[token] || len([]rune(token)) < 4 && !named {
				continue
			}
			rare := frequency[token]*4 <= len(pool)+3
			if !rare && !named {
				continue
			}
			plausible = true
			candidate.score += math.Log(1 + float64(len(pool))/float64(frequency[token]))
			if named {
				candidate.score += 0.5
			}
		}
		for link := range terms.links {
			if candidate.terms.links[link] {
				plausible = true
				candidate.score += 8
			}
		}
		similarity := Similarity(article.Title, candidate.story.Title)
		if similarity >= 0.12 {
			plausible = true
			candidate.score += similarity * 3
		}
		if plausible {
			eligible = append(eligible, candidate)
		}
	}
	sort.Slice(eligible, func(i, j int) bool {
		if eligible[i].score != eligible[j].score {
			return eligible[i].score > eligible[j].score
		}
		if !eligible[i].story.LatestPublishedAt.Equal(eligible[j].story.LatestPublishedAt) {
			return eligible[i].story.LatestPublishedAt.After(eligible[j].story.LatestPublishedAt)
		}
		return eligible[i].story.ID < eligible[j].story.ID
	})
	result := []domain.Story{}
	for _, candidate := range eligible[:min(len(eligible), domain.StoryMatchCandidateLimit)] {
		result = append(result, candidate.story)
	}
	return result
}

func SavedMatchIndex(article domain.Article, stories []domain.Story, decision domain.StoryMatchDecision) int {
	threshold := decision.EffectiveThreshold()
	if decision.ArticleID != article.ID || decision.EvidenceKey != MatchEvidenceKey(article) || decision.AcquisitionScope != article.AcquisitionScope || decision.Status != "matched" || decision.StoryID == "" || decision.Confidence == nil || *decision.Confidence < threshold || threshold < domain.StoryMatchShadowThreshold || math.IsNaN(threshold) || *decision.Confidence > 1 || math.IsNaN(*decision.Confidence) {
		return -1
	}
	for _, id := range decision.CandidateIDs {
		if id == decision.StoryID {
			for i, story := range stories {
				if story.ID == id && MatchCandidateEligible(article, story) {
					return i
				}
			}
		}
	}
	return -1
}

func MatchEvidenceKey(article domain.Article) string {
	return domain.Hash("story-match-evidence-v1", article.URL, article.Title, article.Excerpt, article.Publisher, article.PublishedAt.UTC().Format(time.RFC3339Nano))
}

// AttachReport preserves one report per canonical ID and the existing text
// development decision. Preflight and transactional import use it identically.
func AttachReport(story domain.Story, report domain.Article, development bool) domain.Story {
	story.Sources = append([]domain.Article{}, story.Sources...)
	found := false
	for i, previous := range story.Sources {
		if previous.ID == report.ID {
			if inFeedRepresentationChange(previous, report) && story.Summary == previous.Excerpt {
				story.Summary = report.Excerpt
			}
			story.Sources[i], found = report, true
			break
		}
	}
	if !found {
		story.Sources = append(story.Sources, report)
	}
	if development {
		story.Title, story.Summary = report.Title, report.Excerpt
		if story.LatestPublishedAt.IsZero() || report.PublishedAt.After(story.LatestPublishedAt) {
			story.LatestPublishedAt = report.PublishedAt
		}
	}
	return story
}
