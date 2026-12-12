package api

import (
	"context"
	"errors"
	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"sort"
	"sync"
	"time"
)

func (s *Server) refreshCatalog(parent context.Context, force bool) (RefreshResult, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	now := s.now()
	result := RefreshResult{Feeds: []FeedResult{}, RefreshedAt: now}
	settings, err := s.Store.DeveloperSettings(parent)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(settings.CatalogRefreshSeconds)*time.Second)
	defer cancel()
	ctx = store.WithStoryMatchingBudget(ctx)
	ctx = feeds.WithFullerEvidenceBudget(ctx, s.FeedClient.ArticleLimits)
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return result, err
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		return result, err
	}
	connections, err := s.Store.Connections(ctx)
	if err != nil {
		return result, err
	}
	enabledTopics := map[string]bool{}
	for _, topic := range topics {
		enabledTopics[topic.ID] = topic.Enabled
	}
	type fetchJob struct {
		source      domain.Source
		connections []domain.Connection
		dueAt       time.Time
	}
	jobs := []fetchJob{}
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		if err := s.ownerCapability(ctx, source.OwnerID, plans.CreateSources); err != nil {
			continue
		}
		due := []domain.Connection{}
		for _, conn := range connections {
			if conn.SourceID == source.ID && activeSourceConnection(conn, enabledTopics) && (force || !conn.NextDue.After(now)) {
				due = append(due, conn)
			}
		}
		// Topic schedules may be offset or added during an hour. Apply the
		// Website floor to the source without consuming slower connections.
		if now.Before(sourcePollFloor(source, connections)) {
			continue
		}
		if len(due) > 0 {
			dueAt := due[0].NextDue
			for _, conn := range due[1:] {
				if conn.NextDue.Before(dueAt) {
					dueAt = conn.NextDue
				}
			}
			jobs = append(jobs, fetchJob{source: source, connections: due, dueAt: dueAt})
		}
	}
	if len(jobs) == 0 {
		return result, nil
	}
	// Unattempted/oldest due connections get the next available slot. Reserving
	// their next due time in BeginFetch preserves fairness across short cycles.
	// Rotate tied sources past the preceding cycle's first batch so slow feeds
	// cannot repeatedly exhaust the capture window before later feeds start.
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].dueAt.Equal(jobs[j].dueAt) {
			iAfter := jobs[i].source.ID > s.refreshSourceCursor
			jAfter := jobs[j].source.ID > s.refreshSourceCursor
			if iAfter != jAfter {
				return iAfter
			}
			return jobs[i].source.ID < jobs[j].source.ID
		}
		return jobs[i].dueAt.Before(jobs[j].dueAt)
	})
	registry := s.sourceConnectors()
	result.Feeds = make([]FeedResult, len(jobs))
	imports := make([]store.ImportResult, len(jobs))
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	// A bounded batch prevents a large catalog from opening unbounded connections.
	semaphore := make(chan struct{}, 4)
	for i, job := range jobs {
		result.Feeds[i] = FeedResult{Name: job.source.Name, URL: job.source.URL}
		// Admit in sorted order, rather than racing all goroutines for a slot.
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			errs[i] = ctx.Err()
			result.Feeds[i].Error = ctx.Err().Error()
			continue
		}
		if i < cap(semaphore) {
			s.refreshSourceCursor = job.source.ID
		}
		wg.Add(1)
		go func(i int, job fetchJob) {
			defer wg.Done()
			release := sync.OnceFunc(func() { <-semaphore })
			defer release()
			feed := FeedResult{Name: job.source.Name, URL: job.source.URL}
			if err := s.ownerCapability(ctx, job.source.OwnerID, plans.CreateSources); err != nil {
				errs[i], feed.Error = err, err.Error()
				result.Feeds[i] = feed
				return
			}
			run, err := s.Store.BeginFetch(ctx, job.source, job.connections, now)
			if err != nil {
				errs[i] = err
				feed.Error = "Could not record the fetch attempt"
				result.Feeds[i] = feed
				return
			}
			fetchCtx, cancelFetch := context.WithTimeout(ctx, feeds.FeedRequestTimeout)
			observedAt := s.now()
			fetched, fetchErr := registry.Fetch(fetchCtx, job.source, observedAt)
			values := fetched.Reports
			run.DroppedDates = &fetched.DroppedDates
			if fetchErr == nil {
				fetchErr = fetchCtx.Err()
			}
			cancelFetch()
			// Article pacing and matching must not occupy a feed-fetch slot or
			// inherit the source's network deadline.
			release()
			if fetchErr == nil {
				values, fetchErr = (acquisition.Enricher{Client: s.FeedClient, EvidenceCache: s.Store}).EnrichReports(ctx, job.source, values)
			}
			feed.Articles = len(values)
			feed.DroppedDates = run.DroppedDates
			run.Reports = len(values)
			if fetchErr == nil {
				fetchErr = s.ownerCapability(ctx, job.source.OwnerID, plans.CreateSources)
				if fetchErr == nil {
					imports[i], fetchErr = s.Store.ImportSource(ctx, job.source, job.connections, values, run.ID, s.now())
				}
			}
			run.Status = "success"
			if fetchErr != nil {
				run.Status = "error"
				run.Error = fetchErr.Error()
				if len(run.Error) > 500 {
					run.Error = run.Error[:500]
				}
				feed.Error = run.Error
				if errors.Is(fetchErr, store.ErrConflict) {
					run.Status = "superseded"
					run.Error = "Source configuration changed during the fetch; stale results were discarded"
					feed.Error = run.Error
				}
			}
			// Canceled workers still close their audit entry without holding shutdown.
			audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			finishErr := s.Store.FinishFetch(audit, run, job.connections, s.now())
			cancel()
			if finishErr != nil {
				errs[i] = finishErr
				feed.Error = "Could not record the fetch result"
			} else {
				errs[i] = fetchErr
			}
			result.Feeds[i] = feed
		}(i, job)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	success := 0
	for i, imported := range imports {
		if errs[i] == nil {
			success++
		}
		result.Import.Added += imported.Added
		result.Import.Updated += imported.Updated
		result.Import.Unchanged += imported.Unchanged
		result.Import.NewStories += imported.NewStories
		result.Import.Developments += imported.Developments
		result.Import.EvidenceOnly += imported.EvidenceOnly
		result.Import.Classified += imported.Classified
	}
	all, err := s.Store.Stories(ctx)
	if err != nil {
		return result, err
	}
	result.Import.Stories = len(all)
	if success == 0 {
		return result, ErrSourcesUnavailable
	}
	s.Store.RetryStoryMatches(ctx, s.now())
	return result, nil
}

