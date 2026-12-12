package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

var (
	ErrCompletionChanged = errors.New("completion id reused with different publication")
	ErrCompletionInvalid = errors.New("completion does not match the published station coverage")
)

// This migration is additive. Legacy history remains intact and is never
// assigned an account, a station or a new development by this migration.
func (s *Store) ensureFiniteListeningSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS station_segment_coverage(
station_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),
publication_id TEXT NOT NULL UNIQUE, associated_at TEXT NOT NULL, data TEXT NOT NULL,
PRIMARY KEY(station_id,segment_id));
CREATE TABLE IF NOT EXISTS listener_completion_facts(
listener_id TEXT NOT NULL, completion_id TEXT NOT NULL, station_id TEXT NOT NULL,
publication_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),
coverage_id TEXT NOT NULL, completed_at TEXT NOT NULL, account_id TEXT REFERENCES accounts(id),
test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), data TEXT NOT NULL,
PRIMARY KEY(listener_id,completion_id));
CREATE INDEX IF NOT EXISTS completion_station_coverage ON listener_completion_facts(listener_id,station_id,coverage_id);
CREATE INDEX IF NOT EXISTS completion_station_date ON listener_completion_facts(station_id,completed_at);`)
	return err
}

func (s *Store) StationCoverageAssociations(ctx context.Context, station string) ([]domain.StationCoverage, error) {
	return many[domain.StationCoverage](ctx, s.db, "SELECT data FROM station_segment_coverage WHERE station_id=? ORDER BY associated_at,publication_id", station)
}

// stationCoverage reads the canonical creator mapping first, then the forward
// automatic lineage. A legacy fallback requires a real immutable show
// association; Segment.ChannelID alone is not publication evidence.
func stationCoverage(ctx context.Context, q querier, station, segmentID string) (domain.StationCoverage, error) {
	pub, err := publicationForSegment(ctx, q, station, segmentID)
	if err == nil {
		return domain.CreatorCoverage(pub), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.StationCoverage{}, err
	}
	value, err := one[domain.StationCoverage](q.QueryRowContext(ctx, "SELECT data FROM station_segment_coverage WHERE station_id=? AND segment_id=?", station, segmentID))
	if err == nil || !errors.Is(err, ErrNotFound) {
		return value, err
	}
	segment, err := one[domain.Segment](q.QueryRowContext(ctx, `SELECT segments.data FROM segments
JOIN show_segments ON segments.id=show_segments.segment_id JOIN shows ON shows.id=show_segments.show_id
WHERE shows.channel_id=? AND segments.id=? ORDER BY shows.created_at,shows.rowid LIMIT 1`, station, segmentID))
	if err != nil {
		return value, err
	}
	if segment.PublicationID != "" {
		return value, ErrNotFound
	}
	show, err := one[domain.Show](q.QueryRowContext(ctx, `SELECT shows.data FROM shows JOIN show_segments ON shows.id=show_segments.show_id
