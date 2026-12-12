package store

import (
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// Listening relations use account and test provenance pinned at acceptance.
// Neither current account flags nor browser-selected stations relabel history.
func insightListeningSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) (insightSQL, error) {
	switch m.Source {
	case "activity":
		return insightActivitySQL(m, w, channels, opt), nil
	case "completions":
		return insightCompletionSQL(m, w, channels, opt), nil
	case "waits":
		a := insightPlaysSQL(m, w, channels, opt)
		b := insightEventSQL(m, w, channels, opt, true)
		return insightSQL{Query: "SELECT * FROM (" + a.Query + ") UNION ALL SELECT * FROM (" + b.Query + ")", Args: append(a.Args, b.Args...)}, nil
	case "usage":
		return insightUsageSQL(m, w, channels, opt), nil
	case "skips_activity":
		a := insightActivitySQL(m, w, channels, opt)
		b := insightEventSQL(m, w, channels, opt, false)
		return insightSQL{Query: "SELECT * FROM (" + a.Query + ") UNION ALL SELECT * FROM (" + b.Query + ")", Args: append(a.Args, b.Args...)}, nil
	case "cost_activity":
		a := insightUsageSQL(m, w, channels, opt)
		w.Cohort = "real"
		b := insightActivitySQL(m, w, channels, opt)
		return insightSQL{Query: "SELECT * FROM (" + a.Query + ") UNION ALL SELECT * FROM (" + b.Query + ")", Args: append(a.Args, b.Args...)}, nil
	case "cost_publications":
		a := insightUsageSQL(m, w, channels, opt)
		b := insightPublicationsSQL(m, w, channels, opt)
		return insightSQL{Query: "SELECT * FROM (" + a.Query + ") UNION ALL SELECT * FROM (" + b.Query + ")", Args: append(a.Args, b.Args...)}, nil
	default:
		return insightSQL{}, insights.ErrQuery
	}
}

