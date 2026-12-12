package store

import (
	"context"
	"database/sql"
	"time"
)

// FlowRecord is one dated pipeline step. Key is the source, report or story it
// belongs to, Scope its acquisition owner ("" is the shared catalog) and Title
// the story title where the step concerns a story.
type FlowRecord struct {
	Key, Scope, Title string
	At                time.Time
}

// PipelineActivity holds the dated pipeline steps recorded since a moment:
// source checks (keyed by source), new report versions (by report), story
// revisions, saved conversations and conversation-writing starts (by story).
type PipelineActivity struct {
	Fetches, Reports, StoryVersions, Segments, Writing []FlowRecord
}

// PipelineActivity reads one consistent snapshot. Most timestamps are JSON
// values with varying fractional precision, which do not order as strings, so
// SQL narrows by calendar day (one day early, for offsets) and callers compare
// exact times.
func (s *Store) PipelineActivity(ctx context.Context, since time.Time) (PipelineActivity, error) {
	value := PipelineActivity{}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	day := since.UTC().AddDate(0, 0, -1)
	date := day.Format(time.DateOnly)
	queries := []struct {
		out   *[]FlowRecord
		query string
		since string
	}{
		{&value.Fetches, `SELECT source_id,coalesce(json_extract(data,'$.source_snapshot.owner_id'),''),'',json_extract(data,'$.started_at')
FROM fetch_runs WHERE substr(json_extract(data,'$.started_at'),1,10)>=?`, date},
		{&value.Reports, `SELECT v.report_id,a.acquisition_scope,'',json_extract(v.data,'$.retrieved_at')
FROM report_versions v JOIN articles a ON a.id=v.report_id WHERE substr(json_extract(v.data,'$.retrieved_at'),1,10)>=?`, date},
		{&value.StoryVersions, `SELECT v.story_id,coalesce(json_extract(s.data,'$.acquisition_scope'),''),coalesce(json_extract(s.data,'$.title'),''),json_extract(v.data,'$.updated_at')
FROM story_versions v JOIN stories s ON s.id=v.story_id WHERE substr(json_extract(v.data,'$.updated_at'),1,10)>=?`, date},
		{&value.Segments, `SELECT g.story_id,coalesce(json_extract(s.data,'$.acquisition_scope'),''),coalesce(json_extract(s.data,'$.title'),''),json_extract(g.data,'$.created_at')
FROM segments g JOIN stories s ON s.id=g.story_id WHERE substr(json_extract(g.data,'$.created_at'),1,10)>=?`, date},
		// Event times use the fixed-width store layout, so they compare directly.
		{&value.Writing, `SELECT e.story_id,coalesce(json_extract(s.data,'$.acquisition_scope'),''),coalesce(json_extract(s.data,'$.title'),''),e.at
FROM pipeline_events e JOIN stories s ON s.id=e.story_id WHERE e.kind='segment_writing' AND e.at>=?`, day.Format(sqlTimeLayout)},
	}
	for _, query := range queries {
		if *query.out, err = flowRecords(ctx, tx, query.query, query.since); err != nil {
			return value, err
		}
	}
	return value, nil
}

func flowRecords(ctx context.Context, q querier, query string, args ...any) ([]FlowRecord, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []FlowRecord{}
	for rows.Next() {
		var value FlowRecord
		var at string
		if err = rows.Scan(&value.Key, &value.Scope, &value.Title, &at); err != nil {
			return nil, err
		}
		if value.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
