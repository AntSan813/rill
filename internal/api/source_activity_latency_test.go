package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

// This opt-in measurement uses synthetic, local-only data; it never opens a
// live database or calls a connector/provider. Run with
// RILL_SOURCE_ACTIVITY_LATENCY=1 scripts/go.sh test ./internal/api -run TestSourceActivityLatencyFixture -count=1 -v.
func TestSourceActivityLatencyFixture(t *testing.T) {
	if os.Getenv("RILL_SOURCE_ACTIVITY_LATENCY") != "1" {
		t.Skip("set RILL_SOURCE_ACTIVITY_LATENCY=1 to measure the local generated fixture")
	}
	const (
		// Match the catalog and maximum active owner-source counts in the brief.
		catalogCount, ownedCount = 16, 10
		// Include invisible owner rows to exercise filtering before item lookup.
		foreignCount = 2
		// Retain the production-sized visible report-link population from the brief.
		visibleReportCount = 1561
		// A month of historical fetches exercises the unindexed latest-fetch reads.
		fetchesPerSource = 30
		// Warm SQLite pages before collecting enough samples for a repeatable p95.
		warmups, samples = 3, 50
	)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "activity-latency.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixtureDB, err := sql.Open("sqlite3", path+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer fixtureDB.Close()
	tx, err := fixtureDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	insert := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	encode := func(value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		topic := domain.Topic{ID: fmt.Sprintf("topic-%d", i), Version: 1, Name: fmt.Sprintf("Topic %d", i), Enabled: true}
		insert("INSERT INTO topics(id,version,data) VALUES(?,?,?)", topic.ID, topic.Version, encode(topic))
	}
	sources := []domain.Source{}
	connectionCount := 0
	for i := 0; i < catalogCount+ownedCount+foreignCount; i++ {
		source := domain.Source{ID: fmt.Sprintf("source-%02d", i), Version: 1, Name: fmt.Sprintf("Fixture source %02d", i), Kind: "rss", URL: fmt.Sprintf("https://source-%d.example/feed", i), Access: "public", Enabled: true, Categories: []string{"AI"}}
		if i >= catalogCount && i < catalogCount+ownedCount {
			source.OwnerID = "fixture-owner"
		} else if i >= catalogCount+ownedCount {
			source.OwnerID = "fixture-foreign"
		}
		sources = append(sources, source)
		insert("INSERT INTO sources(id,version,data) VALUES(?,?,?)", source.ID, source.Version, encode(source))
		connections := []domain.Connection{}
		count := 2
		if i < 5 {
			count = 3
		}
		for topic := 0; topic < count; topic++ {
			value := domain.Connection{SourceID: source.ID, TopicID: fmt.Sprintf("topic-%d", topic), Version: 1, IntervalMinutes: 15, Enabled: true, LastAttempt: now.Add(-time.Minute), LastSuccess: now.Add(-time.Minute), NextDue: now.Add(14 * time.Minute)}
			connections = append(connections, value)
			insert("INSERT INTO topic_sources(topic_id,source_id,version,data) VALUES(?,?,?,?)", value.TopicID, value.SourceID, value.Version, encode(value))
		}
		if i < catalogCount+ownedCount {
			connectionCount += len(connections)
		}
		for attempt := fetchesPerSource; attempt > 0; attempt-- {
			at := now.Add(-time.Duration(attempt-1)*24*time.Hour - time.Minute)
			run := domain.FetchRun{SourceID: source.ID, SourceName: source.Name, SourceVersion: source.Version, SourceSnapshot: source, ConnectionSnapshots: connections, Status: "success", StartedAt: at, FinishedAt: at.Add(time.Second)}
			insert("INSERT INTO fetch_runs(source_id,data) VALUES(?,?)", source.ID, encode(run))
		}
	}
	addReport := func(source domain.Source, index int) {
		t.Helper()
		id := fmt.Sprintf("report-%d", index)
		value := domain.Article{ID: id, AcquisitionScope: source.OwnerID, URL: "https://reports.example/" + id, Title: "Stored fixture headline " + id, Excerpt: strings.Repeat("Fictional stored evidence. ", 80), PublishedAt: now.Add(-time.Duration(index%30) * 24 * time.Hour), RetrievedAt: now}
		insert("INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", id, source.OwnerID, value.URL, encode(value))
		insert("INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", source.ID, id)
	}
	for i := 0; i < visibleReportCount; i++ {
		addReport(sources[i%(catalogCount+ownedCount)], i)
	}
	for i := 0; i < foreignCount*60; i++ {
		addReport(sources[catalogCount+ownedCount+i%foreignCount], visibleReportCount+i)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: db, DynamicSources: true, Now: func() time.Time { return now }}
	handler := s.Handler()
	latencies := make([]time.Duration, 0, samples)
	for i := 0; i < warmups+samples; i++ {
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8768/v1/sources/activity", nil)
		request.Header.Set("X-FinalFM-Listener", "fixture-owner")
		response := httptest.NewRecorder()
		start := time.Now()
		handler.ServeHTTP(response, request)
		elapsed := time.Since(start)
		if response.Code != http.StatusOK {
			t.Fatalf("activity returned %d: %s", response.Code, response.Body.String())
		}
		if i == 0 {
			var body struct {
				Sources []sourceActivity `json:"sources"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body.Sources) != catalogCount+ownedCount {
				t.Fatalf("fixture response mismatch: %d sources, %v", len(body.Sources), err)
			}
		}
		if i >= warmups {
			latencies = append(latencies, elapsed)
		}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p95 := latencies[int(math.Ceil(.95*float64(len(latencies))))-1]
	t.Logf("GET /v1/sources/activity generated local fixture: catalog=%d owned=%d hidden=%d visible_connections=%d visible_reports=%d total_reports=%d fetch_runs=%d warmups=%d samples=%d p50=%s p95=%s max=%s target=200ms met=%v; trusted-local handler timing, not a LAN database copy", catalogCount, ownedCount, foreignCount, connectionCount, visibleReportCount, visibleReportCount+foreignCount*60, len(sources)*fetchesPerSource, warmups, samples, latencies[len(latencies)/2], p95, latencies[len(latencies)-1], p95 < 200*time.Millisecond)
	if os.Getenv("RILL_SOURCE_ACTIVITY_PROFILE") != "1" {
		return
	}
	// Profile read phases separately after the unchanged full-handler samples.
	visibleIDs := make([]string, 0, catalogCount+ownedCount)
	visible := map[string]bool{}
	for _, source := range sources[:catalogCount+ownedCount] {
		visibleIDs = append(visibleIDs, source.ID)
		visible[source.ID] = true
	}
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	selected := []domain.Connection{}
	for _, connection := range connections {
		if visible[connection.SourceID] {
			selected = append(selected, connection)
		}
	}
	for _, phase := range []struct {
		name string
		read func() error
	}{
		{"catalog reads", func() error {
			if _, err := db.Sources(ctx); err != nil {
				return err
			}
			if _, err := db.Topics(ctx); err != nil {
				return err
			}
			_, err := db.Connections(ctx)
			return err
		}},
		{"batched latest fetches", func() error {
			_, err := db.LatestConnectionFetches(ctx, selected)
			return err
		}},
		{"stored items and summary", func() error {
			items, err := db.SourceItemsSince(ctx, visibleIDs, now.Add(-sourceActivityWindow-sourceActivityPrefilterSlack))
			if err == nil {
				summarizeSourceItems(items, now)
			}
			return err
		}},
	} {
		times := make([]time.Duration, samples)
		for i := range times {
			start := time.Now()
			if err := phase.read(); err != nil {
				t.Fatal(err)
			}
			times[i] = time.Since(start)
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		t.Logf("profile %s: samples=%d p50=%s p95=%s max=%s", phase.name, samples, times[samples/2], times[int(math.Ceil(.95*float64(samples)))-1], times[samples-1])
	}
}
