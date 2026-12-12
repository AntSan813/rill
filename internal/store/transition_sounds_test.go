package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestTransitionSoundsPreserveStartupSchemaAndLegacyRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "main.sqlite")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	fixture, err := os.ReadFile("testdata/player_styles_main.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(ctx, string(fixture)); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(ctx, `CREATE TABLE listener_player_styles(listener_id TEXT PRIMARY KEY, player_style TEXT NOT NULL);
INSERT INTO listener_preferences VALUES('alice',4,'["ai-tech"]',1.25,0.4,'cue');
INSERT INTO listener_preferences VALUES('bob',7,'[]',1.5,0.6,'host');
INSERT INTO listener_player_styles VALUES('alice','atlas');`); err != nil {
		t.Fatal(err)
	}
	before := playerStyleDatabaseSnapshot(t, raw)
	for range 2 {
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.EnsureListenerSchema(ctx, now); err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct {
			listener, style string
			version         int
		}{{"alice", "station", 4}, {"bob", "host", 7}, {"new", "station", 0}} {
			value, err := db.ListenerPreferences(ctx, input.listener)
			if err != nil || value.TransitionStyle != input.style || value.PlayerStyle != "station" || value.Version != input.version {
				t.Fatal("read-time compatibility failed", value, err)
			}
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		assertPlayerStyleSchemaAddition(t, before, playerStyleDatabaseSnapshot(t, raw), true)
	}
	t.Logf("preserved all %d tables and %d schema objects across startup and reads", len(before.rows), len(before.schema))
}

func TestTransitionSoundPreferencesMergeAndPersist(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "listeners.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err = db.EnsureChannel(ctx, domain.DefaultChannel()); err != nil {
		t.Fatal(err)
	}
	volume, rate, player := .4, 1.25, "disc"
	favorites := []string{"ai-tech"}
	value, err := db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume, PlaybackRate: &rate, PlayerStyle: &player, FavoriteStationIDs: &favorites})
	if err != nil {
		t.Fatal(err)
	}
	for _, sound := range append([]string{"station", "cue"}, domain.TransitionSoundIDs...) {
		saved, err := db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{TransitionStyle: &sound})
		if err != nil || saved.TransitionStyle != domain.NormalizeTransitionStyle(sound) || saved.Version != value.Version+1 || saved.Volume != volume || saved.PlaybackRate != rate || saved.PlayerStyle != player || !reflect.DeepEqual(saved.FavoriteStationIDs, favorites) {
			t.Fatal("transition save lost another preference", saved, err)
		}
		value = saved
	}
	volume = .65
	value, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{Volume: &volume})
	if err != nil || value.TransitionStyle != "host" {
		t.Fatal("unrelated save erased host choice", value, err)
	}
	read, err := db.ListenerPreferences(ctx, "alice")
	if err != nil || !reflect.DeepEqual(read, value) {
		t.Fatal("override was not persisted", read, err)
	}
	for _, sound := range []string{"", "missing", "Chime", " classic "} {
		if _, err = db.SaveListenerPreferences(ctx, "alice", store.ListenerPreferencePatch{TransitionStyle: &sound}); err == nil {
			t.Fatal("invalid transition accepted", sound)
		}
	}
	other, err := db.ListenerPreferences(ctx, "bob")
	if err != nil || other.Version != 0 || other.TransitionStyle != "station" {
		t.Fatal("save crossed listener identity", other, err)
	}
}
