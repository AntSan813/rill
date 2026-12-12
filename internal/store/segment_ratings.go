package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

var (
	ErrRatingInvalid   = errors.New("invalid segment rating")
	ErrRatingsDisabled = errors.New("segment ratings disabled")
)

func (s *Store) ensureSegmentRatingsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS segment_ratings(
listener_id TEXT NOT NULL, publication_id TEXT NOT NULL,
station_id TEXT NOT NULL REFERENCES channels(id), segment_id TEXT NOT NULL REFERENCES segments(id),
rating TEXT NOT NULL CHECK(rating IN ('up','down','none')), reasons TEXT NOT NULL,
note TEXT NOT NULL, play_id TEXT NOT NULL, position_ms INTEGER NOT NULL,
created_at TEXT NOT NULL, updated_at TEXT NOT NULL, revision INTEGER NOT NULL,
PRIMARY KEY(listener_id,publication_id));
CREATE INDEX IF NOT EXISTS segment_ratings_updated ON segment_ratings(updated_at);
CREATE INDEX IF NOT EXISTS segment_ratings_station_updated ON segment_ratings(station_id,updated_at);
CREATE TABLE IF NOT EXISTS segment_rating_revisions(
listener_id TEXT NOT NULL, publication_id TEXT NOT NULL, revision INTEGER NOT NULL,
rating TEXT NOT NULL CHECK(rating IN ('up','down','none')), reasons TEXT NOT NULL, note TEXT NOT NULL,
at TEXT NOT NULL, PRIMARY KEY(listener_id,publication_id,revision));`)
	return err
}

const segmentRatingColumns = `listener_id,publication_id,station_id,segment_id,rating,reasons,note,play_id,position_ms,created_at,updated_at,revision`

func scanSegmentRating(row publicationScanner) (domain.SegmentRating, error) {
	var value domain.SegmentRating
	var reasons []byte
	var created, updated string
	err := row.Scan(&value.ListenerID, &value.PublicationID, &value.StationID, &value.SegmentID, &value.Rating, &reasons, &value.Note, &value.PlayID, &value.PositionMS, &created, &updated, &value.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(reasons, &value.Reasons)
	}
	if err == nil {
		value.CreatedAt, err = time.Parse(sqlTimeLayout, created)
	}
	if err == nil {
		value.UpdatedAt, err = time.Parse(sqlTimeLayout, updated)
	}
	return value, err
}

func (s *Store) SegmentRating(ctx context.Context, listener, publication string) (domain.SegmentRating, error) {
	return scanSegmentRating(s.db.QueryRowContext(ctx, "SELECT "+segmentRatingColumns+" FROM segment_ratings WHERE listener_id=? AND publication_id=?", listener, publication))
}

// SaveSegmentRating binds access to the exact publication and creates the
// editorial/audio report in the same transaction. A reserved request namespace
// separates automatic reports from listener-chosen manual request IDs.
// admitReport shares the HTTP report budget, only for a new report after access
// and deduplication checks. Nil permits trusted internal writes without a quota.
func (s *Store) SaveSegmentRating(ctx context.Context, listener, account string, admin bool, publication string, input domain.SegmentRatingInput, now time.Time, admitReport func() bool) (domain.SegmentRating, []domain.ListenerReport, error) {
	input, err := domain.NormalizeSegmentRating(input)
	if err != nil || listener == "" || publication == "" || len(publication) > domain.ReportIdentifierMax || now.IsZero() ||
		input.PlayID != "" && !validPlayKey(input.PlayID, insights.PlayIDMax) || input.PositionMS < 0 || input.PositionMS > insights.PlayClockMaxMS {
		return domain.SegmentRating{}, nil, ErrRatingInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.SegmentRating{}, nil, err
	}
	defer tx.Rollback()
	settings, err := developerSettings(ctx, tx)
	if err != nil {
		return domain.SegmentRating{}, nil, err
	}
	if !settings.SegmentRatings {
		return domain.SegmentRating{}, nil, ErrRatingsDisabled
	}
	if account != "" {
		var bound string
		err := tx.QueryRowContext(ctx, "SELECT listener_id FROM accounts WHERE id=? AND active=1", account).Scan(&bound)
		if errors.Is(err, sql.ErrNoRows) || err == nil && bound != listener {
			return domain.SegmentRating{}, nil, ErrRatingInvalid
		}
		if err != nil {
			return domain.SegmentRating{}, nil, err
		}
	}
	anchor, err := reportAnchor(ctx, tx, "", "", publication, listener, admin)
	if err != nil {
		return domain.SegmentRating{}, nil, err
	}
	if ok, err := frameSegmentPrerequisite(ctx, tx, anchor.StationID, anchor.SegmentID, listener); err != nil {
		return domain.SegmentRating{}, nil, err
	} else if !ok {
		return domain.SegmentRating{}, nil, ErrNotFound
	}
	current, err := scanSegmentRating(tx.QueryRowContext(ctx, "SELECT "+segmentRatingColumns+" FROM segment_ratings WHERE listener_id=? AND publication_id=?", listener, publication))
	if err == nil && current.Rating == input.Rating && current.Note == input.Note && current.PlayID == input.PlayID && current.PositionMS == input.PositionMS && slices.Equal(current.Reasons, input.Reasons) {
		return current, nil, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return current, nil, err
	}
	value := domain.SegmentRating{ListenerID: listener, PublicationID: publication, StationID: anchor.StationID, SegmentID: anchor.SegmentID, SegmentRatingInput: input, CreatedAt: now.UTC(), UpdatedAt: now.UTC(), Revision: 1}
	if err == nil {
		value.CreatedAt, value.Revision = current.CreatedAt, current.Revision+1
	}
	reasons, err := json.Marshal(input.Reasons)
	if err != nil {
		return value, nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO segment_ratings(`+segmentRatingColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(listener_id,publication_id) DO UPDATE SET rating=excluded.rating,reasons=excluded.reasons,note=excluded.note,play_id=excluded.play_id,position_ms=excluded.position_ms,updated_at=excluded.updated_at,revision=excluded.revision`,
		listener, publication, value.StationID, value.SegmentID, value.Rating, string(reasons), value.Note, value.PlayID, value.PositionMS, value.CreatedAt.Format(sqlTimeLayout), value.UpdatedAt.Format(sqlTimeLayout), value.Revision)
	if err != nil {
		return value, nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO segment_rating_revisions(listener_id,publication_id,revision,rating,reasons,note,at) VALUES(?,?,?,?,?,?,?)`, listener, publication, value.Revision, value.Rating, string(reasons), value.Note, value.UpdatedAt.Format(sqlTimeLayout)); err != nil {
		return value, nil, err
	}
	created := []domain.ListenerReport{}
	category := ""
	if slices.Contains(input.Reasons, "audio_problem") {
		category = "audio"
	}
	if slices.Contains(input.Reasons, "fact_wrong") {
		category = "content"
	}
	if category != "" {
		// One automatic problem per listener/publication across vote changes,
		// removals and retries, even when both report-producing reasons are used.
		requestID := "rating:" + domain.Hash(listener, publication)
		submitter := ReportSubmitterKey(account)
		if account == "" {
			submitter = ReportSubmitterKey("local:" + listener)
		}
		reportID := domain.Hash("listener-rating-report-v1", listener, publication)
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM listener_reports WHERE id=?`, reportID).Scan(&exists)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return value, nil, err
		}
		if errors.Is(err, sql.ErrNoRows) && (admitReport == nil || admitReport()) {
			description := input.Note
			if description == "" {
				description = "Listener marked this segment"
			}
			segment, err := one[domain.Segment](tx.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", anchor.SegmentID))
			if err != nil {
				return value, nil, err
			}
			report := domain.ListenerReport{ID: reportID, Kind: "problem", Category: category, Status: "new", StationID: anchor.StationID, SegmentID: anchor.SegmentID, PublicationID: publication, CreatedAt: now.UTC(), Revision: 1,
				Data: domain.ListenerReportData{Description: description, Context: domain.ReportContext{PlayID: input.PlayID, PositionMS: input.PositionMS, Format: segment.Format, RecentErrors: []string{}}}}
			if err := insertListenerReport(ctx, tx, report, submitter, account, requestID, domain.JSONHash(input)); err != nil {
				return value, nil, err
			}
			created = append(created, report)
		}
	}
	if err := tx.Commit(); err != nil {
		return value, nil, err
	}
	return value, created, nil
}
