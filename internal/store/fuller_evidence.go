package store

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

// ReusableFullerEvidence reads a source's last immutable capture and retry state.
// Looking through revisions preserves reuse when another same-owner connector
// shares the report URL. In-feed captures additionally match the entire supplied
// body, including text past the stored excerpt and capture limit.
func (s *Store) ReusableFullerEvidence(ctx context.Context, source domain.Source, reports []domain.Article) (map[string]domain.Article, error) {
	result := map[string]domain.Article{}
	for _, report := range reports {
		hash := source.FullerEvidencePolicyHash()
		incoming := report.FullerEvidence
		if incoming != nil && incoming.Status == "in_feed" {
			hash = source.InFeedEvidenceHash()
		} else if source.FullerEvidence == nil || !source.FullerEvidence.Enabled {
			continue
		}
		report.AcquisitionScope = source.OwnerID
		report.FullerEvidence = nil
		observed := report.RetrievedAt
		if observed.IsZero() {
			observed = report.PublishedAt
		}
		normalized, err := domain.NormalizeArticle(report, observed)
		if err != nil {
			return nil, err
		}
		old, err := one[domain.Article](s.db.QueryRowContext(ctx, `SELECT report_versions.data FROM report_versions JOIN source_reports ON source_reports.report_id=report_versions.report_id WHERE report_versions.report_id=? AND source_reports.source_id=? AND json_extract(report_versions.data,'$.fuller_evidence.source_id')=? AND json_extract(report_versions.data,'$.fuller_evidence.policy_sha256')=? ORDER BY report_versions.version DESC LIMIT 1`, normalized.ID, source.ID, source.ID, hash))
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if old.AcquisitionScope != source.OwnerID || old.FullerEvidence.SourceVersion > source.Version {
			continue
		}
		capture := old.FullerEvidence
		if incoming != nil && incoming.Status == "in_feed" && (incoming.ContentSHA256 != capture.ContentSHA256 || incoming.TextSHA256 != capture.TextSHA256 || incoming.FeedExcerptSHA256 != capture.FeedExcerptSHA256 || incoming.Truncated != capture.Truncated) {
			continue
		}
		old.FullerEvidence = nil
		old.Labels, normalized.Labels = nil, nil
		if capture.HasText() && !sameArticle(old, normalized) {
			continue
		}
		old.FullerEvidence = capture
		result[normalized.URL] = old
	}
	return result, nil
}

// FullerEvidenceCandidates uses the same connector/topic scoping as production;
// a shared article URL cannot authorize another station owner's capture.
func (s *Store) FullerEvidenceCandidates(ctx context.Context, channel domain.Channel, story domain.Story, now time.Time) ([]feeds.ArticleCaptureRequest, error) {
	missing := story
	missing.Sources = nil
	for _, report := range story.Sources {
		if report.FullerEvidence == nil || !report.FullerEvidence.HasText() {
			missing.Sources = append(missing.Sources, report)
		}
	}
	if len(missing.Sources) == 0 {
		return nil, nil
	}
	sources, err := s.Sources(ctx)
	if err != nil {
		return nil, err
	}
	var result []feeds.ArticleCaptureRequest
	for _, source := range sources {
		if !domain.SourceUsable(source, channel.OwnerID) || !source.CapturesArticles() || source.FullerEvidence == nil || !source.FullerEvidence.Enabled {
			continue
		}
		if channel.SourceIDs != nil {
			selected := false
			for _, id := range channel.SourceIDs {
				selected = selected || id == source.ID
			}
			if !selected {
				continue
			}
		}
		oneSource := channel
		oneSource.SourceIDs = []string{source.ID}
		scoped, err := s.ScopeStories(ctx, oneSource, []domain.Story{missing})
		if err != nil {
			return nil, err
		}
		for _, permitted := range scoped {
			for _, report := range permitted.Sources {
				state, err := readFullerEvidenceRetry(ctx, s.db, report)
				if err != nil {
					return nil, err
				}
				request := feeds.ArticleCaptureRequest{Source: source, Report: report}
				if state.Status != "" {
					retry := state.admission()
					request.Retry = &retry
				}
				if request.NeedsCapture(now) {
					result = append(result, request)
				}
			}
		}
	}
	return result, nil
}

// SaveFullerEvidence is an evidence-only runtime import, with the same report
// revisions and story identity rules as refresh and no new matching request.
func (s *Store) SaveFullerEvidence(ctx context.Context, request feeds.ArticleCaptureRequest) error {
	source, expected := request.Source, request.Report
	if expected.FullerEvidence == nil || expected.FullerEvidence.Status != "acquired" && expected.FullerEvidence.AttemptCount == 0 {
		return ErrConflict
	}
	if err := expected.FullerEvidence.Validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	currentSource, err := one[domain.Source](tx.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", source.ID))
	if err != nil {
		return err
	}
	if currentSource.Version != source.Version || !currentSource.Enabled || currentSource.OwnerID != source.OwnerID || !currentSource.AcceptsFullerEvidence(*expected.FullerEvidence) {
		return ErrConflict
	}
	var associated int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM source_reports WHERE source_id=? AND report_id=?", source.ID, expected.ID).Scan(&associated); err != nil {
		return err
	}
	if associated != 1 || expected.AcquisitionScope != source.OwnerID {
		return ErrConflict
	}
	current, err := one[domain.Article](tx.QueryRowContext(ctx, "SELECT data FROM articles WHERE id=?", expected.ID))
	if err != nil {
		return err
	}
	plainCurrent, plainExpected := current, expected
	plainCurrent.FullerEvidence, plainExpected.FullerEvidence = nil, nil
	plainCurrent.Labels, plainExpected.Labels = nil, nil
	if !sameArticle(plainCurrent, plainExpected) {
		return ErrConflict
	}
	merged := current
	merged.FullerEvidence = expected.FullerEvidence
	merged, err = mergeFullerEvidenceRetry(ctx, tx, merged)
	if err != nil {
		return err
	}
	if current.FullerEvidence != nil && current.FullerEvidence.HasText() && currentSource.AcceptsFullerEvidence(*current.FullerEvidence) {
		return tx.Commit()
	}
	current = retainFullerEvidence(currentSource, current, merged)
	if _, err = importArticles(ctx, tx, []domain.Article{current}, expected.FullerEvidence.CheckedAt, true, 0, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func retainFullerEvidence(source domain.Source, previous, incoming domain.Article) domain.Article {
	if previous.FullerEvidence == nil || previous.FullerEvidence.Status == "in_feed" || !source.AcceptsFullerEvidence(*previous.FullerEvidence) || incoming.FullerEvidence != nil && incoming.FullerEvidence.HasText() {
		return incoming
	}
	old, next := previous.FullerEvidence, incoming.FullerEvidence
	if old.Status != "acquired" && next != nil && next.AttemptCount >= old.AttemptCount && !(next.Status == "limit_reached" && old.AttemptCount > 0) {
		return incoming
	}
	plain := previous
	plain.FullerEvidence = nil
	feed := incoming
	feed.FullerEvidence = nil
	if sameArticle(plain, feed) {
		// An overlapping refresh must not erase a completed capture or retry
		// decision while the feed and policy are unchanged.
		incoming.FullerEvidence = previous.FullerEvidence
	}
	return incoming
}