WHERE shows.channel_id=? AND show_segments.segment_id=? ORDER BY shows.created_at,shows.rowid LIMIT 1`, station, segmentID))
	if err != nil {
		return value, err
	}
	key := domain.CoverageKey{StationID: station, StoryID: segment.StoryID, Development: segment.Development()}
	if !key.Valid() {
		return value, ErrCompletionInvalid
	}
	return domain.StationCoverage{StationID: station, SegmentID: segmentID, PublicationID: domain.AutomaticPublicationID(station, segmentID), Coverage: key, CoverageID: key.ID(), Provenance: domain.CoverageLegacy, FirstEligibleAt: segmentReportingAt(segment), AssociatedAt: show.CreatedAt, GlobalDevelopment: segment.Development()}, nil
}

func (s *Store) StationCoverage(ctx context.Context, station, segment string) (domain.StationCoverage, error) {
	return stationCoverage(ctx, s.db, station, segment)
}

// CoveragePublication resolves an active exact association independently of
// today's eligible pool. Supersession or curation exclusion never repins the
// conversation that is already playing.
func (s *Store) CoveragePublication(ctx context.Context, station, publicationID string) (domain.StationCoverage, error) {
	pub, err := publication(ctx, s.db, station, publicationID)
	if err == nil {
		return domain.CreatorCoverage(pub), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.StationCoverage{}, err
	}
	value, err := one[domain.StationCoverage](s.db.QueryRowContext(ctx, "SELECT data FROM station_segment_coverage WHERE station_id=? AND publication_id=?", station, publicationID))
	if err == nil || !errors.Is(err, ErrNotFound) {
		return value, err
	}
	// Legacy synthetic IDs predate the map. Resolve against verified immutable
	// show membership without persisting an inferred association.
	segments, err := many[domain.Segment](ctx, s.db, `SELECT DISTINCT segments.data FROM segments JOIN show_segments ON segments.id=show_segments.segment_id JOIN shows ON shows.id=show_segments.show_id WHERE shows.channel_id=?`, station)
	if err != nil {
		return value, err
	}
	for _, segment := range segments {
		if segment.PublicationID == "" && domain.AutomaticPublicationID(station, segment.ID) == publicationID {
			return s.StationCoverage(ctx, station, segment.ID)
		}
	}
	return value, ErrNotFound
}

func segmentReportingAt(segment domain.Segment) time.Time {
	memory := map[string]bool{}
	for _, value := range segment.Memories {
		for _, source := range value.Sources {
			memory[source.ID] = true
		}
	}
	var at time.Time
	for _, report := range segment.Sources {
		if !memory[report.ID] && report.PublishedAt.After(at) {
			at = report.PublishedAt
		}
	}
	return at
}

func persistStationCoverage(ctx context.Context, tx *sql.Tx, show domain.Show, item domain.ShowItem) error {
	if item.Coverage == nil || item.Coverage.Provenance == domain.CoverageCreator || item.Coverage.Provenance == domain.CoverageLegacy {
		return nil
	}
	value := *item.Coverage
	segment, err := one[domain.Segment](tx.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", item.SegmentID))
	if err != nil {
		return err
	}
	if !value.Coverage.Valid() || value.Coverage.StationID != show.ChannelID || value.Coverage.StoryID != segment.StoryID || value.Provenance != domain.CoverageAutomatic {
		return ErrCompletionInvalid
	}
	value.StationID, value.SegmentID = show.ChannelID, segment.ID
	value.PublicationID = domain.AutomaticPublicationID(show.ChannelID, segment.ID)
	value.CoverageID = value.Coverage.ID()
	value.AssociatedAt, value.GlobalDevelopment = show.CreatedAt.UTC(), segment.Development()
	existing, err := one[domain.StationCoverage](tx.QueryRowContext(ctx, "SELECT data FROM station_segment_coverage WHERE station_id=? AND segment_id=?", show.ChannelID, segment.ID))
	if err == nil {
		if existing.Coverage != value.Coverage || !existing.FirstEligibleAt.Equal(value.FirstEligibleAt) {
			return fmt.Errorf("%w: an immutable segment already pins another coverage", ErrCompletionInvalid)
		}
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data) VALUES(?,?,?,?,?)", value.StationID, value.SegmentID, value.PublicationID, value.AssociatedAt.Format(sqlTimeLayout), data)
	return err
}

// PublishPrepared associates one exact publication without replacing shared
// channel_playout or acknowledging unrelated reporting in pipeline_checkpoints.
// Live settings and publication access are rechecked in the publication Tx.
func (s *Store) PublishPrepared(ctx context.Context, show domain.Show, segments []domain.Segment, settingsVersion int, actor string, admin bool) error {
	if len(show.Items) != 1 {
		return ErrCompletionInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, show.ChannelID, actor, admin, false)
	if err != nil {
		return err
	}
	if channel.SettingsVersion != settingsVersion {
		return ErrConflict
	}
	item := show.Items[0]
	if channel.ManualPublication() {
		pub, err := publicationForSegment(ctx, tx, channel.ID, item.SegmentID)
		if err != nil {
			return err
		}
		if !domain.CanReadPublication(channel, pub, actor, admin) {
			return ErrNotFound
		}
	} else if item.Coverage == nil || item.Coverage.Coverage.StationID != channel.ID {
		return ErrCompletionInvalid
	}
	if err = insertPublicationManifest(ctx, tx, show, segments); err != nil {
		return err
	}
	return tx.Commit()
}

func sameCompletion(a, b domain.ExactCompletion) bool {
	return a.CompletionID == b.CompletionID && a.StationID == b.StationID && a.PublicationID == b.PublicationID && a.SegmentID == b.SegmentID && a.Coverage == b.Coverage
}

type completionScanner interface{ Scan(...any) error }

func scanCompletion(row completionScanner) (domain.ExactCompletion, error) {
	var value domain.ExactCompletion
	var raw []byte
	var account sql.NullString
	var test bool
	err := row.Scan(&raw, &account, &test)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, err
	}
	value.AuthenticatedAccountID, value.TestTraffic = account.String, test
	return value, nil
}

// CompletePublication accepts a fact once, deriving coverage from the exact
// immutable publication. Retry lookup precedes availability checks so a
// previously accepted fact has the same receipt after withdrawal or settings
// changes. Conflicting reuse never moves history or creates another fact.
func (s *Store) CompletePublication(ctx context.Context, listener, actor string, admin bool, request domain.ExactCompletion, now time.Time) (domain.ExactCompletion, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ExactCompletion{}, err
	}
	defer tx.Rollback()
	existing, err := scanCompletion(tx.QueryRowContext(ctx, "SELECT data,account_id,test_traffic FROM listener_completion_facts WHERE listener_id=? AND completion_id=?", listener, request.CompletionID))
	if err == nil {
		if !sameCompletion(existing, request) {
			return existing, ErrCompletionChanged
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return existing, err
	}
	if request.CompletionID == "" || request.StationID == "" || request.PublicationID == "" || request.SegmentID == "" || !request.Coverage.Valid() {
		return existing, ErrCompletionInvalid
	}
	channel, err := creatorStation(ctx, tx, request.StationID, actor, admin, false)
	if err != nil {
		return existing, err
	}
	association, err := stationCoverage(ctx, tx, request.StationID, request.SegmentID)
	if err != nil {
		return existing, err
	}
	if request.PublicationID != association.PublicationID || request.Coverage != association.Coverage {
		return existing, ErrCompletionInvalid
	}
	if association.Provenance == domain.CoverageCreator {
		pub, err := publication(ctx, tx, request.StationID, request.PublicationID)
		if err != nil {
			return existing, err
		}
		if !domain.CanReadPublication(channel, pub, actor, admin) {
			return existing, ErrNotFound
		}
	}
	if ok, err := frameSegmentPrerequisite(ctx, tx, request.StationID, request.SegmentID, listener); err != nil {
		return existing, err
	} else if !ok {
		return existing, ErrCompletionInvalid
	}
	request.CoverageID, request.CoverageProvenance = association.CoverageID, association.Provenance
	request.CompletedAt = now.UTC()
	if request.AuthenticatedAccountID != "" {
		var pinnedListener string
		err = tx.QueryRowContext(ctx, "SELECT listener_id FROM accounts WHERE id=? AND active=1", request.AuthenticatedAccountID).Scan(&pinnedListener)
		if errors.Is(err, sql.ErrNoRows) || err == nil && pinnedListener != listener {
			return existing, ErrCompletionInvalid
		}
		if err != nil {
			return existing, err
		}
	}
	request.TestTraffic, err = accountTestTraffic(ctx, tx, request.AuthenticatedAccountID)
	if err != nil {
		return existing, err
	}
	data, err := json.Marshal(request)
	if err != nil {
		return existing, err
	}
	var account any
	if request.AuthenticatedAccountID != "" {
		account = request.AuthenticatedAccountID
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,account_id,test_traffic,data) VALUES(?,?,?,?,?,?,?,?,?,?)`, listener, request.CompletionID, request.StationID, request.PublicationID, request.SegmentID, request.CoverageID, request.CompletedAt.Format(sqlTimeLayout), account, request.TestTraffic, data); err != nil {
		return existing, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO listener_history(listener_id,segment_id,completed_at) VALUES(?,?,?) ON CONFLICT(listener_id,segment_id) DO NOTHING`, listener, request.SegmentID, request.CompletedAt.Format(sqlTimeLayout)); err != nil {
		return existing, err
	}
	return request, tx.Commit()
}

func (s *Store) CompletionFacts(ctx context.Context, listener string) ([]domain.ExactCompletion, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data,account_id,test_traffic FROM listener_completion_facts WHERE listener_id=? ORDER BY completed_at DESC,completion_id", listener)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.ExactCompletion{}
	for rows.Next() {
		value, err := scanCompletion(rows)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// CoverageListeningTime retains the exact immutable segment alongside the
// (segment, coverage, audible milliseconds) result for read-only asset lookup.
// It stores no duration and is not a client request or response type.
type CoverageListeningTime struct {
	SegmentID  string
	CoverageID string
	ListenedMS int64
	Segment    domain.Segment
}

// CoverageListeningTimes aggregates accepted audible counters across sessions
// in one query. Session attribution and immutable automatic/creator mappings
// keep another station, standalone playback and unmapped segments out. API
// initialization supplies the existing listener tracking tables.
func (s *Store) CoverageListeningTimes(ctx context.Context, listener, station string) ([]CoverageListeningTime, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.segment_id,SUM(t.listened_ms),g.data,c.data,p.data
FROM listener_segment_time t
JOIN listener_sessions sessions ON sessions.listener_id=t.listener_id AND sessions.session_id=t.session_id
JOIN segments g ON g.id=t.segment_id
LEFT JOIN station_segment_coverage c ON c.station_id=sessions.station_id AND c.segment_id=t.segment_id
LEFT JOIN station_publications p ON p.station_id=sessions.station_id AND p.segment_id=t.segment_id
WHERE t.listener_id=? AND sessions.station_id=? AND t.listened_ms>0
  AND (c.segment_id IS NOT NULL OR p.segment_id IS NOT NULL)
GROUP BY t.segment_id
ORDER BY t.segment_id`, listener, station)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []CoverageListeningTime{}
	for rows.Next() {
		var value CoverageListeningTime
		var raw []byte
		var automatic, creator sql.NullString
		if err := rows.Scan(&value.SegmentID, &value.ListenedMS, &raw, &automatic, &creator); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &value.Segment); err != nil {
			return nil, err
		}
		if creator.Valid {
			var publication domain.Publication
			if err := json.Unmarshal([]byte(creator.String), &publication); err != nil {
				return nil, err
			}
			value.CoverageID = publication.Coverage().ID()
		} else {
			var coverage domain.StationCoverage
			if err := json.Unmarshal([]byte(automatic.String), &coverage); err != nil {
				return nil, err
			}
			value.CoverageID = coverage.CoverageID
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// HeardCoverage unions accepted completions with skipped exact station
// coverage. A skip's session pins its station; a standalone skip cannot infer
// one from later show membership. Legacy segment-only history remains unknown
// and never becomes station suppression through retrospective associations.
func (s *Store) HeardCoverage(ctx context.Context, listener, station string) (map[string]bool, error) {
	return s.heardCoverage(ctx, station, []string{listener})
}

// heardCoverage intersects the completion/skip union in one grouped query.
// SQL groups canonical coverage keys; Go hashes only the resulting keys, so
// creator and legacy mappings need neither per-segment reads nor SQL functions.
func (s *Store) heardCoverage(ctx context.Context, station string, listeners []string) (map[string]bool, error) {
	// Tracking tables are initialized by the API, not Store.Open. Reading an
	// older/offline store must retain exact completions without adding schema.
	var trackingTables int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('listener_sessions','listener_segment_skips')`).Scan(&trackingTables); err != nil {
		return nil, err
	}
	args := make([]any, 0, len(listeners)+2)
	for _, listener := range listeners {
		args = append(args, listener)
	}
	args = append(args, station)
	query := `WITH requested_listeners(listener_id) AS (VALUES ` + strings.TrimSuffix(strings.Repeat("(?),", len(listeners)), ",") + `),
station(station_id) AS (VALUES (?)),
coverage_facts AS (
SELECT facts.listener_id,json_extract(facts.data,'$.coverage') AS coverage
FROM listener_completion_facts facts
JOIN requested_listeners USING(listener_id)
WHERE facts.station_id=(SELECT station_id FROM station)`
	if trackingTables == 2 {
		query += `
UNION ALL
SELECT skips.listener_id,
CASE WHEN p.id IS NOT NULL THEN json_object(
  'station_id',p.station_id,'story_id',p.story_id,
  'development',COALESCE(NULLIF(json_extract(p.data,'$.coverage_development'),0),json_extract(p.data,'$.development')),
  'treatment_epoch',COALESCE(json_extract(p.data,'$.treatment_epoch'),0),
  'correction_epoch',COALESCE(json_extract(p.data,'$.correction_epoch'),0))
WHEN c.segment_id IS NOT NULL THEN json_extract(c.data,'$.coverage')
ELSE json_object(
  'station_id',(SELECT station_id FROM station),'story_id',json_extract(g.data,'$.story_id'),
  'development',CASE WHEN json_extract(g.data,'$.development_version')>0 THEN json_extract(g.data,'$.development_version') ELSE json_extract(g.data,'$.story_version') END,
  'treatment_epoch',0,'correction_epoch',0)
END AS coverage
FROM (
SELECT DISTINCT skips.listener_id,skips.segment_id
FROM listener_segment_skips skips
JOIN listener_sessions sessions ON sessions.listener_id=skips.listener_id AND sessions.session_id=skips.session_id
JOIN requested_listeners ON requested_listeners.listener_id=skips.listener_id
WHERE sessions.station_id=(SELECT station_id FROM station)
) skips
JOIN segments g ON g.id=skips.segment_id
LEFT JOIN station_publications p ON p.station_id=(SELECT station_id FROM station) AND p.segment_id=skips.segment_id
LEFT JOIN station_segment_coverage c ON c.station_id=(SELECT station_id FROM station) AND c.segment_id=skips.segment_id
WHERE p.id IS NOT NULL OR c.segment_id IS NOT NULL OR (
  COALESCE(json_extract(g.data,'$.publication_id'),'')='' AND EXISTS (
    SELECT 1 FROM show_segments membership JOIN shows ON shows.id=membership.show_id
    WHERE membership.segment_id=skips.segment_id AND shows.channel_id=(SELECT station_id FROM station)))`
	}
	query += `
), canonical AS (
SELECT listener_id,json_object(
  'station_id',json_extract(coverage,'$.station_id'),
  'story_id',json_extract(coverage,'$.story_id'),
  'development',json_extract(coverage,'$.development'),
  'treatment_epoch',COALESCE(json_extract(coverage,'$.treatment_epoch'),0),
  'correction_epoch',COALESCE(json_extract(coverage,'$.correction_epoch'),0)) AS coverage_id
FROM coverage_facts
)
SELECT coverage_id FROM canonical
GROUP BY coverage_id HAVING count(DISTINCT listener_id)=?`
	args = append(args, len(listeners))
	keys, err := many[domain.CoverageKey](ctx, s.db, query, args...)
	if err != nil {
		return nil, err
	}
	heard := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !key.Valid() {
			return nil, ErrCompletionInvalid
		}
		heard[key.ID()] = true
	}
	return heard, nil
}
