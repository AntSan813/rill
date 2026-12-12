package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCurrentFallbackModelDefaults(t *testing.T) {
	if DefaultAnthropicTextModel != "claude-haiku-5-5" || DefaultOpenAITextModel != "gpt-5.6-luna" {
		t.Fatal("stale provider model default")
	}
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none"}, nil, nil, nil)
	claude := []string{}
	for _, choice := range runtime.TextCatalog() {
		if choice.Provider == "anthropic" {
			claude = append(claude, choice.Model)
		}
	}
	if !reflect.DeepEqual(claude, []string{"claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-5"}) {
		t.Fatal("stale or expanded Anthropic fallback catalog", claude)
	}
}

func configureCatalog(config *Config, provider, key, base string) {
	switch provider {
	case "gemini":
		config.GeminiKey, config.GeminiBaseURL = key, base
	case "anthropic":
		config.AnthropicKey, config.AnthropicBaseURL = key, base
	case "openai":
		config.OpenAIKey, config.OpenAIBaseURL = key, base
	case "openai-compatible":
		config.CompatibleKey, config.CompatibleBaseURL = key, base
	}
}

func catalogIDs(runtime *Runtime, provider string, text bool) []string {
	result := []string{}
	if text {
		for _, model := range runtime.TextCatalog() {
			if model.Provider == provider && strings.Contains(model.Model, "fixture") {
				result = append(result, model.Model)
			}
		}
	} else {
		for _, model := range runtime.SpeechCatalog() {
			if model.Provider == provider && strings.Contains(model.Model, "fixture") {
				result = append(result, model.Model)
			}
		}
	}
	return result
}

