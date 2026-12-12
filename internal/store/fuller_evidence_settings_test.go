package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestFullerEvidenceSettingsRequireCurrentAdministratorAndAtomicVersion(t *testing.T) {
	db, service, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	initial, err := db.FullerEvidenceSettings(ctx)
	if err != nil || initial.Revision != 1 || initial.PermissionNote != DefaultFullerEvidencePermissionNote || !initial.UpdatedAt.IsZero() {
		t.Fatal("unexpected virtual default", initial, err)
	}
	listener, err := service.CreateAccount(ctx, "article-settings-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", listener.AccountID} {
		if _, err := db.SaveFullerEvidenceSettings(ctx, "Changed basis", 1, actor, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatal("unprivileged account changed article permission", actor, err)
		}
	}
	if _, err := db.SaveFullerEvidenceSettings(ctx, "Changed basis", 1, listener.AccountID, true, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("local flag exempted invited account", err)
	}
	for _, note := range []string{"", "  ", strings.Repeat("界", 501)} {
		if _, err := db.SaveFullerEvidenceSettings(ctx, note, 1, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrInvalidInput) {
			t.Fatal("invalid permission note accepted", err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.SaveFullerEvidenceSettings(ctx, "  Changed basis  ", 1, admin.AccountID, false, clock.Add(time.Minute))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrConflict):
			conflict++
		default:
			t.Fatal("unexpected concurrent edit", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("concurrent devices overwrote a revision", success, conflict)
	}
	current, err := db.SaveFullerEvidenceSettings(ctx, "Changed basis", 2, admin.AccountID, false, clock.Add(time.Hour))
	if err != nil || current.Revision != 2 || current.PermissionNote != "Changed basis" || !current.UpdatedAt.Equal(clock.Add(time.Minute)) {
		t.Fatal("no-op changed the accepted revision", current, err)
	}
	history, err := db.FullerEvidenceSettingsRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].ActorID != admin.AccountID || history[0].PermissionNote != current.PermissionNote || history[0].Revision != 2 || history[0].Action != "update" || history[0].Result != "success" {
		t.Fatal("accepted revision lost its exact audit", history, err)
	}
	if _, err := db.db.ExecContext(ctx, "UPDATE accounts SET role='listener' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveFullerEvidenceSettings(ctx, current.PermissionNote, 2, admin.AccountID, false, *clock); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal("removed administrator retained no-op permission", err)
	}
}

func TestFullerEvidenceSettingsAuditFailureRollsBackFirstSaveAndReopenRetainsChanges(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "articles.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	clock := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER reject_article_audit BEFORE INSERT ON fuller_evidence_settings_revisions BEGIN SELECT RAISE(ABORT,'fixture audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveFullerEvidenceSettings(ctx, "A revised permission basis", 1, "", true, clock); err == nil {
		t.Fatal("save accepted without its audit")
	}
	initial, err := db.FullerEvidenceSettings(ctx)
	if err != nil || initial.Revision != 1 || initial.PermissionNote != DefaultFullerEvidencePermissionNote {
		t.Fatal("audit failure partially changed default", initial, err)
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER reject_article_audit"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveFullerEvidenceSettings(ctx, "A revised permission basis", 1, "", true, clock); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	current, err := db.FullerEvidenceSettings(ctx)
	if err != nil || current.Revision != 2 || current.PermissionNote != "A revised permission basis" || !current.UpdatedAt.Equal(clock) {
		t.Fatal("reopen discarded explicit permission", current, err)
	}
	history, err := db.FullerEvidenceSettingsRevisions(ctx)
	if err != nil || len(history) != 1 || history[0].ActorID != "local-admin" || history[0].PermissionNote != current.PermissionNote {
		t.Fatal("reopen discarded local audit", history, err)
	}
	if _, err := db.SaveFullerEvidenceSettings(ctx, "Old window", 1, "", true, clock); !errors.Is(err, ErrConflict) {
		t.Fatal("stale save replaced persisted permission", err)
	}
}

func TestFullerEvidenceSettingsSchemaAndReadsDoNotRewriteExistingTables(t *testing.T) {
	db, _, _, _ := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.db.ExecContext(ctx, "DROP TABLE fuller_evidence_settings_revisions; DROP TABLE fuller_evidence_settings"); err != nil {
		t.Fatal(err)
	}
	schemas := map[string]string{}
	rows, err := db.db.QueryContext(ctx, "SELECT name,sql FROM sqlite_master WHERE type='table' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, schema string
		if err := rows.Scan(&name, &schema); err != nil {
			t.Fatal(err)
		}
		schemas[name] = schema
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := func() map[string]string {
		result := map[string]string{}
		for name, schema := range schemas {
			var currentSchema string
			if err := db.db.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&currentSchema); err != nil || currentSchema != schema {
				t.Fatal("existing table SQL changed", name, err)
			}
			rows, err := db.db.QueryContext(ctx, `SELECT * FROM "`+name+`" ORDER BY rowid`)
			if err != nil {
				t.Fatal(err)
			}
			columns, _ := rows.Columns()
			data := [][]any{}
			for rows.Next() {
				values := make([]any, len(columns))
				targets := make([]any, len(columns))
				for index := range targets {
					targets[index] = &values[index]
				}
				if err := rows.Scan(targets...); err != nil {
					t.Fatal(err)
				}
				data = append(data, values)
			}
			rows.Close()
			raw, _ := json.Marshal(data)
			result[name] = string(raw)
		}
		return result
	}
	before := snapshot()
	for range 2 {
		if err := db.ensureFullerEvidenceSettingsSchema(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := db.FullerEvidenceSettings(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := db.FullerEvidenceSettingsRevisions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatal("schema initializer or read changed an existing table")
	}
	for _, table := range []string{"fuller_evidence_settings", "fuller_evidence_settings_revisions"} {
		var count int
		if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatal("startup or read seeded a new settings row", table, count, err)
		}
	}
}

func TestRecentSourceCaptureURLsStayScopedAndBounded(t *testing.T) {
	db, _, _, clock := enrollmentFixture(t)
	ctx := context.Background()
	source, err := db.SaveSource(ctx, domain.Source{Name: "Article host fixture", Kind: "rss", URL: "https://feed.example/rss", Access: "public", Enabled: true}, 0, *clock)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 22; index++ {
		article := domain.Article{URL: "https://article.example/" + time.Duration(index).String(), Publisher: source.Name, Title: "A fictional AI article with measured evidence", Excerpt: "A bounded fixture summary.", PublishedAt: clock.Add(time.Duration(-index) * time.Hour)}
		if _, err := db.ImportSource(ctx, source, nil, []domain.Article{article}, 0, *clock); err != nil {
			t.Fatal(err)
		}
	}
	urls, err := db.RecentSourceCaptureURLs(ctx, source.ID, "")
	if err != nil || len(urls) != 20 || urls[0] != "https://article.example/0s" || urls[19] != "https://article.example/19ns" {
		t.Fatal("recent article links were not bounded in publication order", urls, err)
	}
	foreign, err := db.RecentSourceCaptureURLs(ctx, source.ID, "other-owner")
	if err != nil || len(foreign) != 0 {
		t.Fatal("recent link read crossed acquisition scope", foreign, err)
	}
}

func TestRecentSourceCaptureURLsUsePostLinksAndSkipTextPosts(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "post-captures.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	did := "did:plc:abcdefghijklmnopqrstuvwx"
	source, err := db.SaveSource(ctx, domain.Source{Name: "Post capture host fixture", Kind: "bluesky", URL: domain.BlueskyProfileURL(did), Access: "public", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	reports := []domain.Article{
		{Type: "post", URL: domain.BlueskyPostURL(did, "link"), LinkedURL: "https://article.example/linked", Publisher: source.Name, Title: "A fictional linked article", Excerpt: "Post attribution.", PublishedAt: now.Add(-time.Hour)},
		{Type: "post", URL: domain.BlueskyPostURL(did, "text"), Publisher: source.Name, Title: "An unrelated text-only post", Excerpt: "Original standalone words.", PublishedAt: now},
	}
	if _, err := db.ImportSource(ctx, source, nil, reports, 0, now); err != nil {
		t.Fatal(err)
	}
	urls, err := db.RecentSourceCaptureURLs(ctx, source.ID, "")
	if err != nil || !reflect.DeepEqual(urls, []string{"https://article.example/linked"}) {
		t.Fatal("post permalink entered capture suggestions", urls, err)
	}
}
