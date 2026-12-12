package store

import (
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

func insightSQLStationLabel(station string, channels map[string]domain.Channel) string {
	if len(channels) == 0 {
		return station
	}
	var b strings.Builder
	b.WriteString("CASE " + station + " ")
	for id, c := range channels {
		b.WriteString("WHEN " + insightSQLLiteral(id) + " THEN " + insightSQLLiteral(c.Name) + " ")
	}
	b.WriteString("ELSE " + station + " END")
	return b.String()
}
func insightSQLDimension(fields map[string]string, by, key, label string) {
	if by != "" {
		fields["dim"] = key
		fields["label"] = "COALESCE(NULLIF(" + label + ",'')," + key + ")"
	}
}
func insightSQLBool(expr string) string {
	return "json(CASE WHEN " + expr + " THEN 'true' ELSE 'false' END)"
}
func insightSQLJSONRecord(fields ...string) string {
	return "json_object(" + strings.Join(fields, ",") + ")"
}

func insightPipelineSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) (insightSQL, error) {
	if w.Station != "" && insightUnattributed(m.Source) {
		return insightSQL{Query: insightSQLSelect(nil) + " WHERE 0"}, nil
	}
	switch m.Source {
	case "reports":
		return insightReportsSQL(m, w, opt), nil
	case "stories":
		return insightStoriesSQL(w, channels, opt), nil
	case "judgments":
		return insightJudgmentsSQL(m, w, channels, opt), nil
	case "operations_created", "operations_closed":
		return insightOperationsSQL(m, w, channels, opt), nil
	case "publications":
		return insightPublicationsSQL(m, w, channels, opt), nil
	case "fetches":
		return insightFetchesSQL(w, opt), nil
	case "captures":
		return insightCapturesSQL(w, opt), nil
	case "feedback":
		return insightFeedbackSQL(w, channels, opt), nil
	case "listener_reports":
		return insightListenerReportsSQL(w, channels, opt), nil
	case "ratings":
		return insightRatingsSQL(m, w, channels, opt), nil
	case "rating_participation":
		return insightRatingParticipationSQL(w, channels, opt), nil
	default:
		return insightSQL{}, insights.ErrQuery
	}
}

func insightReportCanonicalClock(clock string) string {
	return "(" + clock + " GLOB '????-??-??T??:??:??.?????????Z')"
}

// A report can reach one topic through several sources. Scope and association
// deduplication run before either aggregation or keyset selection.
func insightReportSQLDimensions(report string, w insights.Query, opt insightSQLOptions) (joins, condition, dim, label string) {
	dim, label = "''", "''"
	switch opt.By {
	case "source":
		joins = ` JOIN source_reports link ON link.report_id=` + report + ` JOIN sources src ON src.id=link.source_id`
		condition = " AND " + insightSQLScope("json_extract(src.data,'$.owner_id')", w)
		dim, label = "src.id", `COALESCE(NULLIF(json_extract(src.data,'$.name'),''),src.id)`
	case "topic":
		joins = ` JOIN report_topics link ON link.report_id=` + report + ` JOIN topics topic ON topic.id=link.topic_id`
		condition = ` AND NOT EXISTS(SELECT 1 FROM report_topics earlier WHERE earlier.report_id=link.report_id AND earlier.topic_id=link.topic_id AND earlier.source_id<link.source_id)`
		dim, label = "topic.id", `COALESCE(NULLIF(json_extract(topic.data,'$.name'),''),topic.id)`
	}
	return
}

// Every supported catalog, connector and agent import starts versions at one.
// The indexed minimum fallback retains legacy imports whose first version is
// greater than one, including later insertion of their original first version.
func insightReportFirstVersion(alias string) string {
	return "(" + alias + ".version=1 OR " + alias + ".version=(SELECT MIN(first.version) FROM report_versions first WHERE first.report_id=" + alias + ".report_id))"
}

