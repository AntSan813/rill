package audio_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

type timedDialogue struct{ calls atomic.Int32 }

func (*timedDialogue) Info() providers.Info {
	return providers.Info{Name: "timed-fixture", Mode: "generated"}
}
func (*timedDialogue) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{}, errors.New("expected reviewed whole conversation")
}
func (p *timedDialogue) SynthesizeDialogue(ctx context.Context, r providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	delay := 12 * time.Second
	if r.Turns[0].Text == "Slow reviewed story." {
		delay = 2 * time.Minute
	}
	select {
	case <-ctx.Done():
		return providers.Audio{}, ctx.Err()
	case <-time.After(delay):
		return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
	}
}

func TestReadyAheadSpeechDoesNotWaitForUnrelatedRecording(t *testing.T) {
	provider := newGatedDialogue()
	manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
	t.Cleanup(func() { close(provider.release); _ = manager.Wait(context.Background()) })
	hosts := domain.DefaultChannel().Hosts
	slow := domain.Segment{ID: "slow", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Slow reviewed story."}}}
	next := domain.Segment{ID: "next", Turns: []domain.Turn{{HostID: hosts[1].ID, Text: "Next reviewed story."}}}
	render := func(segment domain.Segment) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := manager.RenderSegment(usage.WithScope(context.Background(), "ai-tech", segment.ID, "story_audio"), segment, hosts)
			done <- err
		}()
		return done
	}
	_ = render(slow)
	await(t, provider.started)
	_ = render(next)
	if scope := await(t, provider.started); scope.ResourceID != next.ID || scope.Stage != "story_audio" {
		t.Fatal("successor speech lost usage attribution", scope)
	}
	if _, err := manager.SegmentAsset(slow, hosts); !errors.Is(err, audio.ErrNotReady) {
		t.Fatal("slow story was published before its complete recording", err)
	}
}

func TestSuccessorRecordingIsReadyBeforeShortStoryEndsDespiteSlowNeighbor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &timedDialogue{}
		manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
		hosts := domain.DefaultChannel().Hosts
		render := func(id, text string) <-chan error {
			done := make(chan error, 1)
			go func() {
				segment := domain.Segment{ID: id, Turns: []domain.Turn{{HostID: hosts[0].ID, Text: text}}}
				_, err := manager.RenderSegment(context.Background(), segment, hosts)
				done <- err
			}()
			return done
		}
		start := time.Now()
		slow := render("slow", "Slow reviewed story.")
		synctest.Wait()
		next := render("next", "Next reviewed story.")
		if err := <-next; err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 12*time.Second || elapsed >= time.Minute {
			t.Fatal("successor missed the one-minute playback window", elapsed)
		}
		if err := <-slow; err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != 2*time.Minute || provider.calls.Load() != 2 {
			t.Fatal("latency reduction changed the slow job or bought extra speech")
		}
	})
}

func TestShowAndListenerJoinOneRecordingWhileItIsBeingPrepared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &timedDialogue{}
		manager := &audio.Manager{Dir: t.TempDir(), Speech: provider}
		hosts := domain.DefaultChannel().Hosts
		segment := domain.Segment{ID: "shared-show-segment", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Next reviewed story."}}}
		show := domain.Show{ID: "show", Items: []domain.ShowItem{{SegmentID: segment.ID}}}
		done := make(chan error, 2)
		go func() { _, err := manager.RenderShow(context.Background(), show, reader{segment}, hosts); done <- err }()
		synctest.Wait()
		go func() { _, err := manager.RenderSegment(context.Background(), segment, hosts); done <- err }()
		synctest.Wait()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if provider.calls.Load() != 1 {
			t.Fatal("show and listener paid for the same immutable recording twice")
		}
	})
}
