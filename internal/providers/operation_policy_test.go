package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func retryInt(value int) *int { return &value }

func TestOperationRetriesReachSharedTextTransportWithoutChangingDefaults(t *testing.T) {
	calls := 0
	var deadlines []time.Duration
	client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
		calls++
		deadline, ok := request.Context().Deadline()
		if !ok {
			t.Fatal("operation timeout did not reach request")
		}
		deadlines = append(deadlines, time.Until(deadline))
		return fixtureResponse(request, 500, `{}`), nil
	})}
	adapter := &OpenAIText{model: "fixture", transport: transport{base: "https://fixture.invalid", client: client, maxAttempts: 3, requestTimeout: 30 * time.Second, retryWait: func(context.Context, time.Duration) error { return nil }}}
	retries := &domain.RetryOverrides{MaxAttempts: retryInt(5), RequestTimeoutSeconds: retryInt(2)}
	reviewer := withRoleInstructions(adapter, domain.RoleReviewer, "", retries)
	// Retained snapshots must not borrow the editor's mutable pointer values.
	*retries.MaxAttempts, *retries.RequestTimeoutSeconds = 1, 1
	if _, err := reviewer.GenerateJSON(context.Background(), JSONRequest{Task: "editorial_review"}); !IsTransient(err) || calls != 5 {
		t.Fatal("operation attempts were ignored or changed after construction", calls, err)
	}
	for _, deadline := range deadlines {
		if deadline <= time.Second || deadline > 2*time.Second {
			t.Fatal("operation request timeout did not reach every attempt", deadlines)
		}
	}
	if adapter.transport.maxAttempts != 3 || adapter.transport.requestTimeout != 30*time.Second {
		t.Fatal("operation changed shared adapter defaults")
	}
	calls, deadlines = 0, nil
	writer := withRoleInstructions(adapter, domain.RoleWriter, "")
	if _, err := writer.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue"}); !IsTransient(err) || calls != 3 || deadlines[0] <= 29*time.Second {
		t.Fatal("another operation inherited overrides", calls, deadlines, err)
	}
	if reviewer.Info() != adapter.Info() || !UsageTrackingAvailable(reviewer) || !AdmissionAvailable(reviewer) {
		t.Fatal("retry wrapper changed identity or hid transport capabilities")
	}
}

func TestRuntimePinsOperationRetriesThroughActualTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
			calls++
			if request.URL.Path == "/audio/speech" && calls == 3 {
				return fixtureResponse(request, 200, "\x00\x00"), nil
			}
			return fixtureResponse(request, 500, `{}`), nil
		})}
		state := InitialModelState(Info{Name: "openai", Model: "fixture", Mode: "generated"}, Info{Name: "openai", Model: "fixture-tts", Mode: "generated"})
		state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Retries: &domain.RetryOverrides{MaxAttempts: retryInt(2)}}}
		state.SpeechRetries = &domain.RetryOverrides{MaxAttempts: retryInt(3)}
		settings := ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech, Roles: state.Roles, SpeechRetries: state.SpeechRetries}
		config := Config{TextProvider: "openai", SpeechProvider: "openai", TextModel: "fixture", SpeechModel: "fixture-tts", OpenAIKey: "fixture", ProviderDefinitions: map[string]ProviderDefinition{"openai": {ID: "openai", Name: "OpenAI", APIType: "openai", BaseURL: "https://fixture.invalid", Limits: ProviderLimits{MaxAttempts: 1, MaxRetryWaitSeconds: 60}}}}
		runtime, err := NewRuntime(nil, config, client, nil, nil, settings, state)
		if err != nil {
			t.Fatal(err)
		}
		pinned := runtime.Pin(context.Background())
		old, _ := SnapshotFromContext(pinned)
		if _, err := old.TextProviderFor(domain.RoleReviewer).GenerateJSON(pinned, JSONRequest{Task: "editorial_review"}); !IsTransient(err) || calls != 2 {
			t.Fatal("runtime omitted role retry override", calls, err)
		}
		calls = 0
		if _, err := old.TextProviderFor(domain.RoleWriter).GenerateJSON(pinned, JSONRequest{Task: "dialogue"}); !IsTransient(err) || calls != 1 {
			t.Fatal("operation override changed another operation's provider policy", calls, err)
		}
		calls = 0
		if _, err := old.Speech.Synthesize(pinned, SpeechRequest{Text: "Fixture audio", Voice: "marin"}); err != nil || calls != 3 {
			t.Fatal("runtime omitted speech retry override", calls, err)
		}
		next, err := runtime.PrepareRoleSettings(state.Text, state.Speech, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Publish(2, next, state.SpeechIdentities)
		calls = 0
		old, _ = SnapshotFromContext(runtime.Pin(pinned))
		if _, err := old.TextProviderFor(domain.RoleReviewer).GenerateJSON(pinned, JSONRequest{Task: "editorial_review"}); !IsTransient(err) || calls != 2 || old.Revision != 1 {
			t.Fatal("new settings replaced in-flight operation policy", calls, err)
		}
		calls = 0
		if _, err := runtime.Current().TextProviderFor(domain.RoleReviewer).GenerateJSON(context.Background(), JSONRequest{Task: "editorial_review"}); !IsTransient(err) || calls != 1 {
			t.Fatal("clearing operation override did not restore provider policy", calls, err)
		}
	})
}

