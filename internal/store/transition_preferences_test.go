package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"github.com/AntSan813/rill/internal/store"
)

func TestTransitionPreferenceMigrationPreservesSavedSettingsAndConcurrentPatches(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old-listeners.sqlite")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE listener_preferences(listener_id TEXT PRIMARY KEY, version INTEGER NOT NULL, favorite_stations TEXT NOT NULL, playback_rate REAL NOT NULL, volume REAL NOT NULL); INSERT INTO listener_preferences VALUES('alice',4,'["ai-tech"]',1.25,0.4);`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var callers sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			errs <- db.EnsureListenerSchema(ctx, now)
		}()
	}
	callers.Wait()
	for range 4 {
		if err = <-errs; err != nil {
			t.Fatal("concurrent existing schema migration failed", err)
		}
	}
	initial, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || initial.Version != 4 || initial.TransitionStyle != "station" || initial.PlaybackRate != 1.25 || initial.Volume != .4 || len(initial.FavoriteStationIDs) != 1 {
		t.Fatal("migration rewrote existing listener settings", initial, err)
	}
	style, volume := "host", .65
	for _, patch := range []store.ListenerPreferencePatch{{TransitionStyle: &style}, {Volume: &volume}} {
		callers.Add(1)
		go func(patch store.ListenerPreferencePatch) {
			defer callers.Done()
			_, err := db.SaveListenerPreferences(ctx, "alice", patch)
			errs <- err
		}(patch)
	}
	callers.Wait()
	for range 2 {
		if err = <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	value, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || value.Version != 6 || value.TransitionStyle != "host" || value.Volume != volume || value.PlaybackRate != initial.PlaybackRate || len(value.FavoriteStationIDs) != 1 {
		t.Fatal("partial saves or restart lost a listener preference", value, err)
	}
	other, err := db.ListenerPreferences(ctx, "bob")
	if err != nil || other.TransitionStyle != "station" {
		t.Fatal("other listeners did not follow the station default")
	}
}
