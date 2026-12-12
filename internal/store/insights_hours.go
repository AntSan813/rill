package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/insights"
)

// SQLite does not ship IANA timezone conversion. Small offset intervals from
// Go's timezone database become a VALUES relation: event selection, latest-play
// attribution, conversion, grouping and pagination all remain portable SQL.
func (r *insightReader) insightTimezoneOffsets(ctx context.Context, w insights.Query, fallback string, source insightSQL) (string, error) {
	rows, err := r.s.db.QueryContext(ctx, "SELECT DISTINCT play_zone FROM ("+source.Query+") WHERE play_zone IS NOT NULL", source.Args...)
	if err != nil {
		return "", err
	}
	zones := map[string]bool{fallback: true}
	for rows.Next() {
		var zone string
		if err = rows.Scan(&zone); err != nil {
			rows.Close()
			return "", err
		}
		zones[zone] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(zones))
	for zone := range zones {
		names = append(names, zone)
	}
	sort.Strings(names)
	values := []string{}
	for _, zone := range names {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return "", err
		}
		for at := w.From.UTC().Truncate(time.Hour); at.Before(w.To); {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			_, offset := at.In(loc).Zone()
			_, end := at.In(loc).ZoneBounds()
			if end.IsZero() || end.After(w.To) {
				end = w.To
			}
			values = append(values, fmt.Sprintf("(%s,%s,%s,%d)", insightSQLLiteral(zone), insightSQLLiteral(at.UTC().Format(sqlTimeLayout)), insightSQLLiteral(end.UTC().Format(sqlTimeLayout)), offset))
			at = end.UTC()
		}
	}
	return "VALUES " + strings.Join(values, ","), nil
}

func (r *insightReader) insightHoursSQL(ctx context.Context, w insights.Query, opt insightSQLOptions) (insightSQL, error) {
	args := []any{w.From.UTC().Truncate(time.Hour).Format(time.RFC3339), w.To.UTC().Truncate(time.Hour).Format(time.RFC3339)}
	// New hourly rows have a fixed whole-hour UTC RFC3339 representation.
	at := "(substr(h.hour,1,19)||'.000000000Z')"
	bounds := insightSQLBounds(at, w, &args)
	id := "printf('hour:%016x',h.rowid)"
	origin := "(CASE WHEN COALESCE(s.station_id,'')='' THEN (SELECT json_extract(gv.data,'$.channel_id') FROM segments gv WHERE gv.id=h.segment_id) ELSE '' END)"
	fields := map[string]string{"id": id, "at": at, "station": "COALESCE(s.station_id,'')", "origin": insightListeningOrigin("s.station_id", origin), "n": "h.listened_ms/60000.0"}
	from := ` FROM listener_activity_hours h INDEXED BY listener_activity_hours_hour CROSS JOIN listener_sessions s ON s.listener_id=h.listener_id AND s.session_id=h.session_id`
	where := ` WHERE h.hour>=? AND h.hour<=? AND h.listened_ms>0 AND ` + bounds + " AND " + insightListeningVisibilitySQL("s.station_id", origin, w, r.channels) + " AND " + insightListeningCohortSQL(w, r.channels, "s.station_id", "s.listener_id", "s.account_id", "s.test_traffic")
	if !opt.Records && opt.By == "" {
		return insightSQL{Query: insightSQLSelect(fields) + from + where, Args: args}, nil
	}
	fallback, err := r.s.insightZone(ctx, w.To)
	if err != nil {
		return insightSQL{}, err
	}
	// The indexed lookup uses immutable first-receipt clocks. A play beginning
	// later in the same hour cannot retroactively provide that hour's timezone.
	zone := "(SELECT p.timezone FROM listener_plays p WHERE p.listener_id=h.listener_id AND p.started_at<=" + at + " ORDER BY p.started_at DESC,p.play_id DESC LIMIT 1)"
	base := "SELECT h.rowid AS row_key," + at + " AS at," + zone + " AS play_zone" + from + where
	// Page skinny authorized hour identities before timezone/detail projection
	// for unfiltered record requests. Dimension-filtered pages need conversion.
	if opt.Records && opt.Limit > 0 && opt.By == "" {
		skinny := map[string]string{"id": id, "at": at, "row_key": "h.rowid"}
		page := insightSQLPage(insightSQLSelect(skinny)+from+where, args, opt)
		base = "SELECT k.row_key,k.at," + zone + " AS play_zone FROM (" + page.Query + ") k JOIN listener_activity_hours h ON h.rowid=k.row_key"
		args = page.Args
	}
	offsets, err := r.insightTimezoneOffsets(ctx, w, fallback, insightSQL{Query: base, Args: args})
	if err != nil {
		return insightSQL{}, err
	}
	effective := "COALESCE(z.play_zone," + insightSQLLiteral(fallback) + ")"
	localHour := "CAST(strftime('%H',h.hour,printf('%+d seconds',o.offset)) AS INTEGER)"
	band := "CASE WHEN " + localHour + "<6 THEN 'night' WHEN " + localHour + "<12 THEN 'morning' WHEN " + localHour + "<18 THEN 'afternoon' ELSE 'evening' END"
	switch opt.By {
	case "local_hour":
		fields["dim"] = "CAST(" + localHour + " AS TEXT)"
		fields["label"] = fields["dim"]
	case "local_band":
		fields["dim"] = band
		fields["label"] = band
	}
	if opt.Records {
		fields["listener"] = "CASE WHEN COALESCE(s.account_id,'')='' THEN '' ELSE h.listener_id END"
		fields["record"] = "json_object('id'," + id + ",'kind','hour','at'," + at + ",'station_id',COALESCE(s.station_id,''),'segment_id',h.segment_id,'story_id',g.story_id,'listened_ms',h.listened_ms,'timezone'," + effective + ",'timezone_inferred'," + insightSQLBool("z.play_zone IS NULL") + ",'local_hour'," + localHour + ")"
	}
	query := "WITH offsets(zone,from_at,to_at,offset) AS (" + offsets + "), zoned AS MATERIALIZED (" + base + ") " + insightSQLSelect(fields) + ` FROM zoned z CROSS JOIN listener_activity_hours h ON h.rowid=z.row_key CROSS JOIN listener_sessions s ON s.listener_id=h.listener_id AND s.session_id=h.session_id CROSS JOIN segments g ON g.id=h.segment_id JOIN offsets o ON o.zone=` + effective + " AND z.at>=o.from_at AND z.at<o.to_at"
	return insightSQL{Query: query, Args: args}, nil
}
