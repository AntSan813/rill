package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

var ErrNotFound = errors.New("not found")

// Fixed fractional precision preserves chronological ordering in SQLite TEXT columns.
const sqlTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

type Store struct {
	db                     *sql.DB
	applicationStartup     bool
	usageFailures          atomic.Int64
	importMu               sync.Mutex
	matchingRetryMu        sync.Mutex
	storyMatcher           StoryMatcher
	matchingCatalogStation string
}
type ImportResult struct {
	Added        int `json:"added"`
	Updated      int `json:"updated"`
	Unchanged    int `json:"unchanged"`
	Stories      int `json:"stories"`
	NewStories   int `json:"new_stories"`
	Developments int `json:"developments"`
	EvidenceOnly int `json:"evidence_only"`
	Classified   int `json:"classified"`
}

func Open(path string) (*Store, error) {
	return open(path, false)
}

// OpenApplication permits only additive startup. Legacy migration helpers stay
// available to deliberate offline tooling through Open, never the HTTP binary.
func OpenApplication(path string) (*Store, error) {
	return open(path, true)
}

func open(path string, application bool) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := "file:" + (&url.URL{Path: abs}).EscapedPath() + "?_busy_timeout=5000&_foreign_keys=on&_journal_mode=WAL&_txlock=immediate"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if application {
		if err := checkApplicationSchema(context.Background(), db); err != nil {
			db.Close()
			return nil, err
		}
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS articles(id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(acquisition_scope,url));
CREATE TABLE IF NOT EXISTS stories(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS story_versions(story_id TEXT NOT NULL REFERENCES stories(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(story_id,version));
CREATE TABLE IF NOT EXISTS segments(id TEXT PRIMARY KEY, story_id TEXT NOT NULL REFERENCES stories(id), story_version INTEGER NOT NULL, cache_key TEXT UNIQUE NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS reviewed_segments(cache_key TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS shows(id TEXT PRIMARY KEY, channel_id TEXT NOT NULL, created_at TEXT NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS show_segments(show_id TEXT NOT NULL REFERENCES shows(id), position INTEGER NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), PRIMARY KEY(show_id,position));
CREATE TABLE IF NOT EXISTS channel_playout(channel_id TEXT PRIMARY KEY, show_id TEXT NOT NULL REFERENCES shows(id));
CREATE TABLE IF NOT EXISTS listener_history(listener_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), completed_at TEXT NOT NULL, PRIMARY KEY(listener_id,segment_id));
CREATE TABLE IF NOT EXISTS listener_player_styles(listener_id TEXT PRIMARY KEY, player_style TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS channels(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS usage_events(id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, station_id TEXT NOT NULL, data TEXT NOT NULL, admitted INTEGER NOT NULL DEFAULT 0, payer_id TEXT NOT NULL DEFAULT '', settled INTEGER NOT NULL DEFAULT 1, charged_microusd INTEGER);
CREATE INDEX IF NOT EXISTS usage_event_date ON usage_events(at,station_id);
CREATE TABLE IF NOT EXISTS usage_settings(id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS catalog_meta(id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS sources(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS topics(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS topic_name ON topics(lower(json_extract(data,'$.name')));
CREATE TABLE IF NOT EXISTS topic_sources(topic_id TEXT NOT NULL REFERENCES topics(id), source_id TEXT NOT NULL REFERENCES sources(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(topic_id,source_id));
CREATE TABLE IF NOT EXISTS source_reports(source_id TEXT NOT NULL REFERENCES sources(id), report_id TEXT NOT NULL REFERENCES articles(id), PRIMARY KEY(source_id,report_id));
CREATE TABLE IF NOT EXISTS report_versions(report_id TEXT NOT NULL REFERENCES articles(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(report_id,version));
CREATE TABLE IF NOT EXISTS report_topics(report_id TEXT NOT NULL REFERENCES articles(id), source_id TEXT NOT NULL REFERENCES sources(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(report_id,source_id,topic_id));
CREATE TABLE IF NOT EXISTS story_reports(report_id TEXT PRIMARY KEY REFERENCES articles(id), story_id TEXT NOT NULL REFERENCES stories(id));
CREATE TABLE IF NOT EXISTS story_topics(story_id TEXT NOT NULL REFERENCES stories(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(story_id,topic_id));
CREATE TABLE IF NOT EXISTS channel_topics(channel_id TEXT NOT NULL REFERENCES channels(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(channel_id,topic_id));
CREATE TABLE IF NOT EXISTS fetch_runs(id INTEGER PRIMARY KEY AUTOINCREMENT, source_id TEXT NOT NULL REFERENCES sources(id), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS fetch_reports(fetch_id INTEGER NOT NULL REFERENCES fetch_runs(id), report_id TEXT NOT NULL, report_version INTEGER NOT NULL, PRIMARY KEY(fetch_id,report_id), FOREIGN KEY(report_id,report_version) REFERENCES report_versions(report_id,version));
CREATE TABLE IF NOT EXISTS pipeline_events(id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, kind TEXT NOT NULL, story_id TEXT NOT NULL, source_id TEXT NOT NULL, fetch_id INTEGER NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS pipeline_story ON pipeline_events(story_id,id);
CREATE INDEX IF NOT EXISTS pipeline_source ON pipeline_events(source_id,id);
CREATE TABLE IF NOT EXISTS pipeline_checkpoints(channel_id TEXT PRIMARY KEY, change_id INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS transition_lines(key TEXT PRIMARY KEY, channel_id TEXT NOT NULL REFERENCES channels(id), from_segment_id TEXT NOT NULL REFERENCES segments(id), to_segment_id TEXT NOT NULL REFERENCES segments(id), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS transition_audio(key TEXT PRIMARY KEY REFERENCES transition_lines(key), audio_key TEXT NOT NULL, rejected INTEGER NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err = os.Chmod(abs, 0600); err != nil {
		db.Close()
		return nil, err
	}
	result := &Store{db: db, applicationStartup: application}
	if err := result.ensureBriefRevisionsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureReadinessRevisionsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureReadinessPreparationsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureWorkClaimSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureCapacitySchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureBackgroundLeaseSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStoryMatchingSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureSourceScopeSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureFullerEvidenceRetrySchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureSourceCaptureStatsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureWebsiteLinksSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureAuthSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureAccessRequestSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureCreatorTokenSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureSystemSettingsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureProviderCredentialsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureProviderEntriesSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureFullerEvidenceSettingsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureDeveloperSettingsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureSponsorSpotsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureAdvertisingSettings(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureAdmissionSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureCreatorSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStoryDocumentSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStationAssistantSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureCreatorGenerationSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureWorkflowSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStationProgrammingSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStorylineSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureStoryJudgeSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureFiniteListeningSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureAgentStationSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureFeedbackSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureListenerReportsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureSegmentRatingsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureReportNoticeSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureOnboardingSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureUsageSettings(context.Background(), time.Now().UTC()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensurePipelineLineageIndexes(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureInsightsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureListenerTelemetrySchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := result.ensureInsightAnnotationsSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return result, nil
}

func (s *Store) Close() error { return s.db.Close() }

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func stories(ctx context.Context, q querier) ([]domain.Story, error) {
	rows, err := q.QueryContext(ctx, "SELECT data FROM stories WHERE coalesce(json_extract(data,'$.merged_into_story_id'),'')=''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Story{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var story domain.Story
		if err := json.Unmarshal(raw, &story); err != nil {
			return nil, err
		}
		result = append(result, story)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].LatestPublishedAt.Equal(result[j].LatestPublishedAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].LatestPublishedAt.After(result[j].LatestPublishedAt)
	})
	return result, nil
}

func (s *Store) Stories(ctx context.Context) ([]domain.Story, error) { return stories(ctx, s.db) }

func one[T any](row *sql.Row) (T, error) {
	var value T
	var raw []byte
	err := row.Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value)
	return value, err
}

func (s *Store) Story(ctx context.Context, id string) (domain.Story, error) {
	return one[domain.Story](s.db.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", id))
}
func (s *Store) Segment(ctx context.Context, id string) (domain.Segment, error) {
	return one[domain.Segment](s.db.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", id))
}
func (s *Store) Show(ctx context.Context, id string) (domain.Show, error) {
	return one[domain.Show](s.db.QueryRowContext(ctx, "SELECT data FROM shows WHERE id=?", id))
}
func (s *Store) LatestShow(ctx context.Context, channel string) (domain.Show, error) {
	return one[domain.Show](s.db.QueryRowContext(ctx, "SELECT shows.data FROM channel_playout JOIN shows ON shows.id=channel_playout.show_id WHERE channel_playout.channel_id=?", channel))
}

func (s *Store) ActivateShow(ctx context.Context, show domain.Show) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = validateAgentPublication(ctx, tx, show, time.Now().UTC()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO channel_playout(channel_id,show_id) VALUES(?,?) ON CONFLICT(channel_id) DO UPDATE SET show_id=excluded.show_id", show.ChannelID, show.ID); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) CachedSegment(ctx context.Context, key string) (domain.Segment, error) {
	segment, err := one[domain.Segment](s.db.QueryRowContext(ctx, "SELECT data FROM segments WHERE cache_key=? UNION ALL SELECT data FROM reviewed_segments WHERE cache_key=? LIMIT 1", key, key))
	if err == nil {
		segment.CacheKey = key
	}
	return segment, err
}

// CacheReviewedSegment preserves a completed script without exposing a
// publication, station coverage or listener-readable segment.
func (s *Store) CacheReviewedSegment(ctx context.Context, segment domain.Segment) error {
	data, err := json.Marshal(segment)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT OR IGNORE INTO reviewed_segments(cache_key,data) SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM stories WHERE id=? AND coalesce(json_extract(data,'$.merged_into_story_id'),'')<>'')", segment.CacheKey, data, segment.StoryID)
	if err == nil {
		var merged bool
		err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM stories WHERE id=? AND coalesce(json_extract(data,'$.merged_into_story_id'),'')<>'')", segment.StoryID).Scan(&merged)
		if merged {
			return ErrConflict
		}
	}
	return err
}
func (s *Store) LastPublishedSegment(ctx context.Context, storyID, channelID string) (domain.Segment, error) {
	return one[domain.Segment](s.db.QueryRowContext(ctx, `SELECT segments.data FROM segments JOIN show_segments ON segments.id=show_segments.segment_id JOIN shows ON shows.id=show_segments.show_id WHERE segments.story_id=? AND shows.channel_id=? ORDER BY shows.created_at DESC,shows.rowid DESC LIMIT 1`, storyID, channelID))
}

func sameArticle(a, b domain.Article) bool {
	a = a.StableEvidence()
	b = b.StableEvidence()
	return domain.JSONHash(a) == domain.JSONHash(b)
}

func (s *Store) Import(ctx context.Context, input []domain.Article, now time.Time) (result ImportResult, err error) {
	_, refreshBudget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
	ctx = WithStoryMatchingBudget(ctx)
	s.importMu.Lock()
	defer func() {
		s.importMu.Unlock()
		if err == nil && !refreshBudget {
			s.RetryStoryMatches(ctx, now)
		}
	}()
	decisions, err := s.preflightStoryMatches(ctx, input, nil, nil, now)
	if err != nil {
		return ImportResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, err
	}
	defer tx.Rollback()
	// Direct imports are the trusted catalog path. Owned scope is assigned only
	// by ImportSource from the live connector, never from report payloads.
	values := append([]domain.Article(nil), input...)
	for i := range values {
		values[i].AcquisitionScope = ""
	}
	result, err = importArticles(ctx, tx, values, now, false, 0, decisions)
	if err != nil {
		return ImportResult{}, err
	}
	return result, tx.Commit()
}

func saveStory(ctx context.Context, tx *sql.Tx, story domain.Story) error {
	data, err := json.Marshal(story)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO stories(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", story.ID, data); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO story_versions(story_id,version,data) VALUES(?,?,?)", story.ID, story.Version, data)
	return err
}

func (s *Store) SetEditorial(ctx context.Context, id string, importance float64, breaking bool) (domain.Story, error) {
	if importance < 0 || importance > 1 {
		return domain.Story{}, fmt.Errorf("importance must be between zero and one")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Story{}, err
	}
	defer tx.Rollback()
	story, err := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", id))
	if err != nil {
		return story, err
	}
	story.Importance = importance
	story.EditorialOverride = true
	story.Breaking = breaking
	data, _ := json.Marshal(story)
	_, err = tx.ExecContext(ctx, "UPDATE stories SET data=? WHERE id=?", data, id)
	if err != nil {
		return story, err
	}
	return story, tx.Commit()
}

func (s *Store) Versions(ctx context.Context, id string) ([]domain.Story, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM story_versions WHERE story_id=? ORDER BY version DESC", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Story{}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var value domain.Story
		if err = json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (s *Store) StorySegments(ctx context.Context, id string) ([]domain.Segment, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM segments WHERE story_id=? ORDER BY rowid DESC", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Segment{}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var value domain.Segment
		if err = json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

// StoryCoverage lets the library disclose which stories have an aired conversation
// without turning generated dialogue into part of the source-backed story record.
func (s *Store) StoryCoverage(ctx context.Context) (map[string]domain.Segment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT segments.story_id,segments.data FROM segments JOIN (SELECT story_id,MAX(rowid) AS latest FROM segments GROUP BY story_id) newest ON segments.rowid=newest.latest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]domain.Segment{}
	for rows.Next() {
		var id string
		var raw []byte
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var segment domain.Segment
		if err = json.Unmarshal(raw, &segment); err != nil {
			return nil, err
		}
		result[id] = segment
	}
	return result, rows.Err()
}

// Publish makes all new segments and their show visible in one transaction.
func (s *Store) Publish(ctx context.Context, show domain.Show, segments []domain.Segment) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertPublicationManifest(ctx, tx, show, segments); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO channel_playout(channel_id,show_id) VALUES(?,?) ON CONFLICT(channel_id) DO UPDATE SET show_id=excluded.show_id", show.ChannelID, show.ID); err != nil {
		return err
	}
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: show.CreatedAt, Kind: "edition_published", ShowID: show.ID, Message: fmt.Sprintf("Edition queued with %d linked segments", len(show.Items))}); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO pipeline_checkpoints(channel_id,change_id) VALUES(?,?) ON CONFLICT(channel_id) DO UPDATE SET change_id=max(change_id,excluded.change_id)", show.ChannelID, show.PipelineRevision); err != nil {
		return err
	}
	return tx.Commit()
}

// insertPublicationManifest is shared by queued and explicitly prepared
// publications. Segment, manifest, membership and coverage become visible
// atomically; callers choose whether to activate shared playout/checkpoints.
func insertPublicationManifest(ctx context.Context, tx *sql.Tx, show domain.Show, segments []domain.Segment) error {
	var err error
	for _, segment := range segments {
		var merged bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM stories WHERE id=? AND coalesce(json_extract(data,'$.merged_into_story_id'),'')<>'')", segment.StoryID).Scan(&merged); err != nil {
			return err
		}
		if merged {
			return ErrConflict
		}
		data, err := json.Marshal(segment)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,?,?,?,?)", segment.ID, segment.StoryID, segment.StoryVersion, segment.CacheKey, data); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM reviewed_segments WHERE cache_key=?", segment.CacheKey); err != nil {
			return err
		}
		if err = recordEvent(ctx, tx, domain.PipelineEvent{At: show.CreatedAt, Kind: "segment_ready", StoryID: segment.StoryID, SegmentID: segment.ID, ShowID: show.ID, Message: segment.Mode + " conversation published; " + segment.Review}); err != nil {
			return err
		}
	}
	if err = validateAgentPublication(ctx, tx, show, time.Now().UTC()); err != nil {
		return err
	}
	data, err := json.Marshal(show)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO shows(id,channel_id,created_at,data) VALUES(?,?,?,?)", show.ID, show.ChannelID, show.CreatedAt.UTC().Format(sqlTimeLayout), data); err != nil {
		return err
	}
	for _, item := range show.Items {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO show_segments(show_id,position,segment_id) VALUES(?,?,?)", show.ID, item.Position, item.SegmentID); err != nil {
			return err
		}
		if err = persistStationCoverage(ctx, tx, show, item); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) MarkHeard(ctx context.Context, listener, segment string, now time.Time) error {
	if _, err := s.Segment(ctx, segment); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO listener_history(listener_id,segment_id,completed_at) VALUES(?,?,?) ON CONFLICT(listener_id,segment_id) DO UPDATE SET completed_at=excluded.completed_at", listener, segment, now.UTC().Format(sqlTimeLayout))
	return err
}

func (s *Store) History(ctx context.Context, listener string) ([]domain.Heard, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT segment_id,completed_at FROM listener_history WHERE listener_id=? ORDER BY completed_at DESC", listener)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Heard{}
	for rows.Next() {
		var item domain.Heard
		var stamp string
		if err = rows.Scan(&item.SegmentID, &stamp); err != nil {
			return nil, err
		}
		item.CompletedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
