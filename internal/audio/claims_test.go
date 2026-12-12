package audio

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type processDialogue struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	fail    atomic.Bool
}

func (*processDialogue) Info() providers.Info {
	return providers.Info{Name: "two-process-fixture", Mode: "generated", Model: "dialogue"}
}
func (*processDialogue) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{}, errors.New("expected dialogue")
}
func (p *processDialogue) SynthesizeDialogue(ctx context.Context, _ providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	p.started <- struct{}{}
	select {
	case <-ctx.Done():
		return providers.Audio{}, ctx.Err()
	case <-p.release:
	}
	if p.fail.Load() {
		return providers.Audio{}, errors.New("local fixture failed")
	}
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func processManagers(t *testing.T) (*Manager, *Manager, *processDialogue) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claims.sqlite")
	a, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	provider := &processDialogue{started: make(chan struct{}, 8), release: make(chan struct{})}
	dir := t.TempDir()
	return &Manager{Dir: dir, Speech: provider, Claims: a, ProcessID: "blue"}, &Manager{Dir: dir, Speech: provider, Claims: b, ProcessID: "green"}, provider
}

func processAwait[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(4 * time.Second):
		t.Fatal("cross-process recording did not finish")
		var zero T
		return zero
	}
}

func TestTwoProcessesShareOnePaidRecording(t *testing.T) {
	a, b, provider := processManagers(t)
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "overlap", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "The same exact recording."}}}
	type result struct {
		asset Asset
		err   error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	go func() {
		asset, err := a.RenderSegment(context.Background(), segment, hosts)
		first <- result{asset, err}
	}()
	processAwait(t, provider.started)
	go func() {
		asset, err := b.RenderSegment(context.Background(), segment, hosts)
		second <- result{asset, err}
	}()
	select {
	case <-provider.started:
		close(provider.release)
		processAwait(t, first)
		processAwait(t, second)
		t.Fatal("the second process purchased the recording again")
	case <-time.After(150 * time.Millisecond):
	}
	close(provider.release)
	x, y := processAwait(t, first), processAwait(t, second)
	if x.err != nil || y.err != nil || x.asset.Key == "" || x.asset.Key != y.asset.Key || !x.asset.CreatedAt.Equal(y.asset.CreatedAt) || provider.calls.Load() != 1 {
		t.Fatal("processes did not receive the one immutable recording", x, y, provider.calls.Load())
	}
}

func TestRecordingClaimTakeoverAfterOwningProcessDies(t *testing.T) {
	dead, live, provider := processManagers(t)
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "dead-owner", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "Recover the interrupted recording."}}}
	at := time.Now().UTC()
	key := dead.segmentKey(segment, hosts)
	claim, owned, err := dead.Claims.AcquireWorkClaim(context.Background(), key, dead.ProcessID, "dead-generation", at, at, 150*time.Millisecond)
	if err != nil || !owned {
		t.Fatal("dead process fixture failed", owned, err)
	}
	// The old process has persisted ownership and then died: no heartbeat,
	// outcome or cached file follows. The new process must wait out the lease.
	done := make(chan error, 1)
	go func() { _, err := live.RenderSegment(context.Background(), segment, hosts); done <- err }()
	select {
	case <-provider.started:
		close(provider.release)
		processAwait(t, done)
		t.Fatal("live claim was stolen before expiry")
	case <-time.After(60 * time.Millisecond):
	}
	processAwait(t, provider.started)
	close(provider.release)
	if err := processAwait(t, done); err != nil || provider.calls.Load() != 1 {
		t.Fatal("dead owner prevented recording takeover", err, provider.calls.Load())
	}
	if owned, err := dead.Claims.FinishWorkClaim(context.Background(), claim, []byte("late result"), time.Now().UTC()); err != nil || owned {
		t.Fatal("old process could overwrite successor outcome", owned, err)
	}
}

func TestCrossProcessFailureIsSharedAndExplicitLaterRetryWorks(t *testing.T) {
	a, b, provider := processManagers(t)
	provider.fail.Store(true)
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "failed-overlap", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "An explicit retry remains possible."}}}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := a.RenderSegment(context.Background(), segment, hosts); first <- err }()
	processAwait(t, provider.started)
	go func() { _, err := b.RenderSegment(context.Background(), segment, hosts); second <- err }()
	select {
	case <-provider.started:
		close(provider.release)
		processAwait(t, first)
		processAwait(t, second)
		t.Fatal("the waiter retried a live paid failure")
	case <-time.After(150 * time.Millisecond):
	}
	close(provider.release)
	if x, y := processAwait(t, first), processAwait(t, second); x == nil || y == nil || provider.calls.Load() != 1 {
		t.Fatal("waiter did not receive original failure", x, y, provider.calls.Load())
	}
	provider.fail.Store(false)
	if _, err := b.RenderSegment(context.Background(), segment, hosts); err != nil || provider.calls.Load() != 2 {
		t.Fatal("explicit later retry could not acquire a new generation", err, provider.calls.Load())
	}
}

