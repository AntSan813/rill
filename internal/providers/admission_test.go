package providers

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type attemptRoundTrip func(*http.Request) (*http.Response, error)

func (roundTrip attemptRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func fixtureResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: request}
}

func controlledTransport(t *testing.T, allowance int64, concurrent int, roundTrip attemptRoundTrip) (transport, *store.Store, *usage.Gate, context.Context) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "attempts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: testBudget(allowance * 1_000_000), ConcurrentAttempts: concurrent, ConcurrentJobs: concurrent, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: testBudget(allowance * 1_000_000), ConcurrentAttempts: concurrent, ConcurrentJobs: concurrent}}}
	if _, err := db.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		t.Fatal(err)
	}
	settings, _ := db.PricingSettings(context.Background())
	settings.Rates = []usage.Rate{{Provider: "gemini", Model: "fixture-model", Namespace: "fake-endpoint", InputPerMillion: "1", OutputPerMillion: "3", Source: "fixture"}}
	if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: db, RequireAccount: true, Now: func() time.Time { return at }}
	client := transport{base: "https://fake-transport.example", client: &http.Client{Transport: roundTrip}, maxAttempts: 3, recorder: db, admission: gate, retryWait: func(context.Context, time.Duration) error { return nil }}
	ctx := usage.WithProvider(usage.WithScope(context.Background(), channel.ID, "story", "dialogue"), "gemini", "fixture-model", "fake-endpoint", "")
	return client, db, gate, ctx
}

func waitAttempt(t *testing.T, channel <-chan struct{}) {
	t.Helper()
	select {
	case <-channel:
	case <-time.After(3 * time.Second):
		t.Fatal("fake transport did not start")
	}
}

func TestAdmissionRetryChargesEveryDispatchAndRechecksStop(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		name := "allowance"
		if stopped {
			name = "stop_between_retries"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client, db, gate, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				return fixtureResponse(request, 503, `{"error":"private prompt and credentials"}`), nil
			})
			client.retryWait = func(context.Context, time.Duration) error {
				if gate.Running().Attempts != 0 {
					t.Error("retry backoff retained an attempt slot")
				}
				if stopped {
					policy, err := db.ProductionPolicy(context.Background())
					if err != nil {
						return err
					}
					policy.Stopped = true
					_, err = db.SaveProductionPolicy(context.Background(), policy, policy.Version)
					return err
				}
				return nil
			}
			_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300, "private": "unrecorded"}, 1024)
			blocked, ok := usage.Blocked(err)
			// Each zero-cost 503 leaves the budget intact; the transport stops at three tries.
			want, attempts := "", 3
			if stopped {
				want, attempts = "production_stopped", 1
			}
			if stopped && (!ok || blocked.Code != want) || !stopped && err == nil || int(calls.Load()) != attempts {
				t.Fatalf("retry escaped admission: sends=%d error=%v", calls.Load(), err)
			}
			events, err := db.UsageEvents(context.Background(), gate.Now().Add(-time.Hour), "")
			if err != nil || len(events) != attempts {
				t.Fatal("retry added/missed an attempt", len(events), err)
			}
			for i, event := range events {
				if event.Admission.State != "settled" || event.ID == 0 || event.Attempt != attempts-i || event.EstimatedUSD == nil || *event.EstimatedUSD != 0 || event.Tokens != nil || *event.Admission.ChargedMicroUSD != 0 {
					t.Fatalf("retry did not retain unknown attempt: %+v", event)
				}
			}
		})
	}
}

func TestAdmissionReservationIsBeforeDispatchAndPinsInFlightRate(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var db *store.Store
	client, repository, gate, ctx := controlledTransport(t, 3, 1, func(request *http.Request) (*http.Response, error) {
		events, err := db.UsageEvents(context.Background(), time.Time{}, "")
		if err != nil || len(events) != 1 || events[0].Admission.State != "reserved" {
			t.Error("HTTP dispatch preceded its durable reservation", events, err)
		}
		close(started)
		<-release
		return fixtureResponse(request, 200, `{"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3}}`), nil
	})
	db = repository
	settings, _ := db.PricingSettings(context.Background())
	settings.Rates = []usage.Rate{{Provider: "gemini", Model: "fixture-model", Namespace: "fake-endpoint", InputPerMillion: "1", OutputPerMillion: "3", Source: "fixture"}}
	settings, err := db.SavePricing(context.Background(), settings, settings.Version)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
		result <- err
	}()
	waitAttempt(t, started)
	settings.Rates[0].InputPerMillion, settings.Rates[0].OutputPerMillion = "100", "100"
	if _, err := db.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	events, _ := db.UsageEvents(context.Background(), gate.Now().Add(-time.Hour), "")
	if len(events) != 1 || events[0].Rate.InputPerMillion != "1" || events[0].EstimatedUSD == nil || *events[0].EstimatedUSD != 11.0/1e6 || events[0].Admission.State != "settled" {
		t.Fatalf("in-flight repricing changed reservation: %+v", events)
	}
}

func TestAdmissionFailedReservationSendsNothing(t *testing.T) {
	var calls atomic.Int32
	client, db, _, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return fixtureResponse(request, 200, `{}`), nil
	})
	policy, _ := db.ProductionPolicy(context.Background())
	policy.Stopped = true
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
	if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "production_stopped" || calls.Load() != 0 {
		t.Fatal("stop dispatched a request", err, calls.Load())
	}
	policy, _ = db.ProductionPolicy(context.Background())
	policy.Stopped = false
	if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err = client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
	if err == nil || calls.Load() != 0 {
		t.Fatal("a failed durable reservation still dispatched HTTP")
	}
}

