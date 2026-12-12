package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

const PipelineLineageLimit = 500

type LineageJudgeState struct {
	Excluded bool
	Reason   string
}

type LineageFilter struct {
	Judgments map[string]LineageJudgeState `json:"-"`
	From      time.Time                    `json:"from"`
	To        time.Time                    `json:"to"`
	StationID string                       `json:"station_id,omitempty"`
	SourceID  string                       `json:"source_id,omitempty"`
	Status    string                       `json:"status,omitempty"`
	Offset    int                          `json:"offset,omitempty"`
}
type LineageNode struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Label     string         `json:"label"`
	Status    string         `json:"status"`
	At        time.Time      `json:"at,omitzero"`
	Counts    map[string]int `json:"counts"`
	Reason    string         `json:"reason,omitempty"`
	Collapsed bool           `json:"collapsed,omitempty"`
	Expand    *LineageFilter `json:"expand,omitempty"`
}
type LineageEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}
type LineageGraph struct {
	From           time.Time     `json:"from"`
	To             time.Time     `json:"to"`
	Nodes          []LineageNode `json:"nodes"`
	Edges          []LineageEdge `json:"edges"`
	Limit          int           `json:"limit"`
	TotalNodes     int           `json:"total_nodes"`
	CollapsedCount int           `json:"collapsed_count"`
	NextOffset     *int          `json:"next_offset,omitempty"`
}
type lineageRecord struct {
	node                  LineageNode
	scope, station, story string
}

func lineageKey(n LineageNode) string { return n.Kind + ":" + n.ID }

// PipelineLineage reads compact metadata in one snapshot. Publication edges
// mean immutable station association; they do not assert that anybody listened.
func (s *Store) PipelineLineage(ctx context.Context, f LineageFilter, actor string) (LineageGraph, error) {
	out := LineageGraph{From: f.From, To: f.To, Nodes: []LineageNode{}, Edges: []LineageEdge{}, Limit: PipelineLineageLimit}
	tx, err := s.db.Conn(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Close()
	// The shared DSN uses immediate write transactions, including BeginTx reads.
	if _, err = tx.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		return out, err
	}
	defer tx.ExecContext(context.Background(), "ROLLBACK")
	return pipelineLineage(ctx, tx, f, actor)
}

