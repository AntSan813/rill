package store

import (
	"context"

	"github.com/AntSan813/rill/internal/insights"
)

func insightJudgmentMembers(ids []string) []int {
	result := []int{}
	for i, id := range ids {
		m, _ := insights.Lookup(id)
		if m.Source == "judgments" && m.DayBasis == "station_timezone" && m.Series == "live" && (m.Measure == "count" || m.Measure == "accepted") {
			result = append(result, i)
		}
	}
	if len(result) < 2 {
		return nil
	}
	return result
}
func insightJudgmentResult(m insights.Metric, v insights.MetricResult) insights.MetricResult {
	v.ID = m.ID
	v.Series = append([]insights.Point(nil), v.Series...)
	if v.Previous != nil {
		p := *v.Previous
		v.Previous = &p
	}
	if m.Measure == "count" {
		count := func(s insights.Snapshot) insights.Snapshot {
			return insights.Finish(m, insights.Contribution{Numerator: float64(s.Count), Count: s.Count})
		}
		v.Snapshot = count(v.Snapshot)
		if v.Previous != nil {
			p := count(*v.Previous)
			v.Previous = &p
		}
		for i := range v.Series {
			v.Series[i].Snapshot = count(v.Series[i].Snapshot)
		}
	}
	return v
}

// One bounded timing relation supplies window and daily percentile ranks. Only
// aggregate snapshots cross the SQL boundary; individual timings stay in records.
func (r *insightReader) percentileWindow(ctx context.Context, m insights.Metric, w insights.Query, compare bool, zone string) (insights.Snapshot, []insights.Point, *insights.Snapshot, error) {
	all := w
	if compare {
		all.From = w.From.Add(-w.To.Sub(w.From))
	}
	source, err := r.sql(ctx, m, all, insightSQLOptions{})
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	days, err := insightDays(w, zone)
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	current := "at>=" + insightSQLLiteral(w.From.UTC().Format(sqlTimeLayout))
	query := `WITH timings AS MATERIALIZED (SELECT at,n,d,u,c,sample FROM (` + source.Query + `)) SELECT 'c:' AS bucket,n,d,u,c,sample FROM timings WHERE ` + current
	if compare {
		query += ` UNION ALL SELECT 'p:',n,d,u,c,sample FROM timings WHERE NOT (` + current + `)`
	}
	query += ` UNION ALL SELECT 'day:'||` + insightSQLDayExpr("at", days) + `,n,d,u,c,sample FROM timings WHERE ` + current
	values, err := r.aggregateSource(ctx, m, insightSQL{Query: query, Args: source.Args}, "bucket")
	if err != nil {
		return insights.Snapshot{}, nil, nil, err
	}
	get := func(key string) insights.Snapshot {
		if v, ok := values[key]; ok {
			return v
		}
		return insights.Finish(m, insights.Contribution{})
	}
	series := make([]insights.Point, 0, len(days))
	for _, day := range days {
		series = append(series, insights.Point{Day: day.Day, Snapshot: get("day:" + day.Day)})
	}
	var p *insights.Snapshot
	if compare {
		previous := get("p:")
		p = &previous
	}
	return get("c:"), series, p, nil
}
