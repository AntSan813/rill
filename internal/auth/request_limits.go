package auth

import (
	"sync"
	"time"
)

// RequestLimitKeysMax bounds single-process admission memory under rotating identities.
const RequestLimitKeysMax = 4096

type limitEntry struct {
	Count int
	Until time.Time
}

// RequestLimiter is the bounded, hashed-identity admission mechanism shared by
// account attempts and best-effort telemetry. Its zero value is ready to use.
// Limits reset after process restart; these are not persisted commercial quotas.
type RequestLimiter struct {
	mu      sync.Mutex
	entries map[string]limitEntry
}

type requestLimits = RequestLimiter

func (l *RequestLimiter) expireLocked(now time.Time) {
	for key, value := range l.entries {
		if !now.Before(value.Until) {
			delete(l.entries, key)
		}
	}
}

// Take accepts at most n items for one key within the caller's key budget,
// returning zero for new keys on capacity exhaustion. Existing keys keep working.
// Keys are hashed before storage so neither addresses nor raw IDs are retained.
func (l *RequestLimiter) Take(now time.Time, key string, window time.Duration, keysMax, maximum, n int) int {
	if n <= 0 || maximum <= 0 || keysMax <= 0 {
		return 0
	}
	key = HashSecret(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireLocked(now)
	if l.entries == nil {
		l.entries = make(map[string]limitEntry)
	}
	value, exists := l.entries[key]
	if !exists {
		if len(l.entries) >= keysMax {
			return 0
		}
		value.Until = now.Add(window)
	}
	accepted := min(n, max(0, maximum-value.Count))
	value.Count += accepted
	l.entries[key] = value
	return accepted
}
