package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

var (
	ErrReportInvalid        = errors.New("invalid listener report")
	ErrReportRequestChanged = errors.New("listener report request payload changed")
	ErrReportChanged        = errors.New("listener report revision changed")
)

func (s *Store) ensureListenerReportsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS listener_reports(
id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('problem','idea')),
category TEXT, status TEXT NOT NULL CHECK(status IN ('new','triaged','planned','fixed','wont_fix')),
station_id TEXT REFERENCES channels(id), segment_id TEXT REFERENCES segments(id), publication_id TEXT,
submitter_key TEXT NOT NULL, account_id TEXT REFERENCES accounts(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, created_at TEXT NOT NULL, revision INTEGER NOT NULL, data TEXT NOT NULL,
UNIQUE(submitter_key,request_id));
CREATE INDEX IF NOT EXISTS listener_reports_date ON listener_reports(created_at,id);
CREATE INDEX IF NOT EXISTS listener_reports_status_date ON listener_reports(status,created_at,id);
CREATE INDEX IF NOT EXISTS listener_reports_station_date ON listener_reports(station_id,created_at,id);
CREATE TABLE IF NOT EXISTS listener_report_revisions(
report_id TEXT NOT NULL, revision INTEGER NOT NULL, status TEXT NOT NULL,
actor_id TEXT NOT NULL, at TEXT NOT NULL, note TEXT NOT NULL,
PRIMARY KEY(report_id,revision));`)
	return err
}

// ReportSubmitterKey keeps account identifiers out of the idempotency key.
func ReportSubmitterKey(accountID string) string {
	return auth.HashSecret("report-account:" + accountID)
}

func normalizeReport(input domain.ListenerReportInput) (domain.ListenerReportInput, error) {
	input, err := domain.NormalizeListenerReport(input)
	if err != nil {
		return input, ErrReportInvalid
	}
	c := &input.Context
	if utf8.RuneCountInString(c.Build) > insights.ClientErrorBuildMax || utf8.RuneCountInString(c.Route) > insights.ClientErrorRouteMax ||
		c.Client != "" && !validTelemetryClient(c.Client) || c.PlayerStyle != "" && !domain.ValidPlayerStyle(c.PlayerStyle) ||
		c.PlayID != "" && !validPlayKey(c.PlayID, insights.PlayIDMax) || c.PositionMS < 0 || c.PositionMS > insights.PlayClockMaxMS || len(c.RecentErrors) > domain.ReportRecentErrorsMax {
		return input, ErrReportInvalid
	}
	switch c.PlayState {
	case "", "playing", "paused", "waiting", "error", "idle":
	default:
		return input, ErrReportInvalid
	}
	for _, fingerprint := range c.RecentErrors {
		if len(fingerprint) != insights.ClientErrorFingerprintHexLength {
			return input, ErrReportInvalid
		}
		if _, err := hex.DecodeString(fingerprint); err != nil {
			return input, ErrReportInvalid
		}
	}
	// Share PR 3's diagnostic fallback policy instead of interpreting paths or text.
	safe := (ClientError{Build: c.Build, Route: c.Route, Client: c.Client}).Sanitized()
	c.Build, c.Route, c.Client = safe.Build, safe.Route, safe.Client
	c.Format = "" // Only the segment supplies format, including on idempotent retries.
	if c.RecentErrors == nil {
		c.RecentErrors = []string{}
	}
	return input, nil
}

type reportLink struct{ station, segment string }

// reportAnchor resolves optional links and reuses the legacy reporter's exact
// audience checks inside the write transaction. IDs alone grant no access.
func reportAnchor(ctx context.Context, q querier, station, segment, pub, actor string, admin bool) (domain.FeedbackAnchor, error) {
	if segment == "" && pub == "" {
		if station != "" {
			channel, err := creatorStation(ctx, q, station, actor, admin, false)
			if err != nil {
				return domain.FeedbackAnchor{}, err
			}
			if channel.DeletedAt != nil {
				return domain.FeedbackAnchor{}, ErrNotFound
			}
		}
		return domain.FeedbackAnchor{StationID: station}, nil
	}
	links := []reportLink{}
	if station != "" && segment != "" {
		links = append(links, reportLink{station, segment})
	} else {
		query := `SELECT DISTINCT shows.channel_id,show_segments.segment_id FROM show_segments JOIN shows ON shows.id=show_segments.show_id WHERE show_segments.segment_id=? ORDER BY shows.channel_id`
		args := []any{segment}
		if segment == "" {
			query = `SELECT station_id,segment_id FROM station_publications WHERE id=? UNION SELECT station_id,segment_id FROM station_segment_coverage WHERE publication_id=? ORDER BY station_id,segment_id`
			args = []any{pub, pub}
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return domain.FeedbackAnchor{}, err
		}
		for rows.Next() {
			var link reportLink
			if err := rows.Scan(&link.station, &link.segment); err != nil {
				rows.Close()
				return domain.FeedbackAnchor{}, err
			}
			if station == "" || station == link.station {
				links = append(links, link)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return domain.FeedbackAnchor{}, err
		}
	}
	if len(links) == 0 && pub != "" && segment == "" {
		// Publications in verified legacy shows predate the coverage map. This
		// mirrors CoveragePublication's read-only synthetic-ID fallback, without
		// creating a mapping or inferring heard coverage from segment history.
		query := `SELECT DISTINCT shows.channel_id,segments.id FROM show_segments
