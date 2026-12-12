package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

func TestStationProducerRefreshesOtherProcessSavesWithoutRegressing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stations.sqlite")
	blue, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	green, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	ctx := context.Background()
	primary, err := blue.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	secondary := primary
	secondary.ID = "second-slot-station"
	secondary, err = blue.EnsureChannel(ctx, secondary)
	if err != nil {
		t.Fatal(err)
	}
	service := &Server{Store: green, Producer: &editorial.Producer{Store: green, Channel: primary}}
	for _, original := range []domain.Channel{primary, secondary} {
		cached, err := service.channelProducer(ctx, original.ID)
		if err != nil {
			t.Fatal(err)
		}
		save := original
		save.Name = "Saved while another slot was live"
		changed, err := blue.SaveChannel(ctx, save, original.SettingsVersion)
		if err != nil {
			t.Fatal(err)
		}
		refreshed, err := service.channelProducer(ctx, original.ID)
		if err != nil {
			t.Fatal(err)
		}
		if refreshed != cached || refreshed.SnapshotChannel().Name != changed.Name || refreshed.SnapshotChannel().SettingsVersion != changed.SettingsVersion {
			t.Fatal("slot retained stale station settings")
		}
		refreshed.RefreshChannel(original)
		if refreshed.SnapshotChannel().SettingsVersion != changed.SettingsVersion {
			t.Fatal("late read regressed a newer station save")
		}
	}
}
