package feeds

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type retryWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *retryWaitingContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestArticleRetryAdmissionAfterHostWait(t *testing.T) {
	var calls atomic.Int32
	client := localArticleClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	waiting := &retryWaitingContext{Context: ctx, waiting: make(chan struct{})}
	request, err := http.NewRequestWithContext(waiting, http.MethodGet, "https://retry-after-wait.example/article", nil)
	if err != nil {
		t.Fatal(err)
	}
	gate := articleHost(request.URL.Hostname())
	gate.slot <- struct{}{}
	release := sync.OnceFunc(func() { <-gate.slot })
	defer release()
	var due atomic.Bool
	due.Store(true)
	budget := newFullerBudget(FullerEvidenceLimits{HostInterval: time.Nanosecond})
	transport := articleHostTransport{base: client.HTTP.Transport, budget: budget, admit: func() error {
		if !due.Load() {
			return errArticleRetryNotDue
		}
		return nil
	}, dispatched: func() {}}
	done := make(chan error, 1)
	go func() {
		response, err := transport.RoundTrip(request)
		if response != nil {
			_ = response.Body.Close()
		}
		done <- err
	}()
	select {
	case <-waiting.waiting:
	case <-ctx.Done():
		t.Fatal("request did not reach host admission")
	}
	// Model a persisted decision changing while this request waits for its
	// publisher. An admission check before the wait would retain the old due.
	due.Store(false)
	release()
	if err := <-done; !errors.Is(err, errArticleRetryNotDue) || calls.Load() != 0 || budget.used != 0 {
		t.Fatalf("stale retry dispatched after host wait: err=%v calls=%d budget=%d", err, calls.Load(), budget.used)
	}
}

func TestArticleRetryReservationPersistenceFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	source, report := permittedSource(), feedReport()
	release, err := reserveArticleRetry(ctx, source, report)
	if err != nil {
		t.Fatal(err)
	}
	waiting := &retryWaitingContext{Context: ctx, waiting: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		release, err := reserveArticleRetry(waiting, source, report)
		if release != nil {
			release(nil)
		}
		done <- err
	}()
	select {
	case <-waiting.waiting:
	case <-ctx.Done():
		release(nil)
		t.Fatal("second capture did not wait for persistence")
	}
	release(errors.New("fixture save failed"))
	if err := <-done; !errors.Is(err, errArticleRetryState) {
		t.Fatalf("failed persistence admitted a waiter from stale state: %v", err)
	}
}

func TestArticleRetryHistoryBudgetMissDoesNotBecomeObservedCapture(t *testing.T) {
	for _, previous := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing capture", true: "existing capture"}[previous], func(t *testing.T) {
			source, report := permittedSource(), feedReport()
			if previous {
				report.FullerEvidence = &domain.FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, Status: "fetch_failed", FailureCode: "transient_http_503", AttemptCount: 1, CheckedAt: articleFixtureTime.Add(-time.Hour), NextAttemptAt: articleFixtureTime.Add(-time.Minute)}
			}
			calls := 0
			client := Client{Now: func() time.Time { return articleFixtureTime }, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				return articleResponse(r, "unexpected", "text/html"), nil
			})}}
			budget := newFullerBudget(FullerEvidenceLimits{HostInterval: time.Nanosecond})
			budget.used = budget.limits.MaxRequests
			history := ArticleRetryState{AttemptCount: 7, PermanentRechecked: true}
			capture := client.captureArticleWithRetry(context.Background(), source, report, budget, &history)
			if calls != 0 {
				t.Fatal("exhausted budget dispatched a request", calls)
			}
			if previous {
				if domain.JSONHash(capture) != domain.JSONHash(report.FullerEvidence) {
					t.Fatal("URL history changed an observed capture without a network attempt", capture)
				}
			} else if capture.Status != "limit_reached" || capture.AttemptCount != 0 || capture.PermanentRechecked {
				t.Fatal("URL history became a synthetic observed attempt", capture)
			}
		})
	}
}
