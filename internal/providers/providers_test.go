package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIResponsesRequestAndFailures(t *testing.T) {
	for _, scenario := range []string{"success", "refusal", "malformed", "incomplete", "http-error"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("invalid provider request")
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid request JSON")
				}
				format := body["text"].(map[string]any)["format"].(map[string]any)
				if body["model"] != "fixture-model" || body["store"] != false || format["type"] != "json_schema" || format["strict"] != true || format["name"] != "dialogue" {
					t.Errorf("request lost schema or configuration: %+v", body)
				}
				switch scenario {
				case "success":
					w.Write([]byte(`{"status":"completed","output":[{"type":"reasoning","summary":[]},{"type":"message","content":[{"type":"output_text","text":"{\"turns\":[]}"}]}]}`))
				case "refusal":
					w.Write([]byte(`{"status":"completed","output":[{"content":[{"type":"refusal","refusal":"No"}]}]}`))
				case "malformed":
					w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"not-json"}]}]}`))
				case "incomplete":
					w.Write([]byte(`{"status":"incomplete","output":[]}`))
				case "http-error":
					w.WriteHeader(401)
					w.Write([]byte(`{"error":"fixture-key sensitive body"}`))
				}
			}))
			defer server.Close()
			p := &OpenAIText{transport: transport{base: server.URL, key: "fixture-key", client: server.Client()}, model: "fixture-model"}
			raw, err := p.GenerateJSON(context.Background(), JSONRequest{Task: "dialogue", Instructions: "Use supplied evidence", Input: map[string]string{"story": "fixture"}, Schema: json.RawMessage(`{"type":"object"}`)})
			if scenario == "success" {
				if err != nil || string(raw) != `{"turns":[]}` {
					t.Fatalf("bad response %s %v", raw, err)
				}
				return
			}
			if err == nil {
				t.Fatal("invalid provider response accepted")
			}
			if scenario == "refusal" && !errors.Is(err, ErrRefusal) {
				t.Fatal("refusal classification lost")
			}
			if strings.Contains(err.Error(), "fixture-key") {
				t.Fatal("provider error leaked sensitive response body")
			}
		})
	}
}

func TestCompatibleProviderAndSpeechTransport(t *testing.T) {
	var chats, speech int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/chat/completions":
			chats++
			if body["response_format"].(map[string]any)["type"] != "json_schema" {
				t.Error("compatible adapter lost structured output")
			}
			w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"approved\":true,\"issues\":[]}"}}]}`))
		case "/audio/speech":
			speech++
			if body["response_format"] != "pcm" || body["voice"] != "cedar" || body["instructions"] != "Conversational" {
				t.Error("speech contract lost")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write([]byte{0, 0, 1, 0})
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p, tts, err := NewRegistry().Build(Config{TextProvider: "openai-compatible", SpeechProvider: "openai", TextModel: "local-model", SpeechModel: "fixture-tts", CompatibleBaseURL: server.URL, CompatibleKey: "fixture", OpenAIBaseURL: server.URL, OpenAIKey: "fixture"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.GenerateJSON(context.Background(), JSONRequest{Task: "editorial_review", Input: map[string]string{}, Schema: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatal(err)
	}
	part, err := tts.Synthesize(context.Background(), SpeechRequest{Text: "Fixture", Voice: "cedar", Instructions: "Conversational"})
	if err != nil || part.SampleRate != 24000 || part.Channels != 1 || len(part.PCM) != 4 || chats != 1 || speech != 1 {
		t.Fatalf("audio normalization failed: %+v %v", part, err)
	}
}

func TestConfigurationIsExplicitAndExtensible(t *testing.T) {
	r := NewRegistry()
	p, s, err := r.Build(Config{TextProvider: "auto", SpeechProvider: "auto"}, nil)
	if err != nil || p.Info().Mode != "preview" || s.Info().Mode != "unavailable" {
		t.Fatal("no-key mode is misrepresented")
	}
	if _, _, err = r.Build(Config{TextProvider: "openai", SpeechProvider: "none"}, nil); err == nil {
		t.Fatal("explicit missing credential silently fell back")
	}
	r.RegisterText("another-vendor", func(Config, *http.Client) (TextProvider, error) { return Preview{}, nil })
	if _, _, err = r.Build(Config{TextProvider: "another-vendor", SpeechProvider: "none"}, nil); err != nil {
		t.Fatal("custom provider cannot be registered")
	}
}

func TestEndpointChangesInvalidateProviderCacheIdentity(t *testing.T) {
	r := NewRegistry()
	c := Config{TextProvider: "openai-compatible", SpeechProvider: "none", TextModel: "same-model", CompatibleBaseURL: "http://localhost:8000/v1", CompatibleKey: "fixture"}
	first, _, err := r.Build(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.CompatibleBaseURL = "http://localhost:9000/v1"
	second, _, err := r.Build(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Info().Fingerprint() == second.Info().Fingerprint() {
		t.Fatal("provider swap reused another endpoint's cached work")
	}
}

func TestCompatibleStartupNamesMissingKeyBeforeMissingEndpoint(t *testing.T) {
	config := Config{TextProvider: "openai-compatible", TextModel: "fixture-model", SpeechProvider: "none"}
	if _, _, err := NewRegistry().Build(config, nil); !errors.Is(err, ErrModelNotReady) || !strings.Contains(err.Error(), "FINALFM_COMPATIBLE_API_KEY") {
		t.Fatal("missing key was hidden by the missing endpoint", err)
	}
	config.CompatibleKey = "fixture-sensitive-compatible-key"
	if _, _, err := NewRegistry().Build(config, nil); err != ErrModelNotReady {
		t.Fatal("configured key hid the missing endpoint", err)
	}
}