func TestCrossProcessCanceledOutcomeRemainsFailureForLiveWaiter(t *testing.T) {
	blue, green, provider := processManagers(t)
	lifetime, cancel := context.WithCancel(context.Background())
	defer cancel()
	blue.Context = lifetime
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "canceled-overlap", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "The canceled recording must not become empty success."}}}
	type outcome struct {
		asset Asset
		err   error
	}
	first, second := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		asset, err := blue.RenderSegment(context.Background(), segment, hosts)
		first <- outcome{asset, err}
	}()
	processAwait(t, provider.started)
	greenContext := context.Background()
	go func() {
		asset, err := green.RenderSegment(greenContext, segment, hosts)
		second <- outcome{asset, err}
	}()
	// Register green's initial observation before canceling blue. Even if
	// acquisition runs after blue finishes, green must join that exact outcome.
	key := green.segmentKey(segment, hosts)
	wait := time.NewTicker(time.Millisecond)
	defer wait.Stop()
	deadline := time.After(2 * time.Second)
	for {
		green.jobsMu.Lock()
		registered := green.jobs[key] != nil
		green.jobsMu.Unlock()
		if registered {
			break
		}
		select {
		case <-wait.C:
		case <-deadline:
			t.Fatal("green did not join the shared recording")
		}
	}
	cancel()
	x, y := processAwait(t, first), processAwait(t, second)
	if !errors.Is(x.err, context.Canceled) || !errors.Is(y.err, context.Canceled) || greenContext.Err() != nil || y.asset.Key != "" || provider.calls.Load() != 1 {
		t.Fatalf("canceled shared render returned success or bought another attempt: blue=%+v green=%+v local=%v calls=%d", x, y, greenContext.Err(), provider.calls.Load())
	}
	if _, err := green.SegmentAsset(segment, hosts); !errors.Is(err, ErrNotReady) {
		t.Fatal("canceled render produced a playable cached asset", err)
	}
}

type processLegacySpeech struct{ provider *processDialogue }

func (p processLegacySpeech) Info() providers.Info { return p.provider.Info() }
func (p processLegacySpeech) Synthesize(ctx context.Context, _ providers.SpeechRequest) (providers.Audio, error) {
	return p.provider.SynthesizeDialogue(ctx, providers.DialogueSpeechRequest{})
}

func TestDifferentProcessRecordingsShareOnePaidLegacyUtterance(t *testing.T) {
	a, b, provider := processManagers(t)
	a.Speech, b.Speech = processLegacySpeech{provider}, processLegacySpeech{provider}
	hosts := domain.DefaultChannel().Hosts
	firstSegment := domain.Segment{ID: "first-recording", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "An identical reusable utterance."}}}
	secondSegment := firstSegment
	secondSegment.ID = "second-recording"
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := a.RenderSegment(context.Background(), firstSegment, hosts); first <- err }()
	processAwait(t, provider.started)
	go func() { _, err := b.RenderSegment(context.Background(), secondSegment, hosts); second <- err }()
	select {
	case <-provider.started:
		close(provider.release)
		processAwait(t, first)
		processAwait(t, second)
		t.Fatal("distinct recordings purchased their shared utterance twice")
	case <-time.After(150 * time.Millisecond):
	}
	close(provider.release)
	if x, y := processAwait(t, first), processAwait(t, second); x != nil || y != nil || provider.calls.Load() != 1 {
		t.Fatal("legacy turn sharing failed across processes", x, y, provider.calls.Load())
	}
}

func TestWorkflowDrainStopsDetachedWorkAndRetainsRequestJob(t *testing.T) {
	manager := &Manager{}
	requestStarted, requestDone := make(chan struct{}), make(chan struct{})
	requestRelease := make(chan struct{})
	if err := manager.StartTask(context.Background(), "request", func(ctx context.Context) error {
		close(requestStarted)
		defer close(requestDone)
		select {
		case <-requestRelease:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}); err != nil {
		t.Fatal(err)
	}
	<-requestStarted
	workflowStarted := make(chan struct{})
	leader, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := manager.StartTask(usage.WithWorkflowStage(leader, "operation", "speech", "activity"), "workflow", func(ctx context.Context) error {
		close(workflowStarted)
		<-ctx.Done()
		return ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	<-workflowStarted
	cancel()
	drain, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := manager.WaitBackground(drain); err != nil {
		close(requestRelease)
		t.Fatal("leadership release left a detached activity running", err)
	}
	select {
	case <-requestDone:
		t.Fatal("leadership release aborted an admitted request job")
	default:
	}
	close(requestRelease)
	if err := manager.Wait(drain); err != nil {
		t.Fatal("request job did not finish within its drain", err)
	}
}
