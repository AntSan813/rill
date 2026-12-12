package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTransientRequestsRetryWithSamePayloadAndBoundedBackoff(t *testing.T) {
	var calls int
	var payload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("x-goog-api-key") != "private-fixture" || (payload != "" && string(body) != payload) {
			t.Error("retry changed credentials or payload")
		}
		payload = string(body)
		if calls < 3 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(503)
			w.Write([]byte("private-fixture secret error body"))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var waits []time.Duration
	transport := transport{base: srv.URL, key: "private-fixture", keyHeader: "x-goog-api-key", client: srv.Client(), maxAttempts: 3, retryWait: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	data, err := transport.post(context.Background(), "/generate", map[string]bool{"ok": true}, 100)
	if err != nil || string(data) != `{"ok":true}` || calls != 3 || len(waits) != 2 {
		t.Fatalf("request did not recover: calls=%d waits=%v err=%v", calls, waits, err)
	}
	for _, delay := range waits {
		if delay < 2*time.Second || delay > time.Minute {
			t.Fatalf("Retry-After not honored within bounds: %v", delay)
		}
	}
}

func TestRetriesStopOnPermanentErrorsExhaustionAndLongRetryAfter(t *testing.T) {
	for _, status := range []int{400, 401, 403, 422, 429, 500, 501, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(status)
				w.Write([]byte("secret-response"))
			}))
			defer srv.Close()
			transport := transport{base: srv.URL, client: srv.Client(), maxAttempts: 3, retryWait: func(context.Context, time.Duration) error { return nil }}
			_, err := transport.post(context.Background(), "/generate", struct{}{}, 100)
			want := 1
			if transientStatus(status) {
				want = 3
			}
			var failure *RequestError
			if calls != want || !errors.As(err, &failure) || failure.Status != status || IsTransient(err) != transientStatus(status) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("bad retry classification: calls=%d err=%v", calls, err)
			}
		})
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(503)
	}))
	defer srv.Close()
	transport := transport{base: srv.URL, client: srv.Client(), maxAttempts: 3}
	_, err := transport.post(context.Background(), "/generate", struct{}{}, 100)
	if calls != 1 || RetryAfter(err) != 2*time.Minute {
		t.Fatalf("long retry was replayed too early: %d %v", calls, err)
	}
}

func TestOverloadRetriesGrowHonorRetryAfterAndBoundTotalWait(t *testing.T) {
	for _, status := range []int{503, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			clock := time.Now().Truncate(time.Second)
			ctx, cancel := context.WithDeadline(context.Background(), clock.Add(5*time.Minute))
			defer cancel()
			calls := 0
			var waits []time.Duration
			client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				response := fixtureResponse(request, status, "private overload response")
				if calls == 1 {
					response.Header.Set("Retry-After", "20")
				} else {
					response.Header.Set("Retry-After", clock.Add(25*time.Second).Format(http.TimeFormat))
				}
				return response, nil
			})}
			transport := transport{base: "https://fixture.example", client: client, maxAttempts: 3, retryNow: func() time.Time { return clock }, retryWait: func(_ context.Context, delay time.Duration) error {
				waits = append(waits, delay)
				clock = clock.Add(delay)
				return nil
			}}
			_, err := transport.post(ctx, "/generate", struct{}{}, 100)
			if calls != 3 || len(waits) != 2 || !IsTransient(err) || waits[0] != 20*time.Second || waits[1] < 25*time.Second || waits[1] >= 40*time.Second || waits[1] <= waits[0] || waits[0]+waits[1] > time.Minute {
				t.Fatalf("overload retries ignored growth, Retry-After, cap or budget: calls=%d waits=%v err=%v", calls, waits, err)
			}
		})
	}
}

func TestOverloadRetriesWaitLongerWithoutRetryAfter(t *testing.T) {
	for _, status := range []int{503, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			var waits []time.Duration
			client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(request, status, "overloaded"), nil
			})}
			transport := transport{base: "https://fixture.example", client: client, maxAttempts: 3, retryWait: func(_ context.Context, delay time.Duration) error { waits = append(waits, delay); return nil }}
			_, err := transport.post(context.Background(), "/generate", struct{}{}, 100)
			if calls != 3 || len(waits) != 2 || !IsTransient(err) || waits[0] < 10*time.Second || waits[0] >= 20*time.Second || waits[1] < 20*time.Second || waits[1] >= 40*time.Second || waits[1] <= waits[0] || waits[0]+waits[1] > time.Minute {
				t.Fatalf("overload retry was immediate or outside its budget: calls=%d waits=%v err=%v", calls, waits, err)
			}
		})
	}
}

func TestRetryWaitBudgetAndDeadlineNeverShortenRetryAfter(t *testing.T) {
	for _, name := range []string{"cumulative_budget", "job_deadline"} {
		t.Run(name, func(t *testing.T) {
			clock := time.Now()
			deadline := clock.Add(5 * time.Minute)
			if name == "job_deadline" {
				deadline = clock.Add(34 * time.Second)
			}
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			calls, waits := 0, 0
			client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				response := fixtureResponse(request, 503, "overloaded")
				response.Header.Set("Retry-After", "30")
				if calls == 2 {
					response.Header.Set("Retry-After", "40")
				}
				return response, nil
			})}
			transport := transport{base: "https://fixture.example", client: client, maxAttempts: 3, retryNow: func() time.Time { return clock }, retryWait: func(_ context.Context, delay time.Duration) error {
				waits++
				if delay != 30*time.Second {
					t.Fatalf("Retry-After was shortened: %v", delay)
				}
				clock = clock.Add(delay)
				return nil
			}}
			_, err := transport.post(ctx, "/generate", struct{}{}, 100)
			wantCalls, wantWaits, wantAfter := 2, 1, 40*time.Second
			if name == "job_deadline" {
				wantCalls, wantWaits, wantAfter = 1, 0, 30*time.Second
			}
			if calls != wantCalls || waits != wantWaits || RetryAfter(err) != wantAfter {
				t.Fatalf("retry exceeded the wait/job budget: calls=%d waits=%d err=%v", calls, waits, err)
			}
		})
	}
}

func TestCancelDuringBackoffStopsBeforeAnotherRequest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(503) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := transport{base: srv.URL, client: srv.Client(), maxAttempts: 3, retryWait: func(ctx context.Context, d time.Duration) error { cancel(); return waitRetry(ctx, d) }}
	_, err := transport.post(ctx, "/generate", struct{}{}, 100)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("canceled retry continued: %d %v", calls, err)
	}
}

func TestRetryAfterDateAndThinkingLevel(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if retryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now) != 5*time.Second || retryAfter("-4", now) != 0 || retryAfter("garbage", now) != 0 || retryAfter("86401", now) != 24*time.Hour {
		t.Fatal("invalid Retry-After parsing")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			GenerationConfig struct {
				ThinkingConfig struct{ ThinkingLevel string }
			}
		}
		json.NewDecoder(r.Body).Decode(&payload)
		if payload.GenerationConfig.ThinkingConfig.ThinkingLevel != "LOW" {
			t.Error("lower-latency Gemini setting missing")
		}
		w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"ok\":true}"}]}}]}`))
	}))
	defer srv.Close()
	p, _, err := NewRegistry().Build(Config{TextProvider: "gemini", SpeechProvider: "none", TextModel: "gemini-3.5-flash-lite", GeminiKey: "fixture", GeminiBaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.GenerateJSON(context.Background(), JSONRequest{Input: struct{}{}, Schema: json.RawMessage(`{"type":"object"}`), Effort: "low"}); err != nil {
		t.Fatal(err)
	}
}