func TestLiveCatalogParsingFilteringPaginationAndCaching(t *testing.T) {
	fixtures := []struct {
		provider, first, second, pageParam string
		text, speech                       []string
	}{
		{"gemini", `{"models":[{"name":"models/gemini-fixture-text","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-fixture-tts","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-fixture-image","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-fixture-native-audio","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-fixture-embedding","supportedGenerationMethods":["embedContent"]},{"name":"models/gemini-fixture-SUPERSECRET","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-fixture-<script>","supportedGenerationMethods":["generateContent"]}],"nextPageToken":"next"}`, `{"models":[{"name":"models/gemini-fixture-next","supportedGenerationMethods":["generateContent"]}]}`, "pageToken", []string{"gemini-fixture-next", "gemini-fixture-text"}, []string{"gemini-fixture-tts"}},
		{"anthropic", `{"data":[{"id":"claude-fixture-text","display_name":"SUPERSECRET"},{"id":"unrelated-fixture"},{"id":"claude-fixture-SUPERSECRET"},{"id":"claude-fixture-<script>"}],"has_more":true,"last_id":"next"}`, `{"data":[{"id":"claude-fixture-next"}],"has_more":false}`, "after_id", []string{"claude-fixture-next", "claude-fixture-text"}, []string{}},
		{"openai", `{"data":[{"id":"gpt-fixture-text"},{"id":"o4-fixture-reasoning"},{"id":"gpt-fixture-image"},{"id":"gpt-fixture-audio"},{"id":"gpt-fixture-tts"},{"id":"gpt-fixture-transcribe"},{"id":"gpt-fixture-realtime"},{"id":"gpt-fixture-search"},{"id":"text-embedding-fixture"},{"id":"whisper-fixture"},{"id":"gpt-fixture-SUPERSECRET"},{"id":"gpt-fixture-<script>"}],"has_more":true,"last_id":"next"}`, `{"data":[{"id":"gpt-fixture-next"}],"has_more":false}`, "after", []string{"gpt-fixture-next", "gpt-fixture-text", "o4-fixture-reasoning"}, []string{"gpt-fixture-tts"}},
		{"openai-compatible", `{"data":[{"id":"vendor/fixture-custom"},{"id":"fixture-SUPERSECRET"},{"id":"fixture-<script>"}],"has_more":true,"last_id":"next"}`, `{"data":[{"id":"vendor/fixture-next"}]}`, "after", []string{"vendor/fixture-custom", "vendor/fixture-next"}, []string{}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.provider, func(t *testing.T) {
			var calls atomic.Int32
			var fail atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.Method != http.MethodGet || request.URL.Path != "/v1/models" || strings.Contains(request.URL.RawQuery, "SUPERSECRET") {
					t.Error("model discovery did not use a safe read-only request", request.URL)
				}
				switch fixture.provider {
				case "gemini":
					if request.Header.Get("x-goog-api-key") != "SUPERSECRET" {
						t.Error("Gemini key header missing")
					}
				case "anthropic":
					if request.Header.Get("x-api-key") != "SUPERSECRET" || request.Header.Get("anthropic-version") != "2023-06-01" {
						t.Error("Anthropic key/version header missing")
					}
				default:
					if request.Header.Get("Authorization") != "Bearer SUPERSECRET" {
						t.Error("bearer key header missing")
					}
				}
				if fail.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					fmt.Fprint(w, `{"error":"SUPERSECRET"}`)
					return
				}
				if request.URL.Query().Get(fixture.pageParam) == "next" {
					fmt.Fprint(w, fixture.second)
				} else {
					fmt.Fprint(w, fixture.first)
				}
			}))
			defer server.Close()
			config := Config{TextProvider: "preview", SpeechProvider: "none"}
			configureCatalog(&config, fixture.provider, "SUPERSECRET", server.URL+"/v1")
			runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
			runtime.RefreshCatalog(context.Background(), false)
			if got := catalogIDs(runtime, fixture.provider, true); !reflect.DeepEqual(got, fixture.text) {
				t.Fatal("text filtering lost or admitted models", got)
			}
			if got := catalogIDs(runtime, fixture.provider, false); !reflect.DeepEqual(got, fixture.speech) {
				t.Fatal("speech filtering lost or admitted models", got)
			}
			data, _ := json.Marshal([]any{runtime.TextCatalog(), runtime.SpeechCatalog(), runtime.ProviderStatuses()})
			if strings.Contains(string(data), "SUPERSECRET") || strings.Contains(string(data), "\\u003cscript\\u003e") {
				t.Fatal("discovery exposed upstream secrets or labels", string(data))
			}
			runtime.RefreshCatalog(context.Background(), false)
			if calls.Load() != 2 {
				t.Fatal("fresh catalog was fetched again", calls.Load())
			}
			runtime.catalogMu.Lock()
			entry := runtime.catalogCache[fixture.provider]
			entry.checkedAt = time.Now().Add(-61 * time.Minute)
			runtime.catalogCache[fixture.provider] = entry
			runtime.catalogMu.Unlock()
			runtime.RefreshCatalog(context.Background(), false)
			if calls.Load() != 4 {
				t.Fatal("expired catalog was not fetched", calls.Load())
			}
			runtime.RefreshCatalog(context.Background(), true)
			if calls.Load() != 6 {
				t.Fatal("explicit refresh ignored", calls.Load())
			}
			fail.Store(true)
			runtime.RefreshCatalog(context.Background(), true)
			if got := catalogIDs(runtime, fixture.provider, true); !reflect.DeepEqual(got, fixture.text) {
				t.Fatal("provider outage discarded last good list", got)
			}
			runtime.RefreshCatalog(context.Background(), false)
			if calls.Load() != 7 {
				t.Fatal("failed list was not briefly cached", calls.Load())
			}
		})
	}
}

func TestCatalogFallbackDefaultsAndInvalidResponse(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":"broken"}`, `not JSON`, `{"data":[],"has_more":true}`, `{"data":[{"id":"gpt-fixture-text"}],"has_more":true,"last_id":"repeat"}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { fmt.Fprint(w, body) }))
			defer server.Close()
			runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture-key", OpenAIBaseURL: server.URL}, server.Client(), nil, nil)
			if _, err := runtime.listModels(context.Background(), runtime.config, "openai"); err == nil {
				t.Fatal("malformed model list validated a key")
			}
			runtime.RefreshCatalog(context.Background(), true)
			if got := catalogIDs(runtime, "openai", true); len(got) != 0 {
				t.Fatal("malformed or incomplete pagination published partial list", got)
			}
			found := false
			for _, choice := range runtime.TextCatalog() {
				found = found || choice.Provider == "openai" && choice.Model == DefaultOpenAITextModel
			}
			if !found {
				t.Fatal("provider failure removed built-in fallback")
			}
		})
	}
}

