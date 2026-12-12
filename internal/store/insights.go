package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// Stored-JSON extraction is portable under the schema guard. Event clocks stay
// in their authoritative records; no cache or derived timestamp is persisted.
func (s *Store) ensureInsightsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS insight_rollups(
day TEXT NOT NULL, metric_id TEXT NOT NULL, breakdown TEXT NOT NULL, key TEXT NOT NULL,
cohort TEXT NOT NULL, numerator REAL, denominator REAL, unknown REAL, computed_at TEXT NOT NULL,
PRIMARY KEY(day,metric_id,breakdown,key,cohort));
CREATE INDEX IF NOT EXISTS insight_rollup_metric_day ON insight_rollups(metric_id,day,cohort);
CREATE INDEX IF NOT EXISTS insight_report_retrieved ON report_versions(json_extract(data,'$.retrieved_at'));
CREATE INDEX IF NOT EXISTS insight_article_scope ON articles(id,acquisition_scope);
CREATE INDEX IF NOT EXISTS insight_usage_station_time ON usage_events(station_id,at);
CREATE INDEX IF NOT EXISTS insight_operation_created ON workflow_operations(created_at,id);
CREATE INDEX IF NOT EXISTS insight_coverage_time ON station_segment_coverage(associated_at,station_id);
CREATE INDEX IF NOT EXISTS insight_completion_time ON listener_completion_facts(completed_at,station_id);
CREATE INDEX IF NOT EXISTS insight_completion_publication ON listener_completion_facts(station_id,publication_id);
CREATE INDEX IF NOT EXISTS insight_recording_claim_time ON work_claims(state,completed_at);
CREATE INDEX IF NOT EXISTS insight_capture_time ON fuller_evidence_attempts(checked_at_unix,source_id);
CREATE INDEX IF NOT EXISTS insight_feedback_time ON feedback_reports(created_at,station_id);`)
	return err
}
func insightTime(raw string) (time.Time, error) { return time.Parse(time.RFC3339Nano, raw) }
func insightVisible(station string, w insights.Query, channels map[string]domain.Channel) bool {
	if w.Station != "" && station != w.Station {
		return false
	}
	if station == "" {
		return true
	}
	c, ok := channels[station]
	return ok && (w.IncludeHidden || !c.HiddenFrom(w.Actor))
}
func insightUnattributed(source string) bool {
	return source == "reports" || source == "stories" || source == "fetches" || source == "captures"
}

type insightReader struct {
	s        *Store
	q        insights.Query
	channels map[string]domain.Channel
	labels   map[string]string
}

func (s *Store) insightReader(ctx context.Context, w insights.Query) (*insightReader, error) {
	if !w.Valid() {
		return nil, insights.ErrQuery
	}
	channels, err := many[domain.Channel](ctx, s.db, "SELECT data FROM channels")
	if err != nil {
		return nil, err
	}
	r := &insightReader{s: s, q: w, channels: map[string]domain.Channel{}}
	for _, c := range channels {
		r.channels[c.ID] = c
	}
	if w.Station != "" && !insightVisible(w.Station, w, r.channels) {
		return nil, ErrNotFound
	}
	return r, nil
}
func (r *insightReader) listenerLabels(ctx context.Context) error {
	if r.labels != nil {
		return nil
	}
	r.labels = map[string]string{}
	// Enumerate keys through covering indexes, then load one first play per
	// identity. Scanning account/guest columns on every play makes all legacy
	// listening drill-downs proportional to the full occurrence history.
	rows, err := r.s.db.QueryContext(ctx, `WITH play_listeners AS MATERIALIZED (
SELECT DISTINCT listener_id FROM listener_plays), first_plays AS MATERIALIZED (
SELECT p.listener_id,p.started_at,p.account_id,p.guest FROM play_listeners k
CROSS JOIN listener_plays p ON p.rowid=(SELECT f.rowid FROM listener_plays f WHERE f.listener_id=k.listener_id ORDER BY f.started_at LIMIT 1)), starts AS (
SELECT 'listener' AS kind,listener_id,MIN(started_at) AS first_at FROM listener_sessions WHERE COALESCE(account_id,'')!='' GROUP BY listener_id
UNION ALL SELECT 'listener',f.listener_id,CASE WHEN COALESCE(f.account_id,'')!='' THEN f.started_at
ELSE (SELECT MIN(p.started_at) FROM listener_plays p WHERE p.listener_id=f.listener_id AND p.guest=0 AND COALESCE(p.account_id,'')!='') END FROM first_plays f WHERE f.guest=0
UNION ALL SELECT 'guest',listener_id,started_at FROM first_plays WHERE guest=1
UNION ALL SELECT 'listener',listener_id,MIN(created_at) FROM segment_ratings GROUP BY listener_id)
SELECT kind,listener_id,MIN(first_at) AS first_at FROM starts WHERE first_at IS NOT NULL GROUP BY kind,listener_id ORDER BY kind,first_at,listener_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	listenerN, guestN := 0, 0
	for rows.Next() {
		var kind, id, at string
		if err = rows.Scan(&kind, &id, &at); err != nil {
			return err
		}
		if kind == "guest" {
			guestN++
			r.labels[id] = fmt.Sprintf("Guest %d", guestN)
		} else {
			listenerN++
			r.labels[id] = fmt.Sprintf("Listener %d", listenerN)
		}
	}
	return rows.Err()
}
func (r *insightReader) sql(ctx context.Context, m insights.Metric, w insights.Query, opt insightSQLOptions) (insightSQL, error) {
	if !insightSQLMeasureAllowed(m) {
		return insightSQL{}, insights.ErrQuery
	}
	switch m.Source {
	case "sessions":
		return insightSessionsSQL(w, r.channels, opt), nil
	case "plays", "plays_ended":
		return insightPlaysSQL(m, w, r.channels, opt), nil
	case "client_errors":
		return insightClientErrorsSQL(w, r.channels, opt), nil
	case "activity_hours":
		return r.insightHoursSQL(ctx, w, opt)
	case "activity", "completions", "waits", "usage", "cost_activity", "cost_publications", "skips_activity":
		return insightListeningSQL(m, w, r.channels, opt)
	default:
		return insightPipelineSQL(m, w, r.channels, opt)
	}
}
func insightDays(w insights.Query, zone string) ([]insightSQLDay, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, err
	}
	days := []insightSQLDay{}
	for from := insightMidnight(w.From, loc); from.Before(w.To); from = from.AddDate(0, 0, 1) {
		days = append(days, insightSQLDay{from.Format(time.DateOnly), from, from.AddDate(0, 0, 1)})
	}
	return days, nil
}
func insightAdd(a, b insights.Contribution) insights.Contribution {
	return insights.Contribution{Numerator: a.Numerator + b.Numerator, Denominator: a.Denominator + b.Denominator, Unknown: a.Unknown + b.Unknown, Count: a.Count + b.Count}
}
func insightContribution(v insights.Snapshot) insights.Contribution {
	return insights.Contribution{Numerator: v.Numerator, Denominator: v.Denominator, Unknown: v.Unknown, Count: v.Count}
}

