package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/AntSan813/rill/internal/domain"
	"strings"
	"time"
)

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func recordEvent(ctx context.Context, q executor, event domain.PipelineEvent) error {
	if event.At.IsZero() {
		event.At = time.Now().UTC()
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, "INSERT INTO pipeline_events(at,kind,story_id,source_id,fetch_id,data) VALUES(?,?,?,?,?,?)", event.At.Format(sqlTimeLayout), event.Kind, event.StoryID, event.SourceID, event.FetchID, raw)
	return err
}
func (s *Store) RecordPipelineEvent(ctx context.Context, event domain.PipelineEvent) error {
	return recordEvent(ctx, s.db, event)
}
func (s *Store) Events(ctx context.Context, storyID, sourceID string, limit int) ([]domain.PipelineEvent, error) {
	if limit < 1 || limit > 200 {
		limit = 80
	}
	where := []string{"1=1"}
	args := []any{}
	if storyID != "" {
		where = append(where, "story_id=?")
		args = append(args, storyID)
	}
	if sourceID != "" {
		where = append(where, "source_id=?")
		args = append(args, sourceID)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, "SELECT id,data FROM pipeline_events WHERE "+strings.Join(where, " AND ")+" ORDER BY id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.PipelineEvent{}
	for rows.Next() {
		var id int64
		var raw []byte
		var value domain.PipelineEvent
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		value.ID = id
		values = append(values, value)
	}
	return values, rows.Err()
}
func (s *Store) BeginFetch(ctx context.Context, source domain.Source, connections []domain.Connection, now time.Time) (domain.FetchRun, error) {
	value := domain.FetchRun{SourceID: source.ID, SourceName: source.Name, SourceVersion: source.Version, TopicIDs: []string{}, StartedAt: now, Status: "fetching"}
	value.SourceSnapshot = source
	value.ConnectionSnapshots = append([]domain.Connection(nil), connections...)
	for _, conn := range connections {
		value.TopicIDs = append(value.TopicIDs, conn.TopicID)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(value)
	result, err := tx.ExecContext(ctx, "INSERT INTO fetch_runs(source_id,data) VALUES(?,?)", source.ID, raw)
	if err != nil {
		return value, err
	}
	value.ID, err = result.LastInsertId()
	if err != nil {
		return value, err
	}
	raw, _ = json.Marshal(value)
	if _, err = tx.ExecContext(ctx, "UPDATE fetch_runs SET data=? WHERE id=?", raw, value.ID); err != nil {
		return value, err
	}
	for _, conn := range connections {
		conn.LastAttempt = now
		conn.NextDue = now.Add(time.Duration(conn.IntervalMinutes) * time.Minute)
		raw, _ = json.Marshal(conn)
		if _, err = tx.ExecContext(ctx, "UPDATE topic_sources SET data=? WHERE topic_id=? AND source_id=? AND version=?", raw, conn.TopicID, conn.SourceID, conn.Version); err != nil {
			return value, err
		}
	}
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "source_fetching", SourceID: source.ID, FetchID: value.ID, Message: source.Name + " fetch started"}); err != nil {
		return value, err
	}
	return value, tx.Commit()
}
func (s *Store) FinishFetch(ctx context.Context, run domain.FetchRun, connections []domain.Connection, now time.Time) error {
	run.FinishedAt = now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(run)
	if _, err = tx.ExecContext(ctx, "UPDATE fetch_runs SET data=? WHERE id=?", raw, run.ID); err != nil {
		return err
	}
	for _, conn := range connections {
		current, err := one[domain.Connection](tx.QueryRowContext(ctx, "SELECT data FROM topic_sources WHERE topic_id=? AND source_id=?", conn.TopicID, conn.SourceID))
		if err != nil {
			return err
		}
		if current.Version != conn.Version {
			continue
		}
		current.Error = run.Error
		if run.Status == "success" {
			current.LastSuccess = now
		}
		raw, _ = json.Marshal(current)
		if _, err = tx.ExecContext(ctx, "UPDATE topic_sources SET data=? WHERE topic_id=? AND source_id=? AND version=?", raw, conn.TopicID, conn.SourceID, conn.Version); err != nil {
			return err
		}
	}
	message := run.SourceName + " fetch " + run.Status
	if run.Error != "" {
		message += "; " + run.Error
	}
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "source_" + run.Status, SourceID: run.SourceID, FetchID: run.ID, Message: message}); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) Fetches(ctx context.Context) ([]domain.FetchRun, error) {
	return many[domain.FetchRun](ctx, s.db, "SELECT data FROM fetch_runs ORDER BY id DESC LIMIT 40")
}

// LatestConnectionFetch is current configuration health evidence, including
// unfinished attempts. Old successes/errors remain in history but cannot prove
// the health of a replaced source URL or connection configuration.
func (s *Store) LatestConnectionFetch(ctx context.Context, sourceID, topicID string) (domain.FetchRun, error) {
	return one[domain.FetchRun](s.db.QueryRowContext(ctx, `SELECT fetch_runs.data FROM fetch_runs
JOIN sources ON sources.id=fetch_runs.source_id
JOIN topic_sources ON topic_sources.source_id=fetch_runs.source_id AND topic_sources.topic_id=?
WHERE fetch_runs.source_id=? AND json_extract(fetch_runs.data,'$.source_version')=sources.version
AND EXISTS(SELECT 1 FROM json_each(fetch_runs.data,'$.connection_snapshots') snapshot
WHERE json_extract(snapshot.value,'$.topic_id')=topic_sources.topic_id AND json_extract(snapshot.value,'$.version')=topic_sources.version)
ORDER BY fetch_runs.id DESC LIMIT 1`, topicID, sourceID))
}

