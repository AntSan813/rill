package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

var ErrSourcesUnavailable = errors.New("all news sources are unavailable")

type RefreshResult struct {
	Feeds       []FeedResult       `json:"feeds"`
	Import      store.ImportResult `json:"import"`
	RefreshedAt time.Time          `json:"refreshed_at"`
}
type NewsStatus struct {
	Enabled           bool         `json:"enabled"`
	Refreshing        bool         `json:"refreshing"`
	Producing         bool         `json:"producing"`
	IntervalSeconds   int          `json:"interval_seconds"`
	LastAttempt       time.Time    `json:"last_attempt,omitzero"`
	LastSuccess       time.Time    `json:"last_success,omitzero"`
	NextCheck         time.Time    `json:"next_check,omitzero"`
	FeedErrors        []FeedResult `json:"feed_errors"`
	Error             string       `json:"error,omitempty"`
	ProductionError   string       `json:"production_error,omitempty"`
	ProductionBlock   string       `json:"production_block,omitempty"`
	ProductionRetryAt time.Time    `json:"production_retry_at,omitzero"`
}

func (s *Server) NewsStatus() NewsStatus {
	s.newsMu.RLock()
	defer s.newsMu.RUnlock()
	result := s.news
	result.FeedErrors = append([]FeedResult{}, s.news.FeedErrors...)
	return result
}

// RefreshSources is shared by the worker and administrative HTTP endpoint.
// Imports serialize; multiple listeners never trigger additional feed fetches.
func (s *Server) RefreshSources(parent context.Context) (RefreshResult, error) {
	if s.DynamicSources {
		return s.refreshCatalog(parent, true)
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	ctx = store.WithStoryMatchingBudget(ctx)
	now := s.now()
	result := RefreshResult{Feeds: make([]FeedResult, len(s.Feeds)), RefreshedAt: now}
	articles := make([][]domain.Article, len(s.Feeds))
	var wg sync.WaitGroup
	for i, feed := range s.Feeds {
		wg.Add(1)
		go func(i int, feed feeds.Feed) {
			defer wg.Done()
			values, err := s.FeedClient.Fetch(ctx, feed, now)
			result.Feeds[i] = FeedResult{Name: feed.Name, URL: feed.URL, Articles: len(values)}
			if err != nil {
				result.Feeds[i].Error = err.Error()
			} else if len(values) == 0 {
				result.Feeds[i].Error = "Feed contained no usable articles"
			}
			articles[i] = values
		}(i, feed)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	all := []domain.Article{}
	for i, feed := range result.Feeds {
		if feed.Error == "" {
			all = append(all, articles[i]...)
		}
	}
	if len(all) == 0 {
		return result, ErrSourcesUnavailable
	}
	var err error
	result.Import, err = s.Store.Import(ctx, all, now)
	if err == nil {
		s.Store.RetryStoryMatches(ctx, now)
	}
	return result, err
}

// SyncNews acquires, groups and classifies evidence without writing dialogue.
// Optional paid preparation runs separately so it cannot delay acquisition.
func (s *Server) SyncNews(ctx context.Context) {
	s.newsCycleMu.Lock()
	defer s.newsCycleMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.newsMu.Lock()
	s.news.Refreshing = true
	s.news.NextCheck = time.Time{}
	s.news.LastAttempt = s.now()
	s.news.Error = ""
	s.newsMu.Unlock()
	var result RefreshResult
	var err error
	if s.DynamicSources {
		result, err = s.refreshCatalog(ctx, false)
	} else {
		result, err = s.RefreshSources(ctx)
	}
	if ctx.Err() != nil {
		s.newsMu.Lock()
		s.news.Refreshing = false
		s.newsMu.Unlock()
		return
	}
	s.newsMu.Lock()
	s.news.Refreshing = false
	s.news.FeedErrors = []FeedResult{}
	for _, feed := range result.Feeds {
		if feed.Error != "" {
			s.news.FeedErrors = append(s.news.FeedErrors, feed)
		}
	}
	if err == nil && len(result.Feeds) > 0 {
		s.news.LastSuccess = s.now()
	} else if err != nil {
		s.news.Error = "News sources are temporarily unavailable. Existing reporting is still available."
	}
	s.newsMu.Unlock()
	if err != nil && s.Logger != nil {
		s.Logger.Warn("automatic source check failed", "failure_code", "source_refresh_failed")
	}
	s.wakeDeveloperPreparation()
}

// StartNews starts at most one worker, immediately checking sources and then
// waiting the configured interval after each finished cycle. Cancellation drains
// the worker; callers can wait on the returned channel before closing the store.
func (s *Server) StartNews(ctx context.Context, interval time.Duration) <-chan struct{} {
	done := make(chan struct{})
	s.newsMu.Lock()
	if interval <= 0 || s.news.Enabled {
		s.newsMu.Unlock()
		close(done)
		return done
	}
	s.news.Enabled = true
	s.newsWake = make(chan struct{}, 1)
	s.developerPreparationWake = make(chan struct{}, 1)
	preparationWake := s.developerPreparationWake
	s.news.IntervalSeconds = int(interval / time.Second)
	s.newsMu.Unlock()
	go func() {
		defer close(done)
		preparationCtx, cancelPreparation := context.WithCancel(ctx)
		preparationDone := make(chan struct{})
		go func() {
			defer close(preparationDone)
			s.runDeveloperPreparation(preparationCtx, interval, preparationWake)
		}()
		defer func() {
			cancelPreparation()
			<-preparationDone
			s.newsMu.Lock()
			s.news.Enabled = false
			s.news.Refreshing = false
			s.news.Producing = false
			s.news.NextCheck = time.Time{}
			s.newsMu.Unlock()
		}()
		for {
			s.SyncNews(ctx)
			if ctx.Err() != nil {
				return
			}
			delay := s.nextSourceDelay(ctx, interval)
			s.newsMu.Lock()
			s.news.NextCheck = s.now().Add(delay)
			s.newsMu.Unlock()
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-s.newsWake:
				timer.Stop()
			}
		}
	}()
	return done
}
