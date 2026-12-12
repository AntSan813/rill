package audio_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/audio/audiotest"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type gatedDialogue struct {
	calls   atomic.Int32
	fail    atomic.Bool
	started chan usage.Operation
	release chan struct{}
}

func newGatedDialogue() *gatedDialogue {
	return &gatedDialogue{started: make(chan usage.Operation, 16), release: make(chan struct{})}
}
func (p *gatedDialogue) Info() providers.Info {
	return providers.Info{Name: "shared-fixture", Model: "conversation", Mode: "generated"}
}
func (p *gatedDialogue) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{}, errors.New("expected whole conversation")
}
func (p *gatedDialogue) SynthesizeDialogue(ctx context.Context, _ providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	p.started <- usage.Scope(ctx)
	select {
	case <-ctx.Done():
		return providers.Audio{}, ctx.Err()
	case <-p.release:
	}
	if p.fail.Load() {
		return providers.Audio{}, errors.New("fixture provider failed")
	}
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func await[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("recording did not finish")
		var zero T
		return zero
	}
}

func TestConcurrentListenersShareOnePersistentConversationRecording(t *testing.T) {
	provider := newGatedDialogue()
	manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "shared", Turns: []domain.Turn{{HostID: "mara", Text: "One sourced story."}}}
	results := make(chan audio.Asset, 16)
	errors := make(chan error, 16)
	var listeners sync.WaitGroup
	for range 16 {
		listeners.Add(1)
		go func() {
			defer listeners.Done()
			asset, err := manager.RenderSegment(context.Background(), segment, hosts)
			results <- asset
			errors <- err
		}()
	}
	await(t, provider.started)
	close(provider.release)
	listeners.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	var saved audio.Asset
	for asset := range results {
		if saved.Key != "" && (asset.Key != saved.Key || !asset.CreatedAt.Equal(saved.CreatedAt)) {
			t.Fatal("listeners received different recordings")
		}
		saved = asset
	}
	if provider.calls.Load() != 1 {
		t.Fatal("simultaneous listeners generated duplicate speech")
	}
	// A new manager models a server restart; recording persistence, rather than
	// an in-memory promise, must prevent another provider request.
	restartedProvider := newGatedDialogue()
	restarted := &audio.Manager{Dir: manager.Dir, Speech: restartedProvider}
	asset, err := restarted.RenderSegment(context.Background(), segment, hosts)
	if err != nil || asset.Key != saved.Key || restartedProvider.calls.Load() != 0 {
		t.Fatal("restart did not reuse the saved station recording")
	}
}

func TestFirstListenerLeavingKeepsRecordingForOtherListeners(t *testing.T) {
	provider := newGatedDialogue()
	manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "leaving", Turns: []domain.Turn{{HostID: "mara", Text: "A station recording."}}}
	ctx, cancel := context.WithCancel(usage.WithScope(context.Background(), "ai-tech", segment.ID, "story_audio"))
	first := make(chan error, 1)
	go func() { _, err := manager.RenderSegment(ctx, segment, hosts); first <- err }()
	scope := await(t, provider.started)
	if scope.StationID != "ai-tech" || scope.ResourceID != segment.ID || scope.Stage != "story_audio" {
		t.Fatal("shared generation lost usage attribution")
	}
	cancel()
	if !errors.Is(await(t, first), context.Canceled) {
		t.Fatal("leaving listener kept waiting")
	}
	second := make(chan error, 1)
	go func() { _, err := manager.RenderSegment(context.Background(), segment, hosts); second <- err }()
	close(provider.release)
	if err := await(t, second); err != nil {
		t.Fatal(err)
	}
	asset, err := manager.SegmentAsset(segment, hosts)
	if err != nil || provider.calls.Load() != 1 {
		t.Fatal("leaving listener discarded or duplicated shared generation")
	}
	suffix, _ := audiotest.StoredFormat(audio.WriteOpusRecordings, asset.SampleRate)
	if raw, err := os.ReadFile(asset.Path); err != nil || !audiotest.IsContainer(raw, suffix) {
		t.Fatal("completed recording was not persisted")
	}
}

func TestSharedRecordingHonorsServerShutdownAndRequestDeadline(t *testing.T) {
	for _, name := range []string{"shutdown", "deadline"} {
		t.Run(name, func(t *testing.T) {
			provider := newGatedDialogue()
			lifecycle, stop := context.WithCancel(context.Background())
			defer stop()
			manager := &audio.Manager{Dir: t.TempDir(), Speech: provider, Context: lifecycle}
			ctx := context.Background()
			if name == "deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			}
			hosts := domain.DefaultChannel().Hosts
			segment := domain.Segment{ID: name, Turns: []domain.Turn{{HostID: "mara", Text: "A bounded recording."}}}
			result := make(chan error, 1)
			go func() { _, err := manager.RenderSegment(ctx, segment, hosts); result <- err }()
			await(t, provider.started)
			if name == "shutdown" {
				stop()
			}
			if err := await(t, result); !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("unbounded recording survived its deadline/lifecycle", err)
			}
			deadline, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := manager.Wait(deadline); err != nil {
				t.Fatal("jobs did not drain", err)
			}
			if _, err := manager.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
				t.Fatal("canceled provider published a partial recording")
			}
		})
	}
}

func TestFailedSharedRecordingAllowsExplicitRetry(t *testing.T) {
	provider := newGatedDialogue()
	provider.fail.Store(true)
	close(provider.release)
	manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "retry", Turns: []domain.Turn{{HostID: "mara", Text: "A retryable recording."}}}
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err == nil {
		t.Fatal("failed recording was accepted")
	}
	if _, err := manager.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
		t.Fatal("failed recording was cached")
	}
	provider.fail.Store(false)
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil || provider.calls.Load() != 2 {
		t.Fatal("explicit retry did not create one new recording", err)
	}
}