type ConnectionKey struct {
	SourceID string `json:"source_id"`
	TopicID  string `json:"topic_id"`
}

// LatestConnectionFetches applies LatestConnectionFetch's persisted-version
// matching and insertion-ID ordering to all requested pairs in one read.
// Missing pairs are absent from the result, so a map lookup returns nil.
func (s *Store) LatestConnectionFetches(ctx context.Context, connections []domain.Connection) (map[ConnectionKey]*domain.FetchRun, error) {
	values := map[ConnectionKey]*domain.FetchRun{}
	if len(connections) == 0 {
		return values, nil
	}
	keys := make([]ConnectionKey, 0, len(connections))
	for _, connection := range connections {
		keys = append(keys, ConnectionKey{SourceID: connection.SourceID, TopicID: connection.TopicID})
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	// Keep fetch_runs as the outer scan. Reordering these joins can rescan the
	// history for every pair or build a temporary index containing every JSON body.
	rows, err := s.db.QueryContext(ctx, `WITH latest AS (
 SELECT fetch_runs.source_id, topic_sources.topic_id, max(fetch_runs.id) AS id
 FROM fetch_runs
 CROSS JOIN sources ON sources.id=fetch_runs.source_id
 CROSS JOIN json_each(fetch_runs.data,'$.connection_snapshots') snapshot
 CROSS JOIN topic_sources ON topic_sources.source_id=fetch_runs.source_id
  AND topic_sources.topic_id=json_extract(snapshot.value,'$.topic_id')
  AND topic_sources.version=json_extract(snapshot.value,'$.version')
 WHERE json_extract(fetch_runs.data,'$.source_version')=sources.version
 AND (fetch_runs.source_id, topic_sources.topic_id) IN (
  SELECT json_extract(value,'$.source_id'), json_extract(value,'$.topic_id') FROM json_each(?)
 )
 GROUP BY fetch_runs.source_id, topic_sources.topic_id
)
SELECT latest.source_id, latest.topic_id, fetch_runs.data
FROM latest JOIN fetch_runs ON fetch_runs.id=latest.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key ConnectionKey
		var run domain.FetchRun
		var data []byte
		if err := rows.Scan(&key.SourceID, &key.TopicID, &data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &run); err != nil {
			return nil, err
		}
		values[key] = &run
	}
	return values, rows.Err()
}

type FetchReport struct {
	Report  domain.Article `json:"report"`
	Version int            `json:"version"`
	StoryID string         `json:"story_id,omitempty"`
}
type FetchDetail struct {
	Run     domain.FetchRun `json:"run"`
	Reports []FetchReport   `json:"reports"`
}

func (s *Store) Fetch(ctx context.Context, id int64) (FetchDetail, error) {
	result := FetchDetail{Reports: []FetchReport{}}
	var err error
	result.Run, err = one[domain.FetchRun](s.db.QueryRowContext(ctx, "SELECT data FROM fetch_runs WHERE id=?", id))
	if err != nil {
		return result, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT report_versions.data,fetch_reports.report_version,coalesce(story_reports.story_id,'') FROM fetch_reports JOIN report_versions ON report_versions.report_id=fetch_reports.report_id AND report_versions.version=fetch_reports.report_version LEFT JOIN story_reports ON story_reports.report_id=fetch_reports.report_id WHERE fetch_id=?`, id)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var value FetchReport
		var raw []byte
		if err = rows.Scan(&raw, &value.Version, &value.StoryID); err != nil {
			return result, err
		}
		if err = json.Unmarshal(raw, &value.Report); err != nil {
			return result, err
		}
		result.Reports = append(result.Reports, value)
	}
	return result, rows.Err()
}
func (s *Store) Editions(ctx context.Context, channelID string) ([]domain.Show, error) {
	return many[domain.Show](ctx, s.db, "SELECT data FROM shows WHERE channel_id=? ORDER BY created_at DESC,rowid DESC LIMIT 12", channelID)
}
func (s *Store) PipelineCounts(ctx context.Context) (map[string]int, error) {
	counts := map[string]int{}
	for _, table := range []string{"sources", "topics", "articles", "stories", "segments", "shows"} {
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			return nil, err
		}
		counts[table] = n
	}
	return counts, nil
}

func (s *Store) PipelineRevision(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM pipeline_events WHERE kind IN ('source_saved','topic_saved','connection_saved','story_created','story_development','story_classified')").Scan(&id)
	return id, err
}
func (s *Store) NeedsPipelineEdition(ctx context.Context, channel string) (bool, error) {
	latest, err := s.PipelineRevision(ctx)
	if err != nil {
		return false, err
	}
	var processed int64
	err = s.db.QueryRowContext(ctx, "SELECT coalesce((SELECT change_id FROM pipeline_checkpoints WHERE channel_id=?),0)", channel).Scan(&processed)
	return latest > processed, err
}
func (s *Store) AcknowledgePipeline(ctx context.Context, channel string, revision int64) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO pipeline_checkpoints(channel_id,change_id) VALUES(?,?) ON CONFLICT(channel_id) DO UPDATE SET change_id=max(change_id,excluded.change_id)", channel, revision)
	return err
}
