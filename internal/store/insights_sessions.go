package store

import (
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// Session duration is accepted audible time, not wall-clock start/end distance.
// The started-at index bounds the session cohort; active sessions remain live.
func insightSessionsSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	bounds := insightSQLBounds("s.started_at", w, &args)
	id := "printf('session:%016x',s.rowid)"
	fields := map[string]string{"id": id, "at": "s.started_at", "station": "COALESCE(s.station_id,'')", "n": "1", "sample": "s.listened_ms"}
	insightListeningDimension(fields, opt.By, "s.station_id", "''", channels)
	if opt.By == "length_band" {
		// Few broad bands keep a small audience legible without false precision.
		fields["dim"] = "CASE WHEN s.listened_ms<120000 THEN 'under_2' WHEN s.listened_ms<300000 THEN '2_to_5' WHEN s.listened_ms<900000 THEN '5_to_15' WHEN s.listened_ms<1800000 THEN '15_to_30' ELSE '30_plus' END"
		fields["label"] = "CASE WHEN s.listened_ms<120000 THEN 'Under 2 minutes' WHEN s.listened_ms<300000 THEN '2–5 minutes' WHEN s.listened_ms<900000 THEN '5–15 minutes' WHEN s.listened_ms<1800000 THEN '15–30 minutes' ELSE '30 minutes or more' END"
	}
	if opt.Records {
		fields["listener"] = "CASE WHEN COALESCE(s.account_id,'')='' THEN '' ELSE s.listener_id END"
		fields["record"] = insightSQLJSONRecord("'id'", id, "'kind'", "'session'", "'at'", "s.started_at", "'station_id'", "COALESCE(s.station_id,'')", "'listened_ms'", "s.listened_ms", "'terminal'", insightSQLBool("s.ended"))
	}
	// Standalone session totals have no station provenance. Exclude a whole
	// mixed session when its underlying history includes inaccessible content.
	originWindow := w
	originWindow.Station = ""
	visibleHistory := `NOT EXISTS(SELECT 1 FROM listener_segment_time t JOIN segments g ON g.id=t.segment_id WHERE t.listener_id=s.listener_id AND t.session_id=s.session_id AND NOT (` + insightSQLVisible("json_extract(g.data,'$.channel_id')", originWindow, channels) + `))`
	condition := bounds + " AND s.listened_ms>0 AND " + insightSQLVisible("s.station_id", w, channels) + " AND " + insightListeningCohortSQL(w, channels, "s.station_id", "s.listener_id", "s.account_id", "s.test_traffic") + " AND (COALESCE(s.station_id,'')!='' OR " + visibleHistory + ")"
	return insightSQLPage(insightSQLSelect(fields)+" FROM listener_sessions s WHERE "+condition, args, opt)
}