// Both aggregate and record reads share this first-version/authorization path.
// Canonical clocks flow straight from index order; only the legacy clock subset
// materializes. Record branches page before public JSON or story projections.
func insightReportCandidatesSQL(m insights.Metric, w insights.Query, opt insightSQLOptions) insightSQL {
	rawClock := `json_extract(v.data,'$.retrieved_at')`
	canonicalArgs := []any{}
	canonicalCondition := insightSQLBounds(rawClock, w, &canonicalArgs) + ` AND ` + insightReportCanonicalClock(rawClock) + ` AND ` + insightReportFirstVersion("v") + ` AND ` + insightSQLScope("a.acquisition_scope", w)
	joins, condition, dim, label := insightReportSQLDimensions("v.report_id", w, opt)
	canonicalFields := map[string]string{"id": "v.report_id", "version": "v.version", "at": rawClock, "scope": "a.acquisition_scope", "n": "1", "dim": dim, "label": label}
	matchCanonical, matchLegacy := "", ""
	if m.Measure == "matched" && !opt.Records {
		matchCanonical = ` LEFT JOIN story_reports matched ON matched.report_id=v.report_id`
		matchLegacy = ` LEFT JOIN story_reports matched ON matched.report_id=r.report_id`
		canonicalFields["n"] = `(matched.report_id IS NOT NULL)`
		canonicalFields["d"] = "1"
	}
	canonical := insightSQLSelect(canonicalFields) + ` FROM report_versions v INDEXED BY insight_report_retrieved CROSS JOIN articles a INDEXED BY insight_article_scope ON a.id=v.report_id` + joins + matchCanonical + ` WHERE ` + canonicalCondition + condition
	if opt.Group != "" {
		canonical = insightSQLGroup(canonical, opt.Group)
	}
	canonicalPage := insightSQLPage(canonical, canonicalArgs, opt)
	// Filter indexed clock keys before reading first-version and owner rows.
	legacyArgs := []any{w.From.Add(-insights.InsightClockIndexMargin).UTC().Format(time.RFC3339Nano), w.To.Add(insights.InsightClockIndexMargin).UTC().Format(time.RFC3339Nano)}
	legacy := `SELECT v.report_id,v.version,` + rawClock + ` AS clock FROM report_versions v INDEXED BY insight_report_retrieved WHERE ` + rawClock + `>=? AND ` + rawClock + `<? AND NOT ` + insightReportCanonicalClock(rawClock)
	legacyPageArgs := []any{}
	legacyCondition := insightSQLBounds("r.at", w, &legacyPageArgs) + ` AND ` + insightReportFirstVersion("r") + ` AND ` + insightSQLScope("a.acquisition_scope", w)
	joins, condition, dim, label = insightReportSQLDimensions("r.report_id", w, opt)
	legacyFields := map[string]string{"id": "r.report_id", "version": "r.version", "at": "r.at", "scope": "a.acquisition_scope", "n": "1", "dim": dim, "label": label}
	if m.Measure == "matched" && !opt.Records {
		legacyFields["n"] = `(matched.report_id IS NOT NULL)`
		legacyFields["d"] = "1"
	}
	legacySelected := insightSQLSelect(legacyFields) + ` FROM legacy_clocks r CROSS JOIN articles a INDEXED BY insight_article_scope ON a.id=r.report_id` + joins + matchLegacy + ` WHERE ` + legacyCondition + condition
	if opt.Group != "" {
		legacySelected = insightSQLGroup(legacySelected, opt.Group)
	}
	legacyPage := insightSQLPage(legacySelected, legacyPageArgs, opt)
	query := `WITH legacy_reports AS MATERIALIZED (` + legacy + `),
legacy_clocks AS MATERIALIZED (SELECT report_id,version,` + insightSQLClock("clock") + ` AS at FROM legacy_reports)
SELECT * FROM (` + canonicalPage.Query + `) UNION ALL SELECT * FROM (` + legacyPage.Query + `)`
	args := append(legacyArgs, canonicalPage.Args...)
	args = append(args, legacyPage.Args...)
	if opt.Limit > 0 {
		query += ` ORDER BY at,id LIMIT ?`
		args = append(args, opt.Limit+1)
	}
	return insightSQL{Query: query, Args: args}
}

