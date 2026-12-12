package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestSourceItemsSinceWindowOrderAndScope(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "source-activity.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	source := func(name, owner string) domain.Source {
		t.Helper()
		value, err := db.SaveSource(ctx, domain.Source{Name: name, OwnerID: owner, Kind: "rss", URL: "https://" + name + ".example/feed", Access: "public", Enabled: true}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	catalog, owned, foreign := source("catalog", ""), source("owned", "alice"), source("foreign", "bob")
	add := func(source domain.Source, id, scope string, publishedAt time.Time) {
		t.Helper()
		article := domain.Article{ID: id, URL: "https://reports.example/" + id, Title: id, AcquisitionScope: scope, PublishedAt: publishedAt}
		raw, err := json.Marshal(article)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", id, scope, article.URL, raw); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, "INSERT INTO source_reports(source_id,report_id) VALUES(?,?)", source.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	since := now.Add(-30 * 24 * time.Hour)
	add(catalog, "catalog-boundary", "", since)
	add(catalog, "catalog-old", "", since.Add(-time.Second))
	add(catalog, "catalog-whole", "", now)
	add(catalog, "catalog-fraction", "", now.Add(time.Nanosecond))
	add(catalog, "catalog-cross-scope", "alice", now)
	add(owned, "owned-current", "alice", now)
	add(owned, "owned-catalog-scope", "", now)
	add(owned, "owned-foreign-scope", "bob", now)
	add(foreign, "foreign-current", "bob", now)
	before := sourceActivityStoreSnapshot(t, db)
	values, err := db.SourceItemsSince(ctx, []string{owned.ID, catalog.ID}, since)
	if err != nil {
		t.Fatal(err)
	}
	bySource := map[string][]SourceItem{}
	for _, item := range values {
		bySource[item.SourceID] = append(bySource[item.SourceID], item)
	}
	if len(values) != 4 || len(bySource[foreign.ID]) != 0 || len(bySource[catalog.ID]) != 3 || len(bySource[owned.ID]) != 1 {
		t.Fatalf("window/visibility/acquisition-scope leak: %+v", values)
	}
	for i, title := range []string{"catalog-fraction", "catalog-whole", "catalog-boundary"} {
		if bySource[catalog.ID][i].Title != title {
			t.Fatalf("source items not newest first, including fractional seconds: %+v", bySource[catalog.ID])
		}
	}
	if bySource[owned.ID][0].Title != "owned-current" {
		t.Fatalf("owner scope was not retained: %+v", bySource[owned.ID])
	}
	if after := sourceActivityStoreSnapshot(t, db); after != before {
		t.Fatal("reading activity changed schema or rows")
	}
}

func sourceActivityStoreSnapshot(t *testing.T, db *Store) string {
	t.Helper()
	// A single connection makes total_changes sensitive to writes during the read.
	db.db.SetMaxOpenConns(1)
	var schema, rows string
	var writes int64
	if err := db.db.QueryRow("SELECT group_concat(coalesce(sql,''),'|') FROM (SELECT sql FROM sqlite_master ORDER BY name)").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRow("SELECT group_concat(data,'|') FROM (SELECT data FROM articles UNION ALL SELECT data FROM sources ORDER BY data)").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRow("SELECT total_changes()").Scan(&writes); err != nil {
		t.Fatal(err)
	}
	return schema + rows + strconv.FormatInt(writes, 10)
}

func TestSourceItemsSinceEmptyIDs(t *testing.T) {
	// No IDs means no query, including on an unavailable database.
	var db Store
	values, err := db.SourceItemsSince(context.Background(), nil, time.Time{})
	if err != nil || len(values) != 0 || values == nil {
		t.Fatalf("empty IDs = %+v, %v", values, err)
	}
}
