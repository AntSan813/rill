package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

// ImportSource delivers a shared fetch to its due, still-current connections.
// The source configuration is checked again inside the import transaction.
func (s *Store) ImportSource(ctx context.Context, source domain.Source, connections []domain.Connection, input []domain.Article, fetchID int64, now time.Time) (result ImportResult, err error) {
	_, refreshBudget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
	ctx = WithStoryMatchingBudget(ctx)
	s.importMu.Lock()
	defer func() {
		s.importMu.Unlock()
		if err == nil && !refreshBudget {
			s.RetryStoryMatches(ctx, now)
		}
	}()
	decisions, err := s.preflightStoryMatches(ctx, input, &source, connections, now)
	if err != nil {
		return ImportResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, err
	}
	defer tx.Rollback()
	current, err := one[domain.Source](tx.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", source.ID))
	if err != nil {
		return ImportResult{}, err
	}
	if current.Version != source.Version || current.OwnerID != source.OwnerID || !current.Enabled {
		return ImportResult{}, ErrConflict
	}
	// Persist normalized reports first so classifications have real foreign keys.
	values := make([]domain.Article, 0, len(input))
	for _, article := range input {
		article.Labels = nil
		article.AcquisitionScope = current.OwnerID
		if !sourceAcceptsEvidence(current, article) {
			return ImportResult{}, ErrConflict
		}
		report, err := domain.NormalizeArticle(article, now)
		if err != nil {
			return ImportResult{}, err
		}
		// Legacy labels are hints, not the dynamic routing decision. Retaining
		// them avoids manufacturing report revisions solely for the migration.
		old, readErr := one[domain.Article](tx.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", report.ID))
		if readErr == nil {
			report.Labels = old.Labels
		} else if !errors.Is(readErr, ErrNotFound) {
			return ImportResult{}, readErr
		}
		report, err = mergeFullerEvidenceRetry(ctx, tx, report)
		if err != nil {
			return ImportResult{}, err
		}
		if readErr == nil {
			report = retainFullerEvidence(current, old, report)
		}
		values = append(values, report)
		raw, _ := json.Marshal(report)
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", report.ID, report.AcquisitionScope, report.URL, raw); err != nil {
			return ImportResult{}, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO source_reports(source_id,report_id) VALUES(?,?)", source.ID, report.ID); err != nil {
			return ImportResult{}, err
		}
		for _, connection := range connections {
			active, err := one[domain.Connection](tx.QueryRowContext(ctx, "SELECT data FROM topic_sources WHERE topic_id=? AND source_id=?", connection.TopicID, source.ID))
			if err != nil {
				return ImportResult{}, err
			}
			if active.Version != connection.Version || !active.Enabled {
				continue
			}
			topic, err := one[domain.Topic](tx.QueryRowContext(ctx, "SELECT data FROM topics WHERE id=?", connection.TopicID))
			if err != nil {
				return ImportResult{}, err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM report_topics WHERE report_id=? AND source_id=? AND topic_id=?", report.ID, source.ID, topic.ID); err != nil {
				return ImportResult{}, err
			}
			if curation.MatchesTopic(report, topic) {
				if _, err = tx.ExecContext(ctx, "INSERT INTO report_topics(report_id,source_id,topic_id) VALUES(?,?,?)", report.ID, source.ID, topic.ID); err != nil {
					return ImportResult{}, err
				}
			}
		}
	}
	// INSERT above is only an FK anchor. An absent report version is the reliable
	// marker of a new report, and its first body is replaced by importArticles.
	result, err = importArticles(ctx, tx, values, now, true, fetchID, decisions)
	if err != nil {
		return ImportResult{}, err
	}
	return result, tx.Commit()
}

func importArticles(ctx context.Context, tx *sql.Tx, input []domain.Article, now time.Time, dynamic bool, fetchID int64, decisions map[string]domain.StoryMatchDecision) (ImportResult, error) {
	result := ImportResult{}
	values := []domain.Article{}
	for _, article := range input {
		report, err := domain.NormalizeArticle(article, now)
		if err != nil {
			return result, err
		}
		if !dynamic && len(report.Labels) == 0 {
			report.Labels = curation.Labels(report.Title, report.Excerpt)
		}
		values = append(values, report)
	}
	sort.SliceStable(values, func(i, j int) bool { return values[i].PublishedAt.Before(values[j].PublishedAt) })
	all, err := stories(ctx, tx)
	if err != nil {
		return result, err
	}
	for _, report := range values {
		old, readErr := one[domain.Article](tx.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", report.ID))
		if readErr != nil && !errors.Is(readErr, ErrNotFound) {
			return result, readErr
		}
		var reportVersion int
		if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(version),0) FROM report_versions WHERE report_id=?", report.ID).Scan(&reportVersion); err != nil {
			return result, err
		}
		isNew := errors.Is(readErr, ErrNotFound) || reportVersion == 0
		changed := isNew || !sameArticle(old, report)
		if isNew {
			result.Added++
		} else if changed {
			result.Updated++
		} else {
			result.Unchanged++
		}
		if changed {
			raw, _ := json.Marshal(report)
			if _, err = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", report.ID, report.AcquisitionScope, report.URL, raw); err != nil {
				return result, err
			}
			reportVersion++
			if _, err = tx.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data) VALUES(?,?,?)", report.ID, reportVersion, raw); err != nil {
				return result, err
			}
		}
		if fetchID > 0 {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO fetch_reports(fetch_id,report_id,report_version) VALUES(?,?,?)", fetchID, report.ID, reportVersion); err != nil {
				return result, err
			}
		}
		index := curation.Match(report, all)
		matchedByAI := false
		if index < 0 {
			index = curation.SavedMatchIndex(report, all, decisions[report.ID])
			matchedByAI = index >= 0
		}
		if dynamic && index < 0 {
			var classified int
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM report_topics WHERE report_id=?", report.ID).Scan(&classified); err != nil {
				return result, err
			}
			if classified == 0 {
				if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "report_unclassified", FetchID: fetchID, ReportID: report.ID, Message: "Report stored; no due topic rule matched"}); err != nil {
					return result, err
				}
				continue
			}
		}
		var story domain.Story
		if index < 0 {
			story = domain.Story{ID: domain.Hash("story", report.ID), AcquisitionScope: report.AcquisitionScope, FirstSeen: now.UTC(), Importance: .5, Sources: []domain.Article{}, Labels: []string{}}
		} else {
			story = all[index]
		}
		alreadyAttached := false
		for _, source := range story.Sources {
			alreadyAttached = alreadyAttached || source.ID == report.ID
		}
		if !changed && index >= 0 && alreadyAttached {
			if dynamic {
				classification, err := syncStoryTopics(ctx, tx, &story, now, true)
				if err != nil {
					return result, err
				}
				if classification {
					result.Classified++
					all[index] = story
				}
			}
			continue
		}
		development, reason := true, "First report creates this story"
		if index >= 0 {
			development, reason = curation.Development(report, story)
		}
		if matchedByAI {
			reason = fmt.Sprintf("Matched by AI: same event as %s. %s. %s", story.Title, decisions[report.ID].Reason, reason)
		}
		story.DevelopmentVersion = story.Development()
		if development {
			story.DevelopmentVersion++
			if index < 0 {
				result.NewStories++
			} else {
				result.Developments++
			}
		} else {
			result.EvidenceOnly++
		}
		story.Version++
		story.UpdatedAt = now.UTC()
		story.ChangeKind = "evidence"
		if development {
			story.ChangeKind = "development"
		}
		story.ChangeReason = reason
		story = curation.AttachReport(story, report, development)
		// Anchor the story before inserting normalized relationships.
		raw, _ := json.Marshal(story)
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO stories(id,data) VALUES(?,?)", story.ID, raw); err != nil {
			return result, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO story_reports(report_id,story_id) VALUES(?,?)", report.ID, story.ID); err != nil {
			return result, err
		}
		if dynamic {
			classification, err := syncStoryTopics(ctx, tx, &story, now, false)
			if err != nil {
				return result, err
			}
			if classification {
				result.Classified++
			}
		} else {
			story.Labels = domain.Unique(append(story.Labels, report.Labels...))
		}
		if err = saveStory(ctx, tx, story); err != nil {
			return result, err
		}
		kind := "story_evidence"
		if index < 0 {
			kind = "story_created"
		} else if development {
			kind = "story_development"
		}
		if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: kind, ReportID: report.ID, StoryID: story.ID, FetchID: fetchID, Message: reason}); err != nil {
			return result, err
		}
		if index < 0 {
			all = append(all, story)
		} else {
			all[index] = story
		}
	}
	result.Stories = len(all)
	return result, nil
}

