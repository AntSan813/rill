package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

func TestOwnerProvenanceMigrationDoesNotClaimExistingMappedSession(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-listening.sqlite")
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE listener_sessions(listener_id TEXT NOT NULL,session_id TEXT NOT NULL,station_id TEXT,started_at TEXT NOT NULL,updated_at TEXT NOT NULL,listened_ms INTEGER NOT NULL,ended INTEGER NOT NULL,PRIMARY KEY(listener_id,session_id));
INSERT INTO listener_sessions VALUES('mapped-listener','old-session',NULL,'2026-10-03T12:00:00Z','2026-10-03T12:01:00Z',60000,1);`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service := &auth.Service{Repository: db}
	account, err := service.CreateAccount(ctx, "migration-fixture", "listener", "mapped-listener")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetAccountTestTraffic(ctx, account.AccountID, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.EnsureListenerSchema(ctx, time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	var principal sql.NullString
	var ms int64
	var test, ended bool
	err = db.db.QueryRowContext(ctx, "SELECT account_id,test_traffic,listened_ms,ended FROM listener_sessions WHERE listener_id='mapped-listener' AND session_id='old-session'").Scan(&principal, &test, &ms, &ended)
	if err != nil || principal.Valid || test || ms != 60000 || !ended {
		t.Fatal("migration claimed or rewrote old session", principal, test, ms, ended, err)
	}
}
