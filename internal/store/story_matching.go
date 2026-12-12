package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

type StoryMatcher interface {
	Match(context.Context, domain.Article, []domain.Story, string, time.Time) *domain.StoryMatchDecision
}

type matchingSourceKey struct{}

func (s *Store) ensureStoryMatchingSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS story_match_decisions(article_id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL, data TEXT NOT NULL);`)
	return err
}

// SetStoryMatcher installs optional acquisition matching, not a startup merge.
func (s *Store) SetStoryMatcher(matcher StoryMatcher, catalogStation string) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.matchingRetryMu.Lock()
	defer s.matchingRetryMu.Unlock()
	s.storyMatcher, s.matchingCatalogStation = matcher, catalogStation
}

func (s *Store) StoryMatchDecision(ctx context.Context, articleID string) (domain.StoryMatchDecision, error) {
	return one[domain.StoryMatchDecision](s.db.QueryRowContext(ctx, "SELECT data FROM story_match_decisions WHERE article_id=?", articleID))
}

func (s *Store) ClaimStoryMatch(ctx context.Context, decision domain.StoryMatchDecision) (bool, error) {
	raw, err := json.Marshal(decision)
	if err != nil {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO story_match_decisions(article_id,acquisition_scope,data) VALUES(?,?,?)", decision.ArticleID, decision.AcquisitionScope, raw)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 1 {
		return count == 1, err
	}
	saved, err := s.StoryMatchDecision(ctx, decision.ArticleID)
	if err != nil || saved.AcquisitionScope != decision.AcquisitionScope || decision.Attempts != saved.Attempts+1 {
		return false, err
	}
	if saved.EvidenceKey != decision.EvidenceKey {
		if !saved.CanRefreshEvidence() || decision.EvidenceChanges != saved.EvidenceChanges+1 {
			return false, nil
		}
		if saved.Status == "matched" {
			var attached bool
			if err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM story_reports WHERE report_id=? AND story_id=?)", saved.ArticleID, saved.StoryID).Scan(&attached); err != nil || attached {
				return false, err
			}
		}
	} else if !saved.Retryable(decision.At) || decision.EvidenceChanges != saved.EvidenceChanges {
		return false, nil
	}
	previous, _ := json.Marshal(saved)
	result, err = s.db.ExecContext(ctx, "UPDATE story_match_decisions SET data=? WHERE article_id=? AND data=?", raw, decision.ArticleID, previous)
	if err != nil {
		return false, err
	}
	count, err = result.RowsAffected()
	return count == 1, err
}

func (s *Store) FinishStoryMatch(ctx context.Context, decision domain.StoryMatchDecision) error {
	raw, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE story_match_decisions SET data=? WHERE article_id=? AND acquisition_scope=? AND json_extract(data,'$.status')='pending' AND json_extract(data,'$.at')=json_extract(?,'$.at') AND json_extract(data,'$.evidence_key')=?", raw, decision.ArticleID, decision.AcquisitionScope, raw, decision.EvidenceKey)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 1 && decision.Status == "deferred" {
		sourceID, _ := ctx.Value(matchingSourceKey{}).(string)
		if sourceID == "" {
			err = tx.QueryRowContext(ctx, "SELECT source_id FROM source_reports WHERE report_id=? ORDER BY source_id LIMIT 1", decision.ArticleID).Scan(&sourceID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if decision.AcquisitionScope != "" && sourceID == "" {
			return tx.Commit()
		}
		if err = recordEvent(ctx, tx, domain.PipelineEvent{At: decision.At, Kind: "story_match_waiting", SourceID: sourceID, ReportID: decision.ArticleID, Message: decision.Reason}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type matchingBudgetKey struct{}
type matchingBudget struct {
	mu      sync.Mutex
	used    time.Duration
	limit   time.Duration
	retries atomic.Bool
}

// WithStoryMatchingBudget shares a start budget across imports in a refresh.
// A started call keeps its full deadline, even when it overshoots that budget.
func WithStoryMatchingBudget(ctx context.Context) context.Context {
	if _, ok := ctx.Value(matchingBudgetKey{}).(*matchingBudget); ok {
		return ctx
	}
	return context.WithValue(ctx, matchingBudgetKey{}, &matchingBudget{limit: domain.StoryMatchPreflightBudget})
}

// Matching never queues for a provider slot. Measure each active call instead
// of elapsed refresh time, preserving time for settlement and atomic import.
func StoryMatchingContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget, ok := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
	if !ok {
		budget = &matchingBudget{limit: domain.StoryMatchPreflightBudget}
	}
	budget.mu.Lock()
	remaining := budget.limit - budget.used
	budget.mu.Unlock()
	started := time.Now()
	deadline := started.Add(domain.StoryMatchCallTimeout)
	if parent, ok := ctx.Deadline(); ok && parent.Add(-domain.StoryMatchSettlementMargin).Before(deadline) {
		deadline = parent.Add(-domain.StoryMatchSettlementMargin)
	}
	if ctx.Err() != nil || min(remaining, deadline.Sub(started)) < domain.StoryMatchStartFloor {
		return context.WithDeadline(ctx, started.Add(-time.Nanosecond))
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			cancel()
			budget.mu.Lock()
			budget.used += time.Since(started)
			budget.mu.Unlock()
		})
	}
}

func (s *Store) matchingStation(ctx context.Context, scope, sourceID string) string {
	if scope == "" {
		channel, err := s.Channel(ctx, s.matchingCatalogStation)
		if err == nil && channel.OwnerID == "system" {
			return channel.ID
		}
		return ""
	}
	channels, err := s.Channels(ctx)
	if err != nil {
		return ""
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].ID < channels[j].ID })
	for _, channel := range channels {
		if channel.OwnerID != scope || channel.AgentSessionStation() || channel.SourceMode == domain.SourcesOriginalOnly {
			continue
		}
		if channel.SourceIDs == nil {
			return channel.ID
		}
		for _, id := range channel.SourceIDs {
			if id == sourceID {
				return channel.ID
			}
		}
	}
	return ""
}

func sourceAcceptsEvidence(source domain.Source, article domain.Article) bool {
	evidence := article.FullerEvidence
	return evidence == nil || source.AcceptsFullerEvidence(*evidence)
}

// preflightStoryMatches uses the same report order and attachment logic as the
// transaction, including earlier reports in this batch. Imports serialize so
// concurrently fetched outlets can see one another before buying a decision.
func (s *Store) preflightStoryMatches(ctx context.Context, input []domain.Article, source *domain.Source, connections []domain.Connection, now time.Time) (map[string]domain.StoryMatchDecision, error) {
	decisions := map[string]domain.StoryMatchDecision{}
	if s.storyMatcher == nil {
		return decisions, nil
	}
	scope, sourceID := "", ""
	topics := []domain.Topic{}
	if source != nil {
		current, err := s.Source(ctx, source.ID)
		if err != nil {
			return nil, err
		}
		if current.Version != source.Version || current.OwnerID != source.OwnerID || !current.Enabled {
			return nil, ErrConflict
		}
		scope, sourceID = current.OwnerID, current.ID
		for _, connection := range connections {
			active, err := one[domain.Connection](s.db.QueryRowContext(ctx, "SELECT data FROM topic_sources WHERE topic_id=? AND source_id=?", connection.TopicID, source.ID))
			if err != nil {
				return nil, err
			}
			if active.Version != connection.Version || !active.Enabled {
				continue
			}
			topic, err := one[domain.Topic](s.db.QueryRowContext(ctx, "SELECT data FROM topics WHERE id=?", active.TopicID))
			if err != nil {
				return nil, err
			}
			topics = append(topics, topic)
		}
	}
	values := make([]domain.Article, 0, len(input))
	for _, article := range input {
		article.AcquisitionScope = scope
		if source != nil {
			article.Labels = nil
			if !sourceAcceptsEvidence(*source, article) {
				return nil, ErrConflict
			}
		}
		report, err := domain.NormalizeArticle(article, now)
		if err != nil {
			return nil, err
		}
		values = append(values, report)
	}
	ctx = WithStoryMatchingBudget(ctx)
	sort.SliceStable(values, func(i, j int) bool { return values[i].PublishedAt.Before(values[j].PublishedAt) })
	all, err := s.Stories(ctx)
	if err != nil {
		return nil, err
	}
	station := s.matchingStation(ctx, scope, sourceID)
	ctx = context.WithValue(ctx, matchingSourceKey{}, sourceID)
	for _, report := range values {
		index := curation.Match(report, all)
		// Assigned reports keep their identity during ordinary feed corrections.
		// Only the bounded deferred pass can reconsider an unpublished fallback.
		if index < 0 {
			assigned := ""
			err := s.db.QueryRowContext(ctx, "SELECT story_id FROM story_reports WHERE report_id=?", report.ID).Scan(&assigned)
			if errors.Is(err, sql.ErrNoRows) {
				saved, savedErr := s.StoryMatchDecision(ctx, report.ID)
				decision := &saved
				if errors.Is(savedErr, ErrNotFound) {
					decision = nil
					if station != "" {
						decision = s.storyMatcher.Match(ctx, report, all, station, now)
					}
				} else if savedErr != nil {
					decision = nil
				}
				if decision != nil {
					decisions[report.ID] = *decision
					index = curation.SavedMatchIndex(report, all, *decision)
				}
			}
		}
		if index < 0 && source != nil {
			classified := false
			for _, topic := range topics {
				classified = classified || curation.MatchesTopic(report, topic)
			}
			var previousClassifications int
			if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM report_topics WHERE report_id=?", report.ID).Scan(&previousClassifications); err != nil {
				return nil, err
			}
			if !classified && previousClassifications == 0 {
				continue
			}
		}
		var story domain.Story
		development := true
		if index < 0 {
			story = domain.Story{ID: domain.Hash("story", report.ID), AcquisitionScope: scope, Title: report.Title, Summary: report.Excerpt, LatestPublishedAt: report.PublishedAt, Sources: []domain.Article{}}
		} else {
			story = all[index]
			development, _ = curation.Development(report, story)
		}
		story = curation.AttachReport(story, report, development)
		if index < 0 {
			all = append(all, story)
		} else {
			all[index] = story
		}
	}
	return decisions, nil
}

// Imports commit and release importMu before optional recovery. Concurrent
// sources never wait for the same refresh's retry pass or provider response.
func (s *Store) RetryStoryMatches(ctx context.Context, now time.Time) {
	ctx = WithStoryMatchingBudget(ctx)
	budget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
	if !budget.retries.CompareAndSwap(false, true) || !s.matchingRetryMu.TryLock() {
		return
	}
	defer s.matchingRetryMu.Unlock()
	if s.storyMatcher == nil {
		return
	}
	// Retries have their own active budget so preflight cannot starve recovery.
	ctx = context.WithValue(ctx, matchingBudgetKey{}, &matchingBudget{limit: domain.StoryMatchRetryBudget})
	work, cancel := context.WithTimeout(context.WithValue(ctx, matchingSourceKey{}, ""), domain.StoryMatchRetryPassTimeout)
	defer cancel()
	if err := s.retryStoryMatches(work, now); err != nil && work.Err() == nil {
		slog.Warn("Deferred story matching stopped", "error", err)
	}
}

// A bounded oldest-due page advances even when no request can dispatch.
func (s *Store) retryStoryMatches(ctx context.Context, now time.Time) error {
	saved, err := many[domain.StoryMatchDecision](ctx, s.db, `SELECT data FROM story_match_decisions
