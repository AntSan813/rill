//go:build !race

package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Like the larger production-scale fixture, this local volume check runs without
// race instrumentation; the selective query-plan assertion runs in both suites.
func TestInsightUnplayedPublicationsPerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("unplayed-publication volume fixture")
	}
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	q.From = q.From.Add(4 * time.Hour)
	q.To = q.From.Add(time.Hour)
	q.Station = "a"
	base := q.From.Format(sqlTimeLayout)
	later := q.From.Add(time.Second).Format(sqlTimeLayout)
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	series := func(n int) string {
		return fmt.Sprintf("WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<%d) ", n)
	}
	exec(`INSERT INTO accounts(id,listener_id,handle,role,active,created_at) VALUES('lookup-account','lookup-listener','lookup', 'listener',1,?)`, base)
	exec(series(1400) + `INSERT INTO segments(id,story_id,story_version,cache_key,data) SELECT 'unplayed-segment-'||n,'s1',1,'unplayed-segment-'||n,'{}' FROM seq`)
	exec(series(1400)+`INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data) SELECT 'a','unplayed-segment-'||n,'unplayed-publication-'||n,CASE WHEN n<=100 THEN ? ELSE ? END,'{}' FROM seq`, base, later)
	// Half of the selected segments have many plays under a different exact
	// publication; the other half have no play rows. Neither is a first play of
	// these publications, and neither may scan unrelated station history.
	exec(series(50000)+`INSERT INTO listener_plays(listener_id,play_id,session_id,station_id,segment_id,publication_id,account_id,test_traffic,guest,started_at,first_audio_ms,audible_ms,timezone,client,control,player_style,lighter_visuals,updated_at)
SELECT 'lookup-listener','history-'||n,'lookup-session','a','unplayed-segment-'||((n-1)%700+1),'earlier-publication-'||((n-1)%700+1),'lookup-account',0,0,?,100,1000,'UTC','desktop_browser','screen','disc',0,? FROM seq`, later, later)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Bound loaded-VM wall time while the plan test enforces the selective path.
	const maxLookupDuration = 5 * time.Second
	for _, count := range []int{100, 1400} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			window := q
			if count == 100 {
				window.To = q.From.Add(time.Second)
			}
			lookupCtx, cancel := context.WithTimeout(ctx, maxLookupDuration)
			defer cancel()
			started := time.Now()
			values, err := db.InsightMetrics(lookupCtx, []string{"publication_played"}, window, false, q.To)
			elapsed := time.Since(started)
			if err != nil {
				t.Fatal(err)
			}
			if len(values) != 1 || values[0].Numerator != 0 || values[0].Denominator != float64(count) || values[0].Count != int64(count) || values[0].Value == nil || *values[0].Value != 0 {
				t.Fatalf("unplayed publications matched unrelated station/segment plays: %+v", values)
			}
			t.Logf("%d unplayed publications against 50,000 station plays: %s", count, elapsed)
			if elapsed >= maxLookupDuration {
				t.Errorf("unplayed-publication lookup %s exceeds %s", elapsed, maxLookupDuration)
			}
		})
	}
}
