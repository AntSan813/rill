package providers

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func paceScope(stage string) context.Context {
	return usage.WithScope(context.Background(), "station", "story", stage)
}

func TestRequestPacerSpacesDispatchesAndDoesNotChargeCanceledWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		start := time.Now()
		if err := p.acquire(paceScope("dialogue")); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(paceScope("speech"))
		canceled := make(chan error, 1)
		go func() { canceled <- p.acquire(ctx) }()
		synctest.Wait()
		time.Sleep(time.Second)
		cancel()
		if err := <-canceled; err != context.Canceled {
			t.Fatal("canceled waiter dispatched", err)
		}
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != 5*time.Second {
			t.Fatal("requests were not spaced or cancellation consumed a slot", time.Since(start))
		}
		if err := p.acquire(paceScope("review")); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != 10*time.Second {
			t.Fatal("text role bypassed pacing", time.Since(start))
		}
	})
}

func TestRequestPacerForegroundPassesQueuedBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		order := make(chan string, 2)
		go func() {
			if err := p.acquire(paceScope("story_judge")); err != nil {
				t.Error(err)
			}
			order <- "judge"
		}()
		synctest.Wait()
		go func() {
			if err := p.acquire(paceScope("dialogue")); err != nil {
				t.Error(err)
			}
			order <- "dialogue"
		}()
		synctest.Wait()
		if got := <-order; got != "dialogue" {
			t.Fatal("background work passed a waiting listener", got)
		}
		if got := <-order; got != "judge" {
			t.Fatal(got)
		}
	})
}

func TestRequestPacerForegroundPassesBackgroundPreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		order := make(chan string, 2)
		go func() {
			if err := p.acquire(usage.WithBackground(paceScope("dialogue"))); err != nil {
				t.Error(err)
			}
			order <- "background-dialogue"
		}()
		synctest.Wait()
		go func() {
			if err := p.acquire(paceScope("dialogue")); err != nil {
				t.Error(err)
			}
			order <- "listener-dialogue"
		}()
		synctest.Wait()
		if got := <-order; got != "listener-dialogue" {
			t.Fatal("background preparation passed a listener", got)
		}
		if got := <-order; got != "background-dialogue" {
			t.Fatal(got)
		}
	})
}

func TestRequestPacerPromotesAlreadyQueuedPreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		order := make(chan string, 2)
		go func() {
			if err := p.acquire(usage.WithBackground(paceScope("speech"))); err != nil {
				t.Error(err)
			}
			order <- "optional"
		}()
		synctest.Wait()
		promoted := usage.WithBackground(paceScope("speech"))
		go func() {
			if err := p.acquire(promoted); err != nil {
				t.Error(err)
			}
			order <- "requested"
		}()
		synctest.Wait()
		usage.PromoteBackground(promoted)
		synctest.Wait()
		if got := <-order; got != "requested" {
			t.Fatal("requested shared job retained background priority", got)
		}
		if got := <-order; got != "optional" {
			t.Fatal(got)
		}
	})
}

func TestRequestPacerMatchingDefersWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		start := time.Now()
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			err := p.acquire(paceScope("story_matching"))
			if !IsPacingDeferred(err) || RetryAfter(err) != 5*time.Second {
				t.Fatal("matching queued instead of deferring", err)
			}
		}
		if time.Now() != start {
			t.Fatal("deferrals burned matching time")
		}
		time.Sleep(5 * time.Second)
		if err := p.acquire(paceScope("story_matching")); err != nil {
			t.Fatal("later matching slot was lost", err)
		}
	})
}