WHERE (json_extract(data,'$.status')='deferred' AND coalesce(julianday(json_extract(data,'$.retry_at')),0)<=julianday(?))
   OR (json_extract(data,'$.status')='pending' AND julianday(json_extract(data,'$.at'))<=julianday(?))
   OR (json_extract(data,'$.status')='failed' AND (json_extract(data,'$.attempts') IS NULL OR json_extract(data,'$.failure') IN ('transient','pacing')))
   OR (json_extract(data,'$.status')='matched'
	   AND coalesce(julianday(json_extract(data,'$.retry_at')),0)<=julianday(?)
       AND NOT EXISTS(SELECT 1 FROM story_reports WHERE report_id=story_match_decisions.article_id AND story_id=json_extract(story_match_decisions.data,'$.story_id')))
ORDER BY coalesce(julianday(json_extract(data,'$.retry_at')),julianday(json_extract(data,'$.first_attempt_at')),julianday(json_extract(data,'$.at'))),article_id LIMIT ?`, now.UTC().Format(time.RFC3339Nano), now.Add(-domain.StoryMatchPendingTimeout).UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), domain.StoryMatchRetryPageLimit)
	if err != nil {
		return err
	}
	attempted := 0
	for _, decision := range saved {
		if attempted >= domain.StoryMatchRetryAttemptLimit {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		decision, err = s.retryableMatchReceipt(ctx, decision, now)
		if err != nil {
			return err
		}
		if !decision.Retryable(now) && decision.Status != "matched" {
			continue
		}
		report, err := one[domain.Article](s.db.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", decision.ArticleID))
		if errors.Is(err, ErrNotFound) {
			if err = s.retainStoryMatch(ctx, decision, "Report is no longer available"); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		evidenceChanged := curation.MatchEvidenceKey(report) != decision.EvidenceKey
		if report.AcquisitionScope != decision.AcquisitionScope || evidenceChanged && !decision.CanRefreshEvidence() {
			if err = s.retainStoryMatch(ctx, decision, "Report evidence changed after the matching request"); err != nil {
				return err
			}
			continue
		}
		all, err := s.Stories(ctx)
		if err != nil {
			return err
		}
		assigned := -1
		pool := make([]domain.Story, 0, len(all))
		for i, story := range all {
			contains := false
			for _, source := range story.Sources {
				contains = contains || source.ID == report.ID
			}
			if contains {
				assigned = i
			} else {
				pool = append(pool, story)
			}
		}
		if assigned >= 0 {
			safe, err := movableMatchingStory(ctx, s.db, all[assigned], report)
			if err != nil {
				return err
			}
			if !safe {
				if err = s.retainStoryMatch(ctx, decision, "Story kept separate because it already has a conversation or other saved work"); err != nil {
					return err
				}
				continue
			}
		}
		station, err := s.retryMatchingStation(ctx, report)
		if err != nil {
			return err
		}
		if station == "" {
			decision.RetryAt = now.Add(domain.StoryMatchRetryBaseDelay)
			if err = s.replaceStoryMatch(ctx, decision); err != nil {
				return err
			}
			continue
		}
		next := &decision
		if index := curation.Match(report, pool); index >= 0 {
			if evidenceChanged {
				next.EvidenceKey, next.EvidenceChanges = curation.MatchEvidenceKey(report), next.EvidenceChanges+1
			}
			confidence := 1.0
			next.Status, next.StoryID, next.ProposedStoryID = "matched", pool[index].ID, pool[index].ID
			next.CandidateIDs, next.Confidence = []string{pool[index].ID}, &confidence
			next.Provider, next.Model, next.PromptVersion = "deterministic", "", ""
			next.Candidates, next.NewFacts = nil, nil
			next.AttachThreshold, next.Failure = 0, ""
			next.Reason, next.RetryAt = "The headline rule matched the existing story", time.Time{}
			if err = s.replaceStoryMatch(ctx, *next); err != nil {
				return err
			}
		} else if decision.Status != "matched" || evidenceChanged {
			next = s.storyMatcher.Match(ctx, report, pool, station, now)
			if next == nil {
				decision.RetryAt = now.Add(domain.StoryMatchRetryBaseDelay)
				if err = s.replaceStoryMatch(ctx, decision); err != nil {
					return err
				}
			}
			if next != nil && next.Attempts > decision.Attempts {
				attempted++
			}
		}
		if next == nil {
			continue
		}
		if curation.SavedMatchIndex(report, pool, *next) < 0 {
			if next.Status == "matched" {
				if err = s.retainStoryMatch(ctx, *next, "Matched story is no longer eligible for this report"); err != nil {
					return err
				}
			}
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		latest, readErr := one[domain.Article](tx.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", report.ID))
		if readErr == nil && latest.AcquisitionScope == next.AcquisitionScope && curation.MatchEvidenceKey(latest) != next.EvidenceKey && next.CanRefreshEvidence() {
			tx.Rollback()
			next.RetryAt = now.Add(domain.StoryMatchRetryBaseDelay)
			if err = s.replaceStoryMatch(ctx, *next); err != nil {
				return err
			}
			continue
		}
		if errors.Is(readErr, ErrNotFound) || readErr == nil && (latest.AcquisitionScope != next.AcquisitionScope || curation.MatchEvidenceKey(latest) != next.EvidenceKey) {
			tx.Rollback()
			if err = s.retainStoryMatch(ctx, *next, "Report evidence changed while matching was running"); err != nil {
				return err
			}
			continue
		}
		if readErr != nil {
			tx.Rollback()
			return readErr
		}
		report = latest
		current, readErr := stories(ctx, tx)
		if readErr != nil {
			tx.Rollback()
			return readErr
		}
		if curation.SavedMatchIndex(report, current, *next) < 0 {
			err = ErrConflict
		}
		if err == nil && assigned >= 0 {
			err = retireMatchingStory(ctx, tx, all[assigned].ID, report, next.StoryID, now)
		}
		if err == nil {
			var dynamic bool
			err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM source_reports WHERE report_id=?)", report.ID).Scan(&dynamic)
			if err == nil {
				_, err = importArticles(ctx, tx, []domain.Article{report}, now, dynamic, 0, map[string]domain.StoryMatchDecision{report.ID: *next})
			}
		}
		if err == nil {
			err = tx.Commit()
		}
		tx.Rollback()
		if errors.Is(err, ErrConflict) {
			next.Status, next.Reason = "retained", "Story kept separate because its conversation was started during matching"
			if err = s.replaceStoryMatch(ctx, *next); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) retainStoryMatch(ctx context.Context, decision domain.StoryMatchDecision, reason string) error {
	decision.Status, decision.Reason, decision.RetryAt = "retained", reason, time.Time{}
	return s.replaceStoryMatch(ctx, decision)
}

func (s *Store) retryMatchingStation(ctx context.Context, report domain.Article) (string, error) {
	sources, err := many[domain.Source](ctx, s.db, "SELECT data FROM sources WHERE id IN (SELECT source_id FROM source_reports WHERE report_id=?) ORDER BY id", report.ID)
	if err != nil {
		return "", err
	}
	if len(sources) == 0 && report.AcquisitionScope == "" {
		return s.matchingStation(ctx, "", ""), nil
	}
	for _, source := range sources {
		if source.OwnerID == report.AcquisitionScope && source.Enabled {
			if station := s.matchingStation(ctx, report.AcquisitionScope, source.ID); station != "" {
				return station, nil
			}
		}
	}
	return "", nil
}

func (s *Store) replaceStoryMatch(ctx context.Context, decision domain.StoryMatchDecision) error {
	raw, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE story_match_decisions SET data=? WHERE article_id=? AND acquisition_scope=?", raw, decision.ArticleID, decision.AcquisitionScope)
	return err
}

// Older failed receipts lack error metadata. Only an actual transient transport
// outcome permits recovery; invalid output and permanent responses stay final.
func (s *Store) retryableMatchReceipt(ctx context.Context, decision domain.StoryMatchDecision, now time.Time) (domain.StoryMatchDecision, error) {
	if decision.Status != "failed" && decision.Status != "pending" {
		return decision, nil
	}
	if decision.Status == "pending" {
		if now.Sub(decision.At) < domain.StoryMatchPendingTimeout {
			return decision, nil
		}
		decision.Attempts = max(decision.Attempts, 1)
		if decision.FirstAttemptAt.IsZero() {
			decision.FirstAttemptAt = decision.At
		}
		decision.Status, decision.Reason, decision.Failure = "deferred", "Interrupted story matching is waiting for another source check", "transient"
		return decision, s.replaceStoryMatch(ctx, decision)
	}
	if decision.Failure == "transient" || decision.Failure == "pacing" {
		decision.Status = "deferred"
		return decision, s.replaceStoryMatch(ctx, decision)
	}
	if decision.Attempts != 0 {
		return decision, nil
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT data FROM usage_events WHERE json_extract(data,'$.resource_id')=? AND json_extract(data,'$.stage')='story_matching' AND station_id=? ORDER BY id DESC LIMIT 1`, decision.ArticleID, decision.StationID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		decision.Attempts = 1
		return decision, s.replaceStoryMatch(ctx, decision)
	}
	if err != nil {
		return decision, err
	}
	var event struct {
		Status  int    `json:"http_status"`
		Outcome string `json:"outcome"`
	}
	if err = json.Unmarshal(raw, &event); err != nil {
		return decision, err
	}
	transient := event.Status == 429 || event.Status == 503 || event.Status == 408 || event.Status >= 500 && event.Status <= 504 || event.Outcome == "network_error" || event.Outcome == "canceled" || event.Outcome == "read_error"
	if !transient {
		decision.Attempts = 1
		return decision, s.replaceStoryMatch(ctx, decision)
	}
	decision.Status, decision.Reason, decision.Attempts, decision.Failure = "deferred", "Story matching is waiting for another source check", 1, "transient"
	decision.FirstAttemptAt = decision.At
	return decision, s.replaceStoryMatch(ctx, decision)
}

