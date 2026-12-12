package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

// Retry decisions belong to a publisher URL within its acquisition scope,
// independent of a connector's permission to reuse captured article text.
type fullerEvidenceRetry struct {
	AttemptCount       int       `json:"attempt_count"`
	NextAttemptAt      time.Time `json:"next_attempt_at,omitzero"`
	PermanentObserved  bool      `json:"permanent_observed,omitempty"`
	PermanentRechecked bool      `json:"permanent_rechecked,omitempty"`
	Terminal           bool      `json:"terminal,omitempty"`
	CheckedAt          time.Time `json:"checked_at"`
	Status             string    `json:"status"`
	FailureCode        string    `json:"failure_code,omitempty"`
}

func (s *Store) ensureFullerEvidenceRetrySchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS fuller_evidence_retries(acquisition_scope TEXT NOT NULL, url TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(acquisition_scope,url));`)
	return err
}

func (state fullerEvidenceRetry) merge(capture *domain.FullerEvidence) fullerEvidenceRetry {
	if capture == nil || capture.Status == "in_feed" || capture.AttemptCount == 0 && capture.Status != "fetch_failed" && capture.Status != "extraction_failed" {
		return state
	}
	next := capture.NextAttemptAt
	if next.IsZero() && !capture.HasText() && !capture.PermanentRechecked && !capture.CheckedAt.IsZero() {
		delay := time.Minute
		if capture.PermanentFailure() {
			delay = 24 * time.Hour
		}
		next = capture.CheckedAt.Add(delay)
	}
	if capture.AttemptCount > state.AttemptCount || capture.AttemptCount == state.AttemptCount && !capture.CheckedAt.Before(state.CheckedAt) {
		state.Status, state.FailureCode = capture.Status, capture.FailureCode
	}
	state.AttemptCount = max(state.AttemptCount, capture.AttemptCount)
	if next.After(state.NextAttemptAt) {
		state.NextAttemptAt = next
	}
	if capture.CheckedAt.After(state.CheckedAt) {
		state.CheckedAt = capture.CheckedAt
	}
	state.PermanentRechecked = state.PermanentRechecked || capture.PermanentRechecked
	// A later transient outcome cannot erase the refusal whose single recheck
	// is still pending. Only a dispatched request marks that recheck consumed.
	state.PermanentObserved = state.PermanentObserved || capture.PermanentRechecked || !capture.HasText() && capture.PermanentFailure()
	state.Terminal = state.Terminal || capture.PermanentRechecked && !capture.HasText() && capture.PermanentFailure()
	return state
}

func readFullerEvidenceRetry(ctx context.Context, q querier, report domain.Article) (fullerEvidenceRetry, error) {
	if report.CaptureURL() == "" {
		return fullerEvidenceRetry{}, nil
	}
	state, err := one[fullerEvidenceRetry](q.QueryRowContext(ctx, `SELECT data FROM fuller_evidence_retries WHERE acquisition_scope=? AND url=?`, report.AcquisitionScope, report.CaptureURL()))
	if !errors.Is(err, ErrNotFound) {
		return state, err
	}
	// Existing installations have immutable capture history but no retry row.
	// Read only this indexed, owner-scoped report's history. Startup and reads
	// never rewrite it; the next capture/import transaction materializes state.
	rows, err := q.QueryContext(ctx, `SELECT data FROM report_versions WHERE report_id=? ORDER BY version`, report.ID)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return state, err
		}
		var old domain.Article
		if err = json.Unmarshal(raw, &old); err != nil {
			return state, err
		}
		if old.AcquisitionScope == report.AcquisitionScope && old.CaptureURL() == report.CaptureURL() {
			state = state.merge(old.FullerEvidence)
		}
	}
	return state, rows.Err()
}

func (state fullerEvidenceRetry) admission() feeds.ArticleRetryState {
	outcome := domain.FullerEvidence{Status: state.Status, FailureCode: state.FailureCode}
	permanentObserved := state.PermanentObserved || state.PermanentRechecked || state.Status != "acquired" && outcome.PermanentFailure()
	return feeds.ArticleRetryState{AttemptCount: state.AttemptCount, NextAttemptAt: state.NextAttemptAt, PermanentRechecked: state.PermanentRechecked, PermanentFailure: permanentObserved, Terminal: state.Terminal}
}

// FullerEvidenceRetryStates projects admission history without attaching a
// capture outcome or another connector's provenance to the incoming report.
func (s *Store) FullerEvidenceRetryStates(ctx context.Context, source domain.Source, reports []domain.Article) (map[string]feeds.ArticleRetryState, error) {
	result := map[string]feeds.ArticleRetryState{}
	if source.FullerEvidence == nil || !source.FullerEvidence.Enabled {
		return result, nil
	}
	for _, report := range reports {
		if report.CaptureURL() == "" {
			continue
		}
		report.AcquisitionScope = source.OwnerID
		observed := report.RetrievedAt
		if observed.IsZero() {
			observed = report.PublishedAt
		}
		normalized, err := domain.NormalizeArticle(report, observed)
		if err != nil {
			return nil, err
		}
		state, err := readFullerEvidenceRetry(ctx, s.db, normalized)
		if err != nil {
			return nil, err
		}
		if state.Status != "" {
			result[normalized.CaptureURL()] = state.admission()
		}
	}
	return result, nil
}

// A consumed request must survive a canceled or superseded evidence import so
// the next refresh cannot dispatch the same attempt again.
func (s *Store) SaveFullerEvidenceRetry(ctx context.Context, source domain.Source, report domain.Article) error {
	report.AcquisitionScope = source.OwnerID
	normalized, err := domain.NormalizeArticle(report, report.FullerEvidence.CheckedAt)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = mergeFullerEvidenceRetry(ctx, tx, normalized); err != nil {
		return err
	}
	return tx.Commit()
}

// Both refresh and preparation call this after acquiring an immediate SQLite
// write transaction, so each result merges the latest committed URL decision.
func mergeFullerEvidenceRetry(ctx context.Context, tx *sql.Tx, report domain.Article) (domain.Article, error) {
	if report.CaptureURL() == "" {
		return report, nil
	}
	if err := recordFullerEvidenceAttempt(ctx, tx, report); err != nil {
		return report, err
	}
	state, err := readFullerEvidenceRetry(ctx, tx, report)
	if err != nil {
		return report, err
	}
	state = state.merge(report.FullerEvidence)
	if state.Status == "" {
		return report, nil
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return report, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fuller_evidence_retries(acquisition_scope,url,data) VALUES(?,?,?) ON CONFLICT(acquisition_scope,url) DO UPDATE SET data=excluded.data`, report.AcquisitionScope, report.CaptureURL(), raw); err != nil {
		return report, err
	}
	if report.FullerEvidence != nil && report.FullerEvidence.AttemptCount > 0 && !report.FullerEvidence.HasText() && state.NextAttemptAt.After(report.FullerEvidence.NextAttemptAt) && !state.NextAttemptAt.Before(report.FullerEvidence.CheckedAt) {
		capture := *report.FullerEvidence
		capture.NextAttemptAt = state.NextAttemptAt
		report.FullerEvidence = &capture
	}
	return report, nil
}
