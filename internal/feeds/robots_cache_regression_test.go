package feeds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func robotsFixtureContext() context.Context {
	return WithFullerEvidenceBudget(context.Background(), FullerEvidenceLimits{HostInterval: time.Nanosecond})
}

func TestRobotsCacheBoundsOriginsAndEvictsExpiredFirst(t *testing.T) {
	const capacity = RobotsOriginLimit
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
	})
	now := articleFixtureTime
	cache := Robots{HTTP: client.HTTP, Now: func() time.Time { return now }}
	check := func(host string) {
		t.Helper()
		if err := cache.Allowed(robotsFixtureContext(), "https://"+host+"/news"); err != nil {
			t.Fatal(err)
		}
	}
	for index := range capacity + 1 {
		check(fmt.Sprintf("cache-%03d.example", index))
		now = now.Add(time.Second)
	}
	if len(cache.entries) > capacity {
		t.Fatalf("cached %d origins, limit %d", len(cache.entries), capacity)
	}
	before := calls.Load()
	check("cache-001.example")
	if calls.Load() != before {
		t.Fatal("evicted a newer policy instead of the oldest")
	}
	check("cache-000.example")
	if calls.Load() != before+1 {
		t.Fatal("oldest origin was not evicted")
	}
	// Give the oldest entry a longer lifetime than the other entries: expired
	// entries must be removed before any valid policy is evicted.
	for key, entry := range cache.entries {
		if key.origin == "https://cache-002.example" {
			entry.expires = now.Add(2 * RobotsCacheLifetime)
		}
	}
	now = now.Add(RobotsCacheLifetime)
	check("fresh.example")
	if len(cache.entries) != 2 {
		t.Fatalf("expired policies retained: %d entries", len(cache.entries))
	}
	before = calls.Load()
	check("cache-002.example")
	if calls.Load() != before {
		t.Fatal("valid policy was evicted before expired entries")
	}
}

func TestRobotsRetainedRulesAreBoundedWithoutTruncatingParsing(t *testing.T) {
	duplicates := "User-agent: *\n" + strings.Repeat("Disallow: /duplicate\n", (RobotsBodyLimit-100)/len("Disallow: /duplicate\n")) + "Disallow: /private\n"
	var unique strings.Builder
	unique.WriteString("User-agent: *\n")
	for index := range RobotsRuleLimit + 1 {
		fmt.Fprintf(&unique, "Disallow: /private/%d\n", index)
	}
	for _, fixture := range []struct {
		name, body string
		want       error
		maxRules   int
	}{
		{"duplicates-near-500-KiB", duplicates, ErrRobotsDisallowed, 2},
		{"too-many-distinct-rules", unique.String(), ErrRobotsUnavailable, 0},
		{"large-rule-memory", "User-agent: *\nDisallow: /" + strings.Repeat("x", RobotsRuleBytesLimit), ErrRobotsUnavailable, 0},
		{"specific-group-replaces-overfull-fallback", unique.String() + "User-agent: rill\nDisallow: /private\n", ErrRobotsDisallowed, 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, fixture.body)
			})
			cache := Robots{HTTP: client.HTTP}
			if err := cache.Allowed(robotsFixtureContext(), "https://bounded-rules.example/private"); !errors.Is(err, fixture.want) {
				t.Fatalf("policy result %v, want %v", err, fixture.want)
			}
			for _, entry := range cache.entries {
				if len(entry.policy.rules) > fixture.maxRules {
					t.Fatalf("retained %d rules, want at most %d", len(entry.policy.rules), fixture.maxRules)
				}
			}
		})
	}
}

type robotsWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *robotsWaitingContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestRobotsCanceledFetchDoesNotPoisonWaitingCaller(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline=%v", deadline), func(t *testing.T) {
			var calls atomic.Int32
			started := make(chan struct{})
			client := localArticleClient(t, func(w http.ResponseWriter, request *http.Request) {
				if calls.Add(1) == 1 {
					close(started)
					<-request.Context().Done()
					return
				}
				_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			})
			cache := Robots{HTTP: client.HTTP}
			ctx, cancel := context.WithCancel(robotsFixtureContext())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(robotsFixtureContext(), 2*time.Second)
			}
			defer cancel()
			first := make(chan error, 1)
			go func() { first <- cache.Allowed(ctx, "https://canceled-policy.example/news") }()
			<-started
			waiting := &robotsWaitingContext{Context: robotsFixtureContext(), waiting: make(chan struct{})}
			healthy := make(chan error, 1)
			go func() { healthy <- cache.Allowed(waiting, "https://canceled-policy.example/news") }()
			<-waiting.waiting
			if !deadline {
				cancel()
			}
			if err := <-first; err == nil || errors.Is(err, ErrRobotsUnavailable) {
				t.Errorf("caller cancellation became publisher failure: %v", err)
			}
			select {
			case err := <-healthy:
				if err != nil {
					t.Errorf("healthy waiter inherited canceled policy: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("canceled fetch did not release waiting caller")
			}
			if calls.Load() != 2 {
				t.Fatalf("healthy waiter made no fresh request: %d calls", calls.Load())
			}
		})
	}
}