func movableMatchingStory(ctx context.Context, q querier, story domain.Story, report domain.Article) (bool, error) {
	if story.ID != domain.Hash("story", report.ID) || story.AcquisitionScope != report.AcquisitionScope || !domain.SharedReporting(story) || story.MergedIntoStoryID != "" || story.HasEditorialOverride() || len(story.Sources) != 1 || story.Sources[0].ID != report.ID {
		return false, nil
	}
	var used bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM segments WHERE story_id=? UNION ALL SELECT 1 FROM reviewed_segments WHERE json_extract(data,'$.story_id')=? UNION ALL SELECT 1 FROM pipeline_events WHERE story_id=? AND kind='segment_writing' UNION ALL SELECT 1 FROM frame_targets,json_each(frame_targets.data,'$.frame.members') member WHERE json_extract(member.value,'$.story_id')=?)`, story.ID, story.ID, story.ID, story.ID).Scan(&used)
	return !used, err
}

// Retirement only removes an unpublished singleton from future selection. The
// target still uses importArticles' one authoritative attachment/development path.
func retireMatchingStory(ctx context.Context, tx *sql.Tx, id string, report domain.Article, target string, now time.Time) error {
	story, err := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", id))
	if err != nil {
		return err
	}
	safe, err := movableMatchingStory(ctx, tx, story, report)
	if err != nil {
		return err
	}
	if !safe {
		return ErrConflict
	}
	story.MergedIntoStoryID, story.ChangeKind, story.ChangeReason = target, "evidence", "Article joined the existing story after story matching completed"
	// The rollback binary ignores the marker: empty evidence excludes selection,
	// and the zero date prevents its headline matcher from reviving this alias.
	story.Sources, story.LatestPublishedAt = []domain.Article{}, time.Time{}
	story.Version++
	story.UpdatedAt = now.UTC()
	if err = saveStory(ctx, tx, story); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM story_reports WHERE report_id=? AND story_id=?", report.ID, id)
	return err
}
