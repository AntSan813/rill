package store

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

func TestInsightReportSQLReadsCurrentMatchesScopesAndVersionOrder(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	check := func(n, d float64) {
		t.Helper()
		v, err := db.InsightMetrics(ctx, []string{"reports_matched"}, w, false, w.To)
		if err != nil || v[0].Numerator != n || v[0].Denominator != d {
			t.Fatal(v, err)
		}
	}
	check(1, 2)
	if _, err := db.db.Exec("INSERT INTO story_reports(report_id,story_id)VALUES('r2','s2')"); err != nil {
		t.Fatal(err)
	}
	check(2, 2)
	if _, err := db.db.Exec("UPDATE articles SET acquisition_scope='other-owner' WHERE id='r2'"); err != nil {
		t.Fatal(err)
	}
	check(1, 1)
	writer, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	a := domain.Article{ID: "writer-tail", RetrievedAt: w.From.Add(time.Hour)}
	raw, _ := json.Marshal(a)
	if _, err = writer.ExecContext(ctx, "INSERT INTO articles(id,url,data)VALUES('writer-tail','https://fixture.invalid/writer-tail',?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err = writer.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data)VALUES('writer-tail',7,?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	check(1, 2)
	// A historical first version can arrive out of order. It replaces the
	// minimum version rather than inheriting a later retrieval clock.
	a.RetrievedAt = w.From.Add(-time.Hour)
	raw, _ = json.Marshal(a)
	if _, err = writer.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data)VALUES('writer-tail',1,?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	check(1, 1)
	var persisted int
	if err = db.db.QueryRow("SELECT COUNT(*) FROM insight_rollups").Scan(&persisted); err != nil || persisted != 0 {
		t.Fatal("metric read persisted cache state", persisted, err)
	}
}

func TestInsightReportSQLDoesNotSubstituteLaterVersionForMissingClock(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	if _, err := db.db.Exec(`INSERT INTO articles(id,url,data)VALUES('no-clock','https://fixture.invalid/no-clock','{}');INSERT INTO report_versions(report_id,version,data)VALUES('no-clock',1,'{}')`); err != nil {
		t.Fatal(err)
	}
	a := domain.Article{ID: "no-clock", RetrievedAt: w.From}
	raw, _ := json.Marshal(a)
	if _, err := db.db.Exec("INSERT INTO report_versions(report_id,version,data)VALUES('no-clock',2,?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	get := func() []insights.MetricResult {
		t.Helper()
		v, err := db.InsightMetrics(ctx, []string{"reports_imported", "reports_matched"}, w, false, w.To)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := get()
	if before[0].Numerator != 2 {
		t.Fatal("later version substituted for unknown first clock", before)
	}
	page, err := db.InsightRecords(ctx, "reports_imported", w, "", "", "", 100)
	if err != nil || len(page.Records) != 2 {
		t.Fatal(page, err)
	}
}

func TestInsightReportSQLConcurrentReadersAndCancellation(t *testing.T) {
	db, w := seedInsightPipeline(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := db.InsightMetrics(canceled, []string{"reports_imported"}, w, false, w.To); !errors.Is(err, context.Canceled) {
		t.Fatal("report SQL ignored cancellation", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			v, err := db.InsightMetrics(context.Background(), []string{"reports_imported", "reports_matched"}, w, false, w.To)
			if err != nil || len(v) != 2 || v[0].Numerator != 2 || v[1].Numerator != 1 {
				t.Error(v, err)
			}
		})
	}
	wg.Wait()
}

func TestInsightReportSQLObservesUpdatedFirstClockAndReusedRowID(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	check := func(n float64) {
		t.Helper()
		v, err := db.InsightMetrics(ctx, []string{"reports_imported"}, w, false, w.To)
		if err != nil || v[0].Numerator != n {
			t.Fatal(v, err)
		}
	}
	check(2)
	// Maintenance can change an existing first-version row without an append.
	// The SQL read has no process watermark or startup snapshot to go stale.
	if _, err := db.db.Exec(`UPDATE report_versions SET data=json_set(data,'$.retrieved_at',?) WHERE report_id='r2' AND version=1`, w.From.Add(-time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	check(1)
	if _, err := db.db.Exec(`UPDATE report_versions SET data=json_set(data,'$.retrieved_at',?) WHERE report_id='r2' AND version=1`, w.From.Add(time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	check(2)
	var rowID int64
	if err := db.db.QueryRow(`SELECT rowid FROM report_versions WHERE report_id='r2' AND version=1`).Scan(&rowID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`DELETE FROM report_versions WHERE report_id='r2' AND version=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`INSERT INTO report_versions(rowid,report_id,version,data)VALUES(?,'r2',1,?)`, rowID, `{"retrieved_at":"2026-09-01T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	check(1)
}

func TestInsightReportSQLPagesMergeCanonicalAndLegacyClocksExactly(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	at := w.From.Add(2*time.Hour + 100*time.Nanosecond)
	for i, id := range []string{"mixed-a-canonical", "mixed-b-offset", "mixed-c-short", "mixed-d-canonical"} {
		clock := at.Format(sqlTimeLayout)
		if i == 1 {
			clock = at.In(time.FixedZone("offset", 3600)).Format(time.RFC3339Nano)
		}
		if i == 2 {
			clock = at.Format(time.RFC3339Nano)
		}
		raw := string(insightTestJSON(t, map[string]any{"id": id, "retrieved_at": clock, "title": id, "publisher": "Fixture"}))
		insightTestExec(t, db, `INSERT INTO articles(id,url,data)VALUES(?,?,?)`, id, "https://fixture.invalid/"+id, raw)
		insightTestExec(t, db, `INSERT INTO report_versions(report_id,version,data)VALUES(?,1,?)`, id, raw)
	}
	w.From = at
	w.To = at.Add(time.Nanosecond)
	cursor := ""
	got := []string{}
	for range 5 {
		page, err := db.InsightRecords(ctx, "reports_imported", w, "", "", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Records {
			if !r.At.Equal(at) {
				t.Fatal("clock merge lost exact time", r)
			}
			got = append(got, r.ReportID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	want := []string{"mixed-a-canonical", "mixed-b-offset", "mixed-c-short", "mixed-d-canonical"}
	if len(got) != len(want) {
		t.Fatal("clock branches lost records", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("clock branches changed global keyset order: %v", got)
		}
	}
}
