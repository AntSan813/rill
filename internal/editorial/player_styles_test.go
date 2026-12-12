package editorial

import (
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestPlayerStyleSnapshotsDoNotShareMutableSettings(t *testing.T) {
	style := "disc"
	channel := domain.DefaultChannel()
	channel.PlayerStyle = &style
	p := &Producer{}
	p.SetChannel(channel)
	style = "neon"
	snapshot := p.SnapshotChannel()
	if snapshot.PlayerStyle == nil || *snapshot.PlayerStyle != "disc" {
		t.Fatal("caller changed the producer's saved default")
	}
	*snapshot.PlayerStyle = "lines"
	if got := p.SnapshotChannel(); got.PlayerStyle == nil || *got.PlayerStyle != "disc" {
		t.Fatal("snapshot changed live station settings")
	}
}
