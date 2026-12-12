package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// insightSQL is a bounded, authorized event relation. Every row supplies additive
// contributions (n,d,u,c), an optional sample, safe record ID and event clock.
// Records alone project public JSON; aggregate reads never construct pseudonyms.
type insightSQL struct {
	Query string
	Args  []any
}
type insightSQLOptions struct {
	By       string
	Records  bool
	Audience bool   // Exposes SQL-only distinct keys for one shared audience aggregation.
	Group    string // Reduces additive report branches before their UNION materializes rows.
	After    *insightCursor
	Limit    int
	Key      string
	// Daily selects distinct observations independently within each calendar day.
	Days []insightSQLDay
}
type insightSQLDay struct {
	Day      string
	From, To time.Time
}

func insightSQLLiteral(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// Persisted relational clocks use sqlTimeLayout; legacy JSON clocks can have
// offsets or variable fractional precision. Normalize seconds and retain all
// nine fractional digits rather than SQLite's millisecond-rounded julianday.
func insightSQLClock(expr string) string {
	// The common UTC form needs no date arithmetic. Fractions sort exactly only
	// after right-padding; SQL date functions would round away nanoseconds.
	utcFraction := "CASE WHEN substr(" + expr + ",20,1)='.' THEN substr(substr(" + expr + ",21,length(" + expr + ")-21)||'000000000',1,9) ELSE '000000000' END"
	utc := "substr(" + expr + ",1,19)||'.'||" + utcFraction + "||'Z'"
	offsetFraction := "CASE WHEN substr(" + expr + ",20,1)='.' THEN substr(substr(" + expr + ",21,length(" + expr + ")-26)||'000000000',1,9) ELSE '000000000' END"
	offset := "strftime('%Y-%m-%dT%H:%M:%S',substr(" + expr + ",1,19)||substr(" + expr + ",-6))||'.'||" + offsetFraction + "||'Z'"
	return "(CASE WHEN " + expr + " GLOB '????-??-??T??:??:??.?????????Z' THEN " + expr + " WHEN substr(" + expr + ",-1)='Z' THEN " + utc + " ELSE " + offset + " END)"
}

func insightSQLBounds(expr string, w insights.Query, args *[]any) string {
	*args = append(*args, w.From.UTC().Format(sqlTimeLayout), w.To.UTC().Format(sqlTimeLayout))
	return expr + ">=? AND " + expr + "<?"
}

// JSON retrieval indexes use the stored clock. Admit neighboring offset dates
// before the exact normalized predicate; no clock cache or fetch-time proxy.
func insightSQLJSONBounds(expr string, w insights.Query, args *[]any) string {
	*args = append(*args, w.From.Add(-insights.InsightClockIndexMargin).UTC().Format(time.RFC3339Nano), w.To.Add(insights.InsightClockIndexMargin).UTC().Format(time.RFC3339Nano))
	coarse := expr + ">=? AND " + expr + "<?"
	if w.From.Nanosecond() == 0 && w.To.Nanosecond() == 0 {
		// UTC whole-second windows compare the seconds prefix exactly at every
		// fractional precision. Offset clocks still take full exact normalization.
		*args = append(*args, w.From.UTC().Format("2006-01-02T15:04:05"), w.To.UTC().Format("2006-01-02T15:04:05"))
		utc := expr + ">=? AND " + expr + "<?"
		exact := insightSQLBounds(insightSQLClock(expr), w, args)
		return coarse + " AND CASE WHEN substr(" + expr + ",-1)='Z' THEN (" + utc + ") ELSE (" + exact + ") END"
	}
	return coarse + " AND " + insightSQLBounds(insightSQLClock(expr), w, args)
}

func insightSQLVisible(expr string, w insights.Query, channels map[string]domain.Channel) string {
	ids := []string{""}
	for id := range channels {
		if insightVisible(id, w, channels) {
			ids = append(ids, id)
		}
	}
	if w.Station != "" {
		ids = nil
		if insightVisible(w.Station, w, channels) {
			ids = []string{w.Station}
		}
	}
	if len(ids) == 0 {
		return "0"
	}
	sort.Strings(ids)
	for i := range ids {
		ids[i] = insightSQLLiteral(ids[i])
	}
	return "COALESCE(" + expr + ",'') IN (" + strings.Join(ids, ",") + ")"
}
func insightSQLScope(expr string, w insights.Query) string {
	if w.IncludeHidden {
		return "1"
	}
	return "COALESCE(" + expr + ",'') IN (''," + insightSQLLiteral(w.Actor) + ")"
}
func insightSQLDayExpr(at string, days []insightSQLDay) string {
	if len(days) == 0 {
		return "''"
	}
	// UTC dates are already encoded in the normalized clock.
	utc := true
	for _, d := range days {
		if d.From.UTC().Hour() != 0 || d.From.UTC().Minute() != 0 || d.From.UTC().Second() != 0 || d.Day != d.From.UTC().Format(time.DateOnly) || d.To.Sub(d.From) != 24*time.Hour {
			utc = false
			break
		}
	}
	if utc {
		return "substr(" + at + ",1,10)"
	}
	var b strings.Builder
	b.WriteString("CASE ")
	for _, d := range days {
		fmt.Fprintf(&b, "WHEN %s>=%s AND %s<%s THEN %s ", at, insightSQLLiteral(d.From.UTC().Format(sqlTimeLayout)), at, insightSQLLiteral(d.To.UTC().Format(sqlTimeLayout)), insightSQLLiteral(d.Day))
	}
	b.WriteString("END")
	return b.String()
}

// Projection defaults keep sources small: each source supplies only meaningful
// expressions, and SQLite prunes unused record/dimension work from aggregates.
func insightSQLSelect(fields map[string]string) string {
	defaults := map[string]string{"id": "''", "at": "''", "station": "''", "scope": "''", "origin": "''", "n": "0", "d": "0", "u": "0", "c": "1", "sample": "NULL", "dim": "''", "label": "''", "record": "'{}'", "listener": "''"}
	for k, v := range fields {
		defaults[k] = v
	}
	names := make([]string, 0, len(defaults))
	for k := range defaults {
		names = append(names, k)
	}
	sort.Strings(names)
	cols := make([]string, 0, len(names))
	for _, k := range names {
		cols = append(cols, defaults[k]+" AS "+k)
	}
	return "SELECT " + strings.Join(cols, ",")
}

// Sources advertise explicit reusable calculations. A new catalog ID selects
// one here; unsupported combinations fail instead of silently becoming counts
// or spend. IDs are never used to choose a store calculation.
func insightSQLMeasureAllowed(m insights.Metric) bool {
	allowed := map[string][]string{
		"reports": {"count", "matched"}, "stories": {"count"}, "judgments": {"count", "accepted"},
		"operations_created": {"count", "published"}, "operations_closed": {"failures", "rejections"},
		"publications": {"count", "latency", "recorded", "played", "completed", "unheard", "first_play_latency"}, "activity": {"accounts", "minutes", "listened_segments"},
		"completions": {"count"}, "skips_activity": {"skips"}, "waits": {"wait"},
		"usage": {"count", "spend"}, "cost_activity": {"cost_efficiency"}, "cost_publications": {"cost_prepared"}, "sessions": {"length"},
		"plays": {"count", "wait", "lighter_visuals"}, "plays_ended": {"completed", "coverage", "skipped"}, "activity_hours": {"minutes"}, "client_errors": {"count"},
		"fetches": {"error_rate"}, "captures": {"acquired_rate"}, "feedback": {"count"},
		"listener_reports": {"count"}, "ratings": {"count", "helpful"}, "rating_participation": {"rated"},
	}
	for _, measure := range allowed[m.Source] {
		if m.Measure == measure {
			return true
		}
	}
	return false
}

// Bound a skinny, already-authorized and deduplicated event relation before
// expensive public projection. Composite record kinds bound each branch, then
// apply the same global ordering and limit once more after UNION ALL.
func insightSQLPage(query string, args []any, opt insightSQLOptions) insightSQL {
	if opt.Limit <= 0 {
		return insightSQL{Query: query, Args: args}
	}
	query = "SELECT * FROM (" + query + ") WHERE 1"
	if opt.By != "" {
		query += " AND dim=?"
		args = append(args, opt.Key)
	}
	if opt.After != nil {
		query += " AND (at>? OR (at=? AND id>?))"
		args = append(args, opt.After.At.UTC().Format(sqlTimeLayout), opt.After.At.UTC().Format(sqlTimeLayout), opt.After.ID)
	}
	query += " ORDER BY at,id LIMIT ?"
	args = append(args, opt.Limit+1)
	return insightSQL{Query: query, Args: args}
}

// Aggregate canonical/legacy branches before UNION so SQLite carries a handful
// of groups instead of wide report rows. The minimum clock remains within the
// same exact calendar/window group; counts and both ratio sides are additive.
func insightSQLGroup(query, group string) string {
	fields := map[string]string{"id": "MIN(id)", "at": "MIN(at)", "station": "MIN(station)", "scope": "MIN(scope)", "origin": "MIN(origin)", "n": "COALESCE(SUM(n),0)", "d": "COALESCE(SUM(d),0)", "u": "COALESCE(SUM(u),0)", "c": "COALESCE(SUM(c),0)"}
	result := insightSQLSelect(fields) + " FROM (" + query + ")"
	if group != "''" {
		result += " GROUP BY " + group
	}
	return result
}
