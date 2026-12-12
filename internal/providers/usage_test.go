package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

type recordingUsage struct {
	events   []usage.Event
	canceled bool
}

func (sink *recordingUsage) RecordUsage(ctx context.Context, event usage.Event) error {
	sink.canceled = sink.canceled || ctx.Err() != nil
	sink.events = append(sink.events, event)
	return nil
}

func TestUsageRecordsEachRetryAndKeepsPrivateResponseBodiesOut(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(503)
			w.Write([]byte(`{"error":"private-key and source text"}`))
			return
		}
		w.Write([]byte(`{"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8},"secret":"private-key and source text"}`))
	}))
	defer srv.Close()
	sink := &recordingUsage{}
	client := transport{base: srv.URL, client: srv.Client(), maxAttempts: 3, recorder: sink, retryWait: func(context.Context, time.Duration) error { return nil }}
	ctx := usage.WithScope(context.Background(), "ai-tech", "story-id", "dialogue")
	ctx = usage.WithProvider(ctx, "gemini", "fixture-model", "fixture-endpoint", "")
	if _, err := client.post(ctx, "/generate", struct{}{}, 4096); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 3 || sink.canceled {
		t.Fatal("retries or recording context lost")
	}
	for i, event := range sink.events {
		if event.Attempt != i+1 || event.StationID != "ai-tech" || event.Stage != "dialogue" || event.ResourceID != "story-id" {
			t.Fatalf("attempt context lost: %+v", event)
		}
		if i < 2 && (event.HTTPStatus != 503 || event.Tokens != nil) {
			t.Fatal("failed attempt usage invented")
		}
	}
	if sink.events[2].Tokens == nil || sink.events[2].Tokens.Input != 12 {
		t.Fatal("success usage missing")
	}
	raw, _ := json.Marshal(sink.events)
	if strings.Contains(string(raw), "private-key") || strings.Contains(string(raw), "source text") {
		t.Fatal("private response body retained")
	}
}

type canceledTransport struct{ cancel context.CancelFunc }

func (rt canceledTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.cancel()
	return nil, context.Canceled
}

func TestCanceledRequestStillRecordsAnUnknownAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &recordingUsage{}
	client := transport{base: "https://example.com", client: &http.Client{Transport: canceledTransport{cancel}}, recorder: sink}
	ctx = usage.WithProvider(ctx, "gemini", "fixture", "fixture", "speech")
	_, err := client.post(ctx, "/generate", struct{}{}, 10)
	if !errors.Is(err, context.Canceled) || len(sink.events) != 1 || sink.canceled || sink.events[0].Outcome != "canceled" || sink.events[0].Tokens != nil {
		t.Fatalf("cancellation erased usage: %+v %v", sink, err)
	}
}