JOIN shows ON shows.id=show_segments.show_id JOIN segments ON segments.id=show_segments.segment_id
WHERE COALESCE(json_extract(segments.data,'$.publication_id'),'')=''
AND NOT EXISTS(SELECT 1 FROM station_segment_coverage c WHERE c.station_id=shows.channel_id AND c.segment_id=segments.id)`
		args := []any{}
		if station != "" {
			query += " AND shows.channel_id=?"
			args = append(args, station)
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return domain.FeedbackAnchor{}, err
		}
		for rows.Next() {
			var link reportLink
			if err := rows.Scan(&link.station, &link.segment); err != nil {
				rows.Close()
				return domain.FeedbackAnchor{}, err
			}
			if domain.AutomaticPublicationID(link.station, link.segment) == pub {
				links = append(links, link)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return domain.FeedbackAnchor{}, err
		}
	}
	for _, link := range links {
		anchor, err := feedbackMember(ctx, q, link.station, link.segment, actor, admin)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return anchor, err
		}
		if pub == "" || pub == anchor.PublicationID {
			return anchor, nil
		}
	}
	return domain.FeedbackAnchor{}, ErrNotFound
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const listenerReportColumns = `id,kind,COALESCE(category,''),status,COALESCE(station_id,''),COALESCE(segment_id,''),COALESCE(publication_id,''),created_at,revision,data`

func scanListenerReport(row publicationScanner) (domain.ListenerReport, error) {
	var value domain.ListenerReport
	var at string
	var data []byte
	err := row.Scan(&value.ID, &value.Kind, &value.Category, &value.Status, &value.StationID, &value.SegmentID, &value.PublicationID, &at, &value.Revision, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err == nil {
		value.CreatedAt, err = time.Parse(sqlTimeLayout, at)
	}
	if err == nil {
		err = json.Unmarshal(data, &value.Data)
	}
	return value, err
}

func legacyListenerReport(value domain.FeedbackReport) domain.ListenerReport {
	status := "new"
	if value.Status == "resolved" {
		status = "fixed"
	}
	return domain.ListenerReport{ID: value.ID, Kind: "problem", Category: value.Category, Status: status, StationID: value.StationID, SegmentID: value.SegmentID, PublicationID: value.PublicationID, CreatedAt: value.CreatedAt, Revision: value.Revision, Legacy: true,
		Data: domain.ListenerReportData{Description: value.Text, Context: domain.ReportContext{RecentErrors: []string{}}}}
}

// insertListenerReport accepts a normalized, authorized snapshot. The caller
// owns its transaction, including rating-triggered reports and their revision.
func insertListenerReport(ctx context.Context, tx *sql.Tx, value domain.ListenerReport, submitter, account, requestID, payloadHash string) error {
	data, err := json.Marshal(value.Data)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO listener_reports(id,kind,category,status,station_id,segment_id,publication_id,submitter_key,account_id,request_id,payload_hash,created_at,revision,data) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		value.ID, value.Kind, nullableString(value.Category), value.Status, nullableString(value.StationID), nullableString(value.SegmentID), nullableString(value.PublicationID), submitter, nullableString(account), requestID, payloadHash, value.CreatedAt.Format(sqlTimeLayout), value.Revision, string(data))
	if err != nil {
		return err
	}
	// Submission identity remains in account_id; the administrator audit does
	// not expose a raw listener account as its initial status actor.
	return appendReportRevision(ctx, tx, value, "", "", value.CreatedAt)
}

func appendReportRevision(ctx context.Context, tx *sql.Tx, value domain.ListenerReport, actor, note string, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO listener_report_revisions(report_id,revision,status,actor_id,at,note) VALUES(?,?,?,?,?,?)`, value.ID, value.Revision, value.Status, actor, at.UTC().Format(sqlTimeLayout), note)
	return err
}

