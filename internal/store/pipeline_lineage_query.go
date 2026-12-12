package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
)

// SQLite's date functions round fractional seconds. Keeping seconds and the
// padded fractional part separate preserves the exact historical cutoff.
func lineageClockSQL(value string) string {
	zone := "CASE WHEN substr(" + value + ",-1)='Z' THEN 'Z' ELSE substr(" + value + ",-6) END"
	return "(unixepoch(substr(" + value + ",1,19)||" + zone + ")*1000000000+CAST(CASE WHEN substr(" + value + ",20,1)='.' THEN substr(substr(" + value + ",21,length(" + value + ")-20-CASE WHEN substr(" + value + ",-1)='Z' THEN 1 ELSE 6 END)||'000000000',1,9) ELSE '0' END AS INTEGER))"
}

func (s *Store) ensurePipelineLineageIndexes(ctx context.Context) error {
	indexes := []struct{ name, table, columns string }{
		{"lineage_story_reports", "story_reports", "story_id,report_id"},
		{"lineage_source_report", "source_reports", "report_id,source_id"},
		{"lineage_fetch_report", "fetch_reports", "report_id,fetch_id"},
		{"lineage_story_segments", "segments", "story_id,id"},
		{"lineage_segment_shows", "show_segments", "segment_id,show_id"},
		{"lineage_station_shows", "shows", "channel_id,created_at"},
		{"lineage_segment_coverage", "station_segment_coverage", "segment_id,station_id"},
		{"lineage_judgment_story", "story_judgments", "story_id"},
		{"lineage_completion_segment", "listener_completion_facts", "segment_id,listener_id"},
		{"lineage_history_segment", "listener_history", "segment_id,listener_id"},
	}
	for _, index := range indexes {
		if _, err := s.db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS "+index.name+" ON "+index.table+"("+index.columns+")"); err != nil {
			return err
		}
	}
	return nil
}

func lineageJSONIDs(ids []string) string {
	raw, _ := json.Marshal(ids)
	return string(raw)
}

