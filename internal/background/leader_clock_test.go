package background

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

type blockedRenewal struct{ release <-chan struct{} }

func (b blockedRenewal) AcquireBackgroundLease(context.Context, string, string, time.Time, time.Duration) (bool, error) {
	return true, nil
}
func (b blockedRenewal) RenewBackgroundLease(context.Context, string, string, time.Time, time.Duration) (bool, error) {
	<-b.release // Like a driver busy wait that outlives context cancellation.
	return false, context.DeadlineExceeded
}
func (blockedRenewal) ReleaseBackgroundLease(context.Context, string, string) error { return nil }

func TestLeaseWatchdogFencesDrainingActivityBeforeWallExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		blocked := make(chan struct{})
		leader := &Leader{Repository: blockedRenewal{blocked}}
		var graceful, hard context.Context
		done := make(chan struct{})
		go func() {
			defer close(done)
			leader.Run(ctx, context.Background(), func(stopping, activities context.Context) error {
				graceful, hard = stopping, activities
				<-activities.Done()
				return nil
			})
		}()
		synctest.Wait()
		stop()
		synctest.Wait()
		if graceful.Err() == nil || hard.Err() != nil {
			t.Fatal("graceful stop did not preserve the activity lifetime")
		}
		// The watchdog uses monotonic elapsed time and fences five seconds
		// before the persisted 45-second wall-clock lease can expire.
		time.Sleep(40 * time.Second)
		synctest.Wait()
		if hard.Err() == nil {
			t.Error("blocked renewal left draining activity live inside the lease safety margin")
		}
		close(blocked)
		<-done
	})
}