type ReportVersion struct {
	Version int            `json:"version"`
	Report  domain.Article `json:"report"`
}
type ReportDetail struct {
	Report   domain.Article             `json:"report"`
	Versions []ReportVersion            `json:"versions"`
	Sources  []domain.Source            `json:"sources"`
	Topics   []domain.Topic             `json:"topics"`
	StoryID  string                     `json:"story_id,omitempty"`
	Matching *domain.StoryMatchDecision `json:"matching,omitempty"`
}

func (s *Store) Report(ctx context.Context, id string) (ReportDetail, error) {
	result := ReportDetail{Versions: []ReportVersion{}}
	var err error
	result.Report, err = one[domain.Article](s.db.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", id))
	if err != nil {
		return result, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT version,data FROM report_versions WHERE report_id=? ORDER BY version DESC", id)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var version ReportVersion
		var raw []byte
		if err = rows.Scan(&version.Version, &raw); err != nil {
			rows.Close()
			return result, err
		}
		if err = json.Unmarshal(raw, &version.Report); err != nil {
			rows.Close()
			return result, err
		}
		result.Versions = append(result.Versions, version)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	result.Sources, err = many[domain.Source](ctx, s.db, "SELECT data FROM sources WHERE id IN (SELECT source_id FROM source_reports WHERE report_id=?)", id)
	if err != nil {
		return result, err
	}
	result.Topics, err = many[domain.Topic](ctx, s.db, "SELECT data FROM topics WHERE id IN (SELECT topic_id FROM report_topics WHERE report_id=?)", id)
	if err != nil {
		return result, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT story_id FROM story_reports WHERE report_id=?", id).Scan(&result.StoryID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err == nil {
		decision, decisionErr := s.StoryMatchDecision(ctx, id)
		if decisionErr == nil {
			result.Matching = &decision
		} else if !errors.Is(decisionErr, ErrNotFound) {
			return result, decisionErr
		}
	}
	return result, err
}
