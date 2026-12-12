package background_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/background"
	"github.com/AntSan813/rill/internal/store"
)

func TestOnlyLeaderRunsRecoveryAndWorkersAndHandsOverAfterStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite")
	blueDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blueDB.Close()
	greenDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer greenDB.Close()
	blueCtx, stopBlue := context.WithCancel(context.Background())
	defer stopBlue()
	greenCtx, stopGreen := context.WithCancel(context.Background())
	defer stopGreen()
	// Keep enough scheduling room for loaded/race runs while still observing
	// renewals across several lease intervals during the held-open drain.
	blue := &background.Leader{Repository: blueDB, Owner: "blue", TTL: 2 * time.Second, RenewEvery: 100 * time.Millisecond, PollEvery: 5 * time.Millisecond}
	green := &background.Leader{Repository: greenDB, Owner: "green", TTL: 2 * time.Second, RenewEvery: 100 * time.Millisecond, PollEvery: 5 * time.Millisecond}
	var active, recoveries, overlap atomic.Int32
	blueStarted, greenStarted, blueDone, greenDone := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	finishBlue := make(chan struct{})
	run := func(ctx, activities context.Context, started chan struct{}, cleanup <-chan struct{}) error {
		recoveries.Add(1)
		if active.Add(1) != 1 {
			overlap.Add(1)
		}
		close(started)
		<-ctx.Done()
		if cleanup != nil {
			<-cleanup
		}
		if activities.Err() != nil {
			t.Error("graceful stop canceled activities before their completion")
		}
		active.Add(-1)
		return nil
	}
	go func() {
		defer close(blueDone)
		blue.Run(blueCtx, context.Background(), func(ctx, activities context.Context) error { return run(ctx, activities, blueStarted, finishBlue) })
	}()
	await(t, blueStarted)
	go func() {
		defer close(greenDone)
		green.Run(greenCtx, context.Background(), func(ctx, activities context.Context) error { return run(ctx, activities, greenStarted, nil) })
	}()
	time.Sleep(40 * time.Millisecond)
	if recoveries.Load() != 1 {
		t.Fatal("standby ran startup recovery")
	}
	stopBlue()
	time.Sleep(6 * time.Second) // Drain spans three lease TTLs.
	select {
	case <-greenStarted:
		t.Fatal("successor started before workers stopped")
	default:
	}
	close(finishBlue)
	await(t, blueDone)
	await(t, greenStarted)
	stopGreen()
	await(t, greenDone)
	if overlap.Load() != 0 || recoveries.Load() != 2 || active.Load() != 0 {
		t.Fatalf("overlap=%d recovery=%d active=%d", overlap.Load(), recoveries.Load(), active.Load())
	}
}

func TestStolenLeaseHardCancelsRunningActivities(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite")
	blueDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blueDB.Close()
	greenDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer greenDB.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	started, stopped, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	leader := &background.Leader{Repository: blueDB, Owner: "blue", TTL: time.Second, RenewEvery: 10 * time.Millisecond, PollEvery: time.Millisecond}
	go func() {
		defer close(done)
		leader.Run(ctx, abortCtx, func(work, activities context.Context) error {
			close(started)
			<-work.Done()
			if activities.Err() != context.Canceled {
				t.Error("lease loss stopped polling without hard-canceling activities")
			}
			close(stopped)
			stop()
			return nil
		})
	}()
	await(t, started)
	// A future application clock simulates another process taking this term.
	now := time.Now().Add(2 * time.Second)
	if held, err := greenDB.AcquireBackgroundLease(context.Background(), background.LeaseName, "green", now, time.Second); err != nil || !held {
		t.Fatal("could not replace the term", held, err)
	}
	await(t, stopped)
	await(t, done)
	if held, err := greenDB.RenewBackgroundLease(context.Background(), background.LeaseName, "green", now, time.Second); err != nil || !held {
		t.Fatal("old owner released the successor's term", held, err)
	}
}

type failedRenewal struct{ *store.Store }

func (f failedRenewal) RenewBackgroundLease(context.Context, string, string, time.Time, time.Duration) (bool, error) {
	return false, context.DeadlineExceeded
}

func TestLeaseExpiryCancelsBackgroundWork(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "shared.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leader := &background.Leader{Repository: failedRenewal{db}, TTL: 70 * time.Millisecond, RenewEvery: 10 * time.Millisecond, PollEvery: 5 * time.Millisecond}
	started, stopped, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		leader.Run(ctx, context.Background(), func(work, _ context.Context) error {
			close(started)
			<-work.Done()
			close(stopped)
			cancel()
			return nil
		})
	}()
	await(t, started)
	await(t, stopped)
	await(t, done)
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("lifecycle did not finish")
	}
}
