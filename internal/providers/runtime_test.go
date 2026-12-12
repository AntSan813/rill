package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func runtimeFixture(t *testing.T, config Config, client *http.Client, recorder usage.Recorder, gate *usage.Gate) (*Runtime, ModelState) {
	t.Helper()
	registry := NewRegistry()
	text, speech, err := registry.Build(config, client)
	if err != nil {
		t.Fatal(err)
	}
	state := InitialModelState(text.Info(), speech.Info())
	settings := ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech, UpdatedAt: time.Now().UTC()}
	runtime, err := NewRuntime(registry, config, client, recorder, gate, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	return runtime, state
}

func TestModelRuntimeSwitchPinsRetryIdentityAndAdmission(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(map[bool]string{false: "finish_old_retry", true: "stop_old_retry"}[stopped], func(t *testing.T) {
			waiting, release := make(chan struct{}), make(chan struct{})
			var mu sync.Mutex
			paths := []string{}
			transport, db, gate, ctx := controlledTransport(t, 8, 2, func(request *http.Request) (*http.Response, error) {
				mu.Lock()
				paths = append(paths, request.URL.Path)
				attempt := len(paths)
				mu.Unlock()
				if attempt == 1 {
					return fixtureResponse(request, 503, `{"error":"fixture retry"}`), nil
				}
				if strings.Contains(request.URL.Path, "generateContent") {
					body := map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(fixtureWAV())}}}}}}}
					data, _ := json.Marshal(body)
					return fixtureResponse(request, 200, string(data)), nil
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(make([]byte, 4800)))), Request: request}, nil
			})
			config := Config{TextProvider: "preview", SpeechProvider: "gemini", SpeechModel: "gemini-saved-tts", GeminiKey: "fixture-key", OpenAIKey: "fixture-key"}
			runtime, state := runtimeFixture(t, config, transport.client, db, gate)
			old := runtime.Current().Speech.(*GeminiSpeech)
			fakePacerClock(old.transport.pacer)
			pricing, _ := db.PricingSettings(context.Background())
			info := old.Info()
			pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
			if _, err := db.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
				t.Fatal(err)
			}
			old.transport.retryWait = func(context.Context, time.Duration) error { close(waiting); <-release; return nil }
			pinned := runtime.Pin(ctx)
			result := make(chan error, 1)
			go func() {
				pair, _ := SnapshotFromContext(pinned)
				_, err := pair.Speech.Synthesize(pinned, SpeechRequest{Text: "Fixture retry", Voice: "Puck"})
				result <- err
			}()
			waitAttempt(t, waiting)
			pair, err := runtime.Prepare(state.Text, ModelSelection{Provider: "openai", Model: DefaultOpenAISpeechModel})
			if err != nil {
				t.Fatal(err)
			}
			state, err = state.WithSelections(state.Text, Selection(pair.Speech.Info()), pair.Speech.Info())
			if err != nil {
				t.Fatal(err)
			}
			runtime.Publish(2, pair, state.SpeechIdentities)
			if stopped {
				policy, _ := db.ProductionPolicy(context.Background())
				policy.Stopped = true
				if _, err := db.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			err = <-result
			if stopped {
				if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "production_stopped" {
					t.Fatal("replaced runtime bypassed Stop", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			captured := append([]string(nil), paths...)
			mu.Unlock()
			want := 2
			if stopped {
				want = 1
			}
			if len(captured) != want {
				t.Fatal("unexpected retry dispatch", captured)
			}
			for _, path := range captured {
				if path != "/v1beta/models/gemini-saved-tts:generateContent" {
					t.Fatal("model changed during retry", captured)
				}
			}
			events, err := db.UsageEvents(context.Background(), time.Time{}, "")
			if err != nil || len(events) != want {
				t.Fatal("retry lost ledger identity", events, err)
			}
			for _, event := range events {
				if event.Model != "gemini-saved-tts" || event.Provider != "gemini" || event.Admission == nil || event.Admission.State != "settled" {
					t.Fatal("wrong retry accounting", event)
				}
			}
			if old.transport.admission != gate || runtime.Current().Speech.(*OpenAISpeech).transport.admission != gate {
				t.Fatal("switch replaced the admission gate")
			}
			again, _ := SnapshotFromContext(runtime.Pin(pinned))
			if again.Speech != old || runtime.Current().Speech == old {
				t.Fatal("idempotent pin lost the old adapter")
			}
		})
	}
}

func TestModelRuntimeCatalogAndRestoreAreLocalAndSafe(t *testing.T) {
	var calls int
	client := &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("fixture forbids transport")
	})}
	config := Config{TextProvider: "preview", SpeechProvider: "none", TextModel: "", OpenAIKey: "", GeminiKey: ""}
	runtime, state := runtimeFixture(t, config, client, nil, nil)
	if len(runtime.TextCatalog()) != 6 || len(runtime.SpeechCatalog()) != 3 {
		t.Fatal("unexpected verified catalog expansion")
	}
	for _, choice := range runtime.TextCatalog() {
		if choice.Provider != "preview" && (choice.Ready || choice.UnavailableReason == "") {
			t.Fatal("missing credentials were reported ready", choice)
		}
	}
	if _, err := runtime.Prepare(ModelSelection{Provider: "gemini", Model: DefaultGeminiTextModel}, state.Speech); !errors.Is(err, ErrModelNotReady) {
		t.Fatal("missing credentials accepted", err)
	}
	if _, err := runtime.Prepare(ModelSelection{Provider: "openai", Model: "unlisted-model"}, state.Speech); !errors.Is(err, ErrModelNotReady) {
		t.Fatal("custom model bypassed missing credentials", err)
	}
	if calls != 0 {
		t.Fatal("catalog/restore made a provider request", calls)
	}
	state.Text = ModelSelection{Provider: "gemini", Model: DefaultGeminiTextModel}
	settings := ModelSettings{Revision: 2, Text: state.Text, Speech: state.Speech}
	if _, err := NewRuntime(nil, config, client, nil, nil, settings, state); !errors.Is(err, ErrModelNotReady) {
		t.Fatal("startup silently substituted saved unavailable provider", err)
	}
}