func insightReportsSQL(m insights.Metric, w insights.Query, opt insightSQLOptions) insightSQL {
	candidates := insightReportCandidatesSQL(m, w, opt)
	if !opt.Records {
		return candidates
	}
	matched := `EXISTS(SELECT 1 FROM story_reports sr WHERE sr.report_id=p.id)`
	fields := map[string]string{"id": "p.id", "at": "p.at", "scope": "p.scope", "n": "1", "dim": "p.dim", "label": "p.label"}
	if m.Measure == "matched" {
		fields["n"] = matched
		fields["d"] = "1"
	}
	source := `(SELECT CASE WHEN COUNT(*)=1 THEN MIN(sr.source_id) ELSE '' END FROM source_reports sr JOIN sources source ON source.id=sr.source_id WHERE sr.report_id=p.id AND ` + insightSQLScope("json_extract(source.data,'$.owner_id')", w) + `)`
	fields["record"] = insightSQLJSONRecord("'id'", "p.id", "'kind'", "'report'", "'at'", "p.at", "'report_id'", "p.id", "'story_id'", `COALESCE((SELECT story_id FROM story_reports WHERE report_id=p.id),'')`, "'source_id'", source, "'title'", `COALESCE(json_extract(v.data,'$.title'),'')`, "'publisher'", `COALESCE(json_extract(v.data,'$.publisher'),'')`, "'matched'", insightSQLBool(matched), "'retrieved_at'", "p.at")
	return insightSQL{Query: `WITH selected_reports AS MATERIALIZED (` + candidates.Query + `) ` + insightSQLSelect(fields) + ` FROM selected_reports p CROSS JOIN report_versions v ON v.report_id=p.id AND v.version=p.version`, Args: candidates.Args}
}

func insightStoriesSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	clock := `json_extract(s.data,'$.first_seen')`
	at := insightSQLClock(clock)
	station := `COALESCE(json_extract(s.data,'$.channel_id'),'')`
	scope := `COALESCE(json_extract(s.data,'$.acquisition_scope'),'')`
	condition := insightSQLJSONBounds(clock, w, &args) + " AND " + insightSQLVisible(station, w, channels) + " AND " + insightSQLScope(scope, w)
	fields := map[string]string{"id": "s.id", "at": at, "station": station, "scope": scope, "n": "1"}
	joins := ` FROM stories s`
	if opt.By == "topic" {
		joins += ` JOIN story_topics link ON link.story_id=s.id JOIN topics topic ON topic.id=link.topic_id`
		insightSQLDimension(fields, opt.By, "topic.id", "json_extract(topic.data,'$.name')")
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", "s.id", "'kind'", "'story'", "'at'", at, "'story_id'", "s.id", "'station_id'", station, "'title'", `COALESCE(json_extract(s.data,'$.title'),'')`)
	}
	return insightSQL{Query: insightSQLSelect(fields) + joins + " WHERE " + condition, Args: args}
}

func insightJudgmentsSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	clock := `json_extract(j.data,'$.at')`
	at := insightSQLClock(clock)
	condition := `j.state='succeeded' AND ` + insightSQLJSONBounds(clock, w, &args) + " AND " + insightSQLVisible("j.station_id", w, channels)
	// Latest selection is made before a dimension filter or keyset pagination.
	partition := `j.station_id,j.story_id`
	if len(opt.Days) > 0 {
		partition += "," + insightSQLDayExpr("j.event_at", opt.Days)
	}
	prefix := `WITH candidates AS MATERIALIZED (SELECT j.*,` + at + ` AS event_at FROM story_judgments j WHERE ` + condition + `), selected AS (SELECT j.*,ROW_NUMBER() OVER(PARTITION BY ` + partition + ` ORDER BY j.event_at DESC,j.cache_key DESC) AS rank FROM candidates j) `
	fields := map[string]string{"id": "j.cache_key", "at": "j.event_at", "station": "j.station_id", "n": "1"}
	fit := `COALESCE(json_extract(j.data,'$.fit'),0)`
	weight := `COALESCE(json_extract(j.data,'$.weight'),'')`
	kind := `COALESCE(NULLIF(json_extract(j.data,'$.kind'),''),'unknown')`
	model := `COALESCE(NULLIF(json_extract(j.data,'$.model'),''),'unknown')`
	if m.Measure == "accepted" {
		fields["n"] = "(" + fit + " AND " + weight + "!='skip')"
		fields["d"] = "1"
	}
	switch opt.By {
	case "station":
		insightSQLDimension(fields, opt.By, "j.station_id", insightSQLStationLabel("j.station_id", channels))
	case "kind":
		insightSQLDimension(fields, opt.By, kind, kind)
	case "model":
		insightSQLDimension(fields, opt.By, model, model)
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", "j.cache_key", "'kind'", kind, "'at'", "j.event_at", "'story_id'", "j.story_id", "'station_id'", "j.station_id", "'fit'", insightSQLBool(fit), "'weight'", weight, "'model'", model, "'status'", "'succeeded'")
	}
	return insightSQL{Query: prefix + insightSQLSelect(fields) + ` FROM selected j WHERE j.rank=1`, Args: args}
}

func insightOperationsSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	clock := "o.created_at"
	condition := ""
	if m.Source == "operations_closed" {
		clock = insightSQLClock(`json_extract(o.data,'$.updated_at')`)
		condition = insightSQLJSONBounds(`json_extract(o.data,'$.updated_at')`, w, &args)
	} else {
		condition = insightSQLBounds(clock, w, &args)
	}
	closed := []string{}
	for _, s := range domain.ClosedWorkflowStatuses() {
		closed = append(closed, insightSQLLiteral(s))
	}
	terminal := `o.status IN (` + strings.Join(closed, ",") + `)`
	rejected := `(o.status='rejected' OR (o.status='failed' AND COALESCE(json_extract(o.data,'$.code'),'') IN ('editorial_review_rejected','review_rejected','dialogue_invalid')))`
	failing := `(NOT ` + rejected + ` AND o.status IN ('failed','expired','interrupted'))`
	condition += " AND " + insightSQLVisible("o.station_id", w, channels)
	if m.Source == "operations_created" {
		condition += ` AND o.kind='dialogue'`
	} else {
		condition = `o.kind IN ('dialogue','station_preparation') AND ` + terminal + ` AND ` + condition
	}
	if m.Measure == "failures" {
		condition = failing + " AND " + condition
	}
	if m.Measure == "rejections" {
		condition = rejected + " AND " + condition
	}
	fields := map[string]string{"id": "o.id", "at": clock, "station": "o.station_id", "n": "1"}
	code := `COALESCE(json_extract(o.data,'$.code'),'')`
	outcome := `CASE WHEN ` + rejected + ` THEN 'rejected' WHEN NOT (` + terminal + `) THEN 'pending' ELSE o.status END`
	// Retry generations may reuse a completed dialogue. Materialize published
	// exact compositions once; one row per station/composition prevents both
	// duplicate numerators and a preparation-table scan for every dialogue.
	prefix, joins := "", ` FROM workflow_operations o`
	published, segment := "0", "''"
	if m.Measure == "published" || opt.Records {
		prefix = `WITH published_compositions AS MATERIALIZED (
SELECT prep.station_id,json_extract(prep.data,'$.result.composition_id') AS composition_id,
MIN(json_extract(prep.data,'$.result.segment_id')) AS segment_id FROM workflow_operations prep
WHERE prep.kind='station_preparation' AND COALESCE(json_extract(prep.data,'$.result.composition_id'),'')!='' AND ` + insightSQLVisible("prep.station_id", w, channels) + ` AND
(EXISTS(SELECT 1 FROM station_segment_coverage coverage WHERE coverage.station_id=prep.station_id AND coverage.segment_id=json_extract(prep.data,'$.result.segment_id')) OR
EXISTS(SELECT 1 FROM station_publications publication WHERE publication.station_id=prep.station_id AND publication.segment_id=json_extract(prep.data,'$.result.segment_id')))
GROUP BY prep.station_id,json_extract(prep.data,'$.result.composition_id')) `
		joins += ` LEFT JOIN published_compositions publication ON publication.station_id=o.station_id AND publication.composition_id=o.id`
		published = `publication.composition_id IS NOT NULL`
		segment = `COALESCE(publication.segment_id,'')`
	}
	if m.Measure == "published" {
		fields["n"] = "CASE WHEN " + terminal + " THEN " + published + " ELSE 0 END"
		fields["d"] = terminal
	}
	switch opt.By {
	case "station":
		insightSQLDimension(fields, opt.By, "o.station_id", insightSQLStationLabel("o.station_id", channels))
	case "outcome":
		insightSQLDimension(fields, opt.By, outcome, outcome)
	case "kind":
		insightSQLDimension(fields, opt.By, "o.kind", "o.kind")
	case "code":
		insightSQLDimension(fields, opt.By, "COALESCE(NULLIF("+code+",''),'unknown')", "COALESCE(NULLIF("+code+",''),'unknown')")
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", "o.id", "'kind'", "o.kind", "'at'", clock, "'operation_id'", "o.id", "'station_id'", "o.station_id", "'story_id'", "o.resource_id", "'segment_id'", segment, "'outcome'", outcome, "'status'", "o.status", "'code'", code, "'published'", insightSQLBool(published), "'terminal'", insightSQLBool(terminal))
	}
	return insightSQL{Query: prefix + insightSQLSelect(fields) + joins + ` WHERE ` + condition, Args: args}
}