// SubmitListenerReport checks an accepted receipt before live audience checks,
// matching SubmitFeedback's retry contract without re-exposing submitted text.
func (s *Store) SubmitListenerReport(ctx context.Context, account, actor string, admin bool, input domain.ListenerReportInput, now time.Time) (domain.ListenerReport, bool, error) {
	input, err := normalizeReport(input)
	if err != nil || account == "" || actor == "" || now.IsZero() {
		return domain.ListenerReport{}, false, ErrReportInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ListenerReport{}, false, err
	}
	defer tx.Rollback()
	submitter, hash := ReportSubmitterKey(account), domain.JSONHash(input)
	var prior string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash FROM listener_reports WHERE submitter_key=? AND request_id=?", submitter, input.RequestID).Scan(&prior)
	if err == nil {
		if prior != hash {
			return domain.ListenerReport{}, false, ErrReportRequestChanged
		}
		value, err := scanListenerReport(tx.QueryRowContext(ctx, "SELECT "+listenerReportColumns+" FROM listener_reports WHERE submitter_key=? AND request_id=?", submitter, input.RequestID))
		return value, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.ListenerReport{}, false, err
	}
	anchor, err := reportAnchor(ctx, tx, input.StationID, input.SegmentID, input.PublicationID, actor, admin)
	if err != nil {
		return domain.ListenerReport{}, false, err
	}
	if anchor.SegmentID != "" {
		segment, err := one[domain.Segment](tx.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", anchor.SegmentID))
		if err != nil {
			return domain.ListenerReport{}, false, err
		}
		input.Context.Format = segment.Format
	}
	value := domain.ListenerReport{ID: domain.Hash("listener-report-v1", submitter, input.RequestID), Kind: input.Kind, Category: input.Category, Status: "new", Revision: 1, StationID: anchor.StationID, SegmentID: anchor.SegmentID, PublicationID: anchor.PublicationID, CreatedAt: now.UTC(), Data: input.ListenerReportData}
	if err := insertListenerReport(ctx, tx, value, submitter, account, input.RequestID, hash); err != nil {
		return value, false, err
	}
	err = tx.Commit()
	return value, err == nil, err
}

func (s *Store) ListenerReport(ctx context.Context, id string) (domain.ListenerReport, error) {
	value, err := scanListenerReport(s.db.QueryRowContext(ctx, "SELECT "+listenerReportColumns+" FROM listener_reports WHERE id=?", id))
	if !errors.Is(err, ErrNotFound) {
		return value, err
	}
	legacy, err := s.FeedbackReport(ctx, id)
	return legacyListenerReport(legacy), err
}

type ReportFilter struct {
	Status, Kind, Station, Cursor string
	Limit                         int
}
type reportCursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

func (s *Store) ListenerReports(ctx context.Context, filter ReportFilter) (domain.ReportPage, error) {
	page := domain.ReportPage{Reports: []domain.ListenerReport{}}
	if filter.Status != "" && filter.Status != "all" && !domain.ValidReportStatus(filter.Status) || filter.Kind != "" && filter.Kind != "problem" && filter.Kind != "idea" || filter.Limit < 0 || filter.Limit > domain.ReportsPageMax {
		return page, ErrReportInvalid
	}
	if filter.Limit == 0 {
		filter.Limit = domain.ReportsPageMax
	}
	var cursor reportCursor
	if filter.Cursor != "" {
		if len(filter.Cursor) > insights.InsightCursorBytesMax {
			return page, ErrReportInvalid
		}
		data, err := base64.RawURLEncoding.DecodeString(filter.Cursor)
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.At.IsZero() || cursor.ID == "" {
			return page, ErrReportInvalid
		}
	}
	// UNION only skinny indexed fields; load descriptions after paging.
	query := `SELECT id,created_at FROM (SELECT id,created_at,status,kind,station_id FROM listener_reports UNION ALL SELECT id,created_at,CASE status WHEN 'open' THEN 'new' ELSE 'fixed' END,'problem',station_id FROM feedback_reports) WHERE 1`
	args := []any{}
	if filter.Status != "" && filter.Status != "all" {
		query += " AND status=?"
		args = append(args, filter.Status)
	}
	if filter.Kind != "" {
		query += " AND kind=?"
		args = append(args, filter.Kind)
	}
	if filter.Station != "" {
		query += " AND station_id=?"
		args = append(args, filter.Station)
	}
	if filter.Cursor != "" {
		query += " AND (created_at<? OR (created_at=? AND id<?))"
		at := cursor.At.UTC().Format(sqlTimeLayout)
		args = append(args, at, at, cursor.ID)
	}
	query += " ORDER BY created_at DESC,id DESC LIMIT ?"
	args = append(args, filter.Limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	keys := []reportCursor{}
	for rows.Next() {
		var key reportCursor
		var at string
		if err := rows.Scan(&key.ID, &at); err != nil {
			rows.Close()
			return page, err
		}
		key.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			rows.Close()
			return page, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	if len(keys) > filter.Limit {
		keys = keys[:filter.Limit]
		data, _ := json.Marshal(keys[len(keys)-1])
		page.Next = base64.RawURLEncoding.EncodeToString(data)
	}
	for _, key := range keys {
		value, err := s.ListenerReport(ctx, key.ID)
		if err != nil {
			return page, err
		}
		page.Reports = append(page.Reports, value)
	}
	return page, nil
}

func (s *Store) ListenerReportRevisions(ctx context.Context, id string) ([]domain.ListenerReportRevision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT revision,status,actor_id,at,note,
EXISTS(SELECT 1 FROM feedback_reports f WHERE f.id=r.report_id)
FROM listener_report_revisions r WHERE report_id=? ORDER BY revision`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.ListenerReportRevision{}
	for rows.Next() {
		v := domain.ListenerReportRevision{ReportID: id}
		var at string
		if err := rows.Scan(&v.Revision, &v.Status, &v.ActorID, &at, &v.Note, &v.Legacy); err != nil {
			return nil, err
		}
		v.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func (s *Store) TriageListenerReport(ctx context.Context, id string, expected int, status, actor, note string, now time.Time) (domain.ListenerReport, error) {
	note = strings.TrimSpace(note)
	if expected < 1 || !domain.ValidReportStatus(status) || utf8.RuneCountInString(note) > domain.ReportNoteMax {
		return domain.ListenerReport{}, ErrReportInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ListenerReport{}, err
	}
	defer tx.Rollback()
	value, err := scanListenerReport(tx.QueryRowContext(ctx, "SELECT "+listenerReportColumns+" FROM listener_reports WHERE id=?", id))
	if errors.Is(err, ErrNotFound) {
		mapped := "open"
		if status == "fixed" || status == "wont_fix" {
			mapped = "resolved"
		}
		legacy, err := triageFeedback(ctx, tx, id, expected, mapped, note != "", now)
		if errors.Is(err, ErrFeedbackChanged) {
			return value, ErrReportChanged
		}
		if err != nil {
			return value, err
		}
		value = legacyListenerReport(legacy)
		if value.Revision != expected {
			if err := appendReportRevision(ctx, tx, value, actor, note, now); err != nil {
				return value, err
			}
		}
		return value, tx.Commit()
	}
	if err != nil {
		return value, err
	}
	if value.Revision != expected {
		return value, ErrReportChanged
	}
	if value.Status == status && note == "" {
		return value, nil
	}
	value.Revision++
	value.Status = status
	if _, err := tx.ExecContext(ctx, "UPDATE listener_reports SET status=?,revision=? WHERE id=? AND revision=?", status, value.Revision, id, expected); err != nil {
		return value, err
	}
	if err := appendReportRevision(ctx, tx, value, actor, note, now); err != nil {
		return value, err
	}
	return value, tx.Commit()
}
