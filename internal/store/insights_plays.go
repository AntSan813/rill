package store

import (
	"fmt"
	"strings"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

// Guest provenance takes precedence over unknown account attribution. Other
// cohorts share the same authoritative classification as heartbeat analytics.
func insightPlayCohort(channels map[string]domain.Channel) string {
	return insightPlayCohortFor(channels, "p")
}

func insightPlayCohortFor(channels map[string]domain.Channel, alias string) string {
	return "CASE WHEN " + alias + ".guest THEN 'guests' ELSE " + analytics.CohortSQL(alias+".account_id", alias+".test_traffic", alias+".listener_id", insightListeningOwner(alias+".station_id", channels)) + " END"
}

func insightPlayPredicate(w insights.Query, channels map[string]domain.Channel) string {
	return insightPlayPredicateFor(w, channels, "p")
}

func insightPlayPredicateFor(w insights.Query, channels map[string]domain.Channel, alias string) string {
	result := insightSQLVisible(alias+".station_id", w, channels)
	if w.Cohort != "all" {
		result += " AND (" + insightPlayCohortFor(channels, alias) + ")=" + insightSQLLiteral(w.Cohort)
	}
	return result
}

func insightPlayDimension(fields map[string]string, by string, channels map[string]domain.Channel) {
	insightListeningDimension(fields, by, "p.station_id", "json_extract(g.data,'$.format')", channels)
	switch by {
	case "client", "control", "player_style":
		fields["dim"] = "COALESCE(NULLIF(p." + by + ",''),'unknown')"
		fields["label"] = fields["dim"]
	case "end_reason":
		fields["dim"] = "COALESCE(p.end_reason,'unknown')"
		fields["label"] = fields["dim"]
	case "guest":
		fields["dim"] = "CAST(p.guest AS TEXT)"
		fields["label"] = "CASE WHEN p.guest THEN 'Guest' ELSE 'Signed in' END"
	}
}

func insightPlayTimeline() string {
	bits := make([]string, 0, insights.PlayCoverageBands)
	for band := 0; band < insights.PlayCoverageBands; band++ {
		bits = append(bits, insightSQLBool(fmt.Sprintf("(COALESCE(p.covered_mask,0)&%d)!=0", 1<<band)))
	}
	return "json_array(" + strings.Join(bits, ",") + ")"
}

func insightPlaysSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	clock := "p.started_at"
	if m.Source == "plays_ended" {
		clock = "p.ended_at"
	}
	args := []any{}
	bounds := insightSQLBounds(clock, w, &args)
	fields := map[string]string{"id": "printf('play:%016x',p.rowid)", "at": clock, "station": "p.station_id", "n": "1"}
	insightPlayDimension(fields, opt.By, channels)
	if m.Measure == "completed" {
		fields["n"] = "p.end_reason='completed'"
		fields["d"] = "1"
	}
	if m.Measure == "skipped" {
		fields["n"] = "p.end_reason='skipped'"
		fields["d"] = "1"
	}
	if m.Measure == "lighter_visuals" {
		fields["n"] = "p.lighter_visuals"
		fields["d"] = "1"
	}
	if m.Measure == "wait" {
		fields["sample"] = "p.first_audio_ms"
	}
	// Without a band there is no meaningful scalar coverage total. Records
	// still return the ended occurrences that justify each band's denominator.
	if m.Measure == "coverage" {
		fields["n"] = "0"
		fields["d"] = "1"
		if opt.By == "band" {
			fields["dim"] = "CAST(b.band AS TEXT)"
			fields["label"] = fields["dim"]
			fields["n"] = "(COALESCE(p.covered_mask,0)&(1<<b.band))!=0"
		}
	}
	from := " FROM listener_plays p"
	segmentJoin := " JOIN segments g ON g.id=p.segment_id"
	if opt.By == "format" || opt.Records && opt.Limit <= 0 {
		from += segmentJoin
	}
	if opt.By == "band" {
		from += " CROSS JOIN (WITH RECURSIVE bands(band) AS (VALUES(0) UNION ALL SELECT band+1 FROM bands WHERE band<" + fmt.Sprint(insights.PlayCoverageBands-1) + ") SELECT band FROM bands) b"
	}
	from += " WHERE " + bounds + " AND " + insightPlayPredicate(w, channels)
	if m.Measure == "wait" {
		from += " AND p.first_audio_ms IS NOT NULL"
	}
	if opt.Records {
		fields["listener"] = "CASE WHEN p.guest OR COALESCE(p.account_id,'')!='' THEN p.listener_id ELSE '' END"
		fields["record"] = "json_object('id'," + fields["id"] + ",'kind','play','at'," + clock + ",'play_id',p.play_id,'station_id',p.station_id,'segment_id',p.segment_id,'publication_id',COALESCE(p.publication_id,''),'story_id',g.story_id,'format',COALESCE(NULLIF(json_extract(g.data,'$.format'),''),'unknown'),'guest'," + insightSQLBool("p.guest") + ",'cohort'," + insightPlayCohort(channels) + ",'first_audio_ms',p.first_audio_ms,'ended_at',p.ended_at,'end_reason',COALESCE(p.end_reason,''),'position_ms',COALESCE(p.end_position_ms,0),'duration_ms',COALESCE(p.duration_ms,0),'audible_ms',COALESCE(p.audible_ms,0),'covered_mask',COALESCE(p.covered_mask,0),'timeline'," + insightPlayTimeline() + ",'timezone',p.timezone,'client',p.client,'control',p.control,'player_style',p.player_style,'lighter_visuals'," + insightSQLBool("p.lighter_visuals") + ")"
		if opt.Limit > 0 {
			skinny := map[string]string{}
			for k, v := range fields {
				if k != "record" && k != "listener" {
					skinny[k] = v
				}
			}
			skinny["row_key"] = "p.rowid"
			page := insightSQLPage(insightSQLSelect(skinny)+from, args, opt)
			// Band is needed again for its numerator, but the selected band is exact.
			bandJoin := ""
			if opt.By == "band" {
				bandJoin = " CROSS JOIN (SELECT CAST(" + insightSQLLiteral(opt.Key) + " AS INTEGER) AS band) b"
			}
			return insightSQL{Query: "WITH selected AS MATERIALIZED (" + page.Query + ") " + insightSQLSelect(fields) + " FROM selected k CROSS JOIN listener_plays p ON p.rowid=k.row_key" + segmentJoin + bandJoin, Args: page.Args}
		}
	}
	return insightSQL{Query: insightSQLSelect(fields) + from, Args: args}
}

func insightClientErrorsSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	bounds := insightSQLBounds("e.at", w, &args)
	fields := map[string]string{"id": "printf('client-error:%016x',e.id)", "at": "e.at", "station": "COALESCE(e.station_id,'')", "n": "1"}
	switch opt.By {
	case "kind", "fingerprint", "client", "build":
		fields["dim"] = "COALESCE(NULLIF(e." + opt.By + ",''),'unknown')"
		fields["label"] = fields["dim"]
	}
	if opt.Records {
		fields["record"] = "json_object('id'," + fields["id"] + ",'kind',e.kind,'at',e.at,'fingerprint',e.fingerprint,'name',e.name,'code',e.code,'frame',e.frame,'build',e.build,'route',e.route,'client',e.client,'play_id',e.play_id,'station_id',e.station_id)"
	}
	from := " FROM client_errors e WHERE " + bounds + " AND " + insightSQLVisible("e.station_id", w, channels)
	return insightSQLPage(insightSQLSelect(fields)+from, args, opt)
}