func TestCredentialPacerSharedAcrossModelsRolesAndSpeech(t *testing.T) {
	r := NewRegistry()
	c := Config{TextProvider: "gemini", SpeechProvider: "gemini", GeminiKey: "fixture"}
	text, speech, err := r.Build(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := text.(*GeminiText).transport.pacer
	if p == nil || speech.(*GeminiSpeech).transport.pacer != p || p.minimum != 0 {
		t.Fatal("credential-wide unpaced default was not shared")
	}
	c.TextModel, c.SpeechModel = "gemini-other-text", "gemini-other-tts"
	otherText, otherSpeech, err := r.Build(c, nil)
	if err != nil || otherText.(*GeminiText).transport.pacer != p || otherSpeech.(*GeminiSpeech).transport.pacer != p {
		t.Fatal("model save reset credential pacing", err)
	}
	c.GeminiKey = "different-fixture"
	otherText, _, err = r.Build(c, nil)
	if err != nil || otherText.(*GeminiText).transport.pacer == p {
		t.Fatal("different credential shared quota", err)
	}
	c.GeminiKey, c.GeminiBaseURL = "fixture", "https://different-fixture.invalid"
	otherText, _, err = r.Build(c, nil)
	if err != nil || otherText.(*GeminiText).transport.pacer == p {
		t.Fatal("different endpoint shared quota", err)
	}
}

func TestProviderPacerConfigurationAndRemovedEnvironmentRates(t *testing.T) {
	for _, rate := range []float64{math.NaN(), math.Inf(1), -1, 0, .001, 60001} {
		value, _ := builtinDefinition(Config{}, "gemini")
		value.Limits.RequestsPerMinute = &rate
		if ValidateProviderDefinition(value, false) == nil {
			t.Fatal("invalid saved request rate accepted", rate)
		}
	}
	for _, rate := range []float64{.01, 12, 60, 60000} {
		value, _ := builtinDefinition(Config{}, "gemini")
		value.Limits.RequestsPerMinute = &rate
		if ValidateProviderDefinition(value, false) != nil {
			t.Fatal("valid saved rate rejected", rate)
		}
		c := Config{TextProvider: "gemini", SpeechProvider: "gemini", GeminiKey: "fixture", ProviderDefinitions: map[string]ProviderDefinition{"gemini": value}}
		text, speech, err := NewRegistry().Build(c, nil)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := requestSpacing(requestRate(value.Limits))
		p := text.(*GeminiText).transport.pacer
		if p == nil || p.minimum != want || speech.(*GeminiSpeech).transport.pacer != p {
			t.Fatal("saved rate did not reach shared pacer", rate)
		}
	}
	for _, name := range []string{"GEMINI", "OPENAI", "COMPATIBLE", "ANTHROPIC"} {
		t.Setenv("FINALFM_"+name+"_REQUESTS_PER_MINUTE", "1")
	}
	c := ConfigFromEnv()
	c.TextProvider, c.SpeechProvider, c.GeminiKey = "gemini", "gemini", "fixture"
	text, speech, err := NewRegistry().Build(c, nil)
	if err != nil || text.(*GeminiText).transport.pacer.minimum != 0 || speech.(*GeminiSpeech).transport.pacer.minimum != 0 {
		t.Fatal("removed environment rates still imposed fixed pacing", err)
	}
}

func TestTransportShares429And503BackoffAndRetryAfter(t *testing.T) {
	for _, status := range []int{429, 503} {
		for _, advice := range []string{"", "90", "date"} {
			t.Run(fmt.Sprintf("%d/%s", status, advice), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := newRequestPacer(5 * time.Second)
					start := time.Now()
					var dispatched []time.Duration
					client := &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
						dispatched = append(dispatched, time.Since(start))
						response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}
						if len(dispatched) == 1 {
							response.StatusCode = status
							if advice == "date" {
								response.Header.Set("Retry-After", start.Add(90*time.Second).Format(http.TimeFormat))
							} else {
								response.Header.Set("Retry-After", advice)
							}
						}
						return response, nil
					})}
					matching := transport{base: "https://fixture.invalid", client: client, pacer: p, maxAttempts: 3}
					speech := transport{base: "https://fixture.invalid", client: client, pacer: p}
					if _, err := matching.post(paceScope("story_matching"), "/match", struct{}{}, 100); !IsTransient(err) {
						t.Fatal("transient response lost", err)
					}
					// A different role must observe the first role's backoff.
					if advice != "" {
						_, err := speech.post(paceScope("speech"), "/speech", struct{}{}, 100)
						if !IsPacingDeferred(err) || !IsTransient(err) || RetryAfter(err) != 90*time.Second || len(dispatched) != 1 || time.Now() != start {
							t.Fatal("over-budget backoff waited or dispatched early", err, dispatched)
						}
						time.Sleep(90 * time.Second)
					}
					if _, err := speech.post(paceScope("speech"), "/speech", struct{}{}, 100); err != nil {
						t.Fatal(err)
					}
					want := 30 * time.Second
					if advice != "" {
						want = 90 * time.Second
					}
					if len(dispatched) != 2 || dispatched[1] != want {
						t.Fatal("credential backoff/advice bypassed", dispatched, want)
					}
				})
			})
		}
	}
}

