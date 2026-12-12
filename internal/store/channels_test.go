package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestStationSettingsPersistIndependentlyAndRejectStaleSaves(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	other := domain.DefaultChannel()
	other.ID = "other-station"
	if _, err = db.EnsureChannel(ctx, other); err != nil {
		t.Fatal(err)
	}
	owned := domain.DefaultChannel()
	owned.ID, owned.Name, owned.OwnerID, owned.Visibility = "owned-station", "Research room", "alice", "community"
	owned.SourceIDs = []string{}
	owned.CreatedAt = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	owned.Hosts[0].Name, owned.Hosts[0].Personality = "Nora", "Warm, direct and curious."
	if _, err = db.CreateChannel(ctx, owned); err != nil {
		t.Fatal(err)
	}
	first.Hosts[0].Voice = "Sulafat"
	first.Hosts[0].Delivery = "A gentle conversational delivery."
	saved, err := db.SaveChannel(ctx, first, first.SettingsVersion)
	if err != nil || saved.SettingsVersion != 2 {
		t.Fatalf("save failed: %v", err)
	}
	if _, err = db.SaveChannel(ctx, first, first.SettingsVersion); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale save overwrote station settings")
	}
	db.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reloaded, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil || reloaded.Hosts[0].Voice != "Sulafat" || reloaded.Hosts[0].Delivery != saved.Hosts[0].Delivery || reloaded.SettingsVersion != 2 {
		t.Fatal("startup defaults replaced saved settings")
	}
	unaffected, err := db.Channel(ctx, other.ID)
	if err != nil || unaffected.Hosts[0].Voice != other.Hosts[0].Voice || unaffected.SettingsVersion != 1 {
		t.Fatal("editing one station changed another")
	}
	directory, err := db.Channels(ctx)
	if err != nil || len(directory) != 3 {
		t.Fatal("station directory did not survive restart")
	}
	reloadedOwned, err := db.Channel(ctx, owned.ID)
	if err != nil || reloadedOwned.OwnerID != "alice" || reloadedOwned.Visibility != "community" || reloadedOwned.SourceIDs == nil || !reloadedOwned.CreatedAt.Equal(owned.CreatedAt) || reloadedOwned.Hosts[0].Name != "Nora" || reloadedOwned.Hosts[0].Personality != owned.Hosts[0].Personality {
		t.Fatal("ownership, explicit empty sources, timestamps or host character did not persist")
	}
	if reloaded.OwnerID != "system" || reloaded.Visibility != "public" {
		t.Fatal("legacy/default station lost its public system ownership")
	}
}
