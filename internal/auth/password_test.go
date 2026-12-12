package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashesAreSaltedArgon2idAndBounded(t *testing.T) {
	service := &Service{}
	t.Cleanup(service.Close)
	password := "a spacious Unicode phrase 🦊"
	first, err := service.hashPassword(context.Background(), password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.hashPassword(context.Background(), password)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !strings.HasPrefix(first, passwordHashPrefix) || strings.Contains(first, password) {
		t.Fatal("password hashing did not preserve independent Argon2id salts")
	}
	for _, input := range []struct {
		password, hash string
		match          bool
	}{{password, first, true}, {password + " ", first, false}, {"wrong password of sufficient length", first, false}, {password, "$argon2id$v=19$m=999999999,t=999999,p=255$bad$bad", false}, {password, dummyPasswordHash, false}} {
		match, err := service.verifyPassword(context.Background(), input.password, input.hash)
		if err != nil || match != input.match {
			t.Fatalf("password verification: match=%v error=%v", match, err)
		}
	}
	for _, password := range []string{"too short", strings.Repeat("x", 129), string([]byte{0xff})} {
		if _, err := service.hashPassword(context.Background(), password); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid password accepted: %v", err)
		}
	}
	service.passwordSlots <- struct{}{}
	service.passwordSlots <- struct{}{}
	if _, err := service.hashPassword(context.Background(), password); !errors.Is(err, ErrBusy) {
		t.Fatal("password work was not bounded", err)
	}
	<-service.passwordSlots
	<-service.passwordSlots
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.hashPassword(canceled, password); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled request began password work", err)
	}
}

func TestAccountLimitsExpireAndDoNotRetainIdentifiers(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	service := &Service{Now: func() time.Time { return now }}
	t.Cleanup(service.Close)
	for range 12 {
		if err := service.AllowAttempt("sign-in", "127.0.0.1", " Alice@Example.com "); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.AllowAttempt("sign-in", "192.0.2.5", "alice@example.com"); !errors.Is(err, ErrRateLimited) {
		t.Fatal("identity limit did not follow canonical email", err)
	}
	for key := range service.limits.entries {
		if strings.Contains(key, "alice") || strings.Contains(key, "127.0.0.1") {
			t.Fatal("limiter retained an unhashed identity")
		}
	}
	now = now.Add(15 * time.Minute)
	if err := service.AllowAttempt("sign-in", "127.0.0.1", "alice@example.com"); err != nil {
		t.Fatal("expired limit was not released", err)
	}
	for i := 0; i < 4096; i++ {
		service.limits.entries[fmt.Sprint(i)] = limitEntry{Until: now.Add(time.Hour)}
	}
	if err := service.AllowAttempt("sign-in", "new-peer", "new@example.com"); !errors.Is(err, ErrRateLimited) {
		t.Fatal("limiter identity map was unbounded", err)
	}
}

// Astra's probe: whether a target address is already throttled must not change
// what the submitting peer may do next.
func TestThrottledIdentifierStillChargesThePeer(t *testing.T) {
	probe := func(throttleTarget bool) error {
		now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
		service := &Service{Now: func() time.Time { return now }}
		defer service.Close()
		if throttleTarget {
			for range 5 {
				if err := service.AllowAttempt("access-request", "198.51.100.1", "target@example.com"); err != nil {
					t.Fatal(err)
				}
			}
		}
		for i := range 18 {
			if err := service.AllowAttempt("access-request", "198.51.100.2", fmt.Sprintf("filler-%d@example.com", i)); err != nil {
				t.Fatal(err)
			}
		}
		_ = service.AllowAttempt("access-request", "198.51.100.2", "target@example.com")
		_ = service.AllowAttempt("access-request", "198.51.100.2", "probe-1@example.com")
		return service.AllowAttempt("access-request", "198.51.100.2", "probe-2@example.com")
	}
	fresh, throttled := probe(false), probe(true)
	if !errors.Is(fresh, ErrRateLimited) || !errors.Is(throttled, ErrRateLimited) {
		t.Fatalf("the peer's next attempt depended on the target's state: fresh %v, throttled %v", fresh, throttled)
	}
}
