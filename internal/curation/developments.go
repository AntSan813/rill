package curation

import (
	"github.com/AntSan813/rill/internal/domain"
	"strings"
)

// This is an inspectable text-change heuristic, not a semantic fact checker.
// Corrections to an existing report are conservatively treated as developments.
// Identical corroboration and changes in retrieval time never qualify.
func Development(article domain.Article, story domain.Story) (bool, string) {
	canonical := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	for _, source := range story.Sources {
		if source.ID == article.ID {
			if inFeedRepresentationChange(source, article) {
				return false, "Full in-feed text moved from the excerpt into a frozen capture"
			}
			if canonical(source.Title) == canonical(article.Title) && canonical(source.Excerpt) == canonical(article.Excerpt) {
				return false, "Source metadata changed; the reported text is unchanged"
			}
			return true, "An existing source corrected or expanded its reported text"
		}
	}
	if story.AcquisitionScope == article.AcquisitionScope {
		for _, source := range story.Sources {
			if sameCaptureURL(article, source) {
				return false, "Shares the same linked article as an existing report"
			}
		}
	}
	known := map[string]bool{}
	for _, source := range story.Sources {
		if canonical(source.Excerpt) == canonical(article.Excerpt) {
			return false, "Another source corroborates the same reported text"
		}
		for token := range Tokens(source.Title + " " + source.Excerpt) {
			known[token] = true
		}
	}
	current := Tokens(article.Title + " " + article.Excerpt)
	novel := 0
	for token := range current {
		if !known[token] {
			novel++
		}
	}
	if novel >= 3 && novel*5 >= len(current) {
		return true, "A new source adds substantial text not present in the existing evidence"
	}
	return false, "Added evidence has too little novel text to qualify as a development"
}

// The former parser put the longer feed body in the excerpt. Splitting that
// exact text into an article capture must not reopen already-heard coverage.
func inFeedRepresentationChange(previous, current domain.Article) bool {
	if current.FullerEvidence == nil || current.FullerEvidence.Status != "in_feed" || previous.FullerEvidence != nil && previous.FullerEvidence.Status == "in_feed" || previous.URL != current.URL || previous.Title != current.Title || !previous.PublishedAt.Equal(current.PublishedAt) {
		return false
	}
	if current.FullerEvidence.FeedExcerptSHA256 != "" {
		return domain.SHA256Bytes([]byte(previous.Excerpt)) == current.FullerEvidence.FeedExcerptSHA256
	}
	text := []rune(current.FullerEvidence.Text)
	legacy := string(text[:min(len(text), 4000)])
	canonical := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	return previous.Excerpt != "" && canonical(previous.Excerpt) == canonical(legacy)
}

func MatchesTopic(article domain.Article, topic domain.Topic) bool {
	if !topic.Enabled {
		return false
	}
	if len(topic.Keywords) == 0 {
		return true
	}
	text := " " + strings.ToLower(ClassificationText(article)) + " "
	for _, keyword := range topic.Keywords {
		keyword = strings.ToLower(strings.TrimSpace(keyword))
		if keyword == "" {
			continue
		}
		// Short words use token boundaries; longer phrases can match inflections.
		if len(keyword) <= 3 {
			if Tokens(text)[keyword] {
				return true
			}
		} else if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

// Topic rules retain the bounded feed body the former parser classified.
// Callers validate capture provenance or scope it to the origin connector.
func ClassificationText(article domain.Article) string {
	text := article.Excerpt
	if capture := article.FullerEvidence; capture != nil && capture.Status == "in_feed" {
		body := []rune(capture.Text)
		legacy := string(body[:min(len(body), 4000)])
		if len([]rune(legacy)) > len([]rune(text)) {
			text = legacy
		}
	}
	return article.Title + " " + text
}