func TestOperationTimeoutAppliesPerRequestAndOverridesClientDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		calls := 0
		client := &http.Client{Timeout: 100 * time.Millisecond, Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
			calls++
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}
		provider := &OpenAIText{model: "fixture", transport: transport{base: "https://fixture.invalid", client: client, maxAttempts: 3}}
		wrapped := withRoleInstructions(provider, domain.RoleWriter, "", &domain.RetryOverrides{RequestTimeoutSeconds: retryInt(2)})
		_, err := wrapped.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue"})
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 || time.Since(started) != 2*time.Second || client.Timeout != 100*time.Millisecond {
			t.Fatal("request timeout ignored, retried ambiguous dispatch or mutated shared client", calls, time.Since(started), err)
		}
	})
}

func TestProviderRetryWaitBudgetIncludesPacing(t *testing.T) {
	for _, budget := range []time.Duration{40 * time.Second, 2 * time.Minute} {
		t.Run(budget.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				p := newRequestPacer(0)
				p.honorAdvice(20 * time.Second)
				var starts []time.Duration
				client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
					starts = append(starts, time.Since(started))
					if len(starts) == 1 {
						response := fixtureResponse(request, 503, `{}`)
						response.Header.Set("Retry-After", "50")
						return response, nil
					}
					return fixtureResponse(request, 200, `{}`), nil
				})}
				tr := transport{base: "https://fixture.invalid", client: client, pacer: p, maxAttempts: 3, maxRetryWait: budget}
				_, err := tr.post(paceScope("dialogue"), "/fixture", struct{}{}, 100)
				if budget == 40*time.Second {
					if !IsTransient(err) || len(starts) != 1 || time.Since(started) != 20*time.Second {
						t.Fatal("pacing and retry waits escaped shared provider wait budget", starts, time.Since(started), err)
					}
				} else if err != nil || len(starts) != 2 || starts[0] != 20*time.Second || starts[1] != 70*time.Second {
					t.Fatal("provider retry wait was capped by the former one-minute default", starts, err)
				}
			})
		})
	}
}

func TestNoFixedPacingStillSharesRetryAfter(t *testing.T) {
	for _, status := range []int{429, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				p := newRequestPacer(0)
				calls := 0
				client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
					calls++
					response := fixtureResponse(request, 200, `{}`)
					if calls == 3 {
						response.StatusCode = status
						response.Header.Set("Retry-After", "90")
					}
					return response, nil
				})}
				tr := transport{base: "https://fixture.invalid", client: client, pacer: p}
				for range 2 {
					if _, err := tr.post(paceScope("dialogue"), "/fixture", struct{}{}, 100); err != nil || time.Now() != started {
						t.Fatal("empty rate imposed fixed pacing", err, time.Since(started))
					}
				}
				if _, err := tr.post(paceScope("dialogue"), "/fixture", struct{}{}, 100); !IsTransient(err) {
					t.Fatal("upstream failure lost", err)
				}
				if _, err := tr.post(paceScope("speech"), "/fixture", struct{}{}, 100); !IsPacingDeferred(err) || RetryAfter(err) != 90*time.Second || calls != 3 || time.Now() != started {
					t.Fatal("empty rate bypassed shared Retry-After", err, calls)
				}
				time.Sleep(90 * time.Second)
				if _, err := tr.post(paceScope("speech"), "/fixture", struct{}{}, 100); err != nil || calls != 4 {
					t.Fatal("expired Retry-After remained blocked", err, calls)
				}
			})
		})
	}
}

