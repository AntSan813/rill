package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func TestJSONValidationRetriesAcrossAdapters(t *testing.T) {
	for _, adapter := range []struct {
		name     string
		provider func(transport) TextProvider
		envelope string
	}{
		{"openai", func(tr transport) TextProvider { return &OpenAIText{transport: tr, model: "fixture"} }, `{"output":[{"content":[{"type":"output_text","text":%s}]}]}`},
		{"compatible", func(tr transport) TextProvider { return &CompatibleText{transport: tr, model: "fixture"} }, `{"choices":[{"finish_reason":"stop","message":{"content":%s}}]}`},
		{"gemini", func(tr transport) TextProvider { return &GeminiText{transport: tr, model: "gemini-fixture"} }, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%s}]}}]}`},
		{"anthropic", func(tr transport) TextProvider { return &AnthropicText{transport: tr, model: "fixture"} }, `{"stop_reason":"end_turn","content":[{"type":"text","text":%s}]}`},
	} {
		for _, scenario := range []string{"recovers", "exhausted", "no_validation"} {
			t.Run(adapter.name+"/"+scenario, func(t *testing.T) {
				calls := 0
				var payload string
				sink := &recordingUsage{}
				tr := transport{base: "https://fixture.invalid", maxAttempts: 3, recorder: sink, client: &http.Client{Transport: attemptRoundTrip(func(r *http.Request) (*http.Response, error) {
					calls++
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					if calls > 1 && string(body) != payload {
						t.Fatal("validation retry changed the request")
					}
					payload = string(body)
					answer := `{"reason":""}`
					if scenario == "recovers" && calls > 1 {
						answer = `{"reason":"Reported result."}`
					}
					quoted, _ := json.Marshal(answer)
					return fixtureResponse(r, 200, fmt.Sprintf(adapter.envelope, quoted)), nil
				})}}
				request := JSONRequest{Task: "story_judge", Input: "fixture", Schema: json.RawMessage(`{"type":"object"}`), Validate: func(raw json.RawMessage) error {
					var value struct{ Reason string }
					if json.Unmarshal(raw, &value) != nil || value.Reason == "" {
						return ErrMalformed
					}
					return nil
				}}
				want := 1 + MalformedJSONRetries
				if scenario == "no_validation" {
					request.Validate, want = nil, 1
				}
				raw, err := adapter.provider(tr).GenerateJSON(context.Background(), request)
				if calls != want || len(sink.events) != want || (scenario == "exhausted" && !errors.Is(err, ErrMalformed)) || (scenario != "exhausted" && err != nil) {
					t.Fatal("validation retry or bound failed", calls, len(sink.events), string(raw), err)
				}
				for i, event := range sink.events {
					if event.Attempt != i+1 {
						t.Fatal("retry reset the attempt sequence", sink.events)
					}
				}
			})
		}
	}
}

func TestJSONValidationRetryRechecksStopAndCancellation(t *testing.T) {
	for _, scenario := range []string{"stop", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			tr, db, gate, ctx := controlledTransport(t, 2, 1, func(r *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(r, 200, `{}`), nil
			})
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			validate := func(json.RawMessage) error {
				if scenario == "cancel" {
					cancel()
				} else {
					policy, err := db.ProductionPolicy(ctx)
					if err != nil {
						t.Fatal(err)
					}
					policy.Stopped = true
					if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
						t.Fatal(err)
					}
				}
				return ErrMalformed
			}
			decode := func(raw []byte) (json.RawMessage, error) { return raw, nil }
			payload := map[string]any{"max_tokens": 100}
			_, err := tr.postJSON(ctx, "/generate", payload, 1024, decode, payload, "max_tokens", 100, validate)
			blocked, ok := usage.Blocked(err)
			if scenario == "stop" && (!ok || blocked.Code != "production_stopped") || scenario == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("retry bypassed stop/cancellation", err)
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, "")
			if err != nil || calls != 1 || len(events) != 1 || events[0].Attempt != 1 || events[0].Admission.State != "settled" || gate.Running().Attempts != 0 {
				t.Fatal("blocked retry lost or added a charge", calls, events, err)
			}
		})
	}
}
