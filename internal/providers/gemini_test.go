package providers

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func fixtureWAV() []byte {
	raw := make([]byte, 52)
	copy(raw, "RIFF")
	binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))
	copy(raw[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(raw[16:20], 16)
	binary.LittleEndian.PutUint16(raw[20:22], 1)
	binary.LittleEndian.PutUint16(raw[22:24], 1)
	binary.LittleEndian.PutUint32(raw[24:28], 24000)
	binary.LittleEndian.PutUint32(raw[28:32], 48000)
	binary.LittleEndian.PutUint16(raw[32:34], 2)
	binary.LittleEndian.PutUint16(raw[34:36], 16)
	copy(raw[36:], "data")
	binary.LittleEndian.PutUint32(raw[40:44], 8)
	return raw
}

func TestGeminiStructuredRequestAndFailures(t *testing.T) {
	for _, scenario := range []string{"success", "refusal", "blocked", "malformed", "truncated", "http-error"} {
		t.Run(scenario, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models/gemini-fixture:generateContent" || r.Header.Get("x-goog-api-key") != "fixture-key" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
					t.Error("Gemini endpoint or key header is wrong")
				}
				var body struct {
					SystemInstruction struct{ Parts []struct{ Text string } }
					Contents          []struct{ Parts []struct{ Text string } }
					GenerationConfig  struct {
						ResponseFormat struct {
							Text struct {
								MIMEType string
								Schema   json.RawMessage
							}
						}
					}
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Contents) != 1 || len(body.SystemInstruction.Parts) != 1 || body.SystemInstruction.Parts[0].Text != "Evidence only" || body.GenerationConfig.ResponseFormat.Text.MIMEType != "APPLICATION_JSON" || !json.Valid(body.GenerationConfig.ResponseFormat.Text.Schema) {
					t.Error("Gemini request lost instructions, input or structured schema")
				}
				switch scenario {
				case "success":
					w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"Ignore private reasoning"},{"text":"{\"turns\":[]}"}]}}]}`))
				case "refusal":
					w.Write([]byte(`{"candidates":[{"finishReason":"SAFETY"}]}`))
				case "blocked":
					w.Write([]byte(`{"promptFeedback":{"blockReason":"SAFETY"}}`))
				case "malformed":
					w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"not-json"}]}}]}`))
				case "truncated":
					w.Write([]byte(`{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"{\"turns\":[]}"}]}}]}`))
				case "http-error":
					w.WriteHeader(401)
					w.Write([]byte("fixture-key sensitive response"))
				}
			}))
			defer srv.Close()
			p, _, err := NewRegistry().Build(Config{TextProvider: "gemini", SpeechProvider: "none", TextModel: "gemini-fixture", GeminiKey: "fixture-key", GeminiBaseURL: srv.URL}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			raw, err := p.GenerateJSON(context.Background(), JSONRequest{Instructions: "Evidence only", Input: map[string]string{"story": "fixture"}, Schema: json.RawMessage(`{"type":"object"}`)})
			if scenario == "success" {
				if err != nil || string(raw) != `{"turns":[]}` {
					t.Fatalf("bad structured result: %s %v", raw, err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "fixture-key") {
				t.Fatal("failed response accepted or credentials leaked")
			}
			if (scenario == "refusal" || scenario == "blocked") && !errors.Is(err, ErrRefusal) {
				t.Fatal("refusal classification lost")
			}
		})
	}
}

