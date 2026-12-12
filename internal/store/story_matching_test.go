package store_test

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestStoryMatchingOpenOnlyAddsEmptyTable(t *testing.T) {
	// Remove only the new table from a disposable fixture to represent the
	// previous artifact; the fixture preserves every existing SQL definition.
	path := t.TempDir() + "/old.sqlite"
	old, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Import(context.Background(), []domain.Article{article("https://example.com/saved-matching-evidence", "Existing matching evidence remains intact")}, now); err != nil {
		t.Fatal(err)
	}
	old.Close()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.Exec("DROP TABLE story_match_decisions"); err != nil {
		t.Fatal(err)
	}
	before := playerStyleDatabaseSnapshot(t, raw)
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Close()
	after := playerStyleDatabaseSnapshot(t, raw)
	key := playerStyleSchemaObject{kind: "table", name: "story_match_decisions"}
	definition, ok := after.schema[key]
	if !ok || definition.String != "CREATE TABLE story_match_decisions(article_id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL, data TEXT NOT NULL)" || len(after.rows[key.name]) != 0 {
		t.Fatal("matching table was not created empty", definition, after.rows[key.name])
	}
	delete(after.schema, key)
	index := playerStyleSchemaObject{kind: "index", name: "sqlite_autoindex_story_match_decisions_1"}
	if definition, ok := after.schema[index]; !ok || definition.Valid {
		t.Fatal("unexpected matching primary-key index", definition)
	}
	delete(after.schema, index)
	delete(after.rows, key.name)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("startup changed existing table SQL or rows")
	}
}
