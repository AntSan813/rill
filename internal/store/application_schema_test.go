package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestApplicationOpenRejectsLegacySchemaBeforeWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE articles(id TEXT PRIMARY KEY,url TEXT UNIQUE NOT NULL,data TEXT NOT NULL);INSERT INTO articles VALUES('preserved','https://fixture.invalid','original bytes')`); err != nil {
		t.Fatal(err)
	}
	if app, err := OpenApplication(path); err == nil {
		app.Close()
		t.Fatal("nonadditive legacy migration ran at application startup")
	}
	var tables int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table'").Scan(&tables); err != nil || tables != 1 {
		t.Fatal("refusal changed schema", tables, err)
	}
	var data string
	if err := db.QueryRow("SELECT data FROM articles WHERE id='preserved'").Scan(&data); err != nil || data != "original bytes" {
		t.Fatal("refusal rewrote rows", data, err)
	}
}

func TestApplicationOpenRefusesPreCatalogEvidenceWithoutAChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imported.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(context.Background(), []domain.Article{{URL: "https://fixture.invalid/imported", Title: "An imported report", Publisher: "Fixture News", Excerpt: "Stored before a catalog was created.", PublishedAt: time.Now().UTC()}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if app, err := OpenApplication(path); err == nil {
		app.Close()
		t.Fatal("application startup would rewrite pre-catalog evidence")
	}
}

func TestApplicationOpenCreatesEmptyCoordinationTablesAndPreservesExistingRows(t *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "current.sqlite")
	blue, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	ctx := context.Background()
	channel, err := blue.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	if err := blue.EnsureCatalog(ctx, nil, 2, now); err != nil {
		t.Fatal(err)
	}
	if err := blue.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	// The connector adds JSON fields only. Standby startup must preserve every
	// current schema object exactly, including implicit indexes and root pages.
	beforeSchema := applicationSchemaSnapshot(t, blue.db)
	var before string
	if err := blue.db.QueryRow("SELECT data FROM channels WHERE id=?", channel.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	green, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	if afterSchema := applicationSchemaSnapshot(t, green.db); !reflect.DeepEqual(beforeSchema, afterSchema) {
		t.Fatal("standby startup changed sqlite_master or added schema objects", beforeSchema, afterSchema)
	}
	var after string
	if err := blue.db.QueryRow("SELECT data FROM channels WHERE id=?", channel.ID).Scan(&after); err != nil || before != after {
		t.Fatal("standby startup rewrote station", err)
	}
	for _, table := range []string{"background_leases", "work_claims", "production_capacity"} {
		var rows int
		if err := green.db.QueryRow("SELECT count(*) FROM " + table).Scan(&rows); err != nil || rows != 0 {
			t.Fatal("startup populated coordination state", table, rows, err)
		}
	}
}

type applicationSchemaObject struct {
	Kind, Name, Table string
	RootPage          int
	SQL               sql.NullString
}

func applicationSchemaSnapshot(t *testing.T, db *sql.DB) []applicationSchemaObject {
	t.Helper()
	rows, err := db.Query("SELECT type,name,tbl_name,rootpage,sql FROM sqlite_master ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []applicationSchemaObject
	for rows.Next() {
		var value applicationSchemaObject
		if err := rows.Scan(&value.Kind, &value.Name, &value.Table, &value.RootPage, &value.SQL); err != nil {
			t.Fatal(err)
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
