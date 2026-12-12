package usage

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"
)

// Capacity is renewable independently of charges: a crashed process must not
// retain a concurrency slot, but its uncertain provider costs remain reserved.
const (
	CapacityLifetime = 45 * time.Second
	CapacityRenewal  = 15 * time.Second
)

var ErrCapacityLost = fmt.Errorf("production concurrency lease lost: %w", Denied("generation_busy"))

type CapacityLease struct {
	ID        string
	OwnerID   string
	ExpiresAt time.Time
}

// CapacityRepository extends pre-dispatch admission without changing monetary
// accounting. The store checks and inserts each slot in one immediate transaction.
type CapacityRepository interface {
	ReserveJob(context.Context, string, time.Time, bool, CapacityLease) (AdmissionState, error)
	RenewCapacity(context.Context, CapacityLease, time.Time, time.Time) (bool, error)
	ReleaseCapacity(context.Context, CapacityLease) error
	LiveCapacity(context.Context, time.Time) (Running, error)
}

type attemptCapacityKey struct{}
type jobCapacityKey struct{}
type capacityCancellationKey struct{}

func AttemptCapacity(ctx context.Context) (CapacityLease, bool) {
	lease, ok := ctx.Value(attemptCapacityKey{}).(CapacityLease)
	return lease, ok
}

func JobCapacity(ctx context.Context) (CapacityLease, bool) {
	lease, ok := ctx.Value(jobCapacityKey{}).(CapacityLease)
	return lease, ok
}

// WithCapacityCancellation preserves lease loss when caller cancellation is
// deliberately detached with context.WithoutCancel for shared provider work.
func WithCapacityCancellation(ctx context.Context) (context.Context, context.CancelFunc) {
	lifetimes, _ := ctx.Value(capacityCancellationKey{}).([]context.Context)
	work, cancel := context.WithCancel(ctx)
	stops := make([]func() bool, 0, len(lifetimes))
	for _, lifetime := range lifetimes {
		if lifetime.Err() != nil {
			cancel()
		}
		stops = append(stops, context.AfterFunc(lifetime, cancel))
	}
	return work, func() {
		for _, stop := range stops {
			stop()
		}
		cancel()
	}
}

func (gate *Gate) newCapacityLease(at time.Time) CapacityLease {
	if gate.ownerID == "" {
		gate.ownerID = rand.Text()
	}
	return CapacityLease{ID: rand.Text(), OwnerID: gate.ownerID, ExpiresAt: at.Add(CapacityLifetime)}
}

// holdCapacity uses a separate lifetime from the waiting HTTP caller. A shared
// job may detach that caller while still obeying expiry of its durable slot.
func (gate *Gate) holdCapacity(ctx context.Context, repository CapacityRepository, lease CapacityLease) (context.Context, func()) {
	lifetime, lost := context.WithCancel(context.Background())
	parents, _ := ctx.Value(capacityCancellationKey{}).([]context.Context)
	lifetimes := append(append([]context.Context(nil), parents...), lifetime)
	ctx = context.WithValue(ctx, capacityCancellationKey{}, lifetimes)
	work, cancel := WithCapacityCancellation(ctx)
	stop, done := make(chan struct{}), make(chan struct{})
	remaining := max(time.Nanosecond, lease.ExpiresAt.Sub(gate.now()))
	// The watchdog must remain independent of SQLite: a busy renewal may not
	// return promptly, but work must still stop at the last confirmed expiry.
	expiry := time.AfterFunc(remaining, lost)
	go func() {
		defer close(done)
		renewal := time.NewTicker(CapacityRenewal)
		defer renewal.Stop()
		defer expiry.Stop()
		deadline := time.Now().Add(remaining)
		for {
			select {
			case <-stop:
				return
			case <-lifetime.Done():
				return
			case <-renewal.C:
				started := time.Now()
				remaining := time.Until(deadline)
				if remaining <= 0 {
					lost()
					return
				}
				check, finish := context.WithTimeout(context.Background(), min(5*time.Second, remaining))
				stopLost := context.AfterFunc(lifetime, finish)
				at := gate.now()
				ok, err := repository.RenewCapacity(check, lease, at, at.Add(CapacityLifetime))
				stopLost()
				finish()
				if lifetime.Err() != nil {
					return
				}
				if err == nil && !ok {
					lost()
					return
				}
				if err == nil {
					deadline = started.Add(CapacityLifetime)
					expiry.Reset(max(time.Nanosecond, time.Until(deadline)))
				}
			}
		}
	}()
	return work, func() {
		close(stop)
		<-done
		cancel()
		lost()
		cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
		defer finish()
		// Failure leaves a bounded slot; it never frees a monetary reservation.
		_ = repository.ReleaseCapacity(cleanup, lease)
	}
}