func insightListeningStationLabel(station string, channels map[string]domain.Channel) string {
	keys := make([]string, 0, len(channels))
	for id := range channels {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("CASE COALESCE(" + station + ",'') WHEN '' THEN 'Standalone' ")
	for _, id := range keys {
		label := channels[id].Name
		if label == "" {
			label = id
		}
		b.WriteString("WHEN " + insightSQLLiteral(id) + " THEN " + insightSQLLiteral(label) + " ")
	}
	b.WriteString("ELSE " + station + " END")
	return b.String()
}
func insightListeningOwner(station string, channels map[string]domain.Channel) string {
	if len(channels) == 0 {
		return "''"
	}
	keys := make([]string, 0, len(channels))
	for id := range channels {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("CASE " + station + " ")
	for _, id := range keys {
		b.WriteString("WHEN " + insightSQLLiteral(id) + " THEN " + insightSQLLiteral(channels[id].OwnerID) + " ")
	}
	b.WriteString("ELSE '' END")
	return b.String()
}
func insightListeningCohortSQL(w insights.Query, channels map[string]domain.Channel, station, listener, account, test string) string {
	if w.Cohort == "all" {
		return "1"
	}
	if w.Cohort == "guests" {
		return "0" // Legacy heartbeat facts have no guest provenance.
	}
	return analytics.CohortSQL(account, test, listener, insightListeningOwner(station, channels)) + "='real'"
}
func insightListeningVisibilitySQL(station, origin string, w insights.Query, channels map[string]domain.Channel) string {
	originWindow := w
	originWindow.Station = ""
	return insightSQLVisible(station, w, channels) + " AND (COALESCE(" + station + ",'')!='' OR " + insightSQLVisible(origin, originWindow, channels) + ")"
}
func insightListeningOrigin(station, origin string) string {
	return "CASE WHEN COALESCE(" + station + ",'')='' THEN COALESCE(" + origin + ",'') ELSE '' END"
}
func insightListeningDimension(fields map[string]string, by, station, format string, channels map[string]domain.Channel) {
	switch by {
	case "station":
		fields["dim"] = "COALESCE(" + station + ",'')"
		fields["label"] = insightListeningStationLabel(station, channels)
	case "format":
		fields["dim"] = "COALESCE(NULLIF(" + format + ",''),'unknown')"
		fields["label"] = fields["dim"]
	}
}
func insightListeningPass() map[string]string {
	f := map[string]string{}
	for _, col := range []string{"id", "at", "station", "scope", "origin", "n", "d", "u", "c", "sample", "dim", "label", "record", "listener"} {
		f[col] = col
	}
	return f
}

func insightActivitySQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{w.From.UTC().Format(time.DateOnly), w.To.UTC().Format(time.DateOnly)}
	at := "(a.day||'T00:00:00.000000000Z')"
	bounds := insightSQLBounds(at, w, &args)
	format := "json_extract(g.data,'$.format')"
	origin := "json_extract(g.data,'$.channel_id')"
	id := "printf('activity:%016x',a.rowid)"
	fields := map[string]string{"id": id, "at": at, "station": "COALESCE(s.station_id,'')", "origin": insightListeningOrigin("s.station_id", origin), "n": "1"}
	if opt.Audience {
		fields["account"] = "COALESCE(s.account_id,'')"
		fields["tuple"] = "json_array(a.listener_id,a.session_id,a.segment_id)"
	}
	insightListeningDimension(fields, opt.By, "s.station_id", format, channels)
	switch m.Measure {
	case "minutes":
		fields["n"] = "a.listened_ms/60000.0"
	case "cost_efficiency":
		fields["n"] = "0"
		fields["d"] = "a.listened_ms/3600000.0"
		fields["c"] = "0"
	case "skips":
		fields["n"] = "0"
		fields["d"] = "1"
	}
	if opt.Records {
		fields["listener"] = "CASE WHEN COALESCE(s.account_id,'')='' THEN '' ELSE a.listener_id END"
		fields["record"] = "json_object('id'," + id + ",'kind','activity','at'," + at + ",'station_id',COALESCE(s.station_id,''),'segment_id',a.segment_id,'story_id',g.story_id,'format',COALESCE(NULLIF(" + format + ",''),'unknown'),'listened_ms',a.listened_ms)"
	}
	// Restrict cohort evaluation to sessions represented by the bounded activity
	// index. The shared cohort expression runs once per session, not per bucket.
	prefix := `WITH relevant_sessions AS MATERIALIZED (
 SELECT DISTINCT listener_id,session_id FROM listener_activity WHERE day>=? AND day<=?),
 accepted_sessions AS MATERIALIZED (
 SELECT s.listener_id,s.session_id,s.station_id,s.account_id,s.test_traffic FROM relevant_sessions k CROSS JOIN listener_sessions s ON s.listener_id=k.listener_id AND s.session_id=k.session_id
 WHERE ` + insightSQLVisible("s.station_id", w, channels) + " AND " + insightListeningCohortSQL(w, channels, "s.station_id", "s.listener_id", "s.account_id", "s.test_traffic") + ") "
	segmentJoin := ""
	baseOrigin := "(CASE WHEN COALESCE(s.station_id,'')='' THEN (SELECT json_extract(gv.data,'$.channel_id') FROM segments gv WHERE gv.id=a.segment_id) ELSE '' END)"
	if opt.By == "format" || opt.Records && opt.Limit <= 0 {
		segmentJoin = " JOIN segments g ON g.id=a.segment_id"
		baseOrigin = origin
	}
	if !opt.Records {
		fields["origin"] = insightListeningOrigin("s.station_id", baseOrigin)
	}
	from := ` FROM listener_activity a INDEXED BY insight_activity_day CROSS JOIN accepted_sessions s ON s.listener_id=a.listener_id AND s.session_id=a.session_id` + segmentJoin + `
 WHERE a.day>=? AND a.day<=? AND a.listened_ms>0 AND ` + bounds + " AND " + insightListeningVisibilitySQL("s.station_id", baseOrigin, w, channels)
	// Arguments for the session-key index precede the second activity range.
	args = append([]any{w.From.UTC().Format(time.DateOnly), w.To.UTC().Format(time.DateOnly)}, args...)
	distinct := ""
	switch m.Measure {
	case "accounts":
		distinct = "s.account_id"
		from += " AND COALESCE(s.account_id,'')!=''"
	case "listened_segments", "skips":
		distinct = "a.listener_id,a.session_id,a.segment_id"
	}
	if len(opt.Days) > 0 && distinct != "" {
		distinct += "," + insightSQLDayExpr(at, opt.Days)
	}
	if opt.Records && opt.Limit > 0 {
		// Select only authorized row identities before public JSON and detail joins.
		// Window deduplication sees the full bounded cohort before keyset paging.
		skinny := map[string]string{}
		for name, value := range fields {
			skinny[name] = value
		}
		delete(skinny, "record")
		delete(skinny, "listener")
		skinny["n"] = "0"
		skinny["d"] = "0"
		skinny["c"] = "0"
		skinny["origin"] = insightListeningOrigin("s.station_id", baseOrigin)
		selected := insightSQLSelect(skinny) + ",a.rowid AS row_key"
		if distinct != "" {
			inner := selected + ",ROW_NUMBER() OVER (PARTITION BY " + distinct + " ORDER BY " + at + " DESC," + id + " DESC) AS occurrence_rank" + from
			selected = insightSQLSelect(insightListeningPass()) + ",row_key FROM (" + inner + ") WHERE occurrence_rank=1"
		} else {
			selected += from
		}
		page := insightSQLPage(prefix+selected, args, opt)
		query := "WITH selected AS MATERIALIZED (" + page.Query + ") " + insightSQLSelect(fields) + ` FROM selected p CROSS JOIN listener_activity a ON a.rowid=p.row_key CROSS JOIN listener_sessions s ON s.listener_id=a.listener_id AND s.session_id=a.session_id CROSS JOIN segments g ON g.id=a.segment_id`
		return insightSQL{Query: query, Args: page.Args}
	}
	if distinct == "" {
		return insightSQL{Query: prefix + insightSQLSelect(fields) + from, Args: args}
	}
	if !opt.Records {
		// Only one contribution survives for each identity (or identity/day). The
		// aggregate clock is its latest observation; public records choose by row ID.
		fields["at"] = "MAX(" + at + ")"
		return insightSQL{Query: prefix + insightSQLSelect(fields) + from + " GROUP BY " + distinct, Args: args}
	}
	inner := insightSQLSelect(fields) + ",ROW_NUMBER() OVER (PARTITION BY " + distinct + " ORDER BY " + at + " DESC," + id + " DESC) AS occurrence_rank" + from
	return insightSQL{Query: prefix + insightSQLSelect(insightListeningPass()) + " FROM (" + inner + ") WHERE occurrence_rank=1", Args: args}
}

func insightCompletionSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	bounds := insightSQLBounds("f.completed_at", w, &args)
	id := "printf('completion:%016x',f.rowid)"
	origin := "json_extract(g.data,'$.channel_id')"
	format := "json_extract(g.data,'$.format')"
	fields := map[string]string{"id": id, "at": "f.completed_at", "station": "COALESCE(f.station_id,'')", "origin": insightListeningOrigin("f.station_id", origin), "n": "1"}
	insightListeningDimension(fields, opt.By, "f.station_id", format, channels)
	if opt.Records {
		fields["listener"] = "CASE WHEN COALESCE(f.account_id,'')='' THEN '' ELSE f.listener_id END"
		fields["record"] = "json_object('id'," + id + ",'kind','completion','at',f.completed_at,'station_id',COALESCE(f.station_id,''),'publication_id',f.publication_id,'segment_id',f.segment_id,'story_id',g.story_id,'format',COALESCE(NULLIF(" + format + ",''),'unknown'))"
	}
	from := " FROM listener_completion_facts f JOIN segments g ON g.id=f.segment_id WHERE " + bounds + " AND " + insightListeningVisibilitySQL("f.station_id", origin, w, channels) + " AND " + insightListeningCohortSQL(w, channels, "f.station_id", "f.listener_id", "f.account_id", "f.test_traffic")
	return insightSQL{Query: insightSQLSelect(fields) + from, Args: args}
}

func insightEventSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions, waits bool) insightSQL {
	table, clock, kind, prefix := "listener_segment_skips", "e.skipped_at", "skip", "skip"
	if waits {
		table, clock, kind, prefix = "listener_playback_waits", "e.waited_at", "start", "wait"
	}
	args := []any{}
	bounds := insightSQLBounds(clock, w, &args)
	id := "printf('" + prefix + ":%016x',e.rowid)"
	origin := "json_extract(g.data,'$.channel_id')"
	format := "json_extract(g.data,'$.format')"
	fields := map[string]string{"id": id, "at": clock, "station": "COALESCE(s.station_id,'')", "origin": insightListeningOrigin("s.station_id", origin), "n": "1"}
	if waits {
		fields["sample"] = "e.wait_ms"
	}
	insightListeningDimension(fields, opt.By, "s.station_id", format, channels)
	if opt.Records {
		fields["listener"] = "CASE WHEN COALESCE(s.account_id,'')='' THEN '' ELSE e.listener_id END"
		fields["record"] = "json_object('id'," + id + ",'kind'," + insightSQLLiteral(kind) + ",'at'," + clock + ",'station_id',COALESCE(s.station_id,''),'segment_id',e.segment_id,'story_id',g.story_id,'format',COALESCE(NULLIF(" + format + ",''),'unknown')"
		if waits {
			fields["record"] += ",'wait_ms',e.wait_ms)"
		} else {
			fields["record"] += ",'position_ms',e.position_ms,'duration_ms',e.duration_ms)"
		}
	}
	from := " FROM " + table + " e JOIN listener_sessions s ON s.listener_id=e.listener_id AND s.session_id=e.session_id JOIN segments g ON g.id=e.segment_id WHERE " + bounds
	if waits {
		from += " AND e.kind='start' AND NOT EXISTS(SELECT 1 FROM listener_plays p WHERE p.listener_id=e.listener_id AND p.session_id=e.session_id AND p.segment_id=e.segment_id AND p.first_audio_ms IS NOT NULL)"
	}
	from += " AND " + insightListeningVisibilitySQL("s.station_id", origin, w, channels) + " AND " + insightListeningCohortSQL(w, channels, "s.station_id", "s.listener_id", "s.account_id", "s.test_traffic")
	return insightSQL{Query: insightSQLSelect(fields) + from, Args: args}
}

