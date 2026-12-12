package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

func (s *Store) insightZone(ctx context.Context, at time.Time) (string, error) {
	p, err := s.ProductionPolicy(ctx)
	if err != nil {
		return "", err
	}
	if p.Weekly != nil {
		return p.Weekly.ZoneAt(at), nil
	}
	return "UTC", nil
}
func insightMidnight(at time.Time, zone *time.Location) time.Time {
	t := at.In(zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, zone)
}
func insightDayWindow(day, zone string) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	from, err := time.ParseInLocation(time.DateOnly, day, loc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return from, from.AddDate(0, 0, 1), nil
}

// Partitions retain enough attribution to apply current visibility when trends
// are read. They contain no listener/account keys, and are never API records.
type insightPartition struct {
	Station           string `json:"station"`
	Scope             string `json:"scope"`
	VisibilityStation string `json:"visibility_station,omitempty"`
}
type insightRollupRow struct {
	metric, by, key, cohort string
	total                   insights.Contribution
}

// InsightRollupDay replaces one calendar date atomically. A date has separate
// UTC and production-zone windows; not-yet-completed windows are left live.
func (s *Store) InsightRollupDay(ctx context.Context, day string, now time.Time) error {
	zone, err := s.insightZone(ctx, now)
	if err != nil {
		return err
	}
	rows := []insightRollupRow{}
	for _, cohort := range []string{"all", "real", "guests"} {
		for _, m := range insights.Catalog() {
			if m.Series != "rollup" {
				continue
			}
			basis := zone
			if m.DayBasis == "utc" {
				basis = "UTC"
			}
			from, to, err := insightDayWindow(day, basis)
			if err != nil {
				return err
			}
			if to.After(now) {
				continue
			}
			w := insights.Query{From: from, To: to, Cohort: cohort, IncludeHidden: true}
			r, err := s.insightReader(ctx, w)
			if err != nil {
				return err
			}
			groups, err := r.aggregate(ctx, m, w, insightSQLOptions{}, `json_object('station',station,'scope',scope,'visibility_station',origin)`)
			if err != nil {
				return err
			}
			total := insights.Contribution{}
			for key, v := range groups {
				c := insightContribution(v)
				total = insightAdd(total, c)
				rows = append(rows, insightRollupRow{m.ID, "__partition", key, cohort, c}, insightRollupRow{m.ID, "__partition_count", key, cohort, insights.Contribution{Numerator: float64(c.Count)}})
			}
			rows = append(rows, insightRollupRow{m.ID, "", "", cohort, total}, insightRollupRow{m.ID, "__count", "", cohort, insights.Contribution{Numerator: float64(total.Count)}}, insightRollupRow{m.ID, "__zone", basis, cohort, insights.Contribution{}})
			// Breakdown endpoints are live. Status, topic/source association and model
			// labels may change later, so only additive visibility partitions are saved.
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM insight_rollups WHERE day=?", day); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO insight_rollups(day,metric_id,breakdown,key,cohort,numerator,denominator,unknown,computed_at) VALUES(?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err = stmt.ExecContext(ctx, day, r.metric, r.by, r.key, r.cohort, r.total.Numerator, r.total.Denominator, r.total.Unknown, now.UTC().Format(sqlTimeLayout)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) insightSavedWindow(ctx context.Context, ids []string, w insights.Query, zone string, channels map[string]domain.Channel) (map[string]map[string]insights.Snapshot, error) {
	result := map[string]map[string]insights.Snapshot{}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, err
	}
	from := min(w.From.UTC().Format(time.DateOnly), w.From.In(loc).Format(time.DateOnly))
	to := max(w.To.UTC().Format(time.DateOnly), w.To.In(loc).Format(time.DateOnly))
	args := []any{from, to, w.Cohort}
	marks := []string{}
	metrics := map[string]insights.Metric{}
	for _, id := range ids {
		m, ok := insights.Lookup(id)
		if !ok {
			return nil, insights.ErrQuery
		}
		if m.Series != "rollup" {
			continue
		}
		metrics[id] = m
		marks = append(marks, "?")
		args = append(args, id)
	}
	if len(marks) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT day,metric_id,breakdown,key,COALESCE(numerator,0),COALESCE(denominator,0),COALESCE(unknown,0)
FROM insight_rollups WHERE day>=? AND day<=? AND cohort=? AND metric_id IN (`+strings.Join(marks, ",")+`) AND breakdown IN ('__zone','__partition','__partition_count')`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type metricDay struct{ metric, day string }
	totals := map[metricDay]insights.Contribution{}
	valid := map[metricDay]bool{}
	for rows.Next() {
		var day, id, by, key string
		var n, d, u float64
		if err = rows.Scan(&day, &id, &by, &key, &n, &d, &u); err != nil {
			return nil, err
		}
		md := metricDay{id, day}
		if by == "__zone" {
			expected := zone
			if metrics[id].DayBasis == "utc" {
				expected = "UTC"
			}
			valid[md] = key == expected
			continue
		}
		var p insightPartition
		if err = json.Unmarshal([]byte(key), &p); err != nil {
			return nil, err
		}
		if !insightVisible(p.Station, w, channels) || !domain.AcquisitionScopeUsable(p.Scope, w.Actor) {
			continue
		}
		visibility := w
		visibility.Station = ""
		if !insightVisible(p.VisibilityStation, visibility, channels) {
			continue
		}
		c := totals[md]
		if by == "__partition_count" {
			c.Count += int64(n)
		} else {
			c.Numerator += n
			c.Denominator += d
			c.Unknown += u
		}
		totals[md] = c
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for md, ok := range valid {
		if ok {
			if result[md.metric] == nil {
				result[md.metric] = map[string]insights.Snapshot{}
			}
			result[md.metric][md.day] = insights.Finish(metrics[md.metric], totals[md])
		}
	}
	return result, nil
}

// First-run discovery reads clocks from the retained records. It is bounded by
// the backfill floor before any daily aggregation and never manufactures dates.
func (s *Store) insightEarliest(ctx context.Context, now time.Time) (time.Time, error) {
	var raw *string
	err := s.db.QueryRowContext(ctx, `SELECT MIN(at) FROM (
SELECT MIN(json_extract(data,'$.retrieved_at')) at FROM report_versions
UNION ALL SELECT MIN(json_extract(data,'$.first_seen')) FROM stories
UNION ALL SELECT MIN(json_extract(data,'$.at')) FROM story_judgments WHERE state='succeeded'
UNION ALL SELECT MIN(created_at) FROM workflow_operations
UNION ALL SELECT MIN(associated_at) FROM station_segment_coverage
UNION ALL SELECT MIN(json_extract(data,'$.published_at')) FROM station_publications
UNION ALL SELECT MIN(day)||'T00:00:00Z' FROM listener_activity
UNION ALL SELECT MIN(completed_at) FROM listener_completion_facts
UNION ALL SELECT MIN(waited_at) FROM listener_playback_waits
UNION ALL SELECT MIN(skipped_at) FROM listener_segment_skips
UNION ALL SELECT MIN(at) FROM usage_events
UNION ALL SELECT MIN(json_extract(data,'$.started_at')) FROM fetch_runs
UNION ALL SELECT MIN(checked_at) FROM fuller_evidence_attempts
UNION ALL SELECT MIN(created_at) FROM feedback_reports
UNION ALL SELECT MIN(created_at) FROM listener_reports
UNION ALL SELECT MIN(started_at) FROM listener_plays
UNION ALL SELECT MIN(at) FROM client_errors) WHERE at IS NOT NULL AND at>='1970'`).Scan(&raw)
	if err != nil {
		return time.Time{}, err
	}
	if raw == nil {
		return now, nil
	}
	return insightTime(*raw)
}

func (s *Store) RecomputeInsightRollups(ctx context.Context, now time.Time) error {
	zone, err := s.insightZone(ctx, now)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return err
	}
	// Calendar dates use UTC solely for iteration, not event day assignment.
	today := now.In(loc).Format(time.DateOnly)
	utcToday := now.UTC().Format(time.DateOnly)
	last := max(today, utcToday)
	end, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return err
	}
	var first *string
	if err = s.db.QueryRowContext(ctx, "SELECT MIN(day) FROM insight_rollups WHERE breakdown=''").Scan(&first); err != nil {
		return err
	}
	start := end
	if first != nil {
		start, err = time.Parse(time.DateOnly, *first)
	} else {
		earliest, e := s.insightEarliest(ctx, now)
		if e != nil {
			return e
		}
		day := min(earliest.UTC().Format(time.DateOnly), earliest.In(loc).Format(time.DateOnly))
		start, err = time.Parse(time.DateOnly, day)
		floor := end.AddDate(0, 0, -insights.InsightRollupBackfillDays)
		if start.Before(floor) {
			start = floor
		}
	}
	if err != nil {
		return err
	}
	olderToday, err := time.Parse(time.DateOnly, min(today, utcToday))
	if err != nil {
		return err
	}
	cutoff := olderToday.AddDate(0, 0, -insights.InsightRollupRecomputeDays)
	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		if err = ctx.Err(); err != nil {
			return err
		}
		date := day.Format(time.DateOnly)
		complete := true
		if day.Before(cutoff) {
			for _, m := range insights.Catalog() {
				if m.Series != "rollup" {
					continue
				}
				basis := zone
				if m.DayBasis == "utc" {
					basis = "UTC"
				}
				_, to, e := insightDayWindow(date, basis)
				if e != nil {
					return e
				}
				if to.After(now) {
					continue
				}
				var exists bool
				if err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM insight_rollups WHERE day=? AND metric_id=? AND breakdown='__zone' AND key=? AND cohort='real')", date, m.ID, basis).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					complete = false
					break
				}
			}
		} else {
			complete = false
		}
		if !complete {
			if err = s.InsightRollupDay(ctx, date, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// RunInsightRollups is invoked and joined inside the background leadership
// term. Cancellation reaches both SQLite work and the timer before return.
func (s *Store) RunInsightRollups(ctx context.Context, now func() time.Time, report func(error)) {
	ticker := time.NewTicker(insights.InsightRollupInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		at := now()
		if err := s.PruneListenerTelemetry(ctx, at); err != nil && !errors.Is(err, context.Canceled) && report != nil {
			report(err)
		}
		if err := s.RecomputeInsightRollups(ctx, at); err != nil && !errors.Is(err, context.Canceled) && report != nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
