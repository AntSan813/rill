package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/mattn/go-sqlite3"
)

type lineageCountQuery struct {
	querier
	queries []string
	args    [][]any
}

func (q *lineageCountQuery) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return q.querier.QueryContext(ctx, query, args...)
}
func (q *lineageCountQuery) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return q.querier.QueryRowContext(ctx, query, args...)
}

func TestPipelineLineageSQLSelectsSparseFilteredHistory(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	tx, err := f.db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4000; i++ {
		a := domain.Article{ID: fmt.Sprintf("history-%05d", i), URL: fmt.Sprintf("https://example.test/history/%d", i), Title: "Old unrelated report", RetrievedAt: lineageNow.Add(-60 * 24 * time.Hour)}
		if i == 3999 {
			a.RetrievedAt = lineageNow.Add(-time.Minute)
			a.Title = "Sparse matching report"
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", a.ID, a.URL, lineageJSON(t, a)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data) VALUES(?,1,?)", a.ID, lineageJSON(t, a)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	filter := lineageFilter()
	filter.From, filter.SourceID, filter.StationID, filter.Status = lineageNow.Add(-2*time.Minute), "ars", "one", "waiting"
	counted := &lineageCountQuery{querier: f.db.db}
	graph, err := pipelineLineage(ctx, counted, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Nodes) != 2 || lineageKeys(graph)["article:history-03999"].ID == "" {
		t.Fatalf("sparse SQL filter returned unrelated history: %+v", graph.Nodes)
	}
	if len(counted.queries) > 14 {
		t.Fatalf("lineage made %d queries for one filtered item", len(counted.queries))
	}
	var rootQuery int = -1
	for i, query := range counted.queries {
		if strings.HasPrefix(query, "WITH RECURSIVE report_activity") {
			rootQuery = i
			break
		}
	}
	if rootQuery < 0 || !strings.Contains(counted.queries[rootQuery], "LIMIT :limit OFFSET :offset") {
		t.Fatal("root query is not bounded before lineage reads")
	}
	rows, err := f.db.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+counted.queries[rootQuery], counted.args[rootQuery]...)
	if err != nil {
		t.Fatal(err)
	}
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	t.Logf("4000 retained articles, one matching report: %d queries; SQL date/filter/limit page:\n%s", len(counted.queries), plan)
}

func TestPipelineLineageReadAllowsConcurrentUsageWrite(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	// A view pauses the real public read after BEGIN and after it establishes
	// its snapshot, without adding a production-only test hook.
	lineageExec(t, f.db, "ALTER TABLE sources RENAME TO lineage_source_data")
	lineageExec(t, f.db, "CREATE VIEW sources AS SELECT id,version,data FROM lineage_source_data WHERE lineage_read_gate()")
	writer, err := f.db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, err := f.db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	if err = reader.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("lineage_read_gate", func() bool { once.Do(func() { close(entered); <-release }); return true }, false)
	}); err != nil {
		t.Fatal(err)
	}
	reader.Close()
	done := make(chan error, 1)
	go func() { _, err := f.db.PipelineLineage(ctx, lineageFilter(), "admin"); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("lineage did not start its snapshot read")
	}
	writeCtx, cancel := context.WithTimeout(ctx, time.Second)
	_, writeErr := writer.ExecContext(writeCtx, "INSERT INTO usage_events(at,station_id,data) VALUES(?,'','{}')", lineageNow.Format(sqlTimeLayout))
	cancel()
	close(release)
	readErr := <-done
	if writeErr != nil {
		t.Fatalf("lineage snapshot blocked concurrent usage write: %v", writeErr)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
}

