package store

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

// ProductionLock extends the producer's station mutex across processes. It
// spans cache lookup, writing/review and private-cache/publication persistence,
// so different listener preparation identities cannot pay for the same script.
// Completed outcomes contain only a success/failure bit, never private text.
func (s *Store) ProductionLock(ctx context.Context, station string) (context.Context, func(error), error) {
	started := time.Now()
	key, token := "station-writing:"+station, rand.Text()
	for {
		claim, acquired, err := s.AcquireWorkClaim(ctx, key, token, token, started, time.Now(), 45*time.Second)
		if err != nil {
			return ctx, nil, err
		}
		if acquired {
			return s.holdProductionLock(ctx, claim)
		}
		for claim.State == "running" && time.Now().Before(claim.ExpiresAt) {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx, nil, ctx.Err()
			case <-timer.C:
			}
			claim, err = s.WorkClaim(ctx, claim.Key, claim.Token)
			if err != nil {
				return ctx, nil, err
			}
		}
		if claim.State == "completed" {
			if string(claim.Outcome) == "failed" {
				return ctx, nil, usage.Denied("generation_busy")
			}
			// Reread selection and private/public caches under a new lock; the
			// previous caller's listener history is not this caller's result.
			started = time.Now()
			if !started.After(claim.CompletedAt) {
				// Equal/coarse clocks (including deterministic tests) must not
				// rejoin the same completed generation in an endless read loop.
				started = claim.CompletedAt.Add(time.Nanosecond)
			}
		}
	}
}

func (s *Store) holdProductionLock(parent context.Context, claim WorkClaim) (context.Context, func(error), error) {
	ctx, cancel := context.WithCancel(parent)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		expires := claim.ExpiresAt
		watchdog := time.AfterFunc(time.Until(expires), cancel)
		defer watchdog.Stop()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now()
				check, finish := context.WithTimeout(ctx, min(3*time.Second, time.Until(expires)))
				ok, err := s.RenewWorkClaim(check, claim, now, 45*time.Second)
				finish()
				if !time.Now().Before(expires) || err == nil && !ok {
					cancel()
					return
				}
				if err != nil {
					continue
				}
				if !watchdog.Stop() {
					cancel()
					return
				}
				expires = now.Add(45 * time.Second)
				watchdog.Reset(time.Until(expires))
			}
		}
	}()
	return ctx, func(workErr error) {
		close(stop)
		<-done
		defer cancel()
		outcome := []byte("ok")
		if workErr != nil {
			outcome = []byte("failed")
		}
		cleanup, finish := context.WithTimeout(context.Background(), 3*time.Second)
		defer finish()
		_, _ = s.FinishWorkClaim(cleanup, claim, outcome, time.Now())
	}, nil
}
