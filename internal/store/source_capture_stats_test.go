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
	"github.com/AntSan813/rill/internal/feeds"
)

func TestSourceCaptureStatsUsesIndexedTimeRange(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "indexed-capture-stats.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	clock := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	rows, err := db.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+sourceCaptureStatsQuery, clock.Unix(), clock.Add(-7*24*time.Hour).Unix(), clock.Unix(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), "SEARCH attempts USING INDEX fuller_evidence_attempt_source_time (source_id=? AND checked_at_unix>? AND checked_at_unix<?)") || strings.Contains(strings.Join(plan, "\n"), "report_versions") {
		t.Fatalf("seven-day statistics did not seek the source's integer timestamp range:\n%s", strings.Join(plan, "\n"))
	}
}

func TestSourceCaptureStatsDeduplicateAttemptsAndKeepSourceScope(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "capture-stats.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	clock := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	source := func(name, owner string) domain.Source {
		t.Helper()
		value, err := db.SaveSource(ctx, domain.Source{Name: name, Kind: "rss", URL: "https://" + name + ".example/feed", OwnerID: owner, Access: "public", Enabled: true}, 0, clock)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	catalog, owned, foreign, empty := source("catalog", ""), source("owned", "alice"), source("foreign", "bob"), source("empty", "")
	add := func(origin domain.Source, id string, version, attempt int, status, failure string, at time.Time, scope string) {
		t.Helper()
		capture := map[string]any{"source_id": origin.ID, "policy_sha256": "fixture-policy", "status": status, "checked_at": at, "failure_code": failure}
		if attempt > 0 {
			capture["attempt_count"] = attempt
		}
		raw, err := json.Marshal(map[string]any{"id": id, "excerpt": fmt.Sprint(version), "fuller_evidence": capture})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "INSERT OR IGNORE INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", id, scope, "https://"+origin.Name+".example/"+id, raw); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "INSERT OR IGNORE INTO source_reports(source_id,report_id) VALUES(?,?)", origin.ID, id); err != nil {
			t.Fatal(err)
		}
		var report domain.Article
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := recordFullerEvidenceAttempt(ctx, tx, report); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data) VALUES(?,?,?)", id, version, raw); err != nil {
			t.Fatal(err)
		}
	}
	add(catalog, "retry", 1, 1, "fetch_failed", "transient_http_503", clock.Add(-4*time.Hour), "")
	add(catalog, "retry", 2, 2, "acquired", "", clock.Add(-3*time.Hour), "")
	add(catalog, "retry", 3, 2, "acquired", "", clock.Add(-3*time.Hour), "")
	add(catalog, "blocked", 1, 0, "fetch_failed", "permanent_http_403", clock.Add(-time.Hour), "")
	add(catalog, "blocked", 2, 0, "fetch_failed", "permanent_http_403", clock.Add(-time.Hour), "")
	add(catalog, "redirect-refused", 1, 1, "not_permitted", "permanent_http_403", clock.Add(-2*time.Hour), "")
	add(catalog, "busy", 1, 1, "fetch_failed", "transient_http_429", clock.Add(-time.Hour), "")
	add(catalog, "boundary", 1, 0, "acquired", "", clock.Add(-7*24*time.Hour), "")
	add(catalog, "budget", 1, 0, "limit_reached", "refresh_request_limit", clock.Add(-time.Hour), "")
	add(catalog, "feed", 1, 1, "in_feed", "", clock.Add(-time.Hour), "")
	add(catalog, "preflight", 1, 0, "not_permitted", "host_not_permitted", clock.Add(-time.Hour), "")
	add(catalog, "stale", 1, 1, "acquired", "", clock.Add(-7*24*time.Hour-time.Second), "")
	add(catalog, "future", 1, 1, "acquired", "", clock.Add(time.Second), "")
	add(catalog, "wrong-scope", 1, 1, "acquired", "", clock.Add(-time.Hour), "bob")
	add(owned, "own", 1, 1, "acquired", "", clock, "alice")
	add(foreign, "other", 1, 1, "acquired", "", clock, "bob")
	values, err := db.SourceCaptureStats(ctx, "alice", clock.Add(-7*24*time.Hour), clock)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]SourceCaptureStats{}
	for _, value := range values {
		got[value.SourceID] = value
	}
	if len(got) != 3 || got[catalog.ID].Attempted != 6 || got[catalog.ID].Acquired != 2 || got[catalog.ID].MostCommonFailure != "permanent_http_403" {
		t.Fatal("attempts counted copied revisions, untouched fallbacks, stale observations or another scope", got)
	}
	if got[owned.ID].Attempted != 1 || got[owned.ID].Acquired != 1 || got[empty.ID].Attempted != 0 {
		t.Fatal("own or empty source statistics changed", got)
	}
	if got[catalog.ID].FirstRecordedAt == nil || !got[catalog.ID].FirstRecordedAt.Equal(clock.Add(-7*24*time.Hour-time.Second)) || got[empty.ID].FirstRecordedAt != nil || got[owned.ID].FirstRecordedAt == nil || !got[owned.ID].FirstRecordedAt.Equal(clock) {
		t.Fatal("first recorded attempt was restricted to the window or another scope", got)
	}
	values, err = db.SourceCaptureStats(ctx, "", clock.Add(-7*24*time.Hour), clock)
	if err != nil || len(values) != 2 {
		t.Fatal("catalog-only actor inherited owned source statistics", values, err)
	}
}