// SQLite reduces the bounded relation. Percentiles use nearest-rank SQL windows;
// even the series never transfers event rows or private distinct keys to Go.
func (r *insightReader) aggregate(ctx context.Context, m insights.Metric, w insights.Query, opt insightSQLOptions, group string) (map[string]insights.Snapshot, error) {
	if m.Source == "reports" {
		opt.Group = group
		if opt.Group == "" {
			opt.Group = "''"
		}
	}
	source, err := r.sql(ctx, m, w, opt)
	if err != nil {
		return nil, err
	}
	return r.aggregateSource(ctx, m, source, group)
}
func (r *insightReader) aggregateSource(ctx context.Context, m insights.Metric, source insightSQL, group string) (map[string]insights.Snapshot, error) {
	if group == "" {
		group = "''"
	}
	query := `WITH events AS (` + source.Query + `) SELECT ` + group + ` AS bucket,COALESCE(SUM(n),0),COALESCE(SUM(d),0),COALESCE(SUM(u),0),COALESCE(SUM(c),0),NULL,NULL FROM events`
	if group != "''" {
		query += ` GROUP BY bucket`
	}
	if m.Percentile {
		// Equal samples share one weighted rank; this preserves exact nearest-rank
		// percentiles without sorting every duplicate playback timing in windows.
		query = `WITH events AS (` + source.Query + `), buckets AS (SELECT n,d,u,c,sample,` + group + ` AS bucket FROM events), totals AS (SELECT bucket,SUM(n) AS n,SUM(d) AS d,SUM(u) AS u,SUM(c) AS c FROM buckets GROUP BY bucket), frequencies AS (SELECT bucket,sample,COUNT(*) AS frequency FROM buckets WHERE sample IS NOT NULL GROUP BY bucket,sample), ranked AS (SELECT bucket,sample,SUM(frequency) OVER(PARTITION BY bucket ORDER BY sample ROWS UNBOUNDED PRECEDING) AS rank,SUM(frequency) OVER(PARTITION BY bucket) AS size FROM frequencies), percentiles AS (SELECT bucket,MIN(CASE WHEN rank>=(size+1)/2 THEN sample END) AS median,MIN(CASE WHEN rank>=(9*size+9)/10 THEN sample END) AS p90 FROM ranked GROUP BY bucket) SELECT t.bucket,t.n,t.d,t.u,t.c,p.median,p.p90 FROM totals t LEFT JOIN percentiles p ON p.bucket=t.bucket`
	}
	rows, err := r.s.db.QueryContext(ctx, query, source.Args...)
	if err != nil {
		return nil, fmt.Errorf("insight %s aggregate: %w", m.ID, err)
	}
	defer rows.Close()
	result := map[string]insights.Snapshot{}
	for rows.Next() {
		var bucket string
		var c insights.Contribution
		var median, p90 sql.NullFloat64
		if err = rows.Scan(&bucket, &c.Numerator, &c.Denominator, &c.Unknown, &c.Count, &median, &p90); err != nil {
			return nil, err
		}
		v := insights.Finish(m, c)
		if m.Percentile && c.Count >= insights.SmallSampleBelow && median.Valid && p90.Valid {
			v.Value = &median.Float64
			v.Median = &median.Float64
			v.P90 = &p90.Float64
			v.Reason = ""
		}
		result[bucket] = v
	}
	return result, rows.Err()
}
func (r *insightReader) live(ctx context.Context, m insights.Metric, w insights.Query) (insights.Snapshot, error) {
	values, err := r.aggregate(ctx, m, w, insightSQLOptions{}, "")
	if err != nil {
		return insights.Snapshot{}, err
	}
	if v, ok := values[""]; ok {
		return v, nil
	}
	return insights.Finish(m, insights.Contribution{}), nil
}
func (r *insightReader) window(ctx context.Context, m insights.Metric, w insights.Query, now time.Time, zone string, saved map[string]insights.Snapshot, series bool) (insights.Snapshot, []insights.Point, error) {
	days, err := insightDays(w, zone)
	if err != nil {
		return insights.Snapshot{}, nil, err
	}
	points := make([]insights.Point, 0, len(days))
	liveDays := []insightSQLDay{}
	usedSaved := map[string]bool{}
	ranges := []insights.Query{}
	total := insights.Contribution{}
	for _, day := range days {
		stored, ok := saved[day.Day]
		useSaved := m.Series == "rollup" && ok && !day.From.Before(w.From) && !day.To.After(w.To) && !day.To.After(now)
		if useSaved {
			usedSaved[day.Day] = true
			total = insightAdd(total, insightContribution(stored))
			points = append(points, insights.Point{Day: day.Day, Snapshot: stored})
			continue
		}
		points = append(points, insights.Point{Day: day.Day})
		liveDays = append(liveDays, day)
		next := w
		next.From = maxTime(day.From, w.From)
		next.To = minTime(day.To, w.To)
		if len(ranges) > 0 && ranges[len(ranges)-1].To.Equal(next.From) {
			ranges[len(ranges)-1].To = next.To
		} else {
			ranges = append(ranges, next)
		}
	}
	if m.Series == "live" {
		v, err := r.live(ctx, m, w)
		if err != nil {
			return v, nil, err
		}
		if !series {
			return v, nil, nil
		}
		values, err := r.aggregate(ctx, m, w, insightSQLOptions{Days: days}, insightSQLDayExpr("at", days))
		if err != nil {
			return v, nil, err
		}
		for i := range points {
			p, ok := values[points[i].Day]
			if !ok {
				p = insights.Finish(m, insights.Contribution{})
			}
			points[i].Snapshot = p
		}
		return v, points, nil
	}
	daily := map[string]insights.Snapshot{}
	for _, gap := range ranges {
		var contribution insights.Snapshot
		if series {
			values, err := r.aggregate(ctx, m, gap, insightSQLOptions{Days: liveDays}, insightSQLDayExpr("at", liveDays))
			if err != nil {
				return insights.Snapshot{}, nil, err
			}
			for day, v := range values {
				daily[day] = v
				total = insightAdd(total, insightContribution(v))
			}
		} else {
			contribution, err = r.live(ctx, m, gap)
			if err != nil {
				return insights.Snapshot{}, nil, err
			}
			total = insightAdd(total, insightContribution(contribution))
		}
	}
	if series {
		for i := range points {
			if usedSaved[points[i].Day] {
				continue
			}
			v, ok := daily[points[i].Day]
			if !ok {
				v = insights.Finish(m, insights.Contribution{})
			}
			points[i].Snapshot = v
		}
	}

	return insights.Finish(m, total), points, nil
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (s *Store) InsightMetrics(ctx context.Context, ids []string, w insights.Query, compare bool, now time.Time) ([]insights.MetricResult, error) {
	r, err := s.insightReader(ctx, w)
	if err != nil {
		return nil, err
	}
	zone, err := s.insightZone(ctx, now)
	if err != nil {
		return nil, err
	}
	previous := w
	previous.To = w.From
	previous.From = w.From.Add(-w.To.Sub(w.From))
	savedQuery := w
	if compare {
		savedQuery.From = previous.From
	}
	saved, err := s.insightSavedWindow(ctx, ids, savedQuery, zone, r.channels)
	if err != nil {
		return nil, err
	}
	results := make([]insights.MetricResult, len(ids))
	failures := make([]error, len(ids))
	for _, id := range ids {
		if _, ok := insights.Lookup(id); !ok {
			return nil, insights.ErrQuery
		}
	}
	judgments := insightJudgmentMembers(ids)
	members := insightAudienceMembers(ids, w, zone)
	shared := map[int]bool{}
	for _, i := range members {
		shared[i] = true
	}
	run := func(i int) {
		if len(judgments) > 0 && i == judgments[0] {
			m, _ := insights.Lookup("stories_accepted")
			current, series, e := r.window(ctx, m, w, now, zone, nil, true)
			v := insights.MetricResult{Snapshot: current, Series: series, TimeZone: zone, DayBasis: m.DayBasis}
			if e == nil && compare {
				p, _, err := r.window(ctx, m, previous, now, zone, nil, false)
				e = err
				v.Previous = &p
			}
			for _, j := range judgments {
				failures[j] = e
				definition, _ := insights.Lookup(ids[j])
				results[j] = insightJudgmentResult(definition, v)
			}
			return
		}
		if len(members) > 0 && i == members[0] {
			batchIDs := make([]string, 0, len(members))
			for _, j := range members {
				batchIDs = append(batchIDs, ids[j])
			}
			batch, err := r.audienceMetrics(ctx, batchIDs, w, compare)
			for _, j := range members {
				failures[j] = err
				results[j] = batch[ids[j]]
			}
			return
		}
		id := ids[i]
		m, _ := insights.Lookup(id)
		basis := zone
		if m.DayBasis == "utc" {
			basis = "UTC"
		}
		v := insights.MetricResult{ID: id, DayBasis: m.DayBasis, TimeZone: basis}
		if m.BreakdownOnly {
			v.Snapshot = insights.Finish(m, insights.Contribution{})
			if compare {
				p := v.Snapshot
				v.Previous = &p
			}
			v.Series = []insights.Point{}
			results[i] = v
			return
		}
		if m.Percentile {
			v.Snapshot, v.Series, v.Previous, failures[i] = r.percentileWindow(ctx, m, w, compare, basis)
		} else if m.Series == "live" && m.DailyAdditive {
			v.Snapshot, v.Series, v.Previous, failures[i] = r.liveAdditive(ctx, m, w, compare, basis)
		} else {
			v.Snapshot, v.Series, failures[i] = r.window(ctx, m, w, now, basis, saved[id], true)
			if failures[i] == nil && compare {
				p, _, e := r.window(ctx, m, previous, now, basis, saved[id], false)
				failures[i] = e
				v.Previous = &p
			}
		}
		if failures[i] != nil {
			return
		}
		if w.Station != "" && insightUnattributed(m.Source) {
			v.Value = nil
			v.Reason = "not_station_attributable"
			if v.Previous != nil {
				v.Previous.Value = nil
				v.Previous.Reason = v.Reason
			}
			for j := range v.Series {
				v.Series[j].Value = nil
				v.Series[j].Reason = v.Reason
			}
		}
		results[i] = v
	}
	tasks := make(chan int)
	var workers sync.WaitGroup
	for range min(insights.InsightQueryConcurrency, len(ids)) {
		workers.Go(func() {
			for i := range tasks {
				run(i)
			}
		})
	}
	for i := range ids {
		if len(judgments) > 0 && i != judgments[0] {
			skip := false
			for _, j := range judgments {
				skip = skip || i == j
			}
			if skip {
				continue
			}
		}
		if shared[i] && i != members[0] {
			continue
		}
		tasks <- i
	}
	close(tasks)
	workers.Wait()
	for _, err := range failures {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

// Mutable amounts and cohort ratios can still be additive within one read.
// Group both comparison windows once, retaining separate partial edge buckets.
func (r *insightReader) liveAdditive(ctx context.Context, m insights.Metric, w insights.Query, compare bool, zone string) (insights.Snapshot, []insights.Point, *insights.Snapshot, error) {
	all := w
	if compare {
		all.From = w.From.Add(-w.To.Sub(w.From))
	}
	allDays, err := insightDays(all, zone)
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	group := "'c:'||" + insightSQLDayExpr("at", allDays)
	if compare {
		group = "(CASE WHEN at>=" + insightSQLLiteral(w.From.UTC().Format(sqlTimeLayout)) + " THEN 'c:' ELSE 'p:' END)||" + insightSQLDayExpr("at", allDays)
	}
	values, err := r.aggregate(ctx, m, all, insightSQLOptions{}, group)
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	current, previous := insights.Contribution{}, insights.Contribution{}
	for key, v := range values {
		if len(key) > 2 && key[:2] == "p:" {
			previous = insightAdd(previous, insightContribution(v))
		} else {
			current = insightAdd(current, insightContribution(v))
		}
	}
	days, err := insightDays(w, zone)
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	points := make([]insights.Point, 0, len(days))
	for _, day := range days {
		v, ok := values["c:"+day.Day]
		if !ok {
			v = insights.Finish(m, insights.Contribution{})
		}
		points = append(points, insights.Point{Day: day.Day, Snapshot: v})
	}
	var p *insights.Snapshot
	if compare {
		v := insights.Finish(m, previous)
		p = &v
	}
	return insights.Finish(m, current), points, p, nil
}

func (s *Store) InsightBreakdown(ctx context.Context, id, by string, w insights.Query) ([]insights.BreakdownRow, error) {
	m, ok := insights.Lookup(id)
	if !ok || !m.Allows(by) {
		return nil, insights.ErrQuery
	}
	r, err := s.insightReader(ctx, w)
	if err != nil {
		return nil, err
	}
	source, err := r.sql(ctx, m, w, insightSQLOptions{By: by})
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT dim,MAX(label),SUM(n),SUM(d),SUM(u),SUM(c) FROM (`+source.Query+`) GROUP BY dim HAVING SUM(n)!=0 OR SUM(d)!=0 OR SUM(u)!=0 OR SUM(c)!=0 ORDER BY SUM(c) DESC,dim`, source.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []insights.BreakdownRow{}
	for rows.Next() {
		var b insights.BreakdownRow
		if err = rows.Scan(&b.Key, &b.Label, &b.Numerator, &b.Denominator, &b.Unknown, &b.Count); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

type insightCursor struct {
	At    time.Time `json:"at"`
	ID    string    `json:"id"`
	Query string    `json:"q"`
}

func (s *Store) InsightRecords(ctx context.Context, id string, w insights.Query, by, key, cursor string, limit int) (insights.RecordsPage, error) {
	page := insights.RecordsPage{Records: []insights.Record{}}
	m, ok := insights.Lookup(id)
	if !ok || limit < 1 || limit > insights.InsightRecordsPageMax || by != "" && !m.Allows(by) || by == "" && key != "" {
		return page, insights.ErrQuery
	}
	page.Kind = m.Records
	fingerprint := domain.Hash("insight-cursor-v2", id, w.From.UTC().Format(sqlTimeLayout), w.To.UTC().Format(sqlTimeLayout), w.Actor, w.Station, w.Cohort, by, key)
	var after insightCursor
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(raw) > insights.InsightCursorBytesMax || json.Unmarshal(raw, &after) != nil || after.At.IsZero() || after.ID == "" || after.Query != fingerprint {
			return page, insights.ErrQuery
		}
	}
	r, err := s.insightReader(ctx, w)
	if err != nil {
		return page, err
	}
	opt := insightSQLOptions{By: by, Records: true, Limit: limit, Key: key}
	if cursor != "" {
		opt.After = &after
	}
	source, err := r.sql(ctx, m, w, opt)
	if err != nil {
		return page, err
	}
	query := `SELECT record,listener,at,id,n,d,u,sample FROM (` + source.Query + `) WHERE 1`
	args := source.Args
	if by != "" {
		query += ` AND dim=?`
		args = append(args, key)
	}
	if cursor != "" {
		query += ` AND (at>? OR (at=? AND id>?))`
		args = append(args, after.At.UTC().Format(sqlTimeLayout), after.At.UTC().Format(sqlTimeLayout), after.ID)
	}
	query += ` ORDER BY at,id LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, fmt.Errorf("insight %s records: %w", id, err)
	}
	listeners := []string{}
	for rows.Next() {
		var raw, listener, at, recordID string
		var n, d, u float64
		var sample sql.NullFloat64
		if err = rows.Scan(&raw, &listener, &at, &recordID, &n, &d, &u, &sample); err != nil {
			rows.Close()
			return page, err
		}
		if len(page.Records) == limit {
			last := page.Records[limit-1]
			b, _ := json.Marshal(insightCursor{At: last.At, ID: last.ID, Query: fingerprint})
			page.NextCursor = base64.RawURLEncoding.EncodeToString(b)
			break
		}
		var record insights.Record
		if err = json.Unmarshal([]byte(raw), &record); err != nil {
			rows.Close()
			return page, err
		}
		record.ID = recordID
		record.At, err = insightTime(at)
		if err != nil {
			rows.Close()
			return page, err
		}
		record.Numerator, record.Denominator, record.Unknown = n, d, u
		if sample.Valid {
			record.Value = &sample.Float64
		}
		page.Records = append(page.Records, record)
		listeners = append(listeners, listener)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	for _, listener := range listeners {
		if listener != "" {
			if err = r.listenerLabels(ctx); err != nil {
				return page, err
			}
			break
		}
	}
	for i, listener := range listeners {
		switch page.Records[i].Kind {
		case "activity", "completion", "skip", "start", "play", "hour", "rating", "rating_participation", "session":
			label := r.labels[listener]
			if label == "" {
				label = "Listener (unknown)"
			}
			page.Records[i].ListenerLabel = label
		}
	}
	return page, nil
}
