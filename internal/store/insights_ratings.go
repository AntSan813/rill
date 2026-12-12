package store

import (
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// Reports retain free-form listener text for administrators. Insights projects
// structured classification and immutable links only, never that private text.
func insightListenerReportsSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	condition := insightSQLBounds("f.created_at", w, &args) + " AND " + insightSQLVisible("f.station_id", w, channels)
	fields := map[string]string{"id": "f.id", "at": "f.created_at", "station": "COALESCE(f.station_id,'')", "n": "1"}
	switch opt.By {
	case "station":
		insightListeningDimension(fields, opt.By, "f.station_id", "''", channels)
	case "kind", "status", "category":
		fields["dim"] = "COALESCE(NULLIF(f." + opt.By + ",''),'unknown')"
		fields["label"] = fields["dim"]
	}
	if opt.Records {
		fields["record"] = "json_object('id',f.id,'kind',f.kind,'at',f.created_at,'report_id',f.id,'station_id',COALESCE(f.station_id,''),'segment_id',COALESCE(f.segment_id,''),'publication_id',COALESCE(f.publication_id,''),'category',COALESCE(f.category,''),'status',f.status)"
	}
	return insightSQLPage(insightSQLSelect(fields)+" FROM listener_reports f WHERE "+condition, args, opt)
}

// Ratings have a stable account-bound listener ID but no pinned traffic fields.
// Their cohort uses the current durable account/test flag, whereas participation
// uses the play's existing receipt-time provenance.
func insightRatingsSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	condition := insightSQLBounds("r.updated_at", w, &args) + " AND r.rating!='none' AND " + insightSQLVisible("r.station_id", w, channels) + " AND " + insightListeningCohortSQL(w, channels, "r.station_id", "r.listener_id", "a.id", "COALESCE(t.test_traffic,0)")
	fields := map[string]string{"id": "printf('rating:%016x',r.rowid)", "at": "r.updated_at", "station": "r.station_id", "n": "1"}
	if m.Measure == "helpful" {
		fields["n"] = "r.rating='up'"
		fields["d"] = "1"
	}
	insightListeningDimension(fields, opt.By, "r.station_id", "json_extract(g.data,'$.format')", channels)
	from := " FROM segment_ratings r LEFT JOIN accounts a ON a.listener_id=r.listener_id LEFT JOIN account_traffic_flags t ON t.account_id=a.id LEFT JOIN segments g ON g.id=r.segment_id"
	switch opt.By {
	case "rating":
		fields["dim"], fields["label"] = "r.rating", "r.rating"
	case "reason", "station_reason", "format_reason":
		from += " JOIN json_each(r.reasons) reason"
		fields["dim"], fields["label"] = "CAST(reason.value AS TEXT)", "CAST(reason.value AS TEXT)"
		if opt.By == "station_reason" {
			fields["dim"] = "json_array(r.station_id,CAST(reason.value AS TEXT))"
			fields["label"] = insightListeningStationLabel("r.station_id", channels) + "||' · '||CAST(reason.value AS TEXT)"
		} else if opt.By == "format_reason" {
			format := "COALESCE(NULLIF(json_extract(g.data,'$.format'),''),'unknown')"
			fields["dim"] = "json_array(" + format + ",CAST(reason.value AS TEXT))"
			fields["label"] = format + "||' · '||CAST(reason.value AS TEXT)"
		}
	}
	if opt.Records {
		fields["listener"] = "r.listener_id"
		fields["record"] = "json_object('id'," + fields["id"] + ",'kind','rating','at',r.updated_at,'station_id',r.station_id,'segment_id',r.segment_id,'publication_id',r.publication_id,'rating',r.rating,'reasons',json(r.reasons),'format',COALESCE(NULLIF(json_extract(g.data,'$.format'),''),'unknown'),'play_id',COALESCE(r.play_id,''),'position_ms',COALESCE(r.position_ms,0))"
	}
	return insightSQLPage(insightSQLSelect(fields)+from+" WHERE "+condition, args, opt)
}

func insightRatingParticipationSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	bounds := insightSQLBounds("p.started_at", w, &args)
	// Only explicit values change the switch. Older overlapping binaries omit
	// the new field on save, and must not silently close an enabled interval.
	clock := insightSQLClock("json_extract(data,'$.updated_at')")
	prefix := "WITH switch_periods AS MATERIALIZED (SELECT " + clock + " AS from_at,LEAD(" + clock + ") OVER (ORDER BY revision) AS to_at,json_extract(data,'$.segment_ratings') AS enabled FROM developer_settings_revisions WHERE result='success' AND json_type(data,'$.segment_ratings') IN ('true','false')), eligible_plays AS MATERIALIZED (SELECT p.rowid AS row_key,p.listener_id,p.publication_id,p.station_id,p.segment_id,p.play_id,p.started_at FROM switch_periods s CROSS JOIN listener_plays p WHERE s.enabled=1 AND p.started_at>=s.from_at AND (s.to_at IS NULL OR p.started_at<s.to_at) AND " + bounds + " AND p.guest=0 AND COALESCE(p.account_id,'')!='' AND COALESCE(p.publication_id,'')!='' AND " + insightPlayPredicate(w, channels) + "), ranked_plays AS (SELECT p.*,ROW_NUMBER() OVER(PARTITION BY p.listener_id,p.publication_id"
	if len(opt.Days) > 0 {
		prefix += "," + insightSQLDayExpr("p.started_at", opt.Days)
	}
	prefix += " ORDER BY p.started_at,p.row_key) AS pair_rank FROM eligible_plays p) "
	fields := map[string]string{"id": "printf('rating-participation:%016x',p.row_key)", "at": "p.started_at", "station": "p.station_id", "n": "CASE WHEN r.rating IN ('up','down') THEN 1 ELSE 0 END", "d": "1"}
	insightListeningDimension(fields, opt.By, "p.station_id", "json_extract(g.data,'$.format')", channels)
	if opt.Records {
		fields["listener"] = "p.listener_id"
		fields["record"] = "json_object('id'," + fields["id"] + ",'kind','rating_participation','at',p.started_at,'station_id',p.station_id,'segment_id',p.segment_id,'publication_id',p.publication_id,'rating',COALESCE(r.rating,'none'),'format',COALESCE(NULLIF(json_extract(g.data,'$.format'),''),'unknown'),'play_id',p.play_id)"
	}
	from := " FROM ranked_plays p LEFT JOIN segment_ratings r ON r.listener_id=p.listener_id AND r.publication_id=p.publication_id LEFT JOIN segments g ON g.id=p.segment_id WHERE p.pair_rank=1"
	return insightSQLPage(prefix+insightSQLSelect(fields)+from, args, opt)
}