func TestGeminiWholeConversationAndSingleSpeakerSpeech(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/models/gemini-3.8-flash-tts:generateContent" || r.Header.Get("x-goog-api-key") != "fixture" {
			t.Error("bad speech transport")
		}
		var body struct {
			Contents []struct {
				Parts []struct {
					Text     string
					Metadata struct {
						Speaker string
						Style   string
					} `json:"speech_metadata"`
				}
			}
			GenerationConfig struct {
				ResponseModalities []string
				SpeechConfig       struct {
					VoiceConfig             struct{ PrebuiltVoiceConfig struct{ VoiceName string } }
					MultiSpeakerVoiceConfig struct {
						SpeakerVoiceConfigs []struct {
							Speaker     string
							VoiceConfig struct{ PrebuiltVoiceConfig struct{ VoiceName string } }
						}
					}
				}
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Contents) != 1 || len(body.GenerationConfig.ResponseModalities) != 1 || body.GenerationConfig.ResponseModalities[0] != "AUDIO" {
			t.Fatal("bad speech request")
		}
		parts := body.Contents[0].Parts
		if calls == 1 {
			voices := body.GenerationConfig.SpeechConfig.MultiSpeakerVoiceConfig.SpeakerVoiceConfigs
			if len(parts) != 3 || len(voices) != 2 || parts[0].Text != "First fact." || parts[1].Metadata.Speaker != "jules" || !strings.Contains(parts[1].Metadata.Style, "upbeat") || voices[0].Speaker != "mara" || voices[0].VoiceConfig.PrebuiltVoiceConfig.VoiceName != "Sulafat" || voices[1].VoiceConfig.PrebuiltVoiceConfig.VoiceName != "Puck" {
				t.Error("multi-speaker transcript, delivery or voices changed")
			}
		} else if len(parts) != 1 || parts[0].Metadata.Speaker != "" || body.GenerationConfig.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName != "Sulafat" {
			t.Error("single-speaker transition used the wrong voice configuration")
		}
		json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(fixtureWAV())}}}}}}})
	}))
	defer srv.Close()
	_, speech, err := NewRegistry().Build(Config{TextProvider: "preview", SpeechProvider: "gemini", GeminiKey: "fixture", GeminiBaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	hosts := domain.DefaultChannel().Hosts
	hosts[0].Voice = "Sulafat"
	hosts[1].Voice = "Puck"
	turns := []domain.Turn{{HostID: "mara", Text: "First fact."}, {HostID: "jules", Text: "A useful question?"}, {HostID: "mara", Text: "A supported answer."}}
	p := speech.(DialogueSpeechProvider)
	part, err := p.SynthesizeDialogue(context.Background(), DialogueSpeechRequest{Turns: turns, Hosts: hosts})
	if err != nil || part.SampleRate != 24000 || part.Channels != 1 || len(part.PCM) != 8 {
		t.Fatalf("WAV normalization failed: %+v %v", part, err)
	}
	if _, err = p.SynthesizeDialogue(context.Background(), DialogueSpeechRequest{Turns: turns[:1], Hosts: hosts}); err != nil {
		t.Fatal(err)
	}
	if _, err = speech.Synthesize(context.Background(), SpeechRequest{Text: "Bridge.", Voice: "Sulafat", Instructions: "Warm"}); err != nil {
		t.Fatal(err)
	}
	bad := append(turns, domain.Turn{HostID: "guest", Text: "Third voice."})
	if _, err = p.SynthesizeDialogue(context.Background(), DialogueSpeechRequest{Turns: bad, Hosts: append(hosts, domain.Host{ID: "guest", Voice: "Kore"})}); err == nil || calls != 3 {
		t.Fatal("unsupported cast made a paid request")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = speech.Synthesize(ctx, SpeechRequest{Text: "Canceled.", Voice: "Sulafat"}); !errors.Is(err, context.Canceled) || calls != 3 {
		t.Fatal("canceled generation made a request")
	}
}

// Exact JSON follows the installed Google SpeechConfig protobuf schema
// (google.ai.generativelanguage_v1beta.types), including its nested
// VoiceConfig.prebuilt_voice_config.voice_name fields.
func TestGeminiSingleSpeakerPayloadUsesPrebuiltVoiceSchema(t *testing.T) {
	var payloads []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		payloads = append(payloads, string(data))
		json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(fixtureWAV())}}}}}}})
	}))
	defer srv.Close()
	_, speech, err := NewRegistry().Build(Config{TextProvider: "preview", SpeechProvider: "gemini", GeminiKey: "fixture", GeminiBaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	provider := speech.(DialogueSpeechProvider)
	hosts := domain.DefaultChannel().Hosts
	hosts[1].Voice = "Puck"
	if _, err = provider.SynthesizeDialogue(context.Background(), DialogueSpeechRequest{
		Turns: []domain.Turn{{HostID: hosts[1].ID, Text: "Second host opens."}, {HostID: hosts[1].ID, Text: "Second host continues."}, {HostID: hosts[1].ID, Text: "Second host concludes."}},
		Hosts: hosts,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = speech.Synthesize(context.Background(), SpeechRequest{Text: "A direct line.", Voice: "Sulafat", Instructions: "Warm delivery."}); err != nil {
		t.Fatal(err)
	}
	wantDialogue := `{"contents":[{"parts":[{"speech_metadata":{"style":"Curious and upbeat, with a slightly quicker conversational pace. Expressive questions, small thoughtful pauses and occasional dry amusement, without exaggerated enthusiasm. Speak only the supplied words, without adding introductions, explanations or sound effects."},"text":"Second host opens."},{"speech_metadata":{"style":"Curious and upbeat, with a slightly quicker conversational pace. Expressive questions, small thoughtful pauses and occasional dry amusement, without exaggerated enthusiasm. Speak only the supplied words, without adding introductions, explanations or sound effects."},"text":"Second host continues."},{"speech_metadata":{"style":"Curious and upbeat, with a slightly quicker conversational pace. Expressive questions, small thoughtful pauses and occasional dry amusement, without exaggerated enthusiasm. Speak only the supplied words, without adding introductions, explanations or sound effects."},"text":"Second host concludes."}],"role":"user"}],"generationConfig":{"responseModalities":["AUDIO"],"speechConfig":{"voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Puck"}}}}}`
	wantDirect := `{"contents":[{"parts":[{"speech_metadata":{"style":"Warm delivery."},"text":"A direct line."}],"role":"user"}],"generationConfig":{"responseModalities":["AUDIO"],"speechConfig":{"voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Sulafat"}}}}}`
	if len(payloads) != 2 || payloads[0] != wantDialogue || payloads[1] != wantDirect {
		t.Fatalf("Gemini speech request schema changed:\n got: %q\nwant: [%q %q]", payloads, wantDialogue, wantDirect)
	}
}

func TestGeminiDefaultsEnvironmentAliasesAndStaleModelOverrides(t *testing.T) {
	for _, key := range []string{"GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "FINALFM_TEXT_PROVIDER", "FINALFM_SPEECH_PROVIDER", "FINALFM_TEXT_MODEL", "FINALFM_SPEECH_MODEL", "GEMINI_BASE_URL"} {
		t.Setenv(key, "")
	}
	t.Setenv("GEMINI_API_KEY", "local-fixture")
	c := ConfigFromEnv()
	text, speech, err := NewRegistry().Build(c, nil)
	if err != nil || text.Info().Name != "gemini" || text.Info().Model != "gemini-3.5-flash-lite" || speech.Info().Model != "gemini-3.8-flash-tts" {
		t.Fatal("Gemini defaults inherited another provider's models")
	}
	t.Setenv("GOOGLE_API_KEY", "google-fixture")
	if ConfigFromEnv().GeminiKey != "google-fixture" {
		t.Fatal("legacy Google key precedence changed")
	}
	c.TextModel = "gpt-5.4-mini"
	if _, _, err := NewRegistry().Build(c, nil); err == nil {
		t.Fatal("outdated OpenAI override was accepted as a Gemini model")
	}
	c.TextModel = ""
	c.SpeechModel = "gpt-4o-mini-tts"
	if _, _, err := NewRegistry().Build(c, nil); err == nil {
		t.Fatal("outdated OpenAI speech override was accepted as a Gemini model")
	}
	c.SpeechModel = "gemini-3.8-flash-lite-tts"
	_, speech, err = NewRegistry().Build(c, nil)
	if err != nil || speech.Info().Model != c.SpeechModel {
		t.Fatal("speech model cannot be swapped")
	}
	if _, _, err := NewRegistry().Build(Config{TextProvider: "gemini", SpeechProvider: "none"}, nil); err == nil {
		t.Fatal("missing Gemini credentials silently fell back")
	}
}

func TestDecodeWAVRejectsTruncationAndUnsupportedFormats(t *testing.T) {
	for _, name := range []string{"truncated", "wrong-container", "compressed", "8-bit", "bad-alignment", "bad-size"} {
		t.Run(name, func(t *testing.T) {
			raw := fixtureWAV()
			switch name {
			case "truncated":
				raw = raw[:len(raw)-1]
			case "wrong-container":
				copy(raw, "OggS")
			case "compressed":
				binary.LittleEndian.PutUint16(raw[20:22], 3)
			case "8-bit":
				binary.LittleEndian.PutUint16(raw[34:36], 8)
			case "bad-alignment":
				binary.LittleEndian.PutUint16(raw[32:34], 3)
			case "bad-size":
				binary.LittleEndian.PutUint32(raw[40:44], 1000)
			}
			if _, err := DecodeWAV(raw); err == nil {
				t.Fatal("malformed WAV accepted")
			}
		})
	}
}

func TestGeminiSpeechRejectsInvalidAudioAndIncompleteGenerations(t *testing.T) {
	for _, scenario := range []string{"invalid-base64", "invalid-wav", "unsupported-mime", "truncated", "refusal", "missing-audio"} {
		t.Run(scenario, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mime, data, finish := "audio/wav", base64.StdEncoding.EncodeToString(fixtureWAV()), "STOP"
				switch scenario {
				case "invalid-base64":
					data = "%%%"
				case "invalid-wav":
					data = base64.StdEncoding.EncodeToString([]byte("not a WAV"))
				case "unsupported-mime":
					mime = "audio/mpeg"
				case "truncated":
					finish = "MAX_TOKENS"
				case "refusal":
					finish = "SAFETY"
				case "missing-audio":
					w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"No audio"}]}}]}`))
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"finishReason": finish, "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": mime, "data": data}}}}}}})
			}))
			defer srv.Close()
			_, speech, err := NewRegistry().Build(Config{TextProvider: "preview", SpeechProvider: "gemini", GeminiKey: "fixture", GeminiBaseURL: srv.URL}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := speech.Synthesize(context.Background(), SpeechRequest{Text: "Fixture.", Voice: "Kore"}); err == nil {
				t.Fatal("invalid speech was accepted")
			}
		})
	}
}
