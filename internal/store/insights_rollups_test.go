package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/usage"

	"github.com/mattn/go-sqlite3"
)

func insightIDs() []string {
	ids := []string{}
	for _, m := range insights.Catalog() {
		ids = append(ids, m.ID)
	}
	return ids
}
func insightRollupDump(t *testing.T, db *Store) string {
	t.Helper()
	rows, err := db.db.Query(`SELECT day,metric_id,breakdown,key,cohort,numerator,denominator,unknown,computed_at FROM insight_rollups ORDER BY day,metric_id,breakdown,key,cohort`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	all := [][]any{}
	for rows.Next() {
		v := make([]any, 9)
		p := make([]any, len(v))
		for i := range v {
			p[i] = &v[i]
		}
		if err = rows.Scan(p...); err != nil {
			t.Fatal(err)
		}
		all = append(all, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(all)
	return string(raw)
}

func TestInsightRollupsAreIdempotentAndSeriesMatchLiveForEveryMetric(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	now := w.To.Add(12 * time.Hour)
	live, err := db.InsightMetrics(ctx, insightIDs(), w, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), now); err != nil {
		t.Fatal(err)
	}
	first := insightRollupDump(t, db)
	if err = db.InsightRollupDay(ctx, w.From.Format(time.DateOnly), now); err != nil {
		t.Fatal(err)
	}
	if got := insightRollupDump(t, db); got != first {
		t.Fatal("same recomputation changed rows")
	}
	saved, err := db.InsightMetrics(ctx, insightIDs(), w, false, now)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range saved {
		if !reflect.DeepEqual(v.Series, live[i].Series) {
			t.Fatalf("%s saved=%+v live=%+v", v.ID, v.Series, live[i].Series)
		}
	}
	// Rollup producers include hidden records but readers still apply visibility.
	w.Station = "a"
	saved, err = db.InsightMetrics(ctx, []string{"segments_published", "operations_failed"}, w, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].Series[0].Numerator != 3 || saved[1].Series[0].Numerator != 3 {
		t.Fatal("private station leaked", saved)
	}
	w.Station = ""
	w.Actor = "other-owner"
	saved, err = db.InsightMetrics(ctx, []string{"segments_published"}, w, false, now)
	if err != nil || saved[0].Series[0].Numerator != 4 {
		t.Fatal("owner lost private partition", saved, err)
	}
}

func TestInsightListeningRollupsPreserveCohortsDistinctTotalsAndCurrentPrivacy(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	now := f.window.To.Add(12 * time.Hour)
	for day := f.window.From; day.Before(f.window.To); day = day.AddDate(0, 0, 1) {
		if err := f.db.InsightRollupDay(ctx, day.Format(time.DateOnly), now); err != nil {
			t.Fatal(err)
		}
	}
	for _, cohort := range []string{"real", "all"} {
		w := f.window
		w.Cohort = cohort
		reader, err := f.db.insightReader(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		values, err := f.db.InsightMetrics(ctx, insightIDs(), w, false, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range values {
			m, _ := insights.Lookup(v.ID)
			expected, err := reader.live(ctx, m, w)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(v.Snapshot, expected) {
				t.Fatalf("%s %s totals %+v expected %+v", cohort, m.ID, v.Snapshot, expected)
			}
			for _, p := range v.Series {
				daily := w
				daily.From, _ = time.Parse(time.DateOnly, p.Day)
				daily.To = daily.From.AddDate(0, 0, 1)
				expected, err := reader.live(ctx, m, daily)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(p.Snapshot, expected) {
					t.Fatalf("%s %s day%s %+v expected %+v", cohort, m.ID, p.Day, p.Snapshot, expected)
				}
			}
		}
	}
	// Changing a station to private cannot leave its measured time in cached trends.
	if _, err := f.db.db.Exec(`UPDATE channels SET data=json_set(data,'$.visibility','private') WHERE id='station-a'`); err != nil {
		t.Fatal(err)
	}
	values, err := f.db.InsightMetrics(ctx, []string{"listening_minutes"}, f.window, false, now)
	if err != nil {
		t.Fatal(err)
	}
	var series float64
	for _, p := range values[0].Series {
		series += p.Numerator
	}
	if series != 2 || values[0].Numerator != 2 {
		t.Fatal("cached privacy changed", values)
	}
}

func TestInsightRollupDayUsesPolicyZoneAndUTCListeningBuckets(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	policy, err := db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly = &usage.WeeklyLimits{Timezone: "America/Los_Angeles"}
	raw, _ := json.Marshal(policy)
	if _, err = db.db.Exec("UPDATE production_policy SET data=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	// Oct 1 UTC midnight is Sep 30 in the production zone.
	now := w.To.Add(12 * time.Hour)
	if err = db.InsightRollupDay(ctx, "2026-09-30", now); err != nil {
		t.Fatal(err)
	}
	var pipelineN, utcN float64
	if err = db.db.QueryRow("SELECT numerator FROM insight_rollups WHERE day='2026-09-30' AND metric_id='segments_published' AND breakdown='' AND cohort='real'").Scan(&pipelineN); err != nil {
		t.Fatal(err)
	}
	if err = db.db.QueryRow("SELECT numerator FROM insight_rollups WHERE day='2026-09-30' AND metric_id='listening_minutes' AND breakdown='' AND cohort='real'").Scan(&utcN); err != nil {
		t.Fatal(err)
	}
	// Three visible and one hidden publication are all in that local date;
	// raw rollups retain partitions for all owners rather than leaking a total.
	if pipelineN != 4 || utcN != 0 {
		t.Fatal("day assignment", pipelineN, utcN)
	}
	w.From = time.Date(2026, 9, 30, 7, 0, 0, 0, time.UTC)
	w.To = w.From.Add(24 * time.Hour)
	values, err := db.InsightMetrics(ctx, []string{"segments_published", "listening_minutes"}, w, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if values[0].TimeZone != "America/Los_Angeles" || values[0].Series[0].Numerator != 3 || values[1].TimeZone != "UTC" || values[1].DayBasis != "utc" {
		t.Fatal(values)
	}
	from, to, err := insightDayWindow("2026-11-01", "America/Los_Angeles")
	if err != nil || to.Sub(from) != 25*time.Hour {
		t.Fatal("DST calendar arithmetic", from, to, err)
	}
}

func TestInsightRollupBackfillBoundAndLateRecompute(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	now := w.To.Add(12 * time.Hour)
	// A much older retained row must not cause unbounded first-run work.
	if _, err := db.db.Exec("INSERT INTO stories(id,data)VALUES('ancient',?)", `{"id":"ancient","first_seen":"2020-01-01T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	if err := db.RecomputeInsightRollups(ctx, now); err != nil {
		t.Fatal(err)
	}
	var first, last string
	var days int
	if err := db.db.QueryRow("SELECT MIN(day),MAX(day),COUNT(DISTINCT day) FROM insight_rollups WHERE breakdown=''").Scan(&first, &last, &days); err != nil {
		t.Fatal(err)
	}
	if days != insights.InsightRollupBackfillDays || first != now.Truncate(24*time.Hour).AddDate(0, 0, -insights.InsightRollupBackfillDays).Format(time.DateOnly) || last != now.AddDate(0, 0, -1).Format(time.DateOnly) {
		t.Fatal("backfill bound", first, last, days)
	}
	if _, err := db.db.Exec(`INSERT INTO articles(id,url,data)VALUES('late','https://fixture.invalid/late','{}');INSERT INTO report_versions(report_id,version,data)VALUES('late',1,'{"retrieved_at":"2026-10-01T03:00:00Z"}')`); err != nil {
		t.Fatal(err)
	}
	if err := db.RecomputeInsightRollups(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var n float64
	if err := db.db.QueryRow("SELECT numerator FROM insight_rollups WHERE day='2026-10-01' AND metric_id='reports_imported' AND cohort='real' AND breakdown=''").Scan(&n); err != nil || n != 4 {
		t.Fatal("late data not refreshed", n, err)
	}
	// Gaps older than the recomputation tail are also repaired.
	gap := now.AddDate(0, 0, -10).Format(time.DateOnly)
	if _, err := db.db.Exec("DELETE FROM insight_rollups WHERE day=?", gap); err != nil {
		t.Fatal(err)
	}
	if err := db.RecomputeInsightRollups(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var found bool
	if err := db.db.QueryRow("SELECT EXISTS(SELECT 1 FROM insight_rollups WHERE day=?)", gap).Scan(&found); err != nil || !found {
		t.Fatal("gap not repaired", err)
	}
}

func TestInsightRollupLoopStopsOnCancel(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		db.RunInsightRollups(ctx, func() time.Time { return w.To }, func(err error) { t.Error(err) })
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("rollup loop ignored canceled leader")
	}
	var n int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM insight_rollups").Scan(&n); err != nil || n != 0 {
		t.Fatal("canceled loop wrote", n, err)
	}
}

func TestInsightRollupRecentTailIncludesTwoCompletedDaysInBothBases(t *testing.T) {
	f := seedInsightListening(t)
	ctx := context.Background()
	policy, err := f.db.ProductionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Weekly = &usage.WeeklyLimits{Timezone: "Pacific/Kiritimati"}
	raw, _ := json.Marshal(policy)
	if _, err = f.db.db.Exec("UPDATE production_policy SET data=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC) // Oct 5 in the production zone.
	if err = f.db.RecomputeInsightRollups(ctx, now); err != nil {
		t.Fatal(err)
	}
	day := "2026-10-02"
	var before, after float64
	query := "SELECT numerator FROM insight_rollups WHERE day=? AND metric_id='listening_minutes' AND cohort='real' AND breakdown=''"
	if err = f.db.db.QueryRow(query, day).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.db.Exec("UPDATE listener_activity SET listened_ms=listened_ms+60000 WHERE listener_id='private-real-one' AND day=?", day); err != nil {
		t.Fatal(err)
	}
	if err = f.db.RecomputeInsightRollups(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = f.db.db.QueryRow(query, day).Scan(&after); err != nil || after != before+1 {
		t.Fatal("second completed UTC day was skipped by local date", before, after, err)
	}
}

func TestInsightSQLCalculationsAreIndependentOfMetricID(t *testing.T) {
	for _, seed := range []func(*testing.T) (*Store, insights.Query){seedInsightPipeline, func(t *testing.T) (*Store, insights.Query) { f := seedInsightListening(t); return f.db, f.window }} {
		db, w := seed(t)
		r, err := db.insightReader(context.Background(), w)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range insights.Catalog() {
			expected, err := r.live(context.Background(), m, w)
			if err != nil {
				t.Fatal(m.ID, err)
			}
			alias := m
			alias.ID = "another_catalog_metric"
			actual, err := r.live(context.Background(), alias, w)
			if err != nil || !reflect.DeepEqual(actual, expected) {
				t.Fatal("ID changed calculation", m.ID, actual, expected, err)
			}
			invalid := m
			invalid.Measure = "unsupported_measure"
			if _, err := r.sql(context.Background(), invalid, w, insightSQLOptions{}); err != insights.ErrQuery {
				t.Fatal("unsupported measure silently accepted", m.ID, err)
			}
		}
	}
}

func TestInsightCompletedRollupTotalsComparisonsAndSeriesNeverReadSourceTables(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	now := w.To.AddDate(0, 0, 5)
	for _, day := range []time.Time{w.From.AddDate(0, 0, -1), w.From} {
		if err := db.InsightRollupDay(ctx, day.Format(time.DateOnly), now); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{}
	for _, m := range insights.Catalog() {
		if m.Series == "rollup" {
			ids = append(ids, m.ID)
		}
	}
	expected, err := db.InsightMetrics(ctx, ids, w, true, now)
	if err != nil {
		t.Fatal(err)
	}
	db.db.SetMaxOpenConns(1)
	db.db.SetMaxIdleConns(1)
	conn, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(raw any) error {
		raw.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(action int, table, column, database string) int {
			if action == sqlite3.SQLITE_READ && table != "channels" && table != "production_policy" && table != "insight_rollups" {
				return sqlite3.SQLITE_DENY
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	actual, err := db.InsightMetrics(ctx, ids, w, true, now)
	if err != nil || !reflect.DeepEqual(actual, expected) {
		t.Fatal("completed-day read depended on source tables", actual, expected, err)
	}
}