func TestMatchingPreparationSharesProviderWaitBudget(t *testing.T) {
	for _, budget := range []time.Duration{2 * time.Second, 5 * time.Second} {
		t.Run(budget.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newRequestPacer(5 * time.Second)
				for range 4 {
					if err := p.acquire(paceScope("speech")); err != nil {
						t.Fatal(err)
					}
				}
				calls := 0
				writer := &OpenAIText{model: "fixture", transport: transport{base: "https://fixture.invalid", pacer: p, maxRetryWait: budget, maxAttempts: 3, client: &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
					calls++
					return fixtureResponse(request, 500, `{}`), nil
				})}}}
				started := time.Now()
				ctx, err := PrepareMatchingRequest(paceScope("story_matching"), writer)
				if budget < 5*time.Second {
					if !IsPacingDeferred(err) || time.Now() != started || calls != 0 {
						t.Fatal("matching ignored provider wait budget before its claim", err, time.Since(started))
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if _, err := writer.GenerateJSON(ctx, JSONRequest{Task: "story_matching"}); !IsTransient(err) || calls != 1 || time.Since(started) != 5*time.Second {
					t.Fatal("matching grant wait was not counted against retry budget", err, calls, time.Since(started))
				}
			})
		})
	}
}

func TestSpeechRetriesPreserveDialogueVoicesAndUsageAdmission(t *testing.T) {
	for _, dialogue := range []bool{false, true} {
		t.Run(fmt.Sprint(dialogue), func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := request.Context().Deadline()
				if !ok || time.Until(deadline) > 2*time.Second {
					t.Fatal("speech timeout did not reach request")
				}
				if calls == 1 {
					return fixtureResponse(request, 500, `{}`), nil
				}
				if dialogue {
					body := fmt.Sprintf(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(fixtureWAV()))
					return fixtureResponse(request, 200, body), nil
				}
				return fixtureResponse(request, 200, "\x00\x00"), nil
			})}
			tr := transport{base: "https://fixture.invalid", client: client, maxAttempts: 1, retryWait: func(context.Context, time.Duration) error { return nil }}
			var adapter SpeechProvider = &OpenAISpeech{model: "fixture", transport: tr}
			if dialogue {
				adapter = &GeminiSpeech{model: "gemini-fixture-tts", transport: tr}
			}
			wrapped := withSpeechRetries(adapter, &domain.RetryOverrides{MaxAttempts: retryInt(2), RequestTimeoutSeconds: retryInt(2)})
			_, supportsDialogue := wrapped.(DialogueSpeechProvider)
			if supportsDialogue != dialogue || len(Voices(wrapped)) != len(Voices(adapter)) || wrapped.Info() != adapter.Info() || !UsageTrackingAvailable(wrapped) || !AdmissionAvailable(wrapped) {
				t.Fatal("speech wrapper changed optional capabilities or identity")
			}
			var err error
			if dialogue {
				_, err = wrapped.(DialogueSpeechProvider).SynthesizeDialogue(context.Background(), DialogueSpeechRequest{Turns: []domain.Turn{{HostID: "host", Text: "Fixture audio"}}, Hosts: []domain.Host{{ID: "host", Voice: "Puck"}}})
			} else {
				_, err = wrapped.Synthesize(context.Background(), SpeechRequest{Text: "Fixture audio", Voice: "marin"})
			}
			if err != nil || calls != 2 {
				t.Fatal("speech override did not reach actual transport", err, calls)
			}
		})
	}
}

func TestCustomProviderUsageParsesAPITypeAndRetainsLedgerIdentity(t *testing.T) {
	sink := &recordingUsage{}
	tr := transport{base: "https://fixture.invalid", apiType: "gemini", client: &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
		return fixtureResponse(request, 200, `{"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8}}`), nil
	})}, recorder: sink}
	ctx := usage.WithProvider(context.Background(), "my-gemini", "custom-model", "custom-endpoint", "speech")
	if _, err := tr.post(ctx, "/fixture", json.RawMessage(`{}`), 1024); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].Provider != "my-gemini" || sink.events[0].Namespace != "custom-endpoint" || sink.events[0].Tokens == nil || sink.events[0].Tokens.Input != 12 || !sink.events[0].UsageReported {
		t.Fatal("custom provider lost usage or changed ledger namespace", sink.events)
	}
}
