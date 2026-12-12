package audio

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type backgroundLegacySpeech struct {
	started  chan string
	canceled chan string
	release  chan struct{}
	a, b     atomic.Int32
}

func (*backgroundLegacySpeech) Info() providers.Info {
	return providers.Info{Name: "local-legacy-fixture", Mode: "generated"}
}
func (p *backgroundLegacySpeech) Synthesize(ctx context.Context, request providers.SpeechRequest) (providers.Audio, error) {
	p.started <- request.Text
	if request.Text == "Optional A" {
		p.a.Add(1)
		select {
		case <-ctx.Done():
			p.canceled <- request.Text
			return providers.Audio{}, ctx.Err()
		case <-p.release:
		}
	} else {
		p.b.Add(1)
	}
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestBackgroundLegacyRecordingYieldsToDirectForegroundRecording(t *testing.T) {
	provider := &backgroundLegacySpeech{started: make(chan string, 4), canceled: make(chan string, 4), release: make(chan struct{})}
	manager := &Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	a := domain.Segment{ID: "optional-a", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Optional A"}}}
	b := domain.Segment{ID: "requested-b", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Requested B"}}}
	background, cancel := context.WithCancel(usage.WithBackground(usage.WithScope(context.Background(), "station", "story-a", "story_audio")))
	var once sync.Once
	t.Cleanup(func() { cancel(); once.Do(func() { close(provider.release) }) })
	optional := make(chan error, 1)
	go func() {
		_, err := manager.PrepareRecording(background, "optional-composite", func(work context.Context) (Asset, error) { return manager.RenderSegment(work, a, hosts) })
		optional <- err
	}()
	if got := <-provider.started; got != "Optional A" {
		t.Fatal(got)
	}
	foreground := make(chan error, 1)
	go func() {
		_, err := manager.RenderSegment(usage.WithScope(context.Background(), "station", "story-b", "story_audio"), b, hosts)
		foreground <- err
	}()
	select {
	case err := <-foreground:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("direct foreground recording remained behind optional legacy speech")
	}
	if err := <-optional; !errors.Is(err, context.Canceled) {
		t.Fatal("optional composite did not yield", err)
	}
	if _, err := manager.SegmentAsset(a, hosts); !errors.Is(err, ErrNotReady) {
		t.Fatal("canceled optional recording was published", err)
	}
	if _, err := manager.SegmentAsset(b, hosts); err != nil || provider.a.Load() != 1 || provider.b.Load() != 1 {
		t.Fatal("foreground recording was lost or duplicated", provider.a.Load(), provider.b.Load(), err)
	}
}

func TestDirectForegroundJoinRetainsBackgroundLegacyComposite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &backgroundLegacySpeech{started: make(chan string, 4), canceled: make(chan string, 4), release: make(chan struct{})}
		manager := &Manager{Dir: t.TempDir(), Speech: provider}
		hosts := domain.DefaultChannel().Hosts
		segment := domain.Segment{ID: "requested-a", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Optional A"}}}
		background, cancel := context.WithCancel(usage.WithBackground(usage.WithScope(context.Background(), "station", "story-a", "story_audio")))
		var once sync.Once
		finish := func() { once.Do(func() { close(provider.release) }) }
		t.Cleanup(func() { cancel(); finish() })
		go func() {
			manager.PrepareRecording(background, "optional-composite", func(work context.Context) (Asset, error) { return manager.RenderSegment(work, segment, hosts) })
		}()
		<-provider.started
		foreground := make(chan error, 1)
		go func() {
			_, err := manager.RenderSegment(usage.WithScope(context.Background(), "station", "story-a", "story_audio"), segment, hosts)
			foreground <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-provider.canceled:
			t.Fatal("direct listener join retained optional cancellation authority")
		default:
		}
		finish()
		if err := <-foreground; err != nil {
			t.Fatal("joined recording was canceled", err)
		}
		drain, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := manager.Wait(drain); err != nil {
			t.Fatal("retained composite did not drain", err)
		}
		if _, err := manager.SegmentAsset(segment, hosts); err != nil || provider.a.Load() != 1 || provider.b.Load() != 0 {
			t.Fatal("direct join duplicated or lost the exact recording", provider.a.Load(), err)
		}
	})
}

func TestBackgroundLegacyOptionalCancellationDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &backgroundLegacySpeech{started: make(chan string, 4), canceled: make(chan string, 4), release: make(chan struct{})}
		manager := &Manager{Dir: t.TempDir(), Speech: provider}
		hosts := domain.DefaultChannel().Hosts
		segment := domain.Segment{ID: "cancel-optional", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Optional A"}}}
		background, cancel := context.WithCancel(usage.WithBackground(context.Background()))
		var once sync.Once
		t.Cleanup(func() { cancel(); once.Do(func() { close(provider.release) }) })
		go func() { manager.RenderSegment(background, segment, hosts) }()
		<-provider.started
		cancel()
		synctest.Wait()
		drain, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := manager.Wait(drain); err != nil {
			t.Fatal("canceled optional recording retained its server job", err)
		}
		select {
		case <-provider.canceled:
		default:
			t.Fatal("optional cancellation did not stop the provider")
		}
		if _, err := manager.SegmentAsset(segment, hosts); !errors.Is(err, ErrNotReady) {
			t.Fatal("canceled optional recording was published", err)
		}
	})
}
