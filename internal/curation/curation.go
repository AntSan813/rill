package curation

import (
	"github.com/AntSan813/rill/internal/domain"
	"regexp"
	"strings"
	"time"
)

var words = regexp.MustCompile(`[\p{L}\p{N}]+`)
var stop = map[string]bool{"a": true, "an": true, "the": true, "and": true, "to": true, "of": true, "for": true, "in": true, "on": true, "with": true, "its": true, "is": true, "new": true, "it": true, "as": true, "by": true}

func Tokens(text string) map[string]bool {
	result := map[string]bool{}
	for _, word := range words.FindAllString(strings.ToLower(text), -1) {
		if !stop[word] && len([]rune(word)) > 1 {
			result[word] = true
		}
	}
	return result
}

func Similarity(a, b string) float64 {
	left, right := Tokens(a), Tokens(b)
	shared := 0
	for token := range left {
		if right[token] {
			shared++
		}
	}
	union := len(left) + len(right) - shared
	if union == 0 {
		return 0
	}
	return float64(shared) / float64(union)
}

// Match groups nearly identical event headlines. Topic labels alone cannot merge stories.
func Match(article domain.Article, stories []domain.Story) int {
	best, linked, score := -1, -1, 0.0
	for i, story := range stories {
		if !domain.SharedReporting(story) || story.MergedIntoStoryID != "" || story.AcquisitionScope != article.AcquisitionScope {
			continue
		}
		for _, source := range story.Sources {
			if source.ID == article.ID {
				return i
			}
			if linked < 0 && sameCaptureURL(article, source) {
				linked = i
			}
		}
		delta := article.PublishedAt.Sub(story.LatestPublishedAt)
		if delta < 0 {
			delta = -delta
		}
		if delta > 7*24*time.Hour {
			continue
		}
		candidate := Similarity(article.Title, story.Title)
		if candidate >= 0.78 && len(Tokens(article.Title)) >= 4 && candidate > score {
			best, score = i, candidate
		}
	}
	if linked >= 0 {
		return linked
	}
	return best
}

func sameCaptureURL(left, right domain.Article) bool {
	captureURL := left.CaptureURL()
	return captureURL != "" && left.AcquisitionScope == right.AcquisitionScope && captureURL == right.CaptureURL()
}

func Labels(title, excerpt string) []string {
	text := strings.ToLower(title + " " + excerpt)
	result := []string{"Technology"}
	groups := []struct {
		label string
		keys  []string
	}{
		{"AI", []string{" ai ", "artificial intelligence", "gemini", "chatgpt", "openai", "anthropic", "claude", "notebooklm"}},
		{"Models", []string{"model", "llm", "reasoning"}},
		{"Research", []string{"research", "paper", "benchmark", "study"}},
		{"Products", []string{"launch", "release", "introduc", "app", "feature"}},
		{"Policy", []string{"regulat", "legislation", "law", "safety", "govern"}},
		{"Business", []string{"funding", "acqui", "revenue", "invest", "company"}},
		{"Infrastructure", []string{"chip", "gpu", "datacenter", "data center", "compute", "hardware"}},
	}
	for _, group := range groups {
		for _, key := range group.keys {
			if strings.Contains(" "+text+" ", key) {
				result = append(result, group.label)
				break
			}
		}
	}
	return result
}
