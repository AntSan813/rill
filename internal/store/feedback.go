package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

var ErrFeedbackRequestChanged = errors.New("feedback request payload changed")
var ErrFeedbackChanged = errors.New("feedback triage revision changed")
var ErrFeedbackInvalid = errors.New("invalid feedback")

func (s *Store) ensureFeedbackSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS feedback_reports(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
segment_id TEXT NOT NULL REFERENCES segments(id), submitter_key TEXT NOT NULL,
request_id TEXT NOT NULL, payload_hash TEXT NOT NULL, created_at TEXT NOT NULL,
revision INTEGER NOT NULL, status TEXT NOT NULL CHECK(status IN ('open','resolved')),
resolved_at TEXT, data TEXT NOT NULL, UNIQUE(submitter_key,station_id,request_id));
CREATE INDEX IF NOT EXISTS feedback_status_date ON feedback_reports(status,created_at);
CREATE TABLE IF NOT EXISTS account_traffic_flags(
account_id TEXT PRIMARY KEY REFERENCES accounts(id), test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)));`)
	return err
}

func scanFeedback(row publicationScanner) (domain.FeedbackReport, error) {
	var value domain.FeedbackReport
	var raw []byte
	var resolved sql.NullString
	err := row.Scan(&raw, &value.Revision, &value.Status, &resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	var immutable domain.FeedbackReport
	if err = json.Unmarshal(raw, &immutable); err != nil {
		return value, err
	}
	immutable.Revision, immutable.Status = value.Revision, value.Status
	if resolved.Valid {
		immutable.ResolvedAt, err = time.Parse(sqlTimeLayout, resolved.String)
	}
	return immutable, err
}

// feedbackMember authorizes the exact station association inside the same
// immediate transaction that records a new report. Domain audience policy is
// shared with transcript/media access; an old completed receipt needs no text.
func feedbackMember(ctx context.Context, q querier, stationID, segmentID, actor string, admin bool) (domain.FeedbackAnchor, error) {
	anchor := domain.FeedbackAnchor{StationID: stationID, SegmentID: segmentID}
	channel, err := creatorStation(ctx, q, stationID, actor, admin, false)
	if err != nil {
		return anchor, err
	}
	if channel.DeletedAt != nil {
		return anchor, ErrNotFound
	}
	var associated int
	err = q.QueryRowContext(ctx, `SELECT 1 FROM show_segments JOIN shows ON shows.id=show_segments.show_id
WHERE shows.channel_id=? AND show_segments.segment_id=? LIMIT 1`, stationID, segmentID).Scan(&associated)
	if errors.Is(err, sql.ErrNoRows) {
		return anchor, ErrNotFound
	}
	if err != nil {
		return anchor, err
	}
	segment, err := one[domain.Segment](q.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", segmentID))
	if err != nil {
		return anchor, err
	}
	pub, err := publicationForSegment(ctx, q, stationID, segmentID)
	if err == nil {
		if !domain.CanReadPublication(channel, pub, actor, admin) {
			return anchor, ErrNotFound
		}
		anchor.PublicationID, anchor.ScriptRevision = pub.ID, pub.ScriptRevision
		anchor.Development = pub.Development
	} else if !errors.Is(err, ErrNotFound) {
		return anchor, err
	} else {
		if segment.PublicationID != "" || segment.Origin == domain.OriginCreator {
			return anchor, ErrNotFound
		}
		association, err := stationCoverage(ctx, q, stationID, segmentID)
		if err != nil {
			return anchor, err
		}
		anchor.PublicationID, anchor.ScriptRevision = association.PublicationID, segment.ScriptRevision
		anchor.Development = segment.Development()
	}
	anchor.StoryID, anchor.StoryVersion = segment.StoryID, segment.StoryVersion
	return anchor, nil
}

// SubmitFeedback checks a completed operation before live publication access.
// Only the submitter's content-free receipt crosses that retry boundary.
func (s *Store) SubmitFeedback(ctx context.Context, stationID, submitterKey, actor string, admin bool, input domain.FeedbackInput, now time.Time) (domain.FeedbackReceipt, error) {
	var receipt domain.FeedbackReceipt
	input, err := domain.NormalizeFeedback(input)
	if err != nil || submitterKey == "" || actor == "" {
		return receipt, ErrFeedbackInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return receipt, err
	}
	defer tx.Rollback()
	payloadHash := domain.JSONHash(input)
	var priorHash, raw string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,data FROM feedback_reports WHERE submitter_key=? AND station_id=? AND request_id=?", submitterKey, stationID, input.RequestID).Scan(&priorHash, &raw)
	if err == nil {
		if priorHash != payloadHash {
			return receipt, ErrFeedbackRequestChanged
		}
		var prior domain.FeedbackReport
		if err := json.Unmarshal([]byte(raw), &prior); err != nil {
			return receipt, err
		}
		return prior.Receipt(), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, err
	}
	anchor, err := feedbackMember(ctx, tx, stationID, input.SegmentID, actor, admin)
	if err != nil {
		return receipt, err
	}
	value := domain.FeedbackReport{ID: domain.Hash("feedback-v1", submitterKey, stationID, input.RequestID), FeedbackAnchor: anchor, Category: input.Category, Text: input.Text, CreatedAt: now.UTC(), Revision: 1, Status: "open"}
	data, err := json.Marshal(value)
	if err != nil {
		return receipt, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO feedback_reports(id,station_id,segment_id,submitter_key,request_id,payload_hash,created_at,revision,status,data)
VALUES(?,?,?,?,?,?,?,1,'open',?)`, value.ID, stationID, input.SegmentID, submitterKey, input.RequestID, payloadHash, now.UTC().Format(sqlTimeLayout), string(data)); err != nil {
		return receipt, err
	}
	return value.Receipt(), tx.Commit()
}

