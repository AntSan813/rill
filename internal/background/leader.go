// Package background owns the single background lifecycle for processes sharing
// a database. HTTP readiness deliberately does not depend on leadership.
package background

import (
	"context"
	"crypto/rand"
	"log/slog"
	"time"
)

const (
	LeaseName     = "background"
	RenewInterval = 15 * time.Second
	LeaseTTL      = 45 * time.Second
	PollInterval  = time.Second
)

type Repository interface {
	AcquireBackgroundLease(context.Context, string, string, time.Time, time.Duration) (bool, error)
	RenewBackgroundLease(context.Context, string, string, time.Time, time.Duration) (bool, error)
	ReleaseBackgroundLease(context.Context, string, string) error
}

type Leader struct {
	Repository Repository
	Owner      string
	Logger     *slog.Logger
	// Timing overrides allow real two-handle tests without wall-clock minutes.
	TTL, RenewEvery, PollEvery time.Duration
}

// Run gives work separate graceful-stop and hard-abort lifetimes. On graceful
// stop, work must stop polling and join in-flight activities before returning.
// Renewal continues until that return. Lease loss or abort cancels both roots.
func (l *Leader) Run(ctx, abort context.Context, work func(context.Context, context.Context) error) {
	if l.Owner == "" {
		l.Owner = rand.Text()
	}
	ttl, renew, poll := l.TTL, l.RenewEvery, l.PollEvery
	if ttl <= 0 {
		ttl = LeaseTTL
	}
	if renew <= 0 {
		renew = RenewInterval
	}
	if poll <= 0 {
		poll = PollInterval
	}
	for ctx.Err() == nil {
		now := time.Now()
		attempt, cancel := context.WithTimeout(ctx, min(3*time.Second, ttl))
		held, err := l.Repository.AcquireBackgroundLease(attempt, LeaseName, l.Owner, now, ttl)
		cancel()
		if err != nil || !held {
			if !pause(ctx, poll) {
				return
			}
			continue
		}
		workCtx, stopWork := context.WithCancel(ctx)
		activityCtx, stopActivities := context.WithCancel(abort)
		lost := func() {
			stopActivities()
			stopWork()
		}
		stopAbort := context.AfterFunc(activityCtx, stopWork)
		renewCtx, stopRenew := context.WithCancel(context.Background())
		renewDone := make(chan struct{})
		go func() {
			defer close(renewDone)
			l.keep(renewCtx, now.Add(ttl), ttl, renew, poll, lost)
		}()
		if l.Logger != nil {
			l.Logger.Info("background leadership acquired")
		}
		err = work(workCtx, activityCtx)
		stopWork()
		stopAbort()
		stopActivities()
		stopRenew()
		<-renewDone
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
		releaseErr := l.Repository.ReleaseBackgroundLease(releaseCtx, LeaseName, l.Owner)
		releaseCancel()
		if l.Logger != nil {
			l.Logger.Info("background leadership released")
			if releaseErr != nil {
				l.Logger.Error("background lease release failed", "error", releaseErr)
			}
			if err != nil && ctx.Err() == nil {
				l.Logger.Error("background work stopped", "error", err)
			}
		}
		if !pause(ctx, poll) {
			return
		}
	}
}

func (l *Leader) keep(ctx context.Context, expires time.Time, ttl, renew, poll time.Duration, lost context.CancelFunc) {
	// This independent watchdog fences work even if SQLite's busy handler is
	// blocked. Reserve one ninth of the TTL (5s by default) for clock/scheduling
	// skew and cancellation before another process can acquire the wall-clock
	// lease. Arbitrary wall-clock steps still require operational coordination.
	margin := ttl / 9
	expires = expires.Add(-margin)
	deadline := time.AfterFunc(time.Until(expires), lost)
	defer deadline.Stop()
	delay := renew
	for pause(ctx, delay) {
		now := time.Now()
		if !now.Before(expires) {
			lost()
			return
		}
		attempt, cancel := context.WithDeadline(ctx, minTime(expires, now.Add(3*time.Second)))
		ok, err := l.Repository.RenewBackgroundLease(attempt, LeaseName, l.Owner, now, ttl)
		cancel()
		if !time.Now().Before(expires) {
			lost()
			return
		}
		if err == nil && !ok {
			lost()
			return
		}
		if err != nil {
			delay = poll
			continue
		}
		if !deadline.Stop() {
			lost()
			return
		}
		expires = now.Add(ttl - margin)
		deadline.Reset(time.Until(expires))
		delay = renew
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
