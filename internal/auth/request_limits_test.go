package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRequestLimiterBoundsItemsExpiresAndHashesIdentity(t *testing.T) {
	var limiter RequestLimiter
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct{ n, want int }{{20, 20}, {20, 10}, {1, 0}} {
		if got := limiter.Take(now, "raw-device-id:192.0.2.1", time.Minute, RequestLimitKeysMax, 30, test.n); got != test.want {
			t.Fatalf("admitted %d, want %d", got, test.want)
		}
	}
	if got := limiter.Take(now.Add(time.Minute-time.Nanosecond), "raw-device-id:192.0.2.1", time.Minute, RequestLimitKeysMax, 30, 1); got != 0 {
		t.Fatal("limit expired early")
	}
	for key := range limiter.entries {
		if strings.Contains(key, "raw-device") || strings.Contains(key, "192.0.2.1") {
			t.Fatal("limiter retained raw identifiers", key)
		}
	}
	if got := limiter.Take(now.Add(time.Minute), "raw-device-id:192.0.2.1", time.Minute, RequestLimitKeysMax, 30, 1); got != 1 {
		t.Fatal("limit did not expire at boundary")
	}
	for i := 0; i < RequestLimitKeysMax; i++ {
		limiter.Take(now.Add(time.Minute), fmt.Sprintf("rotating-device-%d", i), time.Minute, RequestLimitKeysMax, 30, 1)
	}
	if len(limiter.entries) != RequestLimitKeysMax || limiter.Take(now.Add(time.Minute), "new-device", time.Minute, RequestLimitKeysMax, 30, 1) != 0 {
		t.Fatal("limiter keys were not bounded")
	}
	if got := limiter.Take(now.Add(time.Minute), "raw-device-id:192.0.2.1", time.Minute, RequestLimitKeysMax, 30, 1); got != 1 {
		t.Fatal("full limiter refused an existing key")
	}
	if got := limiter.Take(now.Add(2*time.Minute), "new-device", time.Minute, RequestLimitKeysMax, 30, 1); got != 1 {
		t.Fatal("full limiter did not recover after expiry")
	}
}

func TestRequestLimiterUsesCallerKeyBudget(t *testing.T) {
	var limiter RequestLimiter
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	const keyBudget = 2
	for _, key := range []string{"first", "second"} {
		if got := limiter.Take(now, key, time.Minute, keyBudget, 30, 1); got != 1 {
			t.Fatal("refused key within caller budget", key, got)
		}
	}
	if got := limiter.Take(now, "third", time.Minute, keyBudget, 30, 1); got != 0 || len(limiter.entries) != keyBudget {
		t.Fatal("ignored caller key budget", got, len(limiter.entries))
	}
	if got := limiter.Take(now, "first", time.Minute, keyBudget, 30, 1); got != 1 {
		t.Fatal("full budget displaced existing key", got)
	}
}