func (s *Store) FeedbackReports(ctx context.Context, status string) ([]domain.FeedbackReport, error) {
	if status != "open" && status != "resolved" && status != "all" {
		return nil, ErrFeedbackInvalid
	}
	query := "SELECT data,revision,status,resolved_at FROM feedback_reports"
	args := []any{}
	if status != "all" {
		query += " WHERE status=?"
		args = append(args, status)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at DESC,rowid DESC LIMIT 100", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.FeedbackReport{}
	for rows.Next() {
		value, err := scanFeedback(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (s *Store) FeedbackReport(ctx context.Context, id string) (domain.FeedbackReport, error) {
	return scanFeedback(s.db.QueryRowContext(ctx, "SELECT data,revision,status,resolved_at FROM feedback_reports WHERE id=?", id))
}

func (s *Store) TriageFeedback(ctx context.Context, id string, expected int, status string, now time.Time) (domain.FeedbackReport, error) {
	if status != "open" && status != "resolved" || expected < 1 {
		return domain.FeedbackReport{}, ErrFeedbackInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.FeedbackReport{}, err
	}
	defer tx.Rollback()
	value, err := triageFeedback(ctx, tx, id, expected, status, false, now)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

// triageFeedback is shared with the unified inbox so legacy status writes
// retain one authoritative revision/resolution path. An annotation advances the
// same revision even without a status change, fencing stale old and new callers.
func triageFeedback(ctx context.Context, tx *sql.Tx, id string, expected int, status string, annotated bool, now time.Time) (domain.FeedbackReport, error) {
	value, err := scanFeedback(tx.QueryRowContext(ctx, "SELECT data,revision,status,resolved_at FROM feedback_reports WHERE id=?", id))
	if err != nil {
		return value, err
	}
	if value.Revision != expected {
		return value, ErrFeedbackChanged
	}
	if value.Status == status && !annotated {
		return value, nil
	}
	var resolved any
	if value.Status != status {
		value.ResolvedAt = time.Time{}
		if status == "resolved" {
			value.ResolvedAt = now.UTC()
		}
	}
	if !value.ResolvedAt.IsZero() {
		resolved = value.ResolvedAt.Format(sqlTimeLayout)
	}
	value.Revision++
	value.Status = status
	if _, err = tx.ExecContext(ctx, "UPDATE feedback_reports SET revision=?,status=?,resolved_at=? WHERE id=? AND revision=?", value.Revision, status, resolved, id, expected); err != nil {
		return value, err
	}
	return value, nil
}
