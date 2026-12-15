package main

import (
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type seedFile struct {
	RelativeToNow bool             `json:"relative_to_now,omitempty"`
	Articles      []domain.Article `json:"articles"`
}

// parseSeedArticles parses a -seed JSON file. When relative_to_now is true,
// timestamps are shifted uniformly so the newest demo timestamp sits one minute
// before now while preserving relative spacing. Historical snapshots without
// relative_to_now retain their exact timestamps unchanged.
func parseSeedArticles(raw []byte, now time.Time) ([]domain.Article, error) {
	var body seedFile
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if !body.RelativeToNow || len(body.Articles) == 0 {
		return body.Articles, nil
	}
	var anchor time.Time
	for _, article := range body.Articles {
		if article.PublishedAt.After(anchor) {
			anchor = article.PublishedAt
		}
		if article.RetrievedAt.After(anchor) {
			anchor = article.RetrievedAt
		}
	}
	if anchor.IsZero() {
		return body.Articles, nil
	}
	target := now.UTC().Add(-time.Minute).Truncate(time.Second)
	shift := target.Sub(anchor)
	shifted := make([]domain.Article, len(body.Articles))
	for i, article := range body.Articles {
		if !article.PublishedAt.IsZero() {
			article.PublishedAt = article.PublishedAt.Add(shift).UTC()
		}
		if !article.RetrievedAt.IsZero() {
			article.RetrievedAt = article.RetrievedAt.Add(shift).UTC()
		}
		shifted[i] = article
	}
	return shifted, nil
}