func TestGeminiRetryInfoDelaysPeerSpeech(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var dispatched []time.Duration
		client := &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
			dispatched = append(dispatched, time.Since(start))
			response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}
			if len(dispatched) == 1 {
				response.StatusCode = 429
				response.Body = io.NopCloser(strings.NewReader(`{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"90s"}]}}`))
			}
			return response, nil
		})}
		text, speech, err := NewRegistry().Build(Config{TextProvider: "gemini", SpeechProvider: "gemini", GeminiKey: "fixture"}, client)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := text.GenerateJSON(paceScope("story_matching"), JSONRequest{Task: "story_matching"}); !IsTransient(err) {
			t.Fatal("transient response lost", err)
		}
		if _, err := speech.(*GeminiSpeech).transport.post(paceScope("speech"), "/fixture", struct{}{}, 100); !IsPacingDeferred(err) || RetryAfter(err) != 90*time.Second || len(dispatched) != 1 {
			t.Fatal("long Gemini advice retained the foreground request", err, dispatched)
		}
		time.Sleep(90 * time.Second)
		if _, err := speech.(*GeminiSpeech).transport.post(paceScope("speech"), "/fixture", struct{}{}, 100); err != nil {
			t.Fatal(err)
		}
		if len(dispatched) != 2 || dispatched[1] != 90*time.Second {
			t.Fatal("Gemini retry advice did not reach peer speech", dispatched)
		}
	})
}

func TestLegacyGeminiVoiceSpacingDoesNotCreateFixedPacing(t *testing.T) {
	t.Setenv("FINALFM_GEMINI_VOICE_SPACING", "30s")
	config := ConfigFromEnv()
	config.TextProvider, config.SpeechProvider, config.GeminiKey = "gemini", "gemini", "fixture"
	text, speech, err := NewRegistry().Build(config, nil)
	if err != nil || text.(*GeminiText).transport.pacer.minimum != 0 || speech.(*GeminiSpeech).transport.pacer.minimum != 0 {
		t.Fatal("legacy spacing created fixed pacing", err)
	}
}

func TestTransportPacerCountsAllWaitsAgainstOneMinute(t *testing.T) {
	for _, initial := range []time.Duration{0, 40 * time.Second} {
		t.Run(initial.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newRequestPacer(5 * time.Second)
				p.honorAdvice(initial)
				started := time.Now()
				var starts []time.Duration
				tr := transport{base: "https://fixture.invalid", pacer: p, maxAttempts: 3, client: &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
					starts = append(starts, time.Since(started))
					return fixtureResponse(request, 503, `{}`), nil
				})}}
				_, err := tr.post(paceScope("dialogue"), "/fixture", struct{}{}, 100)
				wantCalls, wantUntil := 2, 90*time.Second
				if initial > 0 {
					wantCalls, wantUntil = 1, 70*time.Second
				}
				if !IsTransient(err) || len(starts) != wantCalls || starts[0] != initial || initial == 0 && starts[1] != 30*time.Second || time.Since(started) > time.Minute {
					t.Fatal("pacer bypassed the transport wait budget", starts, err, time.Since(started))
				}
				if !p.until.Equal(started.Add(wantUntil)) {
					t.Fatal("deferral discarded shared provider backoff", p.until)
				}
			})
		})
	}
}

func TestTransportPacerDefersBeforeRequestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(time.Second)
		p.honorAdvice(20 * time.Second)
		ctx, cancel := context.WithTimeout(paceScope("speech"), 22*time.Second)
		defer cancel()
		started := time.Now()
		tr := transport{base: "https://fixture.invalid", pacer: p, client: &http.Client{Transport: attemptRoundTrip(func(*http.Request) (*http.Response, error) {
			t.Fatal("deadline could not fit pacing and useful work")
			return nil, nil
		})}}
		if _, err := tr.post(ctx, "/fixture", struct{}{}, 100); !IsPacingDeferred(err) || RetryAfter(err) != 20*time.Second || time.Now() != started {
			t.Fatal("unusable pacing wait held the request until cancellation", err, time.Since(started))
		}
	})
}

func TestRequestPacerBoundsForegroundStreakForQueuedBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(time.Second)
		if err := p.acquire(paceScope("speech")); err != nil {
			t.Fatal(err)
		}
		order := make(chan string, 6)
		go func() {
			if err := p.acquire(paceScope("story_judge")); err != nil {
				t.Error(err)
			}
			order <- "background"
		}()
		synctest.Wait()
		for i := 0; i < 5; i++ {
			go func() {
				if err := p.acquire(paceScope("dialogue")); err != nil {
					t.Error(err)
				}
				order <- "foreground"
			}()
		}
		synctest.Wait()
		foreground := 1
		for range 6 {
			got := <-order
			if got == "background" {
				if foreground > 4 {
					t.Fatal("foreground demand starved queued background", foreground)
				}
				foreground = -100
			} else {
				foreground++
			}
		}
	})
}

func TestRequestPacerMatchingGetsFairTurnAtLateSourceCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		starts := 0
		writer := &OpenAIText{model: "fixture", transport: transport{base: "https://fixture.invalid", pacer: p, client: &http.Client{Transport: attemptRoundTrip(func(request *http.Request) (*http.Response, error) {
			starts++
			return fixtureResponse(request, 200, `{ "output": [{"content":[{"type":"output_text","text":"{}"}]}] }`), nil
		})}}}
		for round := 0; round < 3; round++ {
			for i := 0; i < 4; i++ {
				if err := p.acquire(paceScope("dialogue")); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(2 * time.Minute)
			if err := p.acquire(paceScope("speech")); err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			prepared, err := PrepareMatchingRequest(paceScope("story_matching"), writer)
			if err != nil || time.Since(at) != 5*time.Second {
				t.Fatal("late source checks cannot get a fair turn", err, time.Since(at))
			}
			if _, err := writer.GenerateJSON(prepared, JSONRequest{Task: "story_matching"}); err != nil || time.Since(at) != 5*time.Second || starts != 2*round+1 {
				t.Fatal("matching grant was paced twice or not dispatched", err, starts, time.Since(at))
			}
			if _, err := writer.GenerateJSON(prepared, JSONRequest{Task: "story_matching"}); err != nil || starts != 2*(round+1) || time.Since(at) != 10*time.Second {
				t.Fatal("a consumed matching grant bypassed pacing twice", err, starts)
			}
		}
	})
}

func TestRequestPacerFairTurnAtExactWaitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newRequestPacer(5 * time.Second)
		for i := 0; i < 4; i++ {
			if err := p.acquire(paceScope("speech")); err != nil {
				t.Fatal(err)
			}
		}
		p.wait = func(ctx context.Context, _ time.Duration, _ <-chan struct{}) error { <-ctx.Done(); return ctx.Err() }
		writer := &OpenAIText{transport: transport{pacer: p}}
		if _, err := PrepareMatchingRequest(paceScope("story_matching"), writer); err != nil {
			t.Fatal("a ready fair turn lost the timer/deadline tie", err)
		}
	})
}

// Existing transport/admission tests advance pacing alongside their fake retry
// wait, so exercising a real overload never adds wall-clock sleeps.
func fakePacerClock(p *requestPacer) {
	if p == nil {
		return
	}
	var mu sync.Mutex
	clock := time.Now()
	p.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	p.wait = func(ctx context.Context, delay time.Duration, _ <-chan struct{}) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		mu.Lock()
		clock = clock.Add(delay)
		mu.Unlock()
		return nil
	}
}
