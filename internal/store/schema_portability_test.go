package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

var schemaSQLTokens = regexp.MustCompile(`(?s)'(?:''|[^'])*'|--[^\n]*|/\*.*?\*/|"(?:""|[^"])*"|` + "`(?:``|[^`])*`" + `|\[[^\]]*\]|[a-zA-Z_][a-zA-Z_0-9]*|[^\s]`)

var unstableSchemaFunctions = strings.Fields(`julianday datetime date time strftime unixepoch timediff
random randomblob changes total_changes last_insert_rowid current_timestamp current_date current_time
sqlite_version sqlite_source_id sqlite_compileoption_get sqlite_compileoption_used load_extension`)

// The October 18, 2026 promotion failed because Go and host Python SQLite
// evaluated julianday(timestamp) differently in report_capture_checked_at.
// Schema expressions must survive both engines; stored JSON extraction and
// plain columns remain safe without interpreting dates or process state.
func schemaFunctionViolations(ddl string, registered map[string]bool) []string {
	banned := map[string]bool{}
	for _, name := range unstableSchemaFunctions {
		banned[name] = true
	}
	for name := range registered {
		banned[name] = true
	}
	tokens := schemaSQLTokens.FindAllString(ddl, -1)
	var sqlTokens []string
	for _, token := range tokens {
		if strings.HasPrefix(token, "'") || strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") {
			continue
		}
		sqlTokens = append(sqlTokens, strings.ToLower(token))
	}
	declarations := map[int]bool{}
	objectName := func(index int) int {
		declarations[index] = true
		if index+1 < len(sqlTokens) && sqlTokens[index+1] == "." {
			declarations[index+2] = true
			return index + 3
		}
		return index + 1
	}
	// Only the CREATE prefix declares an object (and ON a table for indexes).
	// An ON in a view's JOIN condition introduces an expression instead.
	position := 1
	for position < len(sqlTokens) && (sqlTokens[position] == "temp" || sqlTokens[position] == "temporary" || sqlTokens[position] == "unique" || sqlTokens[position] == "virtual") {
		position++
	}
	if len(sqlTokens) > 0 && sqlTokens[0] == "create" && position < len(sqlTokens) && (sqlTokens[position] == "table" || sqlTokens[position] == "index" || sqlTokens[position] == "view" || sqlTokens[position] == "trigger") {
		kind := sqlTokens[position]
		position++
		if position+2 < len(sqlTokens) && sqlTokens[position] == "if" && sqlTokens[position+1] == "not" && sqlTokens[position+2] == "exists" {
			position += 3
		}
		position = objectName(position)
		if kind == "index" && position < len(sqlTokens) && sqlTokens[position] == "on" {
			objectName(position + 1)
		}
	}
	var violations []string
	for i, token := range sqlTokens {
		quoted := strings.ContainsAny(token[:1], "\"`[")
		name := token
		if quoted {
			name = strings.ReplaceAll(token[1:len(token)-1], token[:1]+token[:1], token[:1])
		}
		call := i+1 < len(sqlTokens) && sqlTokens[i+1] == "("
		if banned[name] && !declarations[i] && (call || !quoted && strings.HasPrefix(name, "current_")) {
			violations = append(violations, name)
		}
	}
	return violations
}

