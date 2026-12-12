package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var lineageNow = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

type lineageFixture struct {
	db      *Store
	source  domain.Source
	article domain.Article
	ignored domain.Article
	story   domain.Story
	segment domain.Segment
}

func lineageJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func lineageExec(t *testing.T, db *Store, query string, args ...any) {
	t.Helper()
	if _, e := db.db.ExecContext(context.Background(), query, args...); e != nil {
		t.Fatal(e)
	}
}
func lineageDB(t *testing.T) lineageFixture {
	t.Helper()
	ctx := context.Background()
	db, e := Open(filepath.Join(t.TempDir(), "lineage.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	f := lineageFixture{db: db, source: domain.Source{ID: "ars", Name: "Ars", Version: 1, Kind: "rss", Access: "public", URL: "https://example.test/rss", Enabled: true}}
	lineageExec(t, db, "INSERT INTO sources(id,version,data) VALUES(?,?,?)", f.source.ID, 1, lineageJSON(t, f.source))
	for _, id := range []string{"one", "two"} {
		channel := domain.DefaultChannel()
		channel.ID = id
		channel.Name = "Station " + id
		channel.OwnerID = "system"
		channel.Visibility = "public"
		channel.CreatedAt = lineageNow.Add(-time.Hour)
		lineageExec(t, db, "INSERT INTO channels(id,version,data) VALUES(?,1,?)", id, lineageJSON(t, channel))
	}
	f.article = domain.Article{ID: "article", URL: "https://example.test/report", Publisher: "Ars", Title: "A source report", Excerpt: "  Original feed text.\nSecond line stays.  ", PublishedAt: lineageNow.Add(-2 * time.Hour), RetrievedAt: lineageNow.Add(-time.Hour), FullerEvidence: &domain.FullerEvidence{Status: "acquired", SourceID: "ars", Text: "Fuller captured text\n  exactly as saved.  "}}
	f.ignored = domain.Article{ID: "ignored", URL: "https://example.test/ignored", Publisher: "Ars", Title: "A stored ignored report", Excerpt: "This was received", PublishedAt: lineageNow.Add(-2 * time.Hour), RetrievedAt: lineageNow.Add(-time.Hour)}
	for _, a := range []domain.Article{f.article, f.ignored} {
		lineageExec(t, db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", a.ID, a.AcquisitionScope, a.URL, lineageJSON(t, a))
		lineageExec(t, db, "INSERT INTO report_versions(report_id,version,data) VALUES(?,1,?)", a.ID, lineageJSON(t, a))
		lineageExec(t, db, "INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", f.source.ID, a.ID)
	}
	f.story = domain.Story{ID: "story", Title: "One grouped story", Summary: "The digest from the source", Version: 1, DevelopmentVersion: 1, FirstSeen: lineageNow.Add(-time.Hour), UpdatedAt: lineageNow.Add(-time.Hour), LatestPublishedAt: f.article.PublishedAt, Sources: []domain.Article{f.article}, ChangeKind: "development", ChangeReason: "First report creates this story"}
	lineageExec(t, db, "INSERT INTO stories(id,data) VALUES(?,?)", f.story.ID, lineageJSON(t, f.story))
	lineageExec(t, db, "INSERT INTO story_versions(story_id,version,data) VALUES(?,1,?)", f.story.ID, lineageJSON(t, f.story))
	lineageExec(t, db, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", f.article.ID, f.story.ID)
	f.segment = domain.Segment{ID: "segment", StoryID: f.story.ID, StoryVersion: 1, ChannelID: "one", Title: "One written segment", CreatedAt: lineageNow.Add(-30 * time.Minute), Format: "conversation", CacheKey: "test", Turns: []domain.Turn{{HostID: "mara", Text: "Stored script.", SourceIDs: []string{"article"}}}, Sources: []domain.Article{f.article}}
	for _, id := range []string{"one", "two"} {
		show := domain.Show{ID: "show-" + id, ChannelID: id, CreatedAt: lineageNow.Add(-20 * time.Minute), Items: []domain.ShowItem{{Position: 0, StoryID: f.story.ID, SegmentID: f.segment.ID, Selection: &domain.Selection{Reasons: []string{"Fresh reporting leads the lineup"}}}}}
		if e := db.Publish(ctx, show, []domain.Segment{f.segment}); e != nil {
			t.Fatal(e)
		}
	}
	if e := db.RecordPipelineEvent(ctx, domain.PipelineEvent{At: lineageNow.Add(-time.Hour), ReportID: f.ignored.ID, Kind: "report_unclassified", Message: "Report stored; no due topic rule matched"}); e != nil {
		t.Fatal(e)
	}
	decision := domain.StoryMatchDecision{ArticleID: f.article.ID, StoryID: f.story.ID, Status: "matched", Reason: "Same announcement", At: lineageNow.Add(-time.Hour)}
	if _, e := db.ClaimStoryMatch(ctx, decision); e != nil {
		t.Fatal(e)
	}
	return f
}
func lineageFilter() LineageFilter {
	return LineageFilter{From: lineageNow.Add(-24 * time.Hour), To: lineageNow}
}
func lineageKeys(g LineageGraph) map[string]LineageNode {
	m := map[string]LineageNode{}
	for _, n := range g.Nodes {
		m[lineageKey(n)] = n
	}
	return m
}
func TestPipelineLineageGraphPersistedRelationshipsAndFilters(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	g, e := f.db.PipelineLineage(ctx, lineageFilter(), "admin")
	if e != nil {
		t.Fatal(e)
	}
	keys := lineageKeys(g)
	for _, key := range []string{"source:ars", "article:article", "article:ignored", "story:story", "segment:segment", "station:one", "station:two"} {
		if _, ok := keys[key]; !ok {
			t.Errorf("missing %s: %+v", key, g)
		}
	}
	want := []LineageEdge{{"source:ars", "article:article", "pulled"}, {"article:article", "story:story", "grouped"}, {"story:story", "segment:segment", "written"}, {"segment:segment", "station:one", "aired"}, {"segment:segment", "station:two", "aired"}}
	for _, expected := range want {
		found := false
		for _, actual := range g.Edges {
			found = found || actual == expected
		}
		if !found {
			t.Errorf("missing edge %+v", expected)
		}
	}
	if keys["article:ignored"].Status != "ignored" || keys["article:ignored"].Reason != "Report stored; no due topic rule matched" {
		t.Fatalf("unclassified receipt lost: %+v", keys["article:ignored"])
	}
	filter := lineageFilter()
	filter.StationID = "two"
	station, e := f.db.PipelineLineage(ctx, filter, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := lineageKeys(station)["station:one"]; ok {
		t.Fatal("station filter included another station")
	}
	if _, ok := lineageKeys(station)["segment:segment"]; !ok {
		t.Fatal("station filter lost exact publication")
	}
	filter = lineageFilter()
	filter.SourceID = "ars"
	source, e := f.db.PipelineLineage(ctx, filter, "admin")
	if e != nil || len(source.Nodes) != len(g.Nodes) {
		t.Fatalf("source filter lost lineage %+v %v", source, e)
	}
	for _, status := range []string{"aired", "ignored"} {
		combined := lineageFilter()
		combined.SourceID = "ars"
		combined.Status = status
		view, err := f.db.PipelineLineage(ctx, combined, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if status == "aired" && lineageKeys(view)["segment:segment"].ID == "" {
			t.Fatal("source plus aired lost the published path")
		}
		if status == "ignored" && lineageKeys(view)["article:ignored"].ID == "" {
			t.Fatal("source plus ignored lost the receipt")
		}
	}
	filter = lineageFilter()
	filter.Status = "ignored"
	ignored, e := f.db.PipelineLineage(ctx, filter, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if len(ignored.Nodes) != 2 || lineageKeys(ignored)["article:ignored"].ID == "" {
		t.Fatalf("ignored filter %+v", ignored)
	}
	filter = lineageFilter()
	filter.From = lineageNow.Add(-10 * time.Minute)
	empty, e := f.db.PipelineLineage(ctx, filter, "admin")
	if e != nil || len(empty.Nodes) != 1 {
		t.Fatalf("date filter %+v %v", empty, e)
	}
}
func TestPipelineLineageDetailsStoredTextLengthAndAudienceFacts(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	article, e := f.db.PipelineNode(ctx, "article", f.article.ID, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if article.Article.Evidence.FeedSummary != f.article.Excerpt || article.Article.Evidence.Text != f.article.FullerEvidence.Text || article.Article.Evidence.Used != "fuller_capture" || article.Article.Matching.Reason != "Same announcement" {
		t.Fatalf("article text or matching changed: %+v", article.Article)
	}
	ignored, e := f.db.PipelineNode(ctx, "article", f.ignored.ID, "admin")
	if e != nil || ignored.Status != "ignored" || ignored.Article.Reason == "" {
		t.Fatalf("ignored detail %+v %v", ignored, e)
	}
	story, e := f.db.PipelineNode(ctx, "story", f.story.ID, "admin")
	if e != nil || story.Story.Story.Summary != f.story.Summary || len(story.Story.Versions) != 1 || len(story.Story.Matching) != 1 || len(story.Story.Segments) != 1 {
		t.Fatalf("story detail %+v %v", story, e)
	}
	segment, e := f.db.PipelineNode(ctx, "segment", f.segment.ID, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if segment.Segment.LengthReason != "Not recorded for stories written before October 15" || string(segment.Segment.Length) != "null" || len(segment.Segment.Stations) != 2 || segment.Segment.Listening.Listeners != nil || segment.Segment.Listening.Completions != nil || segment.Segment.Cost.EstimatedUSD != nil || len(segment.Segment.Script.Turns) != 1 {
		t.Fatalf("segment detail %+v", segment.Segment)
	}
	for _, kind := range []string{"source", "station"} {
		id := "ars"
		if kind == "station" {
			id = "one"
		}
		detail, e := f.db.PipelineNode(ctx, kind, id, "admin")
		if e != nil || detail.Label == "" {
			t.Fatalf("%s detail %+v %v", kind, detail, e)
		}
	}
	length := map[string]any{"depth": "standard", "evidence_chars": 3400, "word_ceiling": 450, "words": 123, "cap": "station", "reason": "Standard depth: two sources, 3,400 characters of evidence; capped at 450 words by the station's 3-minute limit."}
	lineageExec(t, f.db, "UPDATE segments SET data=json_set(data,'$.length',json(?)) WHERE id=?", string(lineageJSON(t, length)), f.segment.ID)
	if e := f.db.EnsureListenerSchema(ctx, lineageNow); e != nil {
		t.Fatal(e)
	}
	lineageExec(t, f.db, "INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended) VALUES('one-listener','session','one',?,?,5000,0)", lineageNow.Format(sqlTimeLayout), lineageNow.Format(sqlTimeLayout))
	lineageExec(t, f.db, "INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms) VALUES('one-listener','session',?,5000)", f.segment.ID)
	lineageExec(t, f.db, "INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,test_traffic,data) VALUES('one-listener','completion','one','publication',?,'coverage',?,0,'{}')", f.segment.ID, lineageNow.Format(sqlTimeLayout))
	lineageExec(t, f.db, "INSERT INTO listener_history(listener_id,segment_id,completed_at) VALUES('legacy',?,?)", f.segment.ID, lineageNow.Format(sqlTimeLayout))
	amount := 0.00125
	event := usage.Event{Operation: usage.Operation{Provider: "fixture", Model: "test", ResourceID: f.segment.ID, StationID: "one", Stage: "segment_audio"}, At: lineageNow, EstimatedUSD: &amount}
	lineageExec(t, f.db, "INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", lineageNow.Format(sqlTimeLayout), "one", lineageJSON(t, event))
	event.EstimatedUSD = nil
	lineageExec(t, f.db, "INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", lineageNow.Format(sqlTimeLayout), "one", lineageJSON(t, event))
	// Shared story charges must not be relabeled as exact segment costs.
	event.ResourceID = f.story.ID
	event.At = f.segment.CreatedAt.Add(10 * time.Second)
	event.Stage = "dialogue"
	event.EstimatedUSD = &amount
	lineageExec(t, f.db, "INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", lineageNow.Format(sqlTimeLayout), "one", lineageJSON(t, event))
	segment, e = f.db.PipelineNode(ctx, "segment", f.segment.ID, "admin")
	if e != nil {
		t.Fatal(e)
	}
	v := segment.Segment
	if v.LengthReason != length["reason"] || v.Listening.Listeners == nil || *v.Listening.Listeners != 1 || *v.Listening.Completions != 1 || *v.Listening.ListenedMS != 5000 || v.Listening.LegacyCompletions != 1 || len(v.Models) != 2 || v.Models[0].Scope != "segment" || v.Models[1].Scope != "story" || v.Cost.Attempts != 2 || v.Cost.UnknownCostAttempts != 1 || *v.Cost.EstimatedUSD != amount {
		t.Fatalf("recorded facts %+v", v)
	}
}
func TestPipelineLineageCollapsesAndBoundsWithoutWriting(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	tx, e := f.db.db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 620; i++ {
		id := fmt.Sprintf("dense-%04d", i)
		a := domain.Article{ID: id, URL: "https://example.test/" + id, Title: id, RetrievedAt: lineageNow.Add(-time.Minute)}
		if _, e = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", id, a.URL, lineageJSON(t, a)); e != nil {
			t.Fatal(e)
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", id); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	before, e := f.db.PipelineCounts(ctx)
	if e != nil {
		t.Fatal(e)
	}
	g, e := f.db.PipelineLineage(ctx, lineageFilter(), "admin")
	if e != nil {
		t.Fatal(e)
	}
	var group *LineageNode
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Collapsed && n.Counts["articles"] == 620 {
			group = n
		}
	}
	if group == nil || len(g.Nodes) > PipelineLineageLimit || group.Expand == nil || group.Expand.SourceID != "ars" {
		t.Fatalf("missing collapsed lane %+v", g)
	}
	expanded, e := f.db.PipelineLineage(ctx, *group.Expand, "admin")
	if e != nil {
		t.Fatal(e)
	}
	if len(expanded.Nodes) != PipelineLineageLimit || expanded.NextOffset == nil {
		t.Fatalf("bound %+v", expanded)
	}
	pageFilter := *group.Expand
	pageFilter.Offset = *expanded.NextOffset
	page, e := f.db.PipelineLineage(ctx, pageFilter, "admin")
	if e != nil || len(page.Nodes) == 0 || len(page.Nodes) > PipelineLineageLimit {
		t.Fatalf("expansion page %+v %v", page, e)
	}
	after, e := f.db.PipelineCounts(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatalf("read wrote records %v -> %v", before, after)
	}
	again, e := f.db.PipelineLineage(ctx, lineageFilter(), "admin")
	if e != nil || domain.JSONHash(again) != domain.JSONHash(g) {
		t.Fatal("lineage order is not deterministic")
	}
}
func TestPipelineLineagePrivateAcquisitionAndStationsStayHidden(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	source := f.source
	source.ID = "owned"
	source.OwnerID = "someone-else"
	source.Name = "Private connector"
	lineageExec(t, f.db, "INSERT INTO sources(id,version,data) VALUES(?,1,?)", source.ID, lineageJSON(t, source))
	a := f.ignored
	a.ID = "private-article"
	a.AcquisitionScope = source.OwnerID
	a.URL = "https://example.test/private"
	a.Title = "Private source report"
	lineageExec(t, f.db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", a.ID, a.AcquisitionScope, a.URL, lineageJSON(t, a))
	lineageExec(t, f.db, "INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", source.ID, a.ID)
	channel := domain.DefaultChannel()
	channel.ID = "private"
	channel.Name = "Secret station"
	channel.OwnerID = source.OwnerID
	channel.Visibility = "private"
	lineageExec(t, f.db, "INSERT INTO channels(id,version,data) VALUES(?,1,?)", channel.ID, lineageJSON(t, channel))
	graph, e := f.db.PipelineLineage(ctx, lineageFilter(), "admin")
	if e != nil {
		t.Fatal(e)
	}
	raw := string(lineageJSON(t, graph))
	if strings.Contains(raw, "Private connector") || strings.Contains(raw, "Private source report") || strings.Contains(raw, "Secret station") {
		t.Fatal("foreign private metadata leaked")
	}
	for _, tc := range []struct{ kind, id string }{{"source", source.ID}, {"article", a.ID}, {"station", channel.ID}} {
		if _, e := f.db.PipelineNode(ctx, tc.kind, tc.id, "admin"); e != ErrNotFound {
			t.Fatalf("%s foreign detail: %v", tc.kind, e)
		}
	}
	filter := lineageFilter()
	filter.SourceID = source.ID
	if _, e := f.db.PipelineLineage(ctx, filter, "admin"); e != ErrNotFound {
		t.Fatal("foreign source filter disclosed availability")
	}
	filter = lineageFilter()
	filter.StationID = channel.ID
	if _, e := f.db.PipelineLineage(ctx, filter, "admin"); e != ErrNotFound {
		t.Fatal("foreign station filter disclosed availability")
	}
}

func TestPipelineLineageHistoricalActivityKeepsNewerAncestorMetadata(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	updated := f.story
	updated.UpdatedAt = lineageNow.Add(24 * time.Hour)
	updated.Title = "Later story title"
	lineageExec(t, f.db, "UPDATE stories SET data=? WHERE id=?", lineageJSON(t, updated), updated.ID)
	filter := lineageFilter()
	filter.From = lineageNow.Add(-25 * time.Minute)
	filter.SourceID = "ars"
	filter.Status = "aired"
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	for _, key := range []string{"source:ars", "article:article", "story:story", "segment:segment", "station:one", "station:two"} {
		if keys[key].ID == "" {
			t.Fatalf("historical publication lost %s", key)
		}
	}
}
func TestPipelineLineagePagingRepeatsCompletePaths(t *testing.T) {
	nodes := map[string]LineageNode{}
	edges := []LineageEdge{}
	add := func(kind, id string) {
		node := LineageNode{Kind: kind, ID: id, Label: id, Status: "aired", Counts: map[string]int{}}
		nodes[lineageKey(node)] = node
	}
	add("source", "source")
	add("station", "one")
	add("station", "two")
	for i := 0; i < 350; i++ {
		id := fmt.Sprintf("%04d", i)
		add("article", id)
		add("story", id)
		add("segment", id)
		edges = append(edges, LineageEdge{"source:source", "article:" + id, "pulled"}, LineageEdge{"article:" + id, "story:" + id, "grouped"}, LineageEdge{"story:" + id, "segment:" + id, "written"}, LineageEdge{"segment:" + id, "station:one", "aired"}, LineageEdge{"segment:" + id, "station:two", "aired"})
	}
	seen := map[string]bool{}
	filter := lineageFilter()
	pages := 0
	for {
		values, links, next, _ := lineagePage(nodes, edges, filter)
		pages++
		if len(values) > 500 {
			t.Fatalf("page exceeds bound %d", len(values))
		}
		keys := map[string]bool{}
		for _, n := range values {
			keys[lineageKey(n)] = true
			if n.Kind == "story" {
				seen[n.ID] = true
				for _, required := range []string{"source:source", "article:" + n.ID, "segment:" + n.ID, "station:one", "station:two"} {
					if _, ok := nodes[required]; !ok {
						t.Fatal("fixture dependency absent")
					}
				}
			}
		}
		for _, n := range values {
			if n.Kind != "story" {
				continue
			}
			for _, required := range []string{"source:source", "article:" + n.ID, "segment:" + n.ID, "station:one", "station:two"} {
				if !keys[required] {
					t.Fatalf("page %d severed %s from story %s", pages, required, n.ID)
				}
			}
			if len(links) == 0 {
				t.Fatal("path edges missing")
			}
		}
		if next == nil {
			break
		}
		if *next <= filter.Offset {
			t.Fatal("pagination did not advance")
		}
		filter.Offset = *next
	}
	if pages < 2 || len(seen) != 350 {
		t.Fatalf("paging lost stories: %d pages %d stories", pages, len(seen))
	}
}
func TestPipelineLineageUsesOnlyApplicablePreviewExclusions(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	filter := lineageFilter()
	filter.StationID = "one"
	filter.Status = "ignored"
	// Old receipts alone cannot establish an applicable exclusion.
	judgment := domain.StoryJudgment{Fit: true, Weight: "skip", Reason: "Saved advertising decision", At: lineageNow}
	lineageExec(t, f.db, "INSERT INTO story_judgments(cache_key,station_id,story_id,state,data) VALUES('obsolete','one',?,'succeeded',?)", f.story.ID, lineageJSON(t, judgment))
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if lineageKeys(graph)["story:story"].ID != "" {
		t.Fatal("stale saved judgment excluded current story")
	}
	// The existing preview computes applicability, including the live switch,
	// evidence/brief/provider identity, skip weight and editorial overrides.
	filter.Judgments = map[string]LineageJudgeState{f.story.ID: {Excluded: true, Reason: judgment.Reason}}
	// Remove publication history to leave a genuinely ignored waiting story.
	lineageExec(t, f.db, "DELETE FROM channel_playout")
	lineageExec(t, f.db, "DELETE FROM show_segments")
	lineageExec(t, f.db, "DELETE FROM shows")
	graph, err = f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	if keys["story:story"].Status != "ignored" || keys["story:story"].Reason != judgment.Reason {
		t.Fatal("applicable preview exclusion missing")
	}
	found := false
	for _, edge := range graph.Edges {
		found = found || edge.Kind == "ignored" && edge.To == "story:story"
	}
	if !found {
		t.Fatal("ignored grouping edge missing")
	}
	filter.Judgments = nil
	graph, err = f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil || lineageKeys(graph)["story:story"].ID != "" {
		t.Fatal("missing/disabled preview judgment still excluded story")
	}
}

func TestPipelineLineageDetailsDoNotHoldRowsDuringStationChecks(t *testing.T) {
	for _, kind := range []string{"story", "segment"} {
		t.Run(kind, func(t *testing.T) {
			f := lineageDB(t)
			ctx := context.Background()
			judgment := domain.StoryJudgment{Fit: true, Weight: "segment", Reason: "Saved decision", At: lineageNow}
			lineageExec(t, f.db, "INSERT INTO story_judgments(cache_key,station_id,story_id,state,data) VALUES('saved','one',?,'succeeded',?)", f.story.ID, lineageJSON(t, judgment))
			if err := f.db.EnsureListenerSchema(ctx, lineageNow); err != nil {
				t.Fatal(err)
			}
			lineageExec(t, f.db, "INSERT INTO listener_sessions(listener_id,session_id,station_id,started_at,updated_at,listened_ms,ended) VALUES('one-listener','session','one',?,?,5000,0)", lineageNow.Format(sqlTimeLayout), lineageNow.Format(sqlTimeLayout))
			lineageExec(t, f.db, "INSERT INTO listener_segment_time(listener_id,session_id,segment_id,listened_ms) VALUES('one-listener','session',?,5000)", f.segment.ID)
			// A busy shared pool may leave only one connection for this request. No
			// station authorization query may wait behind this request's own open rows.
			f.db.db.SetMaxOpenConns(1)
			bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			id := f.story.ID
			if kind == "segment" {
				id = f.segment.ID
			}
			if _, err := f.db.PipelineNode(bounded, kind, id, "admin"); err != nil {
				t.Fatalf("nested read exhausted the pool: %v", err)
			}
		})
	}
}

func TestPipelineLineageNewReportKeepsAiredStatusForOlderPublication(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	old := lineageNow.Add(-48 * time.Hour)
	lineageExec(t, f.db, "UPDATE segments SET data=json_set(data,'$.created_at',?)", old.Format(time.RFC3339Nano))
	lineageExec(t, f.db, "UPDATE shows SET created_at=?,data=json_set(data,'$.created_at',?)", old.Format(sqlTimeLayout), old.Format(time.RFC3339Nano))
	lineageExec(t, f.db, "UPDATE stories SET data=json_set(data,'$.updated_at',?)", old.Format(time.RFC3339Nano))
	filter := lineageFilter()
	filter.From = lineageNow.Add(-2 * time.Hour)
	filter.SourceID = "ars"
	filter.Status = "aired"
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	for _, key := range []string{"source:ars", "article:article", "story:story", "segment:segment", "station:one", "station:two"} {
		if keys[key].ID == "" {
			t.Fatalf("new report for an aired story lost %s", key)
		}
	}
}
func TestPipelineLineageHistoricalArticleSnapshotsExcludeFutureReports(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	corrected := f.article
	corrected.Title = "A correction received tomorrow"
	corrected.RetrievedAt = lineageNow.Add(24 * time.Hour)
	lineageExec(t, f.db, "UPDATE articles SET data=? WHERE id=?", lineageJSON(t, corrected), corrected.ID)
	lineageExec(t, f.db, "INSERT INTO report_versions(report_id,version,data) VALUES(?,2,?)", corrected.ID, lineageJSON(t, corrected))
	future := f.article
	future.ID = "future-report"
	future.URL = "https://example.test/future"
	future.Title = "A future report"
	future.RetrievedAt = lineageNow.Add(time.Hour)
	lineageExec(t, f.db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", future.ID, future.URL, lineageJSON(t, future))
	lineageExec(t, f.db, "INSERT INTO report_versions(report_id,version,data) VALUES(?,1,?)", future.ID, lineageJSON(t, future))
	lineageExec(t, f.db, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", future.ID)
	lineageExec(t, f.db, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", future.ID, f.story.ID)
	filter := lineageFilter()
	filter.From = lineageNow.Add(-25 * time.Minute)
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	if keys["article:article"].Label != f.article.Title {
		t.Fatalf("historical article was lost/replaced by future correction: %+v", keys["article:article"])
	}
	if keys["article:future-report"].ID != "" {
		t.Fatal("a future report entered the historical lineage")
	}
}
func TestPipelineLineageGroupExpansionPreservesOutcomeFilter(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	tx, err := f.db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 42; i++ {
		a := f.article
		a.ID = fmt.Sprintf("grouped-%d", i)
		a.URL = "https://example.test/" + a.ID
		if _, err = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", a.ID, a.URL, lineageJSON(t, a)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", a.ID, f.story.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	filter := lineageFilter()
	filter.Status = "aired"
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, node := range graph.Nodes {
		if node.Collapsed && node.Counts["articles"] > 40 {
			found = true
			if node.Expand == nil || node.Expand.Status != "aired" {
				t.Fatalf("expansion discarded the outcome: %+v", node)
			}
		}
	}
	if !found {
		t.Fatal("group fixture did not collapse")
	}
}
func TestPipelineLineagePublicationDetailsDeduplicateQueueAppearances(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	show := domain.Show{ID: "another-show", ChannelID: "one", CreatedAt: lineageNow, Items: []domain.ShowItem{{Position: 0, StoryID: f.story.ID, SegmentID: f.segment.ID}}}
	if err := f.db.Publish(ctx, show, []domain.Segment{f.segment}); err != nil {
		t.Fatal(err)
	}
	detail, err := f.db.PipelineNode(ctx, "segment", f.segment.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	for _, station := range detail.Segment.Stations {
		if len(station.Publications) != 1 || station.Publications[0].ID != domain.AutomaticPublicationID(station.ID, f.segment.ID) {
			t.Fatalf("queue repeats changed publication count/identity: %+v", station)
		}
	}
}
func TestPipelineLineageExceptionalHubsHaveNoRepeatingExpandAction(t *testing.T) {
	nodes := map[string]LineageNode{}
	edges := []LineageEdge{}
	for _, n := range []LineageNode{{ID: "report", Kind: "article"}, {ID: "story", Kind: "story"}, {ID: "segment", Kind: "segment"}, {ID: "station", Kind: "station"}} {
		nodes[lineageKey(n)] = n
	}
	edges = append(edges, LineageEdge{"article:report", "story:story", "grouped"}, LineageEdge{"story:story", "segment:segment", "written"}, LineageEdge{"segment:segment", "station:station", "aired"})
	for i := 0; i < 620; i++ {
		id := fmt.Sprintf("source-%04d", i)
		n := LineageNode{ID: id, Kind: "source"}
		nodes[lineageKey(n)] = n
		edges = append(edges, LineageEdge{lineageKey(n), "article:report", "pulled"})
	}
	values, _, _, _ := lineagePage(nodes, edges, lineageFilter())
	if len(values) > 500 {
		t.Fatal("exceptional hubs exceeded the bound")
	}
	found := false
	for _, n := range values {
		if n.Collapsed {
			found = true
			if n.Expand != nil || n.Reason == "" {
				t.Fatal("aggregate offers a looping expansion")
			}
		}
	}
	if !found {
		t.Fatal("exceptional hubs were not represented")
	}
}

func TestPipelineLineageRecentFetchRetainsUnchangedOldReport(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	old := lineageNow.Add(-72 * time.Hour)
	a := f.article
	a.RetrievedAt = old
	lineageExec(t, f.db, "UPDATE articles SET data=? WHERE id=?", lineageJSON(t, a), a.ID)
	lineageExec(t, f.db, "UPDATE report_versions SET data=? WHERE report_id=?", lineageJSON(t, a), a.ID)
	lineageExec(t, f.db, "UPDATE stories SET data=json_set(data,'$.updated_at',?)", old.Format(time.RFC3339Nano))
	lineageExec(t, f.db, "UPDATE segments SET data=json_set(data,'$.created_at',?)", old.Format(time.RFC3339Nano))
	lineageExec(t, f.db, "UPDATE shows SET created_at=?,data=json_set(data,'$.created_at',?)", old.Format(sqlTimeLayout), old.Format(time.RFC3339Nano))
	filter := lineageFilter()
	filter.SourceID = "ars"
	filter.Status = "aired"
	before, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if lineageKeys(before)["article:article"].ID != "" {
		t.Fatal("old report unexpectedly seeded itself")
	}
	fetch, err := f.db.BeginFetch(ctx, f.source, nil, lineageNow.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	lineageExec(t, f.db, "INSERT INTO fetch_reports(fetch_id,report_id,report_version) VALUES(?,?,1)", fetch.ID, f.article.ID)
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	for _, key := range []string{"source:ars", "article:article", "story:story", "segment:segment", "station:one", "station:two"} {
		if keys[key].ID == "" {
			t.Fatalf("recent unchanged pull lost %s", key)
		}
	}
	if !keys["article:article"].At.Equal(old) {
		t.Fatal("repeat pull rewrote the original report clock")
	}
}