// A normalized timestamp is integral UTC seconds plus an exact fractional
// remainder; subtract those parts separately to avoid Julian-day rounding.
func insightSQLDurationMS(to, from string) string {
	return `(CAST(strftime('%s',substr(` + to + `,1,19)||'Z') AS INTEGER)-CAST(strftime('%s',substr(` + from + `,1,19)||'Z') AS INTEGER))*1000.0+(CAST(substr(` + to + `,21,9) AS INTEGER)-CAST(substr(` + from + `,21,9) AS INTEGER))/1000000.0`
}
func insightPublicationsSQL(m insights.Metric, w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	coverageBounds := insightSQLBounds("associated_at", w, &args)
	creatorClock := `json_extract(data,'$.published_at')`
	creatorBounds := insightSQLJSONBounds(creatorClock, w, &args)
	prefix := `WITH publications AS (SELECT station_id,publication_id AS id,segment_id,associated_at AS at FROM station_segment_coverage WHERE ` + coverageBounds + ` AND COALESCE(json_extract(data,'$.provenance'),'')!='creator' UNION ALL SELECT station_id,id,segment_id,` + insightSQLClock(creatorClock) + ` AS at FROM station_publications WHERE ` + creatorBounds + `), selected AS (SELECT *,ROW_NUMBER() OVER(PARTITION BY id ORDER BY at DESC,segment_id DESC) AS rank FROM publications WHERE ` + insightSQLVisible("station_id", w, channels) + `), timed AS (SELECT p.*,g.story_id,g.data AS segment_data`
	needsTime := m.Measure == "latency" || m.Measure == "first_play_latency"
	if needsTime {
		prefix = strings.Replace(prefix, "timed AS (", "timed AS MATERIALIZED (", 1)
		prefix += `,(SELECT MIN(` + insightSQLClock(`json_extract(v.data,'$.retrieved_at')`) + `) FROM json_each(g.data,'$.report_ids') reports JOIN report_versions v ON v.report_id=reports.value WHERE json_extract(v.data,'$.retrieved_at') IS NOT NULL) AS retrieved_at`
	}
	prefix += ` FROM selected p JOIN segments g ON g.id=p.segment_id WHERE p.rank=1) `
	fields := map[string]string{"id": "p.id", "at": "p.at", "station": "p.station_id", "n": "1"}
	format := `COALESCE(NULLIF(json_extract(p.segment_data,'$.format'),''),'unknown')`
	// Receipt lookup uses the existing station/resource index. A script or a
	// merely successful speech transport does not prove a saved recording.
	recorded := `EXISTS(SELECT 1 FROM workflow_operations receipt WHERE receipt.station_id=p.station_id AND receipt.resource_id=p.story_id AND receipt.kind='station_preparation' AND json_extract(receipt.data,'$.result.segment_id')=p.segment_id AND json_type(receipt.data,'$.result.audio_key')='text' AND json_extract(receipt.data,'$.result.audio_key')!='')`
	needsRecording := m.Measure == "recorded" || m.Measure == "unheard" || m.Measure == "cost_prepared"
	if needsRecording {
		// Finite preparation persists a composite work-claim receipt after saving
		// its station recording. A plain state/time index bounds this scan; exact
		// show/segment membership supplies station attribution without guessing
		// from an asset-only speech claim or a successful transport attempt.
		outcome := "receipt.data"
		prefix = strings.TrimSuffix(prefix, " ") + `, recording_claims AS MATERIALIZED (SELECT CAST(outcome AS TEXT) AS data,completed_at FROM work_claims WHERE state='completed' AND completed_at>=? AND json_valid(CAST(outcome AS TEXT))), claim_recordings AS MATERIALIZED (SELECT DISTINCT publication.id FROM recording_claims receipt JOIN shows saved_show ON saved_show.id=json_extract(` + outcome + `,'$.show_id') JOIN show_segments membership ON membership.show_id=saved_show.id AND membership.segment_id=json_extract(` + outcome + `,'$.segment_id') JOIN timed publication ON publication.station_id=saved_show.channel_id AND publication.segment_id=membership.segment_id WHERE receipt.completed_at>=(CAST(strftime('%s',substr(publication.at,1,19)||'Z') AS INTEGER)*1000000000+CAST(substr(publication.at,21,9) AS INTEGER)) AND json_type(` + outcome + `,'$.station_asset')='text' AND json_extract(` + outcome + `,'$.station_asset')!='' AND COALESCE(json_type(` + outcome + `,'$.error'),'null')='null' AND COALESCE(json_type(` + outcome + `,'$.recording_error'),'null')='null') `
		args = append(args, w.From.UnixNano())
		recorded = "(" + recorded + " OR EXISTS(SELECT 1 FROM claim_recordings claim WHERE claim.id=p.id))"
		prefix = strings.TrimSuffix(prefix, " ") + `, recordings AS MATERIALIZED (SELECT p.*,` + recorded + ` AS recording_confirmed FROM timed p) `
		recorded = "p.recording_confirmed"
	}
	// Anchor exact publication checks to the existing segment index. MIN's
	// station/time plan scans later station history for every unplayed publication.
	firstPlay := `SELECT MIN(audible.started_at) FROM listener_plays audible INDEXED BY listener_plays_segment WHERE audible.segment_id=p.segment_id AND audible.station_id=p.station_id AND audible.publication_id=p.id AND audible.started_at>=p.at AND (audible.first_audio_ms IS NOT NULL OR audible.audible_ms>0) AND ` + insightPlayPredicateFor(w, channels, "audible")
	completed := `EXISTS(SELECT 1 FROM listener_completion_facts completed WHERE completed.station_id=p.station_id AND completed.segment_id=p.segment_id AND completed.publication_id=p.id AND completed.completed_at>=p.at AND ` + insightListeningCohortSQL(w, channels, "completed.station_id", "completed.listener_id", "completed.account_id", "completed.test_traffic") + `)`
	if m.Measure == "first_play_latency" || m.Measure == "played" || m.Measure == "unheard" {
		from := "timed"
		if needsRecording {
			from = "recordings"
		}
		prefix = strings.TrimSuffix(prefix, " ") + `, audible AS MATERIALIZED (SELECT p.*,(` + firstPlay + `) AS first_play_at FROM ` + from + ` p) `
	}
	if m.Measure == "latency" {
		fields["n"] = "CASE WHEN p.retrieved_at IS NOT NULL THEN 1 ELSE 0 END"
		fields["c"] = fields["n"]
		fields["u"] = "CASE WHEN p.retrieved_at IS NULL THEN 1 ELSE 0 END"
		fields["sample"] = insightSQLDurationMS("p.at", "p.retrieved_at")
	}
	if m.Measure == "first_play_latency" {
		known := "(p.retrieved_at IS NOT NULL AND p.first_play_at IS NOT NULL AND p.first_play_at>=p.retrieved_at)"
		fields["n"], fields["c"] = known, known
		fields["u"] = "NOT " + known
		fields["sample"] = "CASE WHEN " + known + " THEN " + insightSQLDurationMS("p.first_play_at", "p.retrieved_at") + " END"
	}
	switch m.Measure {
	case "recorded":
		fields["n"], fields["u"] = recorded, "NOT "+recorded
	case "played":
		fields["n"], fields["d"] = "p.first_play_at IS NOT NULL", "1"
	case "completed":
		fields["n"], fields["d"] = completed, "1"
	case "unheard":
		legacyAudible := `EXISTS(SELECT 1 FROM listener_segment_time time JOIN listener_sessions session ON session.listener_id=time.listener_id AND session.session_id=time.session_id WHERE time.segment_id=p.segment_id AND session.station_id=p.station_id AND time.listened_ms>0 AND ` + insightListeningCohortSQL(w, channels, "session.station_id", "session.listener_id", "session.account_id", "session.test_traffic") + `)`
		fields["n"] = "(" + recorded + " AND p.first_play_at IS NULL AND NOT " + completed + " AND NOT " + legacyAudible + ")"
		fields["d"], fields["u"] = recorded, "NOT "+recorded
	case "cost_prepared":
		fields["n"], fields["d"], fields["c"] = "0", recorded, "0"
	}
	from := "timed"
	if needsRecording {
		from = "recordings"
	}
	if m.Measure == "first_play_latency" || m.Measure == "played" || m.Measure == "unheard" {
		from = "audible"
	}
	joins := ""
	switch opt.By {
	case "station":
		insightSQLDimension(fields, opt.By, "p.station_id", insightSQLStationLabel("p.station_id", channels))
	case "format":
		insightSQLDimension(fields, opt.By, format, format)
	case "source":
		// Source linkage is intentionally independent of the publication's story
		// current membership: immutable segment report IDs pin the evidence.
		prefix = strings.TrimSuffix(prefix, " ") + `, publication_sources AS MATERIALIZED (SELECT p.id,source.id AS source_id,COALESCE(NULLIF(json_extract(source.data,'$.name'),''),source.id) AS source_name FROM ` + from + ` p JOIN json_each(p.segment_data,'$.report_ids') evidence JOIN articles report ON report.id=evidence.value JOIN source_reports link ON link.report_id=report.id JOIN sources source ON source.id=link.source_id WHERE ` + insightSQLScope("report.acquisition_scope", w) + ` AND ` + insightSQLScope("json_extract(source.data,'$.owner_id')", w) + ` GROUP BY p.id,source.id) `
		joins = ` LEFT JOIN publication_sources source ON source.id=p.id`
		fields["dim"] = "COALESCE(source.source_id,'unknown')"
		fields["label"] = "COALESCE(source.source_name,'Unknown source')"
	}
	if opt.Records {
		record := []string{"'id'", "p.id", "'kind'", "'publication'", "'at'", "p.at", "'publication_id'", "p.id", "'station_id'", "p.station_id", "'story_id'", "p.story_id", "'segment_id'", "p.segment_id", "'format'", format, "'published_at'", "p.at"}
		if needsTime {
			record = append(record, "'retrieved_at'", "p.retrieved_at")
		}
		if m.Measure == "first_play_latency" {
			record = append(record, "'first_play_at'", "p.first_play_at")
		}
		if needsRecording {
			record = append(record, "'recorded'", "CASE WHEN "+recorded+" THEN json('true') ELSE NULL END")
		}
		if opt.By == "source" {
			record = append(record, "'source_id'", "COALESCE(source.source_id,'')")
		}
		fields["record"] = insightSQLJSONRecord(record...)
	}
	return insightSQL{Query: prefix + insightSQLSelect(fields) + ` FROM ` + from + ` p` + joins, Args: args}
}