func schemaPortabilityErrors(ctx context.Context, db *sql.Conn) ([]string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA function_list")
	if err != nil {
		return nil, err
	}
	registered := map[string]bool{}
	for rows.Next() {
		var name, kind, encoding string
		var builtin, arguments, flags int
		if err := rows.Scan(&name, &builtin, &kind, &encoding, &arguments, &flags); err != nil {
			rows.Close()
			return nil, err
		}
		if builtin == 0 || kind == "s" && flags&0x800 == 0 {
			registered[strings.ToLower(name)] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, "SELECT type,name,sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var kind, name, ddl string
		if err := rows.Scan(&kind, &name, &ddl); err != nil {
			return nil, err
		}
		for _, function := range schemaFunctionViolations(ddl, registered) {
			violations = append(violations, kind+" "+name+": "+function)
		}
	}
	return violations, rows.Err()
}

func TestSchemaUsesPortableSQL(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "schema.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.EnsureListenerSchema(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	connection, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	for table, wantIndexes := range map[string]int{"listener_plays": 5, "listener_activity_hours": 1, "client_errors": 2} {
		var tables, indexes int
		if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&tables); err != nil || tables != 1 {
			t.Fatal("telemetry table absent from portability check", table, tables, err)
		}
		if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name=? AND sql IS NOT NULL", table).Scan(&indexes); err != nil || indexes != wantIndexes {
			t.Fatal("telemetry index set changed", table, indexes, wantIndexes, err)
		}
	}
	var skipTable, skipIndexes int
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='listener_segment_skips'").Scan(&skipTable); err != nil || skipTable != 1 {
		t.Fatalf("skip table absent from portability check: count=%d err=%v", skipTable, err)
	}
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='listener_segment_skips' AND sql IS NOT NULL").Scan(&skipIndexes); err != nil || skipIndexes != 1 {
		t.Fatalf("skip table must add exactly the approved time index: count=%d err=%v", skipIndexes, err)
	}
	var waitTable, waitIndexes int
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='listener_playback_waits'").Scan(&waitTable); err != nil || waitTable != 1 {
		t.Fatalf("wait table absent from portability check: count=%d err=%v", waitTable, err)
	}
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='listener_playback_waits' AND sql IS NOT NULL").Scan(&waitIndexes); err != nil || waitIndexes != 1 {
		t.Fatalf("wait table must add exactly the approved kind/time index: count=%d err=%v", waitIndexes, err)
	}
	for name, want := range map[string]string{
		"insight_article_scope":    "CREATE INDEX insight_article_scope ON articles(id,acquisition_scope)",
		"insight_report_retrieved": "CREATE INDEX insight_report_retrieved ON report_versions(json_extract(data,'$.retrieved_at'))",
		"insight_skip_time":        "CREATE INDEX insight_skip_time ON listener_segment_skips(skipped_at)",
		"insight_wait_time":        "CREATE INDEX insight_wait_time ON listener_playback_waits(kind,waited_at)",
	} {
		var ddl string
		if err := connection.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='index' AND name=?", name).Scan(&ddl); err != nil || ddl != want {
			t.Fatalf("approved plain-column index %s changed: got %q, want %q, err=%v", name, ddl, want, err)
		}
	}
	var briefTable, briefIndexes int
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='station_brief_revisions'").Scan(&briefTable); err != nil || briefTable != 1 {
		t.Fatalf("brief revisions absent from portability check: count=%d err=%v", briefTable, err)
	}
	if err := connection.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='station_brief_revisions' AND sql IS NOT NULL").Scan(&briefIndexes); err != nil || briefIndexes != 0 {
		t.Fatalf("brief revisions must use only their primary-key index: count=%d err=%v", briefIndexes, err)
	}
	violations, err := schemaPortabilityErrors(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("schema depends on SQLite version or application functions:\n%s", strings.Join(violations, "\n"))
	}
}

