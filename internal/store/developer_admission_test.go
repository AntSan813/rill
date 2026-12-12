package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func TestBackgroundPreparationLeavesJobAndAttemptCapacityForListeners(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	background := usage.WithBackground(usage.WithScope(context.Background(), "alice-station", "top-story", "dialogue"))
	background, releaseBackground, err := gate.BeginJob(background)
	if err != nil {
		t.Fatal("idle capacity did not admit optional work", err)
	}
	defer releaseBackground()
	if _, _, err := gate.BeginJob(usage.WithBackground(usage.WithScope(context.Background(), "bob-station", "other", "dialogue"))); err == nil {
		t.Fatal("background work occupied the listener's remaining job slot")
	} else {
		requireBlocked(t, err, "generation_busy")
	}
	foreground, releaseForeground, err := gate.BeginJob(usage.WithScope(context.Background(), "bob-station", "listener-story", "dialogue"))
	if err != nil {
		t.Fatal("background work delayed a listener job", err)
	}
	defer releaseForeground()
	_, releaseAttempt, err := gate.BeginAttempt(bounded(usage.WithProvider(background, "fixture", "local-test", "fake-endpoint", "dialogue")), 1)
	if err != nil {
		t.Fatal("optional attempt could not use idle capacity", err)
	}
	defer releaseAttempt()
	if _, _, err := gate.BeginAttempt(bounded(usage.WithProvider(background, "fixture", "local-test", "fake-endpoint", "dialogue")), 1); err == nil {
		t.Fatal("background work occupied the listener's remaining attempt slot")
	} else {
		requireBlocked(t, err, "generation_busy")
	}
	_, releaseListenerAttempt, err := gate.BeginAttempt(bounded(usage.WithProvider(foreground, "fixture", "local-test", "fake-endpoint", "dialogue")), 1)
	if err != nil {
		t.Fatal("background attempt delayed a listener dispatch", err)
	}
	defer releaseListenerAttempt()
	events, err := db.UsageEvents(context.Background(), admissionAt.Add(-time.Hour), "")
	if err != nil || len(events) != 2 || gate.Running().Jobs != 2 || gate.Running().Attempts != 2 {
		t.Fatal("deferrals charged usage or changed real slot counts", len(events), gate.Running(), err)
	}
}

func TestSingleSlotPolicyDefersOptionalPreparation(t *testing.T) {
	db, _, _, _ := admissionFixture(t)
	policy, err := db.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Limits.ConcurrentJobs, policy.Limits.ConcurrentAttempts = 1, 1
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return admissionAt }}
	background := usage.WithBackground(usage.WithScope(context.Background(), "alice-station", "top-story", "dialogue"))
	_, _, err = gate.BeginJob(background)
	requireBlocked(t, err, "generation_busy")
	_, _, err = gate.BeginAttempt(bounded(usage.WithProvider(background, "fixture", "local-test", "fake-endpoint", "dialogue")), 1)
	requireBlocked(t, err, "generation_busy")
	foreground, release, err := gate.BeginJob(usage.WithScope(context.Background(), "alice-station", "listener", "dialogue"))
	if err != nil {
		t.Fatal("one-slot policy blocked listener instead of optional work", err)
	}
	defer release()
	_, releaseAttempt, err := gate.BeginAttempt(bounded(usage.WithProvider(foreground, "fixture", "local-test", "fake-endpoint", "dialogue")), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseAttempt()
	events, err := db.UsageEvents(context.Background(), admissionAt.Add(-time.Hour), "")
	if err != nil || len(events) != 1 {
		t.Fatal("deferred work left a charge", len(events), err)
	}
}