func pipelineLineage(ctx context.Context, tx querier, f LineageFilter, actor string) (LineageGraph, error) {
	out := LineageGraph{From: f.From, To: f.To, Nodes: []LineageNode{}, Edges: []LineageEdge{}, Limit: PipelineLineageLimit}
	sources, err := many[domain.Source](ctx, tx, "SELECT data FROM sources ORDER BY id")
	if err != nil {
		return out, err
	}
	stations, err := many[domain.Channel](ctx, tx, "SELECT data FROM channels ORDER BY id")
	if err != nil {
		return out, err
	}
	nodes := map[string]LineageNode{}
	records := map[string]lineageRecord{}
	visibleSources := map[string]domain.Source{}
	visibleStations := map[string]domain.Channel{}
	add := func(n LineageNode) {
		if n.Counts == nil {
			n.Counts = map[string]int{}
		}
		nodes[lineageKey(n)] = n
	}
	for _, v := range sources {
		if !domain.SourceVisible(v, actor) {
			continue
		}
		visibleSources[v.ID] = v
		status := "active"
		if !v.Enabled {
			status = "paused"
		}
		add(LineageNode{ID: v.ID, Kind: "source", Label: v.Name, Status: status})
	}
	for _, v := range stations {
		if v.DeletedAt != nil || v.HiddenFrom(actor) {
			continue
		}
		visibleStations[v.ID] = v
		add(LineageNode{ID: v.ID, Kind: "station", Label: v.Name, Status: "waiting", At: v.CreatedAt})
	}
	if f.SourceID != "" {
		if _, ok := visibleSources[f.SourceID]; !ok {
			return out, ErrNotFound
		}
	}
	var selected *domain.Channel
	if f.StationID != "" {
		v, ok := visibleStations[f.StationID]
		if !ok {
			return out, ErrNotFound
		}
		selected = &v
	}
	selection, err := lineageSelect(ctx, tx, f, actor, visibleSources, visibleStations, selected)
	if err != nil {
		return out, err
	}
	queries := []struct {
		kind, query string
	}{
		{kind: "article", query: `WITH article_snapshots AS (
SELECT a.id,a.acquisition_scope,coalesce((SELECT v.data FROM report_versions v WHERE v.report_id=a.id AND ` + lineageClockSQL("json_extract(v.data,'$.retrieved_at')") + `<=` + fmt.Sprint(f.To.UnixNano()) + ` ORDER BY v.version DESC LIMIT 1),a.data) data
FROM articles a WHERE ` + lineageInIDs("a.id", selection.Articles) + `)
SELECT a.id,coalesce(json_extract(a.data,'$.title'),''),a.acquisition_scope,'',coalesce(r.story_id,''),coalesce(json_extract(a.data,'$.retrieved_at'),''),'' FROM article_snapshots a LEFT JOIN story_reports r ON r.report_id=a.id ORDER BY a.id`},
		{kind: "story", query: `SELECT id,coalesce(json_extract(data,'$.title'),''),coalesce(json_extract(data,'$.acquisition_scope'),''),coalesce(json_extract(data,'$.channel_id'),''),'',coalesce(json_extract(data,'$.updated_at'),''),coalesce(json_extract(data,'$.origin'),'') FROM stories WHERE ` + lineageInIDs("id", selection.Stories)},
		{kind: "segment", query: `SELECT id,coalesce(json_extract(data,'$.title'),''),'',coalesce(json_extract(data,'$.channel_id'),''),story_id,coalesce(json_extract(data,'$.created_at'),''),'' FROM segments WHERE ` + lineageInIDs("id", selection.Segments)},
	}
	for _, query := range queries {
		rows, e := tx.QueryContext(ctx, query.query)
		if e != nil {
			return out, e
		}
		for rows.Next() {
			var v lineageRecord
			var at, origin string
			if e = rows.Scan(&v.node.ID, &v.node.Label, &v.scope, &v.station, &v.story, &at, &origin); e != nil {
				rows.Close()
				return out, e
			}
			if !domain.AcquisitionScopeUsable(v.scope, actor) {
				continue
			}
			if v.station != "" {
				if _, ok := visibleStations[v.station]; !ok {
					continue
				}
			}
			if at != "" {
				v.node.At, e = time.Parse(time.RFC3339Nano, at)
				if e != nil {
					rows.Close()
					return out, e
				}
			}
			if (query.kind == "article" || query.kind == "segment") && !v.node.At.IsZero() && v.node.At.After(f.To) {
				continue
			}
			v.node.Kind, v.node.Status = query.kind, "waiting"
			if query.kind == "article" && v.story != "" {
				v.node.Status = "grouped"
			}
			// Mutable creator content remains scoped to its origin station.
			if query.kind == "story" && origin != "" && origin != domain.OriginReported && v.station == "" {
				continue
			}
			// Parsed clocks preserve RFC3339 fractional precision; the first
			// accepted version is the newest one that existed by the range end.
			if _, exists := records[lineageKey(v.node)]; exists {
				continue
			}
			records[lineageKey(v.node)] = v
			add(v.node)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return out, e
		}
	}
	edges := []LineageEdge{}
	edgeTimes := map[LineageEdge]time.Time{}
	addEdge := func(from, to, kind string, at time.Time) {
		if _, ok := nodes[from]; !ok {
			return
		}
		if _, ok := nodes[to]; !ok {
			return
		}
		e := LineageEdge{from, to, kind}
		if previous, exists := edgeTimes[e]; !exists {
			edges = append(edges, e)
			edgeTimes[e] = at
		} else if at.After(previous) {
			edgeTimes[e] = at
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT source_id,report_id FROM source_reports WHERE "+lineageInIDs("report_id", selection.Articles)+" ORDER BY source_id,report_id")
	if err != nil {
		return out, err
	}
	reportSources := map[string][]string{}
	for rows.Next() {
		var source, report string
		if err = rows.Scan(&source, &report); err != nil {
			rows.Close()
			return out, err
		}
		if _, ok := visibleSources[source]; !ok {
			continue
		}
		reportSources[report] = append(reportSources[report], source)
		addEdge("source:"+source, "article:"+report, "pulled", nodes["article:"+report].At)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	// An unchanged report keeps its original receipt clock. Exact fetch/report
	// associations still prove it was pulled again during the selected range.
	rows, err = tx.QueryContext(ctx, `WITH observations AS (
SELECT id,source_id,coalesce(json_extract(data,'$.finished_at'),json_extract(data,'$.started_at')) at FROM fetch_runs)
SELECT f.source_id,r.report_id,f.at FROM fetch_reports r JOIN observations f ON f.id=r.fetch_id
WHERE `+lineageInIDs("r.report_id", selection.Articles)+` AND substr(f.at,1,10)>=? AND substr(f.at,1,10)<=?`, f.From.UTC().AddDate(0, 0, -1).Format(time.DateOnly), f.To.UTC().AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var source, report, stamp string
		if err = rows.Scan(&source, &report, &stamp); err != nil {
			rows.Close()
			return out, err
		}
		at, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			rows.Close()
			return out, e
		}
		if at.After(f.To) {
			continue
		}
		addEdge("source:"+source, "article:"+report, "pulled", at)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	// Only persisted exclusions are called ignored. A matching 'none' receipt
	// means a separate event, not an ignored report.
	rows, err = tx.QueryContext(ctx, `SELECT coalesce(json_extract(data,'$.report_id'),''),json_extract(data,'$.message') FROM pipeline_events WHERE `+lineageInIDs("json_extract(data,'$.report_id')", selection.Articles)+` AND kind='report_unclassified' AND at<=? ORDER BY id`, f.To.UTC().Format(sqlTimeLayout))
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, reason string
		if err = rows.Scan(&id, &reason); err != nil {
			rows.Close()
			return out, err
		}
		key := "article:" + id
		if n, ok := nodes[key]; ok && records[key].story == "" {
			n.Status, n.Reason = "ignored", reason
			nodes[key] = n
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	// Applicability comes from the existing read-only production preview, which
	// validates saved judgment identity and the live switch before excluding.
	for id, judgment := range f.Judgments {
		key := "story:" + id
		if node, ok := nodes[key]; ok {
			node.Reason = judgment.Reason
			if judgment.Excluded {
				node.Status = "ignored"
			}
			nodes[key] = node
		}
	}
	for key, v := range records {
		if v.node.Kind == "article" && v.story != "" {
			kind := "grouped"
			if nodes["story:"+v.story].Status == "ignored" {
				kind = "ignored"
			}
			addEdge(key, "story:"+v.story, kind, v.node.At)
		}
		if v.node.Kind == "segment" {
			story, ok := records["story:"+v.story]
			if !ok || !domain.AcquisitionScopeUsable(story.scope, actor) {
				delete(nodes, key)
				continue
			}
			addEdge("story:"+v.story, key, "written", v.node.At)
		}
	}
	rows, err = tx.QueryContext(ctx, `SELECT ss.segment_id,sh.channel_id,sh.created_at FROM show_segments ss JOIN shows sh ON sh.id=ss.show_id WHERE `+lineageInIDs("ss.segment_id", selection.Segments)+` UNION SELECT segment_id,station_id,associated_at FROM station_segment_coverage WHERE `+lineageInIDs("segment_id", selection.Segments)+` UNION SELECT segment_id,station_id,json_extract(data,'$.published_at') FROM station_publications WHERE `+lineageInIDs("segment_id", selection.Segments))
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var segment, station, stamp string
		if err = rows.Scan(&segment, &station, &stamp); err != nil {
			rows.Close()
			return out, err
		}
		at, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			rows.Close()
			return out, e
		}
		if at.After(f.To) {
			continue
		}
		addEdge("segment:"+segment, "station:"+station, "aired", at)
		if n, ok := nodes["segment:"+segment]; ok {
			if selected == nil || selected.ID == station {
				n.Status = "aired"
			}
			nodes["segment:"+segment] = n
			storyKey := "story:" + records["segment:"+segment].story
			story := nodes[storyKey]
			if selected == nil || selected.ID == station {
				story.Status = "aired"
				nodes[storyKey] = story
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	// Keep exact historical station membership as well as currently selected
	// source/topic evidence. This uses the existing production scoping contract.
	allowedArticles := map[string]bool{}
	allowedStories := map[string]bool{}
	allowedSegments := map[string]bool{}
	if selected != nil {
		for _, id := range selection.Stories {
			allowedStories[id] = true
		}
		for _, id := range selection.Articles {
			allowedArticles[id] = true
		}
		for _, e := range edges {
			if e.Kind == "aired" && e.To == "station:"+selected.ID {
				allowedSegments[strings.TrimPrefix(e.From, "segment:")] = true
				allowedStories[records[e.From].story] = true
			}
		}
		for _, v := range records {
			if v.node.Kind == "segment" && v.station == selected.ID {
				allowedSegments[v.node.ID] = true
				allowedStories[v.story] = true
			}
		}
		for _, v := range records {
			if v.node.Kind == "article" && allowedStories[v.story] {
				allowedArticles[v.node.ID] = true
			}
		}
		// Unclassified reports have no story to scope. Their connector selection is
		// still inspectable; an ignored topic decision must not disappear itself.
		for id, ids := range reportSources {
			if records["article:"+id].story != "" {
				continue
			}
			for _, source := range ids {
				if !domain.SourceUsable(visibleSources[source], selected.OwnerID) || selected.SourceMode == domain.SourcesOriginalOnly {
					continue
				}
				if selected.SourceIDs == nil {
					allowedArticles[id] = true
				}
				for _, chosen := range selected.SourceIDs {
					if source == chosen {
						allowedArticles[id] = true
					}
				}
			}
		}
	}
	sourceLineage := map[string]bool{}
	if f.SourceID != "" {
		sourceLineage["source:"+f.SourceID] = true
		for changed := true; changed; {
			changed = false
			for _, edge := range edges {
				if sourceLineage[edge.From] && nodes[edge.From].Kind != "station" && !sourceLineage[edge.To] {
					sourceLineage[edge.To], changed = true, true
				}
			}
		}
	}
	keep := map[string]bool{}
	within := func(at time.Time) bool { return !at.IsZero() && !at.Before(f.From) && !at.After(f.To) }
	matches := func(key string, n LineageNode) bool {
		if n.Kind == "source" || n.Kind == "station" {
			return false
		}
		if selected != nil && (n.Kind == "article" && !allowedArticles[n.ID] || n.Kind == "story" && !allowedStories[n.ID] || n.Kind == "segment" && !allowedSegments[n.ID] && records[key].station != selected.ID) {
			return false
		}
		if f.SourceID != "" && !sourceLineage[key] {
			return false
		}
		status := n.Status
		if n.Kind == "article" && records[key].story != "" {
			status = nodes["story:"+records[key].story].Status
		}
		if f.Status != "" && status != f.Status {
			return false
		}
		return true
	}
	for key, n := range nodes {
		if matches(key, n) && within(n.At) {
			keep[key] = true
		}
	}
	for _, edge := range edges {
		if edge.Kind == "pulled" && within(edgeTimes[edge]) && matches(edge.To, nodes[edge.To]) {
			keep[edge.From], keep[edge.To] = true, true
		}
	}
	// Seed publication activity even when its input report and script are older.
	for _, e := range edges {
		if e.Kind == "aired" && within(edgeTimes[e]) && (selected == nil || e.To == "station:"+selected.ID) && (f.SourceID == "" || sourceLineage[e.From]) && (f.Status == "" || f.Status == "aired") {
			keep[e.From], keep[e.To] = true, true
		}
	}
	// Filter seeds, then retain their complete connected lineage. Source/station
	// hubs stop traversal so an outlet never pulls in unrelated articles.
	for changed := true; changed; {
		changed = false
		for _, e := range edges {
			from, to := nodes[e.From], nodes[e.To]
			if keep[e.From] && from.Kind != "source" && from.Kind != "station" && !keep[e.To] {
				if selected != nil && (to.Kind == "station" && to.ID != selected.ID || to.Kind == "segment" && !allowedSegments[to.ID]) {
					continue
				}
				keep[e.To] = true
				changed = true
			}
			if keep[e.To] && to.Kind != "source" && to.Kind != "station" && !keep[e.From] {
				keep[e.From] = true
				changed = true
			}
		}
	}
	if f.Status == "" && f.StationID == "" {
		for id := range visibleSources {
			if f.SourceID == "" || f.SourceID == id {
				keep["source:"+id] = true
			}
		}
	}
	if f.SourceID != "" {
		keep["source:"+f.SourceID] = true
	}
	for key := range nodes {
		if !keep[key] {
			delete(nodes, key)
		}
	}
	filtered := []LineageEdge{}
	seenEdges := map[LineageEdge]bool{}
	for _, e := range edges {
		if _, ok := nodes[e.From]; !ok {
			continue
		}
		if _, ok := nodes[e.To]; !ok || seenEdges[e] {
			continue
		}
		seenEdges[e] = true
		filtered = append(filtered, e)
	}
	out.TotalNodes = len(nodes)
	// Large article lanes collapse by connector and recorded state. Narrowing to
	// that connector expands them; pagination guarantees the hard response bound.
	if f.SourceID == "" {
		groups := map[string][]string{}
		for key, n := range nodes {
			if n.Kind != "article" || len(reportSources[n.ID]) == 0 {
				continue
			}
			source := reportSources[n.ID][0]
			group := source + "\x00" + n.Status
			groups[group] = append(groups[group], key)
		}
		for group, keys := range groups {
			total := max(len(keys), selection.ArticleTotals[group])
			if total <= 40 {
				continue
			}
			parts := strings.Split(group, "\x00")
			source, status := parts[0], parts[1]
			id := "group-" + domain.Hash(group)
			query := f
			query.SourceID = source
			if status != "grouped" {
				query.Status = status
			}
			query.Offset = 0
			n := LineageNode{ID: id, Kind: "article", Label: fmt.Sprintf("%d %s articles from %s", total, status, visibleSources[source].Name), Status: status, Counts: map[string]int{"total": total, "articles": total}, Collapsed: true, Expand: &query}
			add(n)
			replace := map[string]bool{}
			for _, key := range keys {
				delete(nodes, key)
				replace[key] = true
			}
			for i, e := range filtered {
				if replace[e.From] {
					filtered[i].From = lineageKey(n)
				}
				if replace[e.To] {
					filtered[i].To = lineageKey(n)
				}
			}
			out.CollapsedCount += total - 1
		}
	}
	var hidden int
	pageFilter := f
	pageFilter.Offset = 0
	out.Nodes, filtered, out.NextOffset, hidden = lineagePage(nodes, filtered, pageFilter)
	if out.NextOffset != nil {
		*out.NextOffset += f.Offset
		for i := range out.Nodes {
			if out.Nodes[i].Expand != nil && strings.HasPrefix(out.Nodes[i].ID, "group-page-") {
				out.Nodes[i].Expand.Offset = *out.NextOffset
			}
		}
	} else if selection.More {
		next := f.Offset + len(selection.Roots)
		out.NextOffset = &next
		query := f
		query.Offset = next
		out.Nodes = append(out.Nodes, LineageNode{ID: fmt.Sprintf("group-page-%d", next), Kind: "article", Label: "More groups", Status: "waiting", Counts: map[string]int{}, Collapsed: true, Expand: &query})
	}
	out.CollapsedCount += hidden
	visible := map[string]int{}
	for i, n := range out.Nodes {
		visible[lineageKey(n)] = i
	}
	seenEdges = map[LineageEdge]bool{}
	for _, e := range filtered {
		from, ok := visible[e.From]
		if !ok {
			continue
		}
		to, ok := visible[e.To]
		if !ok || seenEdges[e] || e.From == e.To {
			continue
		}
		seenEdges[e] = true
		out.Edges = append(out.Edges, e)
		if out.Nodes[from].Counts == nil {
			out.Nodes[from].Counts = map[string]int{}
		}
		if out.Nodes[to].Counts == nil {
			out.Nodes[to].Counts = map[string]int{}
		}
		out.Nodes[from].Counts["outgoing"]++
		out.Nodes[to].Counts["incoming"]++
	}
	sort.Slice(out.Edges, func(i, j int) bool {
		a, b := out.Edges[i], out.Edges[j]
		return a.From+"\x00"+a.To+"\x00"+a.Kind < b.From+"\x00"+b.To+"\x00"+b.Kind
	})
	return out, nil
}