func TestSchemaPortabilityRejectsUnstableExpressions(t *testing.T) {
	for _, function := range unstableSchemaFunctions {
		if got := schemaFunctionViolations("CREATE VIEW bad AS SELECT "+function+"(value)", nil); len(got) != 1 {
			t.Errorf("unstable function %s accepted: %v", function, got)
		}
	}
	for _, ddl := range []string{
		`CREATE INDEX report_capture_checked_at ON report_versions(julianday(json_extract(data,'$.fuller_evidence.checked_at'))) WHERE json_type(data,'$.fuller_evidence')='object'`,
		`CREATE VIEW dates AS SELECT datetime('now')`,
		`CREATE TRIGGER changed AFTER INSERT ON reports BEGIN SELECT changes(); END`,
		`CREATE TABLE generated(value TEXT, day TEXT GENERATED ALWAYS AS (date(value)))`,
		`CREATE TABLE checked(value INTEGER CHECK(value < random()))`,
		`CREATE VIEW clock AS SELECT CURRENT_TIMESTAMP`,
		`CREATE INDEX quoted ON reports("julianday"(value))`,
		`CREATE VIEW clock AS SELECT "current_timestamp", CURRENT_DATE, CURRENT_TIME, random /* comment */ (), 'date()'`,
		`CREATE VIEW custom AS SELECT application_clock()`,
	} {
		t.Run(ddl, func(t *testing.T) {
			if len(schemaFunctionViolations(ddl, map[string]bool{"application_clock": true})) == 0 {
				t.Fatal("unstable schema expression accepted")
			}
		})
	}
	if got := schemaFunctionViolations(`CREATE INDEX safe ON reports(json_extract(data,'$.time(random())')) /* date() */ WHERE json_type(data,'$.capture')='object' -- time()
`, nil); len(got) != 0 {
		t.Fatal("stored text or comments treated as SQL", got)
	}
}

func TestSchemaPortabilityIgnoresQuotedIdentifiersAndLiterals(t *testing.T) {
	for _, ddl := range []string{
		`CREATE TABLE safe("current_timestamp" TEXT, "date" TEXT)`,
		"CREATE INDEX safe ON reports(`current_date`, [current_time])",
		`CREATE TABLE "current_timestamp"("random" TEXT)`,
		`CREATE TABLE IF NOT EXISTS main."current_timestamp"("date" TEXT)`,
		`CREATE INDEX "random" ON "date"("current_timestamp")`,
		"CREATE VIEW safe AS SELECT 'it''s current_timestamp random()', \"escaped\"\"current_date\", `escaped``current_time` /* current_timestamp */ -- random()\n",
	} {
		t.Run(ddl, func(t *testing.T) {
			if got := schemaFunctionViolations(ddl, map[string]bool{"application_clock": true}); len(got) != 0 {
				t.Fatal("quoted identifier or literal treated as a function", got)
			}
		})
	}
}

func TestSchemaPortabilityRejectsQuotedFunctionCalls(t *testing.T) {
	for _, name := range []string{"julianday", "current_timestamp", "application_clock"} {
		for _, quoted := range []string{`"` + name + `"`, "`" + name + "`", "[" + name + "]"} {
			t.Run(quoted, func(t *testing.T) {
				got := schemaFunctionViolations("CREATE VIEW bad AS SELECT "+quoted+" /* comment */ (value)", map[string]bool{"application_clock": true})
				if len(got) != 1 || got[0] != name {
					t.Fatal("quoted function call bypassed guard", got)
				}
			})
		}
	}
}

func TestSchemaPortabilityRejectsViewJoinFunctions(t *testing.T) {
	for _, expression := range []string{"random()", `"random"()`} {
		got := schemaFunctionViolations("CREATE VIEW bad AS SELECT a.value FROM reports a JOIN reports b ON "+expression+" > 0", nil)
		if len(got) != 1 || got[0] != "random" {
			t.Errorf("join function bypassed guard: %s: %v", expression, got)
		}
	}
}

func TestSchemaPortabilityRejectsRegisteredFunctions(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	connection, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("application_clock", func(value string) string { return value }, true)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.ExecContext(ctx, "CREATE TABLE values_table(value TEXT); CREATE INDEX custom ON values_table(application_clock(value))"); err != nil {
		t.Fatal(err)
	}
	violations, err := schemaPortabilityErrors(ctx, connection)
	if err != nil || len(violations) != 1 || !strings.Contains(violations[0], "application_clock") {
		t.Fatal("application SQL function accepted in persisted schema", violations, err)
	}
}
