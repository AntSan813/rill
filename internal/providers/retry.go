package providers

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MalformedJSONRetries gives validated structured output one chance to recover without repeated purchases.
const MalformedJSONRetries = 1

// RequestError retains only safe transport metadata, never upstream bodies or URLs.
type RequestError struct {
	Status     int
	RetryAfter time.Duration
	Transient  bool
}

func (e *RequestError) Error() string {
	if e.Status == 0 {
		return "provider request failed"
	}
	return fmt.Sprintf("provider returned HTTP %d", e.Status)
}

func IsTransient(err error) bool {
	var request *RequestError
	return IsPacingDeferred(err) || errors.As(err, &request) && request.Transient
}

func RetryAfter(err error) time.Duration {
	var deferred *PacingDeferred
	if errors.As(err, &deferred) {
		return deferred.Delay
	}
	var request *RequestError
	if errors.As(err, &request) {
		return request.RetryAfter
	}
	return 0
}

func RetryAfterSeconds(err error) int {
	delay := min(RetryAfter(err), maxRetryAdvice)
	return int((delay + time.Second - 1) / time.Second)
}

func transientStatus(status int) bool {
	switch status {
	case 408, 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}

func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds > 0 {
			return time.Duration(min(seconds, 86400)) * time.Second
		}
		return 0
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Sub(now)
	}
	return 0
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

const maxRetryWait = time.Minute

func (t transport) now() time.Time {
	if t.retryNow != nil {
		return t.retryNow()
	}
	return time.Now()
}

func (t transport) backoff(attempt, status int, minimum time.Duration) time.Duration {
	base := time.Second
	if status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests {
		base = 20 * time.Second
	}
	delay := min(base*time.Duration(1<<min(attempt, 10)), maxRetryWait)
	// Equal jitter spreads clients without permitting an immediate retry.
	delay = delay/2 + time.Duration(rand.Int64N(max(int64(delay/2), 1)))
	return max(delay, minimum)
}
