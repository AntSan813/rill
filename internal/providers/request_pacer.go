package providers

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

// A registry shares one pacer across models and roles using the same credential.
// Keeping queued work outside attempt admission leaves capacity for listeners.
type requestPacer struct {
	mu               sync.Mutex
	minimum, spacing time.Duration
	last, until      time.Time
	foreground       []*pacerWaiter
	background       []*pacerWaiter
	foregroundStarts int
	changed          chan struct{}
	now              func() time.Time
	wait             func(context.Context, time.Duration, <-chan struct{}) error
}

type pacerWaiter struct{ marker byte }

func newRequestPacer(minimum time.Duration) *requestPacer {
	return &requestPacer{minimum: minimum, spacing: minimum, changed: make(chan struct{}), now: time.Now, wait: waitPacer}
}

// Quota deferral leaves the shared backoff intact without reserving an attempt.
type PacingDeferred struct{ Delay time.Duration }

func (*PacingDeferred) Error() string { return "Provider request is waiting for a later check" }

func IsPacingDeferred(err error) bool {
	var deferred *PacingDeferred
	return errors.As(err, &deferred)
}

type noPacingWaitKey struct{}

type matchingPacingWaitKey struct{}
type pacingGrantKey struct{}
type pacingGrant struct {
	pacer  *requestPacer
	used   atomic.Bool
	waited time.Duration
}

// PrepareMatchingRequest keeps a brief fair quota wait outside active matching
// time. Its grant is consumed by exactly one transport dispatch, before charging.
func PrepareMatchingRequest(ctx context.Context, provider TextProvider) (context.Context, error) {
	var t *transport
	switch adapter := underlyingProvider(provider).(type) {
	case *GeminiText:
		t = &adapter.transport
	case *OpenAIText:
		t = &adapter.transport
	case *CompatibleText:
		t = &adapter.transport
	case *AnthropicText:
		t = &adapter.transport
	}
	if t == nil || t.pacer == nil {
		return ctx, nil
	}
	p := t.pacer
	p.mu.Lock()
	fairTurn := p.foregroundStarts >= foregroundStartLimit
	p.mu.Unlock()
	if fairTurn {
		ctx = context.WithValue(ctx, matchingPacingWaitKey{}, true)
	}
	budget := t.maxRetryWait
	if budget <= 0 {
		budget = maxRetryWait
	}
	started := p.now()
	if err := p.acquireWithin(ctx, min(domain.StoryMatchQuotaWait, budget)); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, pacingGrantKey{}, &pacingGrant{pacer: p, waited: max(p.now().Sub(started), 0)}), nil
}

// Optional background work must not hold a job slot while awaiting a quota slot.
func WithoutPacingWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, noPacingWaitKey{}, true)
}

func matchingRequest(ctx context.Context) bool { return usage.Scope(ctx).Stage == "story_matching" }

func backgroundRequest(ctx context.Context) bool {
	if usage.IsBackground(ctx) {
		return true
	}
	switch usage.Scope(ctx).Stage {
	case "story_matching", "story_judge", "judge":
		return true
	}
	return false
}

func (p *requestPacer) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *requestPacer) ready() time.Time { return maxTime(p.until, p.last.Add(p.spacing)) }

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (p *requestPacer) acquire(ctx context.Context) error {
	return p.acquireWithin(ctx, time.Duration(1<<63-1))
}

const foregroundStartLimit = 4

func (p *requestPacer) backgroundTurn() bool {
	return p.foregroundStarts >= foregroundStartLimit && len(p.background) > 0
}

func (p *requestPacer) started(background bool) {
	p.last = p.now()
	if background {
		p.foregroundStarts = 0
	} else {
		p.foregroundStarts = min(p.foregroundStarts+1, foregroundStartLimit)
	}
}

func (p *requestPacer) acquireWithin(ctx context.Context, available time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stopPromotion := usage.OnForeground(ctx, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.notify()
	})
	defer stopPromotion()
	p.mu.Lock()
	background := backgroundRequest(ctx)
	noWait, _ := ctx.Value(noPacingWaitKey{}).(bool)
	matchingWait, _ := ctx.Value(matchingPacingWaitKey{}).(bool)
	if matchingRequest(ctx) && !matchingWait || noWait {
		delay := p.ready().Sub(p.now())
		if delay > 0 || len(p.background) > 0 || len(p.foreground) > 0 && !p.backgroundTurn() {
			p.mu.Unlock()
			return &PacingDeferred{Delay: max(delay, time.Second)}
		}
		p.started(background)
		p.mu.Unlock()
		return nil
	}
	entry := &pacerWaiter{}
	queue := &p.foreground
	if background {
		queue = &p.background
	}
	*queue = append(*queue, entry)
	p.notify()
	defer func() {
		for i, waiter := range *queue {
			if waiter == entry {
				*queue = append((*queue)[:i], (*queue)[i+1:]...)
				break
			}
		}
		p.notify()
		p.mu.Unlock()
	}()
	if deadline, ok := ctx.Deadline(); ok {
		available = min(available, max(deadline.Sub(p.now())-5*time.Second, 0))
	}
	waitCtx, cancel := context.WithTimeout(ctx, available)
	defer cancel()
	waitStarted := p.now()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if background && !backgroundRequest(ctx) {
			for i, waiter := range *queue {
				if waiter == entry {
					*queue = append((*queue)[:i], (*queue)[i+1:]...)
					break
				}
			}
			background, queue = false, &p.foreground
			*queue = append(*queue, entry)
			p.notify()
		}
		backgroundTurn := p.backgroundTurn()
		first := len(p.background) > 0 && p.background[0] == entry && (len(p.foreground) == 0 || backgroundTurn) || len(p.foreground) > 0 && p.foreground[0] == entry && !backgroundTurn
		delay := p.ready().Sub(p.now())
		if first && delay <= 0 {
			p.started(background)
			return nil
		}
		remaining := available - max(p.now().Sub(waitStarted), 0)
		if delay > remaining || remaining <= 0 || waitCtx.Err() != nil {
			return &PacingDeferred{Delay: max(delay, time.Second)}
		}
		if !first {
			delay = 0
		}
		changed := p.changed
		p.mu.Unlock()
		err := p.wait(waitCtx, delay, changed)
		p.mu.Lock()
		if err != nil {
			if ctx.Err() == nil && waitCtx.Err() != nil {
				// Readiness and the wait deadline can fire together. Recheck the
				// turn before expiring a slot that became usable on the boundary.
				continue
			}
			return err
		}
	}
}

func waitPacer(ctx context.Context, delay time.Duration, changed <-chan struct{}) error {
	var tick <-chan time.Time
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		tick = timer.C
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-changed:
	case <-tick:
	}
	return nil
}

func (p *requestPacer) limited(advice time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spacing = max(p.minimum, min(max(p.spacing*2, 30*time.Second), 2*time.Minute))
	// An explicit Retry-After is never shortened to fit a retry budget.
	p.until = maxTime(p.until, p.now().Add(max(advice, p.spacing)))
	p.notify()
}

func (p *requestPacer) honorAdvice(advice time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.until = maxTime(p.until, p.now().Add(advice))
	p.notify()
}

func (p *requestPacer) succeeded() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spacing = max(p.minimum, p.spacing/2)
	p.notify()
}
