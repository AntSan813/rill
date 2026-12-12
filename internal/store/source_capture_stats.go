package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type SourceCaptureStats struct {
	SourceID          string     `json:"source_id"`
	Attempted         int        `json:"attempted"`
	Acquired          int        `json:"acquired"`
	MostCommonFailure string     `json:"most_common_failure,omitempty"`
	FirstRecordedAt   *time.Time `json:"first_recorded_at,omitempty"`
}

func (s *Store) ensureSourceCaptureStatsSchema(ctx context.Context) error {
	// Retry outcomes can precede report import, so report IDs have no foreign key.
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS fuller_evidence_attempts(
source_id TEXT NOT NULL, report_id TEXT NOT NULL, checked_at_unix INTEGER NOT NULL,
checked_at TEXT NOT NULL, status TEXT NOT NULL, failure_code TEXT NOT NULL,
policy_sha256 TEXT NOT NULL, attempt_count INTEGER NOT NULL,
PRIMARY KEY(source_id,report_id,policy_sha256,attempt_count,checked_at));
CREATE INDEX IF NOT EXISTS fuller_evidence_attempt_source_time ON fuller_evidence_attempts(source_id,checked_at_unix);`)
	return err
}

func recordFullerEvidenceAttempt(ctx context.Context, tx *sql.Tx, report domain.Article) error {
	capture := report.FullerEvidence
	if capture == nil || capture.Status == "in_feed" || capture.AttemptCount == 0 && capture.Status != "acquired" && capture.Status != "fetch_failed" && capture.Status != "extraction_failed" {
		return nil
	}
	// Reusing pre-release evidence must not backfill its old capture as a newly
	// recorded attempt. Later report revisions keep the same capture identity.
	checkedAt := capture.CheckedAt.Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO fuller_evidence_attempts(source_id,report_id,checked_at_unix,checked_at,status,failure_code,policy_sha256,attempt_count)
SELECT ?,?,?,?,?,?,?,? WHERE NOT EXISTS (
SELECT 1 FROM report_versions WHERE report_id=?
AND json_extract(data,'$.fuller_evidence.source_id')=?
AND COALESCE(json_extract(data,'$.fuller_evidence.policy_sha256'),'')=?
AND COALESCE(json_extract(data,'$.fuller_evidence.attempt_count'),0)=?
AND json_extract(data,'$.fuller_evidence.checked_at')=?)`,
		capture.SourceID, report.ID, capture.CheckedAt.Unix(), checkedAt, capture.Status, capture.FailureCode, capture.PolicySHA256, capture.AttemptCount,
		report.ID, capture.SourceID, capture.PolicySHA256, capture.AttemptCount, checkedAt)
	return err
}

const sourceCaptureStatsQuery = `SELECT sources.id,attempts.status,attempts.failure_code,
(SELECT first.checked_at_unix FROM fuller_evidence_attempts AS first
JOIN source_reports ON source_reports.source_id=first.source_id AND source_reports.report_id=first.report_id
JOIN articles ON articles.id=first.report_id
WHERE first.source_id=sources.id AND first.checked_at_unix<=?
AND articles.acquisition_scope=COALESCE(json_extract(sources.data,'$.owner_id'),'')
ORDER BY first.checked_at_unix LIMIT 1)
FROM sources
LEFT JOIN fuller_evidence_attempts AS attempts ON attempts.source_id=sources.id
AND attempts.checked_at_unix>=? AND attempts.checked_at_unix<=?
AND EXISTS (SELECT 1 FROM source_reports JOIN articles ON articles.id=source_reports.report_id
WHERE source_reports.source_id=attempts.source_id AND source_reports.report_id=attempts.report_id
AND articles.acquisition_scope=COALESCE(json_extract(sources.data,'$.owner_id'),''))
WHERE COALESCE(json_extract(sources.data,'$.owner_id'),'')='' OR json_extract(sources.data,'$.owner_id')=?
ORDER BY lower(json_extract(sources.data,'$.name')),sources.id`

func (s *Store) SourceCaptureStats(ctx context.Context, actor string, from, to time.Time) ([]SourceCaptureStats, error) {
	rows, err := s.db.QueryContext(ctx, sourceCaptureStatsQuery, to.Unix(), from.Unix(), to.Unix(), actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []SourceCaptureStats{}
	failures := map[string]int{}
	for rows.Next() {
		var id string
		var status, failure sql.NullString
		var first sql.NullInt64
		if err := rows.Scan(&id, &status, &failure, &first); err != nil {
			return nil, err
		}
		if len(values) == 0 || values[len(values)-1].SourceID != id {
			value := SourceCaptureStats{SourceID: id}
			if first.Valid {
				at := time.Unix(first.Int64, 0).UTC()
				value.FirstRecordedAt = &at
			}
			values = append(values, value)
			failures = map[string]int{}
		}
		value := &values[len(values)-1]
		if !status.Valid {
			continue
		}
		value.Attempted++
		if status.String == "acquired" {
			value.Acquired++
		} else if failure.String != "" {
			failures[failure.String]++
			if failures[failure.String] > failures[value.MostCommonFailure] || failures[failure.String] == failures[value.MostCommonFailure] && failure.String < value.MostCommonFailure {
				value.MostCommonFailure = failure.String
			}
		}
	}
	return values, rows.Err()
}
