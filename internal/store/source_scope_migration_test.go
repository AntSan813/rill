package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
)

func scopeRawDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=off")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func restoreLegacyArticleSchema(t *testing.T, raw *sql.DB) {
	t.Helper()
	if _, err := raw.Exec(`BEGIN IMMEDIATE;
CREATE TABLE legacy_articles(id TEXT PRIMARY KEY,url TEXT UNIQUE NOT NULL,data TEXT NOT NULL);
INSERT INTO legacy_articles(id,url,data) SELECT id,url,data FROM articles;
DROP TABLE articles;
ALTER TABLE legacy_articles RENAME TO articles;
DROP INDEX source_owner_name;
CREATE UNIQUE INDEX source_name ON sources(lower(json_extract(data,'$.name')));
COMMIT;`); err != nil {
		t.Fatal(err)
	}
}

func scopeFixtureSnapshot(t *testing.T, raw *sql.DB) map[string][]string {
	t.Helper()
	result := map[string][]string{}
	queries := map[string]string{
		"articles":       "SELECT id,url,data FROM articles ORDER BY id",
		"reports":        "SELECT report_id,version,data FROM report_versions ORDER BY report_id,version",
		"stories":        "SELECT id,data FROM stories ORDER BY id",
		"story_versions": "SELECT story_id,version,data FROM story_versions ORDER BY story_id,version",
		"segments":       "SELECT id,story_id,story_version,cache_key,data FROM segments ORDER BY id",
		"shows":          "SELECT id,channel_id,created_at,data FROM shows ORDER BY id",
		"memberships":    "SELECT show_id,position,segment_id FROM show_segments ORDER BY show_id,position",
		"playout":        "SELECT channel_id,show_id FROM channel_playout ORDER BY channel_id",
		"history":        "SELECT listener_id,segment_id,completed_at FROM listener_history ORDER BY listener_id,segment_id",
		"sources":        "SELECT id,version,data FROM sources ORDER BY id",
		"source_reports": "SELECT source_id,report_id FROM source_reports ORDER BY source_id,report_id",
		"report_topics":  "SELECT report_id,source_id,topic_id FROM report_topics ORDER BY report_id,source_id,topic_id",
		"fetch_runs":     "SELECT id,data FROM fetch_runs ORDER BY id",
		"fetch_reports":  "SELECT fetch_id,report_id,report_version FROM fetch_reports ORDER BY fetch_id,report_id",
		"creator_pubs":   "SELECT id,data FROM station_publications ORDER BY id",
	}
	for name, query := range queries {
		rows, err := raw.Query(query)
		if err != nil {
			t.Fatal(name, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			values, targets := make([]string, len(columns)), make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			result[name] = append(result[name], values...)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return result
}

func TestSourceScopeMigrationPreservesPopulatedHistoryForeignKeysAndNoopReopen(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "populated-legacy.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	report := article("https://example.com/migration", "Atlas releases an open language model for developers")
	if _, err := db.Import(ctx, []domain.Article{report}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureCatalog(ctx, []feeds.Feed{{Name: report.Publisher, URL: "https://example.com/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	sources, _ := db.Sources(ctx)
	connections, _ := db.Connections(ctx)
	run, err := db.BeginFetch(ctx, sources[0], connections, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportSource(ctx, sources[0], connections, []domain.Article{report}, run.ID, now); err != nil {
		t.Fatal(err)
	}
	run.Status = "success"
	if err := db.FinishFetch(ctx, run, connections, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	segment := domain.Segment{ID: "migration-segment", ChannelID: channel.ID, StoryID: all[0].ID, StoryVersion: all[0].Version, CacheKey: "migration-cache", Sources: all[0].Sources, CreatedAt: now}
	show := domain.Show{ID: "migration-show", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: segment.StoryID}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkHeard(ctx, "listener", segment.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	creator := creatorStationFixture(t, db, "creator-migration")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "migration-draft", StationID: creator.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishCreatorDraft(ctx, creator.ID, draft.ID, "alice", "on-air", false, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: creator.SettingsVersion, RequestID: "migration-publish", ChangeKind: "style"}, now); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw := scopeRawDatabase(t, path)
	restoreLegacyArticleSchema(t, raw)
	before := scopeFixtureSnapshot(t, raw)
	raw.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw = scopeRawDatabase(t, path)
	after := scopeFixtureSnapshot(t, raw)
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("migration rewrote report bodies, pinned fetches or published/history bytes")
	}
	var scope, integrity string
	if err := raw.QueryRow("SELECT acquisition_scope FROM articles WHERE id=?", domain.Hash(report.URL)).Scan(&scope); err != nil || scope != "" {
		t.Fatal("migration changed catalog identity or inferred ownership", scope, err)
	}
	if err := raw.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal("migration failed SQLite integrity", integrity, err)
	}
	rows, err := raw.Query("PRAGMA foreign_key_check")
	if err != nil || rows.Next() {
		t.Fatal("migration broke referenced reports/publications", err)
	}
	rows.Close()
	var firstVersion int
	if err := raw.QueryRow("PRAGMA schema_version").Scan(&firstVersion); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw = scopeRawDatabase(t, path)
	var reopenedVersion int
	if err := raw.QueryRow("PRAGMA schema_version").Scan(&reopenedVersion); err != nil || firstVersion != reopenedVersion {
		t.Fatal("ordinary reopen rebuilt schema/index", firstVersion, reopenedVersion, err)
	}
	if domain.JSONHash(after) != domain.JSONHash(scopeFixtureSnapshot(t, raw)) {
		t.Fatal("reopen altered migrated history")
	}
}

func TestSourceScopeMigrationForeignKeyFailureRollsBackTableAndIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-legacy.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(context.Background(), []domain.Article{article("https://example.com/rollback", "Migration rollback fixture report")}, now); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw := scopeRawDatabase(t, path)
	restoreLegacyArticleSchema(t, raw)
	if _, err := raw.Exec("INSERT INTO report_versions(report_id,version,data) VALUES('missing-report',1,'{}')"); err != nil {
		t.Fatal(err)
	}
	before := scopeFixtureSnapshot(t, raw)
	raw.Close()
	if db, err := store.Open(path); err == nil {
		db.Close()
		t.Fatal("migration accepted invalid foreign key")
	}
	raw = scopeRawDatabase(t, path)
	var definition string
	if err := raw.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name='articles'").Scan(&definition); err != nil || strings.Contains(definition, "acquisition_scope") || !strings.Contains(definition, "UNIQUE") {
		t.Fatal("failed migration replaced legacy article table", definition, err)
	}
	var legacy, scoped int
	if err := raw.QueryRow("SELECT count(*) FILTER(WHERE name='source_name'),count(*) FILTER(WHERE name='source_owner_name') FROM sqlite_master WHERE type='index'").Scan(&legacy, &scoped); err != nil || legacy != 1 || scoped != 0 {
		t.Fatal("failed migration replaced source-name index", legacy, scoped, err)
	}
	if domain.JSONHash(before) != domain.JSONHash(scopeFixtureSnapshot(t, raw)) {
		t.Fatal("failed migration changed evidence/history")
	}
}