func insightFetchesSQL(w insights.Query, opt insightSQLOptions) insightSQL {
	args := []any{}
	clock := `json_extract(f.data,'$.started_at')`
	at := insightSQLClock(clock)
	condition := insightSQLJSONBounds(clock, w, &args) + " AND " + insightSQLScope("json_extract(s.data,'$.owner_id')", w) + ` AND COALESCE(json_extract(f.data,'$.finished_at'),'') NOT IN ('','0001-01-01T00:00:00Z')`
	status := `COALESCE(json_extract(f.data,'$.status'),'')`
	fields := map[string]string{"id": "CAST(f.id AS TEXT)", "at": at, "scope": `COALESCE(json_extract(s.data,'$.owner_id'),'')`, "n": "(" + status + "='error')", "d": "1"}
	if opt.By == "source" {
		insightSQLDimension(fields, opt.By, "f.source_id", "json_extract(s.data,'$.name')")
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", "CAST(f.id AS TEXT)", "'kind'", "'fetch'", "'at'", at, "'fetch_id'", "f.id", "'source_id'", "f.source_id", "'status'", status)
	}
	return insightSQL{Query: insightSQLSelect(fields) + ` FROM fetch_runs f LEFT JOIN sources s ON s.id=f.source_id WHERE ` + condition, Args: args}
}
func insightCapturesSQL(w insights.Query, opt insightSQLOptions) insightSQL {
	args := []any{w.From.Unix(), w.To.Unix() + 1}
	// checked_at_unix is the recorded event clock, irrespective of any JSON time.
	at := `strftime('%Y-%m-%dT%H:%M:%S',a.checked_at_unix,'unixepoch')||'.000000000Z'`
	condition := `a.checked_at_unix>=? AND a.checked_at_unix<? AND ` + insightSQLBounds(at, w, &args) + " AND " + insightSQLScope("json_extract(s.data,'$.owner_id')", w)
	id := `'capture:'||a.rowid`
	code := `COALESCE(NULLIF(a.failure_code,''),'unknown')`
	fields := map[string]string{"id": id, "at": at, "scope": `COALESCE(json_extract(s.data,'$.owner_id'),'')`, "n": "(a.status='acquired')", "d": "1"}
	switch opt.By {
	case "source":
		insightSQLDimension(fields, opt.By, "a.source_id", "json_extract(s.data,'$.name')")
	case "code":
		insightSQLDimension(fields, opt.By, code, code)
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", id, "'kind'", "'capture'", "'at'", at, "'source_id'", "a.source_id", "'report_id'", "a.report_id", "'status'", "a.status", "'code'", "a.failure_code")
	}
	return insightSQL{Query: insightSQLSelect(fields) + ` FROM fuller_evidence_attempts a LEFT JOIN sources s ON s.id=a.source_id WHERE ` + condition, Args: args}
}
func insightFeedbackSQL(w insights.Query, channels map[string]domain.Channel, opt insightSQLOptions) insightSQL {
	args := []any{}
	condition := insightSQLBounds("f.created_at", w, &args) + " AND " + insightSQLVisible("f.station_id", w, channels)
	kind := `COALESCE(NULLIF(json_extract(f.data,'$.category'),''),'unknown')`
	fields := map[string]string{"id": "f.id", "at": "f.created_at", "station": "f.station_id", "n": "1"}
	switch opt.By {
	case "station":
		insightSQLDimension(fields, opt.By, "f.station_id", insightSQLStationLabel("f.station_id", channels))
	case "kind":
		insightSQLDimension(fields, opt.By, kind, kind)
	case "status":
		insightSQLDimension(fields, opt.By, "f.status", "f.status")
	}
	if opt.Records {
		fields["record"] = insightSQLJSONRecord("'id'", "f.id", "'kind'", "'feedback'", "'at'", "f.created_at", "'station_id'", "f.station_id", "'story_id'", `COALESCE(json_extract(f.data,'$.story_id'),'')`, "'segment_id'", "f.segment_id", "'publication_id'", `COALESCE(json_extract(f.data,'$.publication_id'),'')`, "'category'", kind, "'status'", "f.status")
	}
	return insightSQL{Query: insightSQLSelect(fields) + ` FROM feedback_reports f WHERE ` + condition, Args: args}
}