func TestCredentialValidationErrorsAreSafeAndRedirectsStayLocal(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":"fixture-secret-key"}`)
			}))
			defer server.Close()
			runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture-secret-key", OpenAIBaseURL: server.URL}, server.Client(), nil, nil)
			_, err := runtime.listModels(context.Background(), runtime.config, "openai")
			if err == nil || strings.Contains(err.Error(), "fixture-secret-key") {
				t.Fatal("bad key was accepted or echoed", err)
			}
			if (status == 401 || status == 403) && !errors.Is(err, ErrCredentialRejected) {
				t.Fatal("rejected key did not receive a plain validation error", err)
			}
		})
	}
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { leaked.Add(1) }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", GeminiKey: "fixture-secret-key", GeminiBaseURL: origin.URL}, origin.Client(), nil, nil)
	if _, err := runtime.listModels(context.Background(), runtime.config, "gemini"); err == nil || leaked.Load() != 0 {
		t.Fatal("model list forwarded credential across a redirect", err, leaked.Load())
	}
}

func TestProviderAddressChangeInvalidatesCatalog(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if strings.HasPrefix(request.URL.Path, "/new/") {
			fmt.Fprint(w, `{"data":[{"id":"gpt-fixture-new"}]}`)
		} else {
			fmt.Fprint(w, `{"data":[{"id":"gpt-fixture-old"}]}`)
		}
	}))
	defer server.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture-key", OpenAIBaseURL: server.URL, AllowPrivateCompatibleEndpoints: true}, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), false)
	value := entryFixture("openai", "OpenAI", "openai", server.URL+"/new")
	if err := runtime.SetEntries(map[string]ProviderEntry{"openai": {Definition: &value}}); err != nil {
		t.Fatal(err)
	}
	runtime.RefreshCatalog(context.Background(), false)
	if got := catalogIDs(runtime, "openai", true); !reflect.DeepEqual(got, []string{"gpt-fixture-new"}) || calls.Load() != 2 {
		t.Fatal("address change retained a fresh old-endpoint list", got, calls.Load())
	}
}

func TestStaleCatalogResponseCannotReplaceChangedAddress(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if !strings.HasPrefix(request.URL.Path, "/new/") {
			once.Do(func() { close(started) })
			<-release
			fmt.Fprint(w, `{"data":[{"id":"gpt-fixture-old"}]}`)
		} else {
			fmt.Fprint(w, `{"data":[{"id":"gpt-fixture-new"}]}`)
		}
	}))
	defer server.Close()
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture-old-key", OpenAIBaseURL: server.URL, AllowPrivateCompatibleEndpoints: true}, server.Client(), nil, nil)
	finished := make(chan struct{})
	go func() { runtime.RefreshCatalog(context.Background(), true); close(finished) }()
	<-started
	value := entryFixture("openai", "OpenAI", "openai", server.URL+"/new")
	if err := runtime.SetEntries(map[string]ProviderEntry{"openai": {Definition: &value}}); err != nil {
		t.Fatal(err)
	}
	runtime.RefreshCatalog(context.Background(), true)
	close(release)
	<-finished
	if got := catalogIDs(runtime, "openai", true); !reflect.DeepEqual(got, []string{"gpt-fixture-new"}) {
		t.Fatal("late old-address response replaced current model list", got)
	}
}

func TestCachedCatalogCannotExposeAnotherDeployedCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"gpt-fixture-new-secret"}]}`)
	}))
	defer server.Close()
	config := Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture-old-key", OpenAIBaseURL: server.URL, providerKeys: map[string]string{"FINALFM_PROVIDER_KEY_PRIVATE": "fixture-new-secret"}}
	runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
	runtime.RefreshCatalog(context.Background(), false)
	if len(catalogIDs(runtime, "openai", true)) != 1 {
		t.Fatal("fixture did not establish the cache")
	}
	value := entryFixture("private", "Private", "openai-compatible", "https://fixture.invalid")
	if err := runtime.SetEntries(map[string]ProviderEntry{"private": {Definition: &value}}); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(runtime.TextCatalog())
	if strings.Contains(string(data), "fixture-new-secret") {
		t.Fatal("last-good cache exposed a deployment credential")
	}
}