func TestSourceCaptureAttemptsPersistInCaptureWriteTransactions(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "capture-writes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	clock := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	source, err := db.SaveSource(ctx, domain.Source{Name: "Capture writes", Kind: "rss", URL: "https://capture.example/feed", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"capture.example"}}}, 0, clock)
	if err != nil {
		t.Fatal(err)
	}
	report := domain.Article{URL: "https://capture.example/story", Title: "A fictional capture", Publisher: source.Name, Excerpt: "The original summary.", PublishedAt: clock.Add(-2 * time.Hour)}
	report.FullerEvidence = &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, Status: "fetch_failed", FailureCode: "transient_http_503", AttemptCount: 1, CheckedAt: clock.Add(-time.Hour)}
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{report}, 0, clock); err != nil {
		t.Fatal(err)
	}
	report.Excerpt = "A revised summary retains the same attempt."
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{report}, 0, clock); err != nil {
		t.Fatal(err)
	}
	report.FullerEvidence.AttemptCount++
	report.FullerEvidence.CheckedAt = clock.Add(-30 * time.Minute)
	for range 2 {
		if err := db.SaveFullerEvidenceRetry(ctx, source, report); err != nil {
			t.Fatal(err)
		}
	}
	report, err = domain.NormalizeArticle(report, clock)
	if err != nil {
		t.Fatal(err)
	}
	report.FullerEvidence = &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, Status: "acquired", AttemptCount: 3, CheckedAt: clock, AcquiredAt: clock, Extractor: "html-main-v1", Text: "Fictional saved article text."}
	report.FullerEvidence.TextSHA256 = domain.SHA256Bytes([]byte(report.FullerEvidence.Text))
	report.FullerEvidence.ContentSHA256 = domain.SHA256Bytes([]byte("<article>Fictional saved article text.</article>"))
	for range 2 {
		if err := db.SaveFullerEvidence(ctx, feeds.ArticleCaptureRequest{Source: source, Report: report}); err != nil {
			t.Fatal(err)
		}
	}
	values, err := db.SourceCaptureStats(ctx, "", clock.Add(-7*24*time.Hour), clock)
	if err != nil || len(values) != 1 || values[0].Attempted != 3 || values[0].Acquired != 1 || values[0].MostCommonFailure != "transient_http_503" || values[0].FirstRecordedAt == nil || !values[0].FirstRecordedAt.Equal(clock.Add(-time.Hour)) {
		t.Fatal("capture writes lost an attempt, counted a copied revision or omitted first observation", values, err)
	}
	var count int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM fuller_evidence_attempts").Scan(&count); err != nil || count != 3 {
		t.Fatal("capture write paths did not persist exactly three attempts", count, err)
	}
}

func TestSourceCaptureAttemptsDoNotBackfillHistoryOrCopiedEvidence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-captures.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	source, err := db.SaveSource(ctx, domain.Source{Name: "Legacy captures", Kind: "rss", URL: "https://legacy.example/feed", Access: "public", Enabled: true, FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"legacy.example"}}}, 0, clock)
	if err != nil {
		t.Fatal(err)
	}
	report := domain.Article{URL: "https://legacy.example/story", Title: "A fictional legacy capture", Publisher: source.Name, Excerpt: "Original feed summary.", PublishedAt: clock.Add(-time.Hour), FullerEvidence: &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), Status: "fetch_failed", FailureCode: "transient_http_503", AttemptCount: 1, CheckedAt: clock}}
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{report}, 0, clock); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, "DROP TABLE fuller_evidence_attempts"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(attempts int) {
		t.Helper()
		values, err := db.SourceCaptureStats(ctx, "", clock.Add(-7*24*time.Hour), clock.Add(time.Minute))
		if err != nil || len(values) != 1 || values[0].Attempted != attempts || attempts == 0 && values[0].FirstRecordedAt != nil {
			t.Fatal("legacy history or copied evidence became a recorded attempt", values, err)
		}
	}
	check(0)
	report.Excerpt = "Changed feed text still has the pre-release capture."
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{report}, 0, clock.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveFullerEvidenceRetry(ctx, source, report); err != nil {
		t.Fatal(err)
	}
	check(0)
	report.FullerEvidence.AttemptCount++
	report.FullerEvidence.CheckedAt = clock.Add(time.Minute)
	if _, err := db.ImportSource(ctx, source, nil, []domain.Article{report}, 0, clock.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	check(1)
	values, err := db.SourceCaptureStats(ctx, "", clock.Add(-7*24*time.Hour), clock.Add(time.Minute))
	if err != nil || values[0].FirstRecordedAt == nil || !values[0].FirstRecordedAt.Equal(clock.Add(time.Minute)) {
		t.Fatal("partial statistics inherited the legacy attempt time", values, err)
	}
}
