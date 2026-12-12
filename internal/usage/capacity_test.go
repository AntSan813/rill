package usage

import (
	"context"
	"testing"
	"time"
)

type capacityFixture struct{}

func (capacityFixture) ReserveJob(context.Context, string, time.Time, bool, CapacityLease) (AdmissionState, error) {
	return AdmissionState{}, nil
}
func (capacityFixture) RenewCapacity(context.Context, CapacityLease, time.Time, time.Time) (bool, error) {
	return true, nil
}
func (capacityFixture) ReleaseCapacity(context.Context, CapacityLease) error { return nil }
func (capacityFixture) LiveCapacity(context.Context, time.Time) (Running, error) {
	return Running{}, nil
}

func TestCapacityExpiryCancelsDetachedSharedWork(t *testing.T) {
	caller, cancelCaller := context.WithCancel(context.Background())
	defer cancelCaller()
	gate := &Gate{}
	work, release := gate.holdCapacity(caller, capacityFixture{}, CapacityLease{ExpiresAt: time.Now().Add(100 * time.Millisecond)})
	defer release()
	detached, cancelDetached := WithCapacityCancellation(context.WithoutCancel(work))
	defer cancelDetached()
	cancelCaller()
	if detached.Err() != nil {
		t.Fatal("a waiting caller canceled the shared job")
	}
	select {
	case <-detached.Done():
	case <-time.After(time.Second):
		t.Fatal("lost durable capacity did not stop detached paid work")
	}
}

func TestCapacityAlreadyLostCannotBeDetachedAgain(t *testing.T) {
	lifetime, lost := context.WithCancel(context.Background())
	lost()
	ctx := context.WithValue(context.Background(), capacityCancellationKey{}, []context.Context{lifetime})
	work, cancel := WithCapacityCancellation(context.WithoutCancel(ctx))
	defer cancel()
	if work.Err() == nil {
		t.Fatal("detached work escaped an already lost capacity lease")
	}
}