func TestAdmissionAttemptContentionDeniesRatherThanQueues(t *testing.T) {
	started, release := make(chan struct{}, 4), make(chan struct{})
	var calls atomic.Int32
	client, db, gate, ctx := controlledTransport(t, 3, 1, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return fixtureResponse(request, 200, `{}`), nil
	})
	result := make(chan error, 1)
	go func() {
		_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
		result <- err
	}()
	waitAttempt(t, started)
	_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
	if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "generation_busy" || calls.Load() != 1 {
		t.Fatal("concurrency admission queued/dispatched another attempt", err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024); err != nil {
		t.Fatal("finished slot was not released", err)
	}
	events, _ := db.UsageEvents(context.Background(), gate.Now().Add(-time.Hour), "")
	if len(events) != 2 || calls.Load() != 2 || gate.Running().Attempts != 0 {
		t.Fatal("concurrency denial charged a non-dispatch")
	}
}

func TestAdmissionRedirectCannotReplayOutsideReservation(t *testing.T) {
	var calls atomic.Int32
	client, db, gate, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		response := fixtureResponse(request, 307, "")
		response.Header.Set("Location", "https://fake-transport.example/different")
		return response, nil
	})
	_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
	events, _ := db.UsageEvents(context.Background(), gate.Now().Add(-time.Hour), "")
	if err == nil || calls.Load() != 1 || len(events) != 1 || events[0].HTTPStatus != 307 {
		t.Fatal("redirect replay escaped dispatch admission", err, calls.Load())
	}
}

type unsupportedGeneratedAdapter struct{}

func (unsupportedGeneratedAdapter) Info() Info {
	return Info{Name: "unsupported-fixture", Mode: "generated"}
}

func TestAdmissionUnsupportedGeneratedAdapterFailsClosed(t *testing.T) {
	if err := ConfigureAdmission(unsupportedGeneratedAdapter{}, &usage.Gate{}); err == nil {
		t.Fatal("controlled mode accepted an adapter without pre-dispatch support")
	}
	if err := ConfigureAdmission(Preview{}, &usage.Gate{}); err != nil {
		t.Fatal("local preview was treated as paid work", err)
	}
}

func TestRequestCostBoundsUseWireInputAndTextOrSpeechOutput(t *testing.T) {
	for _, test := range []struct {
		name, path, raw string
		output          int64
	}{
		{"gemini_text", "/models/writer:generateContent", `{"systemInstruction":{"parts":[{"text":"instructions"}]},"contents":[{"parts":[{"text":"report"}]}],"generationConfig":{"maxOutputTokens":123,"responseFormat":{"schema":{"type":"object"}}}}`, 123},
		{"responses", "/responses", `{"instructions":"instructions","input":"report","max_output_tokens":77}`, 77},
		{"compatible", "/chat/completions", `{"messages":[{"content":"report"}],"max_tokens":45}`, 45},
		{"openai_speech", "/audio/speech", `{"input":"One two three","instructions":"unspoken direction"}`, 450},
		{"gemini_speech", "/models/voice:generateContent", `{"contents":[{"parts":[{"text":"One two"},{"text":"three"}]}],"generationConfig":{"responseModalities":["AUDIO"]}}`, 450},
		{"unicode_speech", "/audio/speech", `{"input":"世界你好"}`, 300},
		{"unbounded", "/responses", `{"input":"report"}`, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			bound := requestEstimate(test.path, []byte(test.raw))
			if bound.Input != int64(len(test.raw))+256 || bound.Output != test.output || bound.CachedInput != 0 {
				t.Fatalf("request bound: %+v", bound)
			}
		})
	}
}

func TestAdmissionUnpricedModelNeverDispatches(t *testing.T) {
	var calls atomic.Int32
	client, db, _, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return fixtureResponse(request, 200, `{}`), nil
	})
	ctx = usage.WithProvider(ctx, "gemini", "unpriced-fixture", "fake-endpoint", "")
	_, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024)
	blocked, ok := usage.Blocked(err)
	if !ok || blocked.Code != "model_unpriced" || !strings.Contains(blocked.Message, "Set its rate") || calls.Load() != 0 {
		t.Fatal("unpriced work escaped", err, calls.Load())
	}
	events, err := db.UsageEvents(context.Background(), time.Time{}, "")
	if err != nil || len(events) != 0 {
		t.Fatal("unpriced work created a charge", events, err)
	}
}

type lostErrorBody struct{}

func (lostErrorBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestAdmissionLostHTTPErrorBodyRetainsReservation(t *testing.T) {
	client, db, _, ctx := controlledTransport(t, 2, 1, func(request *http.Request) (*http.Response, error) {
		response := fixtureResponse(request, 503, "")
		response.Body = io.NopCloser(lostErrorBody{})
		return response, nil
	})
	client.maxAttempts = 1
	if _, err := client.post(ctx, "/generate", map[string]any{"max_output_tokens": 300}, 1024); err == nil {
		t.Fatal("lost error response succeeded")
	}
	events, err := db.UsageEvents(context.Background(), time.Time{}, "")
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	event := events[0]
	if event.Outcome != "read_error" || event.HTTPStatus != 503 || event.EstimatedUSD != nil || event.Admission.ChargedMicroUSD == nil || *event.Admission.ChargedMicroUSD == 0 || *event.Admission.ChargedMicroUSD != *event.Admission.ReservedMicroUSD {
		t.Fatalf("lost error response became free: %+v", event)
	}
}

func testBudget(value int64) *usage.MicroUSD { amount := usage.MicroUSD(value); return &amount }