// Charges use immutable observations, never current rate cards or reservations.
// Missing, negative, or nonnumeric costs remain unknown and may use a valid estimate.
func insightUsageSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	bounds := insightSQLBounds("u.at", w, &args)
	reported := "json_extract(u.data,'$.provider_reported_usd')"
	estimated := "json_extract(u.data,'$.estimated_usd')"
	valid := func(expr string) string {
		return "typeof(" + expr + ") IN ('integer','real') AND " + expr + ">=0 AND " + expr + "<=" + insightSQLLiteral("1.7976931348623157e+308") + "+0.0"
	}
	cost := "CASE WHEN " + valid(reported) + " THEN " + reported + " WHEN " + valid(estimated) + " THEN " + estimated + " ELSE NULL END"
	fields := map[string]string{"id": "CAST(u.id AS TEXT)", "at": "u.at", "station": "u.station_id", "n": "1"}
	if m.Measure != "count" {
		fields["n"] = "COALESCE(" + cost + ",0)"
		fields["u"] = "(" + cost + ") IS NULL"
	}
	switch opt.By {
	case "station":
		// This category is derived for reporting only; the stored attempt has
		// no station, and unrelated stationless usage remains Unassigned.
		sponsor := "u.station_id='' AND json_extract(u.data,'$.stage')='sponsor_spot'"
		fields["dim"] = "CASE WHEN " + sponsor + " THEN 'scope:sponsor_spots' ELSE u.station_id END"
		fields["label"] = "CASE WHEN " + sponsor + " THEN 'Sponsor spots' ELSE " + insightListeningStationLabel("u.station_id", channels) + " END"
	case "provider", "model", "stage", "outcome":
		fields["dim"] = "COALESCE(NULLIF(json_extract(u.data,'$." + opt.By + "'),''),'unknown')"
		fields["label"] = fields["dim"]
	}
	from := " FROM usage_events u"
	baseFrom := from
	if opt.Records {
		linkWindow := w
		linkWindow.Station = ""
		from += ` LEFT JOIN stories st ON st.id=json_extract(u.data,'$.resource_id') LEFT JOIN segments sg ON sg.id=json_extract(u.data,'$.resource_id') LEFT JOIN workflow_operations op ON op.id=json_extract(u.data,'$.resource_id')`
		story := "CASE WHEN " + insightSQLScope("json_extract(st.data,'$.acquisition_scope')", w) + " AND " + insightSQLVisible("json_extract(st.data,'$.channel_id')", linkWindow, channels) + " THEN COALESCE(st.id,'') ELSE '' END"
		segment := "CASE WHEN " + insightSQLVisible("json_extract(sg.data,'$.channel_id')", linkWindow, channels) + " THEN COALESCE(sg.id,'') ELSE '' END"
		operation := "CASE WHEN " + insightSQLVisible("op.station_id", linkWindow, channels) + " THEN COALESCE(op.id,'') ELSE '' END"
		fields["record"] = "json_object('id',CAST(u.id AS TEXT),'kind','attempt','at',u.at,'station_id',u.station_id,'story_id'," + story + ",'segment_id'," + segment + ",'operation_id'," + operation + ",'provider',COALESCE(json_extract(u.data,'$.provider'),''),'model',COALESCE(json_extract(u.data,'$.model'),''),'stage',COALESCE(json_extract(u.data,'$.stage'),''),'outcome',COALESCE(json_extract(u.data,'$.outcome'),'unknown'),'value'," + cost + ")"
	}
	predicate := " WHERE " + bounds + " AND " + insightSQLVisible("u.station_id", w, channels)
	if !opt.Records && m.Measure != "count" {
		// A materialized scalar charge is evaluated once per attempt. Otherwise
		// SQLite expands the cost expression separately for the sum and unknowns.
		inner := "SELECT u.id,u.at,u.station_id," + cost + " AS cost"
		for _, name := range []string{"dim", "label"} {
			if value, ok := fields[name]; ok {
				inner += "," + value + " AS " + name
				fields[name] = "u." + name
			}
		}
		fields["n"] = "COALESCE(u.cost,0)"
		fields["u"] = "u.cost IS NULL"
		return insightSQL{Query: "WITH costed AS MATERIALIZED (" + inner + baseFrom + predicate + ") " + insightSQLSelect(fields) + " FROM costed u", Args: args}
	}
	if opt.Records && opt.Limit > 0 {
		skinny := map[string]string{"id": "CAST(u.id AS TEXT)", "at": "u.at", "station": "u.station_id"}
		for _, name := range []string{"dim", "label"} {
			if value, ok := fields[name]; ok {
				skinny[name] = value
			}
		}
		page := insightSQLPage(insightSQLSelect(skinny)+",u.id AS row_key"+baseFrom+predicate, args, opt)
		// Resource links and charge observations are loaded only for the selected
		// page, rather than joining three resource catalogs for every window row.
		query := "WITH selected AS MATERIALIZED (" + page.Query + ") " + insightSQLSelect(fields) + " FROM selected p CROSS JOIN usage_events u ON u.id=p.row_key" + strings.TrimPrefix(from, baseFrom)
		return insightSQL{Query: query, Args: page.Args}
	}
	from += predicate
	return insightSQL{Query: insightSQLSelect(fields) + from, Args: args}
}
