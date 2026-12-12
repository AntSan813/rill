package api

import (
	"errors"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) importSources(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Articles []domain.Article `json:"articles"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Articles) == 0 || len(body.Articles) > 200 {
		apiError(w, 400, "invalid_articles", "Import 1-200 articles at a time")
		return
	}
	result, err := s.Store.Import(r.Context(), body.Articles, s.now())
	if err != nil {
		apiError(w, 400, "invalid_articles", err.Error())
		return
	}
	writeJSON(w, 200, result)
}

type FeedResult struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Articles     int    `json:"articles"`
	DroppedDates *int   `json:"dropped_dates,omitempty"`
	Error        string `json:"error,omitempty"`
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	result, err := s.RefreshSources(r.Context())
	if errors.Is(err, ErrSourcesUnavailable) {
		writeJSON(w, 502, map[string]any{"error": "sources_unavailable", "feeds": result.Feeds})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	status := 200
	for _, feed := range result.Feeds {
		if feed.Error != "" {
			status = 207
			break
		}
	}
	writeJSON(w, status, result)
}
func ValidateFeeds(values []feeds.Feed) error {
	if len(values) < 1 || len(values) > 12 {
		return fmt.Errorf("configure 1-12 feeds")
	}
	for _, feed := range values {
		if strings.TrimSpace(feed.Name) == "" {
			return fmt.Errorf("feed name is required")
		}
		if _, err := domain.CanonicalURL(feed.URL); err != nil {
			return err
		}
	}
	return nil
}