func TestPipelineLineageStoryEventsHidePrivatePublicationMetadata(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	private := domain.DefaultChannel()
	private.ID, private.Name, private.OwnerID, private.Visibility = "foreign-private", "Secret station", "someone-else", "private"
	lineageExec(t, f.db, "INSERT INTO channels(id,version,data) VALUES(?,1,?)", private.ID, lineageJSON(t, private))
	segment := f.segment
	segment.ID, segment.CacheKey, segment.ChannelID, segment.Title = "private-segment", "private-cache", private.ID, "Private script metadata"
	show := domain.Show{ID: "private-show", ChannelID: private.ID, CreatedAt: lineageNow, Items: []domain.ShowItem{{Position: 0, StoryID: f.story.ID, SegmentID: segment.ID}, {Position: 1, StoryID: f.story.ID, SegmentID: f.segment.ID}}}
	if err := f.db.Publish(ctx, show, []domain.Segment{segment, f.segment}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.RecordPipelineEvent(ctx, domain.PipelineEvent{At: lineageNow, Kind: "edition_published", StoryID: f.story.ID, ShowID: show.ID, Message: "Private queue metadata"}); err != nil {
		t.Fatal(err)
	}
	detail, err := f.db.PipelineNode(ctx, "story", f.story.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	raw := string(lineageJSON(t, detail))
	for _, secret := range []string{segment.ID, show.ID, segment.Title, "Private queue metadata"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("shared story leaked %q: %s", secret, raw)
		}
	}
	owner, err := f.db.PipelineNode(ctx, "story", f.story.ID, private.OwnerID)
	if err != nil || !strings.Contains(string(lineageJSON(t, owner)), show.ID) {
		t.Fatalf("owner lost private history: %v", err)
	}
	events, err := f.db.Events(ctx, f.story.ID, "", 80)
	if err != nil {
		t.Fatal(err)
	}
	visible, err := f.db.VisiblePipelineEvents(ctx, events, "admin")
	if err != nil || string(lineageJSON(t, visible)) != string(lineageJSON(t, detail.Events)) {
		t.Fatalf("legacy endpoint filter differs from detail filter: %v", err)
	}
}

func TestPipelineLineageBatchesSegmentAccess(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	segments := make([]domain.Segment, 80)
	show := domain.Show{ID: "many-publications", ChannelID: "one", CreatedAt: lineageNow}
	ids := make([]string, 0, len(segments))
	for i := range segments {
		segments[i] = f.segment
		segments[i].ID = fmt.Sprintf("many-%03d", i)
		segments[i].CacheKey = segments[i].ID
		ids = append(ids, segments[i].ID)
		show.Items = append(show.Items, domain.ShowItem{Position: i, StoryID: f.story.ID, SegmentID: segments[i].ID})
	}
	if err := f.db.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	stations, err := f.db.lineageVisibleStations(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	counted := &lineageCountQuery{querier: f.db.db}
	allowed, err := lineageAccessibleSegments(ctx, counted, ids, "admin", stations)
	if err != nil || len(allowed) != len(ids) {
		t.Fatalf("lost accessible segments: %d/%d %v", len(allowed), len(ids), err)
	}
	if len(counted.queries) > 3 {
		t.Fatalf("segment access made %d queries for %d segments", len(counted.queries), len(ids))
	}
	t.Logf("%d segments authorized in %d queries", len(ids), len(counted.queries))
}

func TestPipelineLineageStationHistorySliceKeepsSelectedPublication(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	segments := []domain.Segment{}
	show := domain.Show{ID: "other-station-history", ChannelID: "two", CreatedAt: lineageNow}
	for i := 0; i < 45; i++ {
		segment := f.segment
		segment.ID = fmt.Sprintf("before-selected-%03d", i)
		segment.CacheKey = segment.ID
		segment.ChannelID = "two"
		segment.CreatedAt = lineageNow.Add(-time.Minute)
		segments = append(segments, segment)
		show.Items = append(show.Items, domain.ShowItem{Position: i, StoryID: f.story.ID, SegmentID: segment.ID})
	}
	if err := f.db.Publish(ctx, show, segments); err != nil {
		t.Fatal(err)
	}
	filter := lineageFilter()
	filter.StationID = "one"
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil || lineageKeys(graph)["segment:"+f.segment.ID].ID == "" {
		t.Fatalf("other station filled selected station history slice: %v", err)
	}
}

func TestPipelineLineageBroadStoryRetainsMultipleSourceChunks(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	source := f.source
	source.ID, source.Name = "second", "Second source"
	lineageExec(t, f.db, "INSERT INTO sources(id,version,data) VALUES(?,1,?)", source.ID, lineageJSON(t, source))
	for i := 0; i < 60; i++ {
		a := f.article
		a.ID = fmt.Sprintf("many-report-%02d", i)
		a.URL = "https://example.test/" + a.ID
		sourceID := f.source.ID
		if i >= 30 {
			sourceID = source.ID
		}
		lineageExec(t, f.db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", a.ID, a.URL, lineageJSON(t, a))
		lineageExec(t, f.db, "INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", sourceID, a.ID)
		lineageExec(t, f.db, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", a.ID, f.story.ID)
	}
	graph, err := f.db.PipelineLineage(ctx, lineageFilter(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	keys := lineageKeys(graph)
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("article:many-report-%02d", i)
		if keys[id].ID == "" {
			t.Fatalf("broad story silently dropped history chunk %s", id)
		}
	}
}

func TestPipelineLineageCollapsedLaneIncludesRefetchedOldReports(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	fetch, err := f.db.BeginFetch(ctx, f.source, nil, lineageNow.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 45; i++ {
		a := f.article
		a.ID, a.URL, a.RetrievedAt = fmt.Sprintf("refetched-%02d", i), fmt.Sprintf("https://example.test/refetched/%d", i), lineageNow.Add(-72*time.Hour)
		lineageExec(t, f.db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", a.ID, a.URL, lineageJSON(t, a))
		lineageExec(t, f.db, "INSERT INTO report_versions(report_id,version,data) VALUES(?,1,?)", a.ID, lineageJSON(t, a))
		lineageExec(t, f.db, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", a.ID)
		lineageExec(t, f.db, "INSERT INTO fetch_reports(fetch_id,report_id,report_version) VALUES(?,?,1)", fetch.ID, a.ID)
	}
	filter := lineageFilter()
	filter.From = lineageNow.Add(-2 * time.Minute)
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range graph.Nodes {
		if node.Collapsed && node.Counts["articles"] == 45 {
			return
		}
	}
	t.Fatalf("recent refetch activity lost old report lane: %+v", graph.Nodes)
}

func TestPipelineLineageShowEventsRespectExactFollowUpBaseline(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	baseline := domain.CoverageKey{StationID: "one", StoryID: f.story.ID, Development: 1}
	other := baseline
	other.Development = 2
	variant := domain.FrameVariant{ID: "follow", TargetID: "target", PreparationID: "prep", SegmentID: f.segment.ID, Explanation: domain.FrameExplanation{Kind: domain.ExplanationFollowUp, Baselines: []domain.FrameBaseline{{Coverage: baseline}, {Coverage: other}}}}
	lineageExec(t, f.db, "INSERT INTO frame_targets(id,station_id,frame_id,sequence,data) VALUES('target','one',?,3,'{}')", f.story.ID)
	lineageExec(t, f.db, "INSERT INTO frame_variants(id,target_id,preparation_id,segment_id,data) VALUES('follow','target','prep',?,?)", f.segment.ID, lineageJSON(t, variant))
	events := []domain.PipelineEvent{{Kind: "edition_published", StoryID: f.story.ID, ShowID: "show-one"}, {Kind: "edition_published", StoryID: f.story.ID, ShowID: "show-two"}}
	visible, err := f.db.VisiblePipelineEvents(ctx, events, "admin")
	if err != nil || len(visible) != 0 {
		t.Fatalf("unheard follow-up show exposed metadata: %+v %v", visible, err)
	}
	if _, _, err = sourceSegmentAccess(ctx, f.db.db, f.segment.ID, "", "admin", true); err != ErrNotFound {
		t.Fatalf("legacy access baseline expectation: %v", err)
	}
	lineageExec(t, f.db, "INSERT INTO listener_completion_facts(listener_id,completion_id,station_id,publication_id,segment_id,coverage_id,completed_at,test_traffic,data) VALUES('admin','baseline','one','baseline-publication',?,?,?,1,'{}')", f.segment.ID, baseline.ID(), lineageNow.Format(sqlTimeLayout))
	visible, err = f.db.VisiblePipelineEvents(ctx, events, "admin")
	if err != nil || len(visible) != 1 || visible[0].ShowID != "show-one" {
		t.Fatalf("one exact baseline did not authorize only its station: %+v %v", visible, err)
	}
	if _, _, err = sourceSegmentAccess(ctx, f.db.db, f.segment.ID, "", "admin", true); err != nil {
		t.Fatalf("batch access diverged from legacy any-baseline rule: %v", err)
	}
}

func TestPipelineLineageDetailHistoryLookupsUseSegmentIndexes(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	if err := f.db.EnsureListenerSchema(ctx, lineageNow); err != nil {
		t.Fatal(err)
	}
	queries := []struct{ query, index string }{
		{`SELECT t.listener_id,coalesce(se.station_id,''),t.listened_ms FROM listener_segment_time t JOIN listener_sessions se ON se.listener_id=t.listener_id AND se.session_id=t.session_id WHERE t.segment_id=? AND t.listened_ms>0`, "lineage_time_segment"},
		{`SELECT listener_id,station_id FROM listener_completion_facts WHERE segment_id=?`, "lineage_completion_segment"},
		{`SELECT count(*) FROM listener_history h WHERE h.segment_id=? AND NOT EXISTS(SELECT 1 FROM listener_completion_facts f WHERE f.segment_id=h.segment_id AND f.listener_id=h.listener_id)`, "lineage_history_segment"},
	}
	for _, check := range queries {
		args := []any{f.segment.ID}
		if strings.Contains(check.query, "IN (?,?)") {
			args = append(args, f.story.ID)
		}
		rows, err := f.db.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+check.query, args...)
		if err != nil {
			t.Fatal(err)
		}
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan += detail + "\n"
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if !strings.Contains(plan, check.index) {
			t.Fatalf("detail lookup did not use %s:\n%s", check.index, plan)
		}
	}
}

func TestPipelineLineageSQLPagesRetainWholeHistory(t *testing.T) {
	for _, kind := range []string{"article", "segment"} {
		t.Run(kind, func(t *testing.T) {
			f := lineageDB(t)
			ctx := context.Background()
			tx, err := f.db.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 620; i++ {
				id := fmt.Sprintf("paged-%03d", i)
				at := lineageNow.Add(time.Duration(i-620) * time.Second)
				if kind == "article" {
					a := f.article
					a.ID, a.URL, a.RetrievedAt = id, "https://example.test/"+id, at
					if _, err = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", id, a.URL, lineageJSON(t, a)); err != nil {
						t.Fatal(err)
					}
					if _, err = tx.ExecContext(ctx, "INSERT INTO source_reports(source_id,report_id) VALUES('ars',?)", id); err != nil {
						t.Fatal(err)
					}
					if _, err = tx.ExecContext(ctx, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", id, f.story.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					segment := f.segment
					segment.ID, segment.CacheKey, segment.CreatedAt = id, id, at
					if _, err = tx.ExecContext(ctx, "INSERT INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,?,1,?,?)", id, f.story.ID, id, lineageJSON(t, segment)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			filter := lineageFilter()
			filter.SourceID = "ars"
			seen := map[string]bool{}
			pages := 0
			for {
				graph, err := f.db.PipelineLineage(ctx, filter, "admin")
				if err != nil {
					t.Fatal(err)
				}
				pages++
				t.Logf("%s page %d offset %d next %v nodes %d", kind, pages, filter.Offset, graph.NextOffset, len(graph.Nodes))
				if len(graph.Nodes) > PipelineLineageLimit {
					t.Fatalf("page exceeds response bound: %d", len(graph.Nodes))
				}
				keys := lineageKeys(graph)
				if keys["source:ars"].ID == "" {
					t.Fatalf("page lost connected ancestors: %+v", graph.Nodes)
				}
				for _, node := range graph.Nodes {
					if node.Kind == kind && strings.HasPrefix(node.ID, "paged-") {
						if keys["story:"+f.story.ID].ID == "" {
							t.Fatal("story item lost connected ancestor")
						}
						seen[node.ID] = true
					}
				}
				if graph.NextOffset == nil {
					break
				}
				if pages > 10 || *graph.NextOffset <= filter.Offset {
					t.Fatal("pagination did not make progress")
				}
				filter.Offset = *graph.NextOffset
			}
			if pages < 2 || len(seen) != 620 {
				t.Fatalf("SQL paging lost %s history: %d of 620 after %d pages", kind, len(seen), pages)
			}
		})
	}
}

func TestPipelineLineageCollapsedRepresentativesShareStationEligibility(t *testing.T) {
	f := lineageDB(t)
	ctx := context.Background()
	station, err := f.db.Channel(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	station.SourceIDs, station.TopicIDs = []string{f.source.ID}, []string{"selected-topic"}
	lineageExec(t, f.db, "UPDATE channels SET data=? WHERE id=?", lineageJSON(t, station), station.ID)
	for _, id := range []string{"selected-topic", "other-topic"} {
		topic := domain.Topic{ID: id, Name: id, Enabled: true}
		lineageExec(t, f.db, "INSERT INTO topics(id,version,data) VALUES(?,1,?)", id, lineageJSON(t, topic))
	}
	for i := 0; i < 86; i++ {
		id, topic := fmt.Sprintf("selected-%02d", i), "selected-topic"
		if i < 41 {
			id, topic = fmt.Sprintf("distractor-%02d", i), "other-topic"
		}
		a := domain.Article{ID: id, URL: "https://example.test/" + id, Title: id, RetrievedAt: lineageNow.Add(-time.Minute)}
		lineageExec(t, f.db, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,'',?,?)", id, a.URL, lineageJSON(t, a))
		lineageExec(t, f.db, "INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", f.source.ID, id)
		lineageExec(t, f.db, "INSERT INTO report_topics(report_id,source_id,topic_id) VALUES(?,?,?)", id, f.source.ID, topic)
	}
	filter := lineageFilter()
	filter.From = lineageNow.Add(-2 * time.Minute)
	filter.StationID = station.ID
	stations, err := f.db.lineageVisibleStations(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	selected, err := lineageSelect(ctx, f.db.db, filter, "admin", map[string]domain.Source{f.source.ID: f.source}, stations, &station)
	if err != nil {
		t.Fatal(err)
	}
	if selected.ArticleTotals[f.source.ID+"\x00waiting"] != 45 || len(selected.Articles) != 41 {
		t.Fatalf("unexpected eligible collapsed lane: %+v", selected)
	}
	for _, id := range selected.Articles {
		if !strings.HasPrefix(id, "selected-") {
			t.Fatalf("other-topic report filled selected-topic representative slice: %s", id)
		}
	}
	graph, err := f.db.PipelineLineage(ctx, filter, "admin")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range graph.Nodes {
		if node.Collapsed && node.Counts["articles"] == 45 {
			return
		}
	}
	t.Fatalf("selected-topic collapsed lane missing: %+v", graph.Nodes)
}
