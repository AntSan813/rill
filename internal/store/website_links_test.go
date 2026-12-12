package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func websiteStore(t *testing.T) (*Store, domain.Source) {
	t.Helper()
	db, err := OpenApplication(filepath.Join(t.TempDir(), "website.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source, err := db.SaveSource(context.Background(), domain.Source{Name: "Website fixture", Kind: "website", URL: "https://website.example/news", Access: "public", Enabled: true, Website: &domain.WebsiteConfig{LinkPattern: "/news/*"}}, 0, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	return db, source
}

func TestWebsiteLinksReadUpsertAndListingIsolation(t *testing.T) {
	ctx := context.Background()
	db, source := websiteStore(t)
	rows, anyRows, err := db.WebsiteLinks(ctx, source.ID, source.URL, []string{"https://website.example/news/first"})
	if err != nil || anyRows || len(rows) != 0 {
		t.Fatalf("empty cache=%v any=%t err=%v", rows, anyRows, err)
	}
	firstSeen := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	row := domain.WebsiteLink{URL: "https://website.example/news/first", FirstSeen: firstSeen, Baseline: true, Status: "pending", Title: "Original hint"}
	if err := db.SaveWebsiteLinks(ctx, source.ID, source.URL, []domain.WebsiteLink{row}); err != nil {
		t.Fatal(err)
	}
	row.Status, row.Title, row.PublishedAt = "item", "Frozen page title", firstSeen.Add(-time.Hour)
	if err := db.SaveWebsiteLinks(ctx, source.ID, source.URL, []domain.WebsiteLink{row}); err != nil {
		t.Fatal(err)
	}
	rows, anyRows, err = db.WebsiteLinks(ctx, source.ID, source.URL, []string{row.URL})
	if err != nil || !anyRows || len(rows) != 1 || !reflect.DeepEqual(rows[row.URL], row) {
		t.Fatalf("upsert=%v any=%t err=%v", rows, anyRows, err)
	}
	for _, key := range []struct{ sourceID, listing string }{{source.ID, "https://website.example/other"}, {"another-source", source.URL}} {
		rows, anyRows, err = db.WebsiteLinks(ctx, key.sourceID, key.listing, []string{row.URL})
		if err != nil || anyRows || len(rows) != 0 {
			t.Fatalf("cache crossed source/listing: %+v any=%t err=%v", rows, anyRows, err)
		}
	}
	var raw string
	if err := db.db.QueryRow("SELECT data FROM website_links").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	if _, exists := fields["url"]; exists {
		t.Fatalf("URL duplicated into cache JSON: %s", raw)
	}
}

func TestWebsiteLinksLookupDoesNotReadHistory(t *testing.T) {
	ctx := context.Background()
	db, source := websiteStore(t)
	firstSeen := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	historical := domain.WebsiteLink{URL: "https://website.example/news/historical", FirstSeen: firstSeen, Baseline: true, Status: "pending"}
	current := domain.WebsiteLink{URL: "https://website.example/news/current", FirstSeen: firstSeen.Add(time.Hour), Status: "item", Title: "Current report"}
	if err := db.SaveWebsiteLinks(ctx, source.ID, source.URL, []domain.WebsiteLink{historical, current}); err != nil {
		t.Fatal(err)
	}
	// A malformed historical payload makes accidental loading observable;
	// neither the bounded read nor its baseline check may decode this row.
	if _, err := db.db.ExecContext(ctx, "UPDATE website_links SET data='invalid fixture JSON' WHERE source_id=? AND listing_url=? AND url=?", source.ID, source.URL, historical.URL); err != nil {
		t.Fatal(err)
	}
	for _, urls := range [][]string{nil, {"https://website.example/news/new"}, {current.URL}} {
		rows, anyRows, err := db.WebsiteLinks(ctx, source.ID, source.URL, urls)
		want := 0
		if len(urls) == 1 && urls[0] == current.URL {
			want = 1
		}
		if err != nil || !anyRows || len(rows) != want {
			t.Fatalf("current urls=%v rows=%+v any=%t err=%v", urls, rows, anyRows, err)
		}
		if want == 1 && !reflect.DeepEqual(rows[current.URL], current) {
			t.Fatalf("current row changed: %+v", rows[current.URL])
		}
	}
	if _, _, err := db.WebsiteLinks(ctx, source.ID, source.URL, []string{historical.URL}); err == nil {
		t.Fatal("a selected corrupt row must still report its decoding failure")
	}
}

func TestWebsiteLinksBatchRollsBackOnInvalidRecord(t *testing.T) {
	db, source := websiteStore(t)
	now := time.Now().UTC()
	valid := domain.WebsiteLink{URL: "https://website.example/news/valid", FirstSeen: now, Status: "pending"}
	invalid := valid
	invalid.URL = "https://website.example/news/invalid"
	invalid.PublishedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.SaveWebsiteLinks(context.Background(), source.ID, source.URL, []domain.WebsiteLink{valid, invalid}); err == nil {
		t.Fatal("invalid JSON date was saved")
	}
	rows, anyRows, err := db.WebsiteLinks(context.Background(), source.ID, source.URL, []string{valid.URL, invalid.URL})
	if err != nil || anyRows || len(rows) != 0 {
		t.Fatalf("partial cache batch persisted: %v any=%t err=%v", rows, anyRows, err)
	}
}

func TestWebsiteConnectionHourlyFloorIncludesCatalog(t *testing.T) {
	db, source := websiteStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Website topic", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	connection := domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: domain.WebsiteMinIntervalMinutes - 1, Enabled: true}
	if _, err := db.SaveConnection(ctx, connection, 0, now); err == nil || !strings.Contains(err.Error(), "at least") {
		t.Fatalf("website floor accepted short interval: %v", err)
	}
	connection.IntervalMinutes = domain.WebsiteMinIntervalMinutes
	if _, err := db.SaveConnection(ctx, connection, 0, now); err != nil {
		t.Fatalf("website minimum interval rejected: %v", err)
	}
}

type websiteSchemaEntry struct{ kind, name, table, sql string }

func websiteSchema(t *testing.T, db *sql.DB) []websiteSchemaEntry {
	t.Helper()
	rows, err := db.Query("SELECT type,name,tbl_name,sql FROM sqlite_master WHERE tbl_name<>'website_links' ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []websiteSchemaEntry
	for rows.Next() {
		var entry websiteSchemaEntry
		var definition sql.NullString
		if err := rows.Scan(&entry.kind, &entry.name, &entry.table, &definition); err != nil {
			t.Fatal(err)
		}
		entry.sql = definition.String
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func websiteTableRows(t *testing.T, db *sql.DB, schema []websiteSchemaEntry) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, entry := range schema {
		if entry.kind != "table" {
			continue
		}
		rows, err := db.Query(`SELECT * FROM "` + entry.name + `" ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var all [][]any
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			for i, value := range values {
				if raw, ok := value.([]byte); ok {
					values[i] = string(raw)
				}
			}
			all = append(all, values)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		raw, err := json.Marshal(all)
		if err != nil {
			t.Fatal(err)
		}
		result[entry.name] = string(raw)
	}
	return result
}

func TestWebsiteSchemaIsAdditiveAndPreservesAllExistingSQLAndRows(t *testing.T) {
	// PR B changes no existing schema definitions. Reconstruct the current main
	// schema by omitting only the new table, without dropping any fixture object.
	referencePath := filepath.Join(t.TempDir(), "schema-reference.sqlite")
	reference, err := OpenApplication(referencePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reference.Close()
	legacySchema := websiteSchema(t, reference.db)
	path := filepath.Join(t.TempDir(), "main-schema.sqlite")
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	legacy.SetMaxOpenConns(1)
	creation := append([]websiteSchemaEntry(nil), legacySchema...)
	sort.SliceStable(creation, func(i, j int) bool { return creation[i].kind == "table" && creation[j].kind != "table" })
	for _, entry := range creation {
		if entry.sql == "" || strings.HasPrefix(entry.name, "sqlite_") {
			continue
		}
		if _, err := legacy.Exec(entry.sql); err != nil {
			t.Fatalf("legacy schema %s: %v", entry.name, err)
		}
	}
	// A main-binary-created database already has its persistent default policy
	// rows. Preserve those exact bytes too, rather than testing first-run seeding.
	if _, err := legacy.Exec("ATTACH DATABASE ? AS website_reference", referencePath); err != nil {
		t.Fatal(err)
	}
	for _, entry := range legacySchema {
		if entry.kind == "table" && !strings.HasPrefix(entry.name, "sqlite_") {
			if _, err := legacy.Exec(`INSERT INTO "` + entry.name + `" SELECT * FROM website_reference."` + entry.name + `"`); err != nil {
				t.Fatalf("legacy initial rows %s: %v", entry.name, err)
			}
		}
	}
	if _, err := legacy.Exec("DETACH DATABASE website_reference"); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO catalog_meta(id) VALUES(1); INSERT INTO sources(id,version,data) VALUES('legacy-rss',3,'{"id":"legacy-rss","version":3,"name":"Existing RSS","kind":"rss","url":"https://fixture.example/rss","access":"public","enabled":true}'); CREATE INDEX fixture_legacy_source_version ON sources(version); CREATE VIEW fixture_legacy_source_view AS SELECT id,version,data FROM sources; CREATE TRIGGER fixture_legacy_source_trigger AFTER INSERT ON sources BEGIN SELECT NEW.id; END;`); err != nil {
		t.Fatal(err)
	}
	beforeSchema := websiteSchema(t, legacy)
	beforeRows := websiteTableRows(t, legacy, beforeSchema)
	current, err := OpenApplication(path)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	afterSchema := websiteSchema(t, current.db)
	afterRows := websiteTableRows(t, current.db, afterSchema)
	if !reflect.DeepEqual(beforeSchema, afterSchema) {
		t.Fatal("Website startup changed a pre-existing table/index/trigger/view SQL string")
	}
	if !reflect.DeepEqual(beforeRows, afterRows) {
		for table, before := range beforeRows {
			if afterRows[table] != before {
				t.Errorf("table %s changed: before=%s after=%s", table, before, afterRows[table])
			}
		}
		t.Fatal("Website startup changed existing rows")
	}
	var newRows int
	if err := current.db.QueryRow("SELECT count(*) FROM website_links").Scan(&newRows); err != nil || newRows != 0 {
		t.Fatalf("new table rows=%d err=%v", newRows, err)
	}
	var integrity string
	if err := current.db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("fixture integrity=%s err=%v", integrity, err)
	}
}
