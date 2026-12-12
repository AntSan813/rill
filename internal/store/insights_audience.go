package store

import (
	"context"

	"github.com/AntSan813/rill/internal/insights"
)

// Compatible cards share one authorized SQL audience relation, rather than
// repeatedly joining the same activity for each distinct count and cost ratio.
// Other cohorts/zones use the same individual calculations without this sharing.
func insightAudienceMembers(ids []string, w insights.Query, zone string) []int {
	if w.Cohort != "real" || zone != "UTC" {
		return nil
	}
	members := []int{}
	for i, id := range ids {
		m, _ := insights.Lookup(id)
		if m.Source == "activity" && (m.Measure == "accounts" || m.Measure == "listened_segments") || m.Source == "skips_activity" && m.Measure == "skips" || m.Source == "cost_activity" && m.Measure == "cost_efficiency" || m.Source == "usage" && m.Measure == "spend" {
			members = append(members, i)
		}
	}
	if len(members) < 2 {
		return nil
	}
	return members
}

type insightAudience struct {
	accounts, segments int64
	minutes            float64
}

func (r *insightReader) audienceMetrics(ctx context.Context, ids []string, w insights.Query, compare bool) (map[string]insights.MetricResult, error) {
	all := w
	if compare {
		all.From = w.From.Add(-w.To.Sub(w.From))
	}
	side := "'c'"
	if compare {
		side = "CASE WHEN at>=" + insightSQLLiteral(w.From.UTC().Format(sqlTimeLayout)) + " THEN 'c' ELSE 'p' END"
	}
	measurement, _ := insights.Lookup("listening_minutes")
	source := insightActivitySQL(measurement, all, r.channels, insightSQLOptions{Audience: true})
	query := `WITH timed AS MATERIALIZED (SELECT ` + side + ` AS side,substr(at,1,10) AS day,account,tuple,n FROM (` + source.Query + `))
SELECT side,'total','',COUNT(DISTINCT NULLIF(account,'')),COUNT(DISTINCT tuple),COALESCE(SUM(n),0) FROM timed GROUP BY side
UNION ALL SELECT side,'day',day,COUNT(DISTINCT NULLIF(account,'')),COUNT(DISTINCT tuple),COALESCE(SUM(n),0) FROM timed WHERE side='c' GROUP BY side,day`
	rows, err := r.s.db.QueryContext(ctx, query, source.Args...)
	if err != nil {
		return nil, err
	}
	stats := map[string]insightAudience{}
	for rows.Next() {
		var side, kind, day string
		var a insightAudience
		if err = rows.Scan(&side, &kind, &day, &a.accounts, &a.segments, &a.minutes); err != nil {
			rows.Close()
			return nil, err
		}
		stats[side+":"+day] = a
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	needSkips, needCost := false, false
	for _, id := range ids {
		m, _ := insights.Lookup(id)
		needSkips = needSkips || m.Measure == "skips"
		needCost = needCost || m.Measure == "spend" || m.Measure == "cost_efficiency"
	}
	skips := map[string]int64{}
	if needSkips {
		m, _ := insights.Lookup("skip_rate")
		source := insightEventSQL(m, all, r.channels, insightSQLOptions{}, false)
		rows, err := r.s.db.QueryContext(ctx, `SELECT `+side+`,substr(at,1,10),COUNT(*) FROM (`+source.Query+`) GROUP BY 1,2`, source.Args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var side, day string
			var count int64
			if err = rows.Scan(&side, &day, &count); err != nil {
				rows.Close()
				return nil, err
			}
			skips[side+":"+day] += count
			skips[side+":"] += count
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	costs := map[string]insights.Contribution{}
	if needCost {
		m, _ := insights.Lookup("spend_usd")
		current, series, previous, err := r.liveAdditive(ctx, m, w, compare, "UTC")
		if err != nil {
			return nil, err
		}
		costs["c:"] = insightContribution(current)
		if previous != nil {
			costs["p:"] = insightContribution(*previous)
		}
		for _, p := range series {
			costs["c:"+p.Day] = insightContribution(p.Snapshot)
		}
	}
	days, err := insightDays(w, "UTC")
	if err != nil {
		return nil, err
	}
	result := map[string]insights.MetricResult{}
	for _, id := range ids {
		m, _ := insights.Lookup(id)
		snapshot := func(key string) insights.Snapshot {
			a := stats[key]
			c := insights.Contribution{}
			switch m.Measure {
			case "accounts":
				c = insights.Contribution{Numerator: float64(a.accounts), Count: a.accounts}
			case "listened_segments":
				c = insights.Contribution{Numerator: float64(a.segments), Count: a.segments}
			case "skips":
				c = insights.Contribution{Numerator: float64(skips[key]), Denominator: float64(a.segments), Count: skips[key] + a.segments}
			case "spend":
				c = costs[key]
			case "cost_efficiency":
				c = costs[key]
				c.Denominator = a.minutes / 60
			}
			return insights.Finish(m, c)
		}
		v := insights.MetricResult{ID: id, Snapshot: snapshot("c:"), DayBasis: m.DayBasis, TimeZone: "UTC", Series: make([]insights.Point, 0, len(days))}
		if compare {
			p := snapshot("p:")
			v.Previous = &p
		}
		for _, day := range days {
			v.Series = append(v.Series, insights.Point{Day: day.Day, Snapshot: snapshot("c:" + day.Day)})
		}
		result[id] = v
	}
	return result, nil
}