func lineageMapIDs[T any](values map[string]T) []string {
	ids := make([]string, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

type lineageRoot struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Part   int    `json:"part"`
	Source string `json:"source"`
	Status string `json:"status"`
	Total  int    `json:"total"`
}

type lineageSelection struct {
	Roots                       []lineageRoot
	Articles, Stories, Segments []string
	ArticleTotals               map[string]int
	More                        bool
}

func lineageAiredSQL(segment, station string) string {
	stationFilter := func(column string) string {
		where := column + " IN (SELECT value FROM json_each(:stations))"
		if station != "" {
			where += " AND " + column + "=:station"
		}
		return where
	}
	return `(EXISTS(SELECT 1 FROM show_segments ss JOIN shows sh ON sh.id=ss.show_id WHERE ss.segment_id=` + segment + ` AND ` + stationFilter("sh.channel_id") + ` AND ` + lineageClockSQL("sh.created_at") + `<=:until)
OR EXISTS(SELECT 1 FROM station_segment_coverage sc WHERE sc.segment_id=` + segment + ` AND ` + stationFilter("sc.station_id") + ` AND ` + lineageClockSQL("sc.associated_at") + `<=:until)
OR EXISTS(SELECT 1 FROM station_publications sp WHERE sp.segment_id=` + segment + ` AND ` + stationFilter("sp.station_id") + ` AND ` + lineageClockSQL("json_extract(sp.data,'$.published_at')") + `<=:until))`
}

// Roots are SQL pages of complete story bundles (40 reports/segments per
// part), or ungrouped reports. Only their bounded lineage is decoded in Go.
func lineageSelect(ctx context.Context, q querier, f LineageFilter, actor string, sources map[string]domain.Source, stations map[string]domain.Channel, station *domain.Channel) (lineageSelection, error) {
	out := lineageSelection{ArticleTotals: map[string]int{}}
	ignored := []string{}
	for id, judgment := range f.Judgments {
		if judgment.Excluded {
			ignored = append(ignored, id)
		}
	}
	chosenSources := []string{}
	owner := actor
	if station != nil {
		owner = station.OwnerID
		for id, source := range sources {
			if !domain.SourceUsable(source, owner) || station.SourceMode == domain.SourcesOriginalOnly {
				continue
			}
			if station.SourceIDs == nil || slices.Contains(station.SourceIDs, id) {
				chosenSources = append(chosenSources, id)
			}
		}
	}
	args := []any{sql.Named("sources", lineageJSONIDs(lineageMapIDs(sources))), sql.Named("stations", lineageJSONIDs(lineageMapIDs(stations))), sql.Named("chosen", lineageJSONIDs(chosenSources)), sql.Named("ignored", lineageJSONIDs(ignored)), sql.Named("actor", actor), sql.Named("owner", owner), sql.Named("since", f.From.UnixNano()), sql.Named("until", f.To.UnixNano()), sql.Named("station", f.StationID), sql.Named("source", f.SourceID), sql.Named("status", f.Status), sql.Named("offset", max(0, f.Offset)), sql.Named("limit", PipelineLineageLimit+1)}
	between := func(stamp string) string { return lineageClockSQL(stamp) + " BETWEEN :since AND :until" }
	visibleStory := `(coalesce(json_extract(s.data,'$.acquisition_scope'),'')='' OR json_extract(s.data,'$.acquisition_scope')=:actor)
AND (coalesce(json_extract(s.data,'$.channel_id'),'')='' AND coalesce(json_extract(s.data,'$.origin'),'') IN ('','reported') OR json_extract(s.data,'$.channel_id') IN (SELECT value FROM json_each(:stations)))`
	visibleSegment := `(coalesce(json_extract(g.data,'$.channel_id'),'')='' OR json_extract(g.data,'$.channel_id') IN (SELECT value FROM json_each(:stations))) AND ` + lineageClockSQL("json_extract(g.data,'$.created_at')") + `<=:until`
	selectedSegment := visibleSegment + ` AND (:station='' OR json_extract(g.data,'$.channel_id')=:station OR ` + lineageAiredSQL("g.id", f.StationID) + `)`
	stationStory := "1"
	stationArticle := "1"
	if station != nil {
		topic := "1"
		if len(station.TopicIDs) > 0 {
			args = append(args, sql.Named("topics", lineageJSONIDs(station.TopicIDs)))
			topic = `EXISTS(SELECT 1 FROM report_topics rt JOIN topics t ON t.id=rt.topic_id WHERE rt.report_id=sr.report_id AND rt.source_id=sr.source_id AND rt.topic_id IN (SELECT value FROM json_each(:topics)) AND json_extract(t.data,'$.enabled')=1)`
		}
		selectedReport := `EXISTS(SELECT 1 FROM source_reports sr WHERE sr.report_id=a.id AND sr.source_id IN (SELECT value FROM json_each(:chosen)) AND ` + topic + `)`
		if station.SourceIDs == nil && station.SourceMode != domain.SourcesOriginalOnly {
			selectedReport = `(` + selectedReport + ` OR a.acquisition_scope='' AND NOT EXISTS(SELECT 1 FROM source_reports sr WHERE sr.report_id=a.id))`
		}
		stationArticle = selectedReport
		stationStory = `(EXISTS(SELECT 1 FROM segments g WHERE g.story_id=s.id AND (json_extract(g.data,'$.channel_id')=:station OR ` + lineageAiredSQL("g.id", f.StationID) + `)) OR (
coalesce(json_extract(s.data,'$.origin'),'') IN ('','reported') AND (coalesce(json_extract(s.data,'$.acquisition_scope'),'')='' OR json_extract(s.data,'$.acquisition_scope')=:owner)
AND EXISTS(SELECT 1 FROM story_reports r JOIN articles a ON a.id=r.report_id WHERE r.story_id=s.id AND (a.acquisition_scope='' OR a.acquisition_scope=:owner) AND ` + selectedReport + `)))`
	}
	cte := `WITH RECURSIVE report_activity(id) AS (
SELECT id FROM articles WHERE ` + between("json_extract(data,'$.retrieved_at')") + `
UNION SELECT report_id FROM report_versions WHERE ` + between("json_extract(data,'$.retrieved_at')") + `
UNION SELECT fr.report_id FROM fetch_runs f JOIN fetch_reports fr ON fr.fetch_id=f.id WHERE ` + between("coalesce(json_extract(f.data,'$.finished_at'),json_extract(f.data,'$.started_at'))") + `),
story_activity(id) AS (
SELECT id FROM stories WHERE ` + between("json_extract(data,'$.updated_at')") + `
UNION SELECT r.story_id FROM report_activity a JOIN story_reports r ON r.report_id=a.id
UNION SELECT story_id FROM segments WHERE ` + between("json_extract(data,'$.created_at')") + `
UNION SELECT g.story_id FROM shows sh JOIN show_segments ss ON ss.show_id=sh.id JOIN segments g ON g.id=ss.segment_id WHERE sh.channel_id IN (SELECT value FROM json_each(:stations)) AND ` + between("sh.created_at") + `
UNION SELECT g.story_id FROM station_segment_coverage sc JOIN segments g ON g.id=sc.segment_id WHERE sc.station_id IN (SELECT value FROM json_each(:stations)) AND ` + between("sc.associated_at") + `
UNION SELECT sp.story_id FROM station_publications sp WHERE sp.station_id IN (SELECT value FROM json_each(:stations)) AND ` + between("json_extract(sp.data,'$.published_at')") + `),
story_candidates AS (
SELECT s.id,` + lineageClockSQL("json_extract(s.data,'$.updated_at')") + ` at,
CASE WHEN EXISTS(SELECT 1 FROM segments g WHERE g.story_id=s.id AND ` + visibleSegment + ` AND ` + lineageAiredSQL("g.id", f.StationID) + `) THEN 'aired' WHEN s.id IN (SELECT value FROM json_each(:ignored)) THEN 'ignored' ELSE 'waiting' END status,
(SELECT count(*) FROM story_reports r JOIN articles a ON a.id=r.report_id WHERE r.story_id=s.id AND (a.acquisition_scope='' OR a.acquisition_scope=:actor) AND (` + lineageClockSQL("json_extract(a.data,'$.retrieved_at')") + `<=:until OR EXISTS(SELECT 1 FROM report_versions v WHERE v.report_id=a.id AND ` + lineageClockSQL("json_extract(v.data,'$.retrieved_at')") + `<=:until))) reports,
(SELECT count(*) FROM segments g WHERE g.story_id=s.id AND ` + selectedSegment + `) segments
FROM story_activity activity JOIN stories s ON s.id=activity.id WHERE ` + visibleStory + ` AND ` + stationStory + `
AND (:source='' OR EXISTS(SELECT 1 FROM story_reports r JOIN source_reports sr ON sr.report_id=r.report_id WHERE r.story_id=s.id AND sr.source_id=:source))),
article_candidates AS (
SELECT a.id,` + lineageClockSQL("json_extract(a.data,'$.retrieved_at')") + ` at,
coalesce((SELECT sr.source_id FROM source_reports sr WHERE sr.report_id=a.id AND sr.source_id IN (SELECT value FROM json_each(:sources)) ORDER BY sr.source_id LIMIT 1),'') source,
CASE WHEN EXISTS(SELECT 1 FROM pipeline_events e WHERE json_extract(e.data,'$.report_id')=a.id AND e.kind='report_unclassified' AND e.at<=:end_stamp) THEN 'ignored' ELSE 'waiting' END status
FROM report_activity activity JOIN articles a ON a.id=activity.id WHERE (a.acquisition_scope='' OR a.acquisition_scope=:actor) AND NOT EXISTS(SELECT 1 FROM story_reports r WHERE r.report_id=a.id)
AND (:source='' OR EXISTS(SELECT 1 FROM source_reports sr WHERE sr.report_id=a.id AND sr.source_id=:source)) AND ` + stationArticle + `),
article_groups AS (SELECT source,status,count(*) total,max(at) at FROM article_candidates WHERE :source='' AND source<>'' AND (:status='' OR status=:status) GROUP BY source,status HAVING count(*)>40),
roots(kind,id,part,source,status,total,at,parts) AS (
SELECT 'story',id,0,'',status,0,at,max(1,(reports+39)/40,(segments+39)/40) FROM story_candidates WHERE :status='' OR status=:status
UNION ALL SELECT 'article',a.id,0,a.source,a.status,1,a.at,1 FROM article_candidates a WHERE (:status='' OR a.status=:status) AND NOT EXISTS(SELECT 1 FROM article_groups g WHERE g.source=a.source AND g.status=a.status)
UNION ALL SELECT 'group',source||':'||status,0,source,status,total,at,1 FROM article_groups
UNION ALL SELECT kind,id,part+1,source,status,total,at,parts FROM roots WHERE part+1<parts)`
	rootQuery := cte + `
SELECT kind,id,part,source,status,total FROM roots ORDER BY CASE kind WHEN 'story' THEN 0 ELSE 1 END,at DESC,kind,id,part LIMIT :limit OFFSET :offset`
	args = append(args, sql.Named("end_stamp", f.To.UTC().Format(sqlTimeLayout)))
	rows, err := q.QueryContext(ctx, rootQuery, args...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var root lineageRoot
		if err = rows.Scan(&root.Kind, &root.ID, &root.Part, &root.Source, &root.Status, &root.Total); err != nil {
			rows.Close()
			return out, err
		}
		out.Roots = append(out.Roots, root)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(out.Roots) == 0 {
		return out, err
	}
	out.More = len(out.Roots) > PipelineLineageLimit
	out.Roots = out.Roots[:min(len(out.Roots), PipelineLineageLimit)]
	rootJSON, _ := json.Marshal(out.Roots)
	selectedRoots := `SELECT json_extract(value,'$.kind') kind,json_extract(value,'$.id') id,json_extract(value,'$.part') part,json_extract(value,'$.source') source,json_extract(value,'$.status') status FROM json_each(:root_json)`
	rootCTE := "WITH roots AS (" + selectedRoots + "),"
	selectedArgs := append(append([]any{}, args...), sql.Named("root_json", string(rootJSON)))
	// The root page fixes both the item set and the history slice before any
	// article bodies, transcript JSON or report versions are loaded.
	rootStories := map[string]bool{}
	rootReports := map[string]bool{}
	for _, root := range out.Roots {
		if root.Kind == "story" {
			rootStories[root.ID] = true
		} else if root.Kind == "article" {
			rootReports[root.ID] = true
		} else {
			out.ArticleTotals[root.Source+"\x00"+root.Status] = root.Total
		}
	}
	query := rootCTE + `asof_reports AS MATERIALIZED (SELECT r.report_id id,r.story_id,
coalesce((SELECT json_extract(v.data,'$.retrieved_at') FROM report_versions v WHERE v.report_id=a.id AND ` + lineageClockSQL("json_extract(v.data,'$.retrieved_at')") + `<=:until ORDER BY v.version DESC LIMIT 1),json_extract(a.data,'$.retrieved_at')) stamp
FROM story_reports r JOIN articles a ON a.id=r.report_id WHERE r.story_id IN (SELECT id FROM roots WHERE kind='story') AND (a.acquisition_scope='' OR a.acquisition_scope=:actor)),
ranked AS (SELECT id,story_id,row_number() OVER(PARTITION BY story_id ORDER BY ` + lineageClockSQL("stamp") + ` DESC,id) n,count(*) OVER(PARTITION BY story_id) total FROM asof_reports WHERE ` + lineageClockSQL("stamp") + `<=:until)
SELECT DISTINCT ranked.id FROM ranked JOIN roots ON roots.kind='story' AND roots.id=ranked.story_id AND (ranked.n-1)/40=roots.part%max(1,(ranked.total+39)/40)`
	ids, err := lineageIDs(ctx, q, query, selectedArgs...)
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		rootReports[id] = true
	}
	// Collapsed ungrouped lanes require only 41 representatives, regardless of
	// how many retained reports their count describes.
	query = cte + ",selected_roots AS (" + selectedRoots + `),ranked AS (
SELECT a.id,selected.id root,row_number() OVER(PARTITION BY selected.id ORDER BY a.id) n
FROM selected_roots selected JOIN article_candidates a ON a.source=selected.source AND a.status=selected.status WHERE selected.kind='group')
SELECT DISTINCT id FROM ranked WHERE n<=41`
	ids, err = lineageIDs(ctx, q, query, selectedArgs...)
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		rootReports[id] = true
	}
	query = rootCTE + `ranked AS (SELECT g.id,g.story_id,row_number() OVER(PARTITION BY g.story_id ORDER BY ` + lineageClockSQL("json_extract(g.data,'$.created_at')") + ` DESC,g.id) n,count(*) OVER(PARTITION BY g.story_id) total FROM segments g WHERE g.story_id IN (SELECT id FROM roots WHERE kind='story') AND ` + selectedSegment + `) SELECT DISTINCT ranked.id FROM ranked JOIN roots ON roots.kind='story' AND roots.id=ranked.story_id AND (ranked.n-1)/40=roots.part%max(1,(ranked.total+39)/40)`
	out.Segments, err = lineageIDs(ctx, q, query, selectedArgs...)
	if err != nil {
		return out, err
	}
	out.Articles, out.Stories = lineageMapIDs(rootReports), lineageMapIDs(rootStories)
	if f.SourceID == "" && len(out.Stories) > 0 {
		rows, err := q.QueryContext(ctx, `SELECT (SELECT min(sr.source_id) FROM source_reports sr WHERE sr.report_id=a.id AND sr.source_id IN (SELECT value FROM json_each(?))) source,count(*)
FROM story_reports r JOIN articles a ON a.id=r.report_id WHERE r.story_id IN (SELECT value FROM json_each(?)) AND (a.acquisition_scope='' OR a.acquisition_scope=?)
AND (`+lineageClockSQL("json_extract(a.data,'$.retrieved_at')")+`<=? OR EXISTS(SELECT 1 FROM report_versions v WHERE v.report_id=a.id AND `+lineageClockSQL("json_extract(v.data,'$.retrieved_at')")+`<=?)) GROUP BY source`, lineageJSONIDs(lineageMapIDs(sources)), lineageJSONIDs(out.Stories), actor, f.To.UnixNano(), f.To.UnixNano())
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var source sql.NullString
			var count int
			if err = rows.Scan(&source, &count); err != nil {
				rows.Close()
				return out, err
			}
			if source.Valid {
				out.ArticleTotals[source.String+"\x00grouped"] = count
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func lineageIDs(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func lineageInIDs(column string, ids []string) string {
	return fmt.Sprintf("%s IN (SELECT value FROM json_each('%s'))", column, strings.ReplaceAll(lineageJSONIDs(ids), "'", "''"))
}