func (s *Server) wakeNews() {
	s.newsMu.RLock()
	wake := s.newsWake
	s.newsMu.RUnlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
func (s *Server) nextSourceDelay(ctx context.Context, maximum time.Duration) time.Duration {
	if !s.DynamicSources {
		return maximum
	}
	connections, err := s.Store.Connections(ctx)
	if err != nil {
		return maximum
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return maximum
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		return maximum
	}
	enabledSources, enabledTopics := map[string]bool{}, map[string]bool{}
	pollFloors := map[string]time.Time{}
	for _, source := range sources {
		enabledSources[source.ID] = source.Enabled && s.ownerCapability(ctx, source.OwnerID, plans.CreateSources) == nil
		pollFloors[source.ID] = sourcePollFloor(source, connections)
	}
	for _, topic := range topics {
		enabledTopics[topic.ID] = topic.Enabled
	}
	delay := maximum
	now := s.now()
	for _, conn := range connections {
		if conn.Enabled && enabledSources[conn.SourceID] && enabledTopics[conn.TopicID] {
			due := conn.NextDue
			if floor := pollFloors[conn.SourceID]; floor.After(due) {
				due = floor
			}
			remaining := due.Sub(now)
			delay = min(delay, max(time.Second, remaining))
		}
	}
	return max(delay, time.Second)
}
