package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type waitingWriter struct {
	started chan struct{}
	release chan struct{}
}

func (p *waitingWriter) Info() providers.Info {
	return providers.Info{Name: "waiting-fixture", Mode: "preview"}
}
func (p *waitingWriter) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
	}
	return (providers.Preview{}).GenerateJSON(ctx, r)
}

func TestVoiceSaveDuringProductionCannotPublishObsoleteCast(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	importAll(t, db, source("voice-settings", "A fictional AI research story"))
	old, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	report := source("voice-settings", "A fictional AI research story")
	report.Excerpt = "A changed model architecture is now reported."
	importAll(t, db, report)
	writer := &waitingWriter{started: make(chan struct{}, 1), release: make(chan struct{})}
	p.Text = writer
	done := make(chan error, 1)
	go func() { _, err := prepareTestShow(p, ctx, 1); done <- err }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("producer did not begin")
	}
	channel := p.SnapshotChannel()
	channel.Hosts[0].Voice = "Sulafat"
	channel.Hosts[0].Delivery = "A warmer voice."
	p.SetChannel(channel)
	copy := p.SnapshotChannel()
	copy.Hosts[0].Voice = "accidental-mutation"
	if p.SnapshotChannel().Hosts[0].Voice != "Sulafat" {
		t.Fatal("snapshot aliased mutable configuration")
	}
	close(writer.release)
	select {
	case err := <-done:
		if !errors.Is(err, editorial.ErrChannelChanged) {
			t.Fatalf("old cast was published: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("producer did not finish")
	}
	retained, _ := db.LatestShow(ctx, channel.ID)
	if retained.ID != old.ID {
		t.Fatal("in-flight generation replaced current show after a voice save")
	}
	fresh, err := prepareTestShow(p, ctx, 1)
	if err != nil || fresh.Hosts[0].Voice != "Sulafat" {
		t.Fatal("next edition did not use new voices")
	}
	history, _ := db.Show(ctx, old.ID)
	segment, _ := db.Segment(ctx, old.Items[0].SegmentID)
	if history.Hosts[0].Voice != old.Hosts[0].Voice || segment.Hosts[0].Voice != old.Hosts[0].Voice {
		t.Fatal("historical cast was changed")
	}
}
