package audio_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// Hide the optional dialogue capability to exercise Gemini's direct single-turn
// transport through the same server audio boundary as OpenAI.
type singleTurnSpeech struct{ providers.SpeechProvider }

func TestSpeechTransportsReceiveWordsWithoutChangingPublishedTurns(t *testing.T) {
	for _, mode := range []string{"openai", "gemini-single", "gemini-dialogue", "gemini-chunks"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			providerName := strings.Split(mode, "-")[0]
			var received []string
			client := &http.Client{Transport: modelAudioTransport(func(r *http.Request) (*http.Response, error) {
				var payload struct {
					Input    string `json:"input"`
					Contents []struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					} `json:"contents"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					return nil, err
				}
				pcm := make([]byte, 4800)
				body := pcm
				if providerName == "openai" {
					received = append(received, payload.Input)
				} else {
					for _, content := range payload.Contents {
						for _, part := range content.Parts {
							received = append(received, part.Text)
						}
					}
					body, _ = json.Marshal(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(audio.WAV(providers.Audio{PCM: pcm, SampleRate: 24000, Channels: 1}))}}}}}}})
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
			})}
			_, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "preview", SpeechProvider: providerName, OpenAIKey: "fixture", GeminiKey: "fixture", GeminiVoiceSpacing: "0"}, client)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "gemini-single" {
				speech = singleTurnSpeech{speech}
			}
			hosts := domain.DefaultChannel().Hosts
			if providerName == "gemini" {
				hosts[0].Voice, hosts[1].Voice = "Sulafat", "Puck"
			}
			padding := ""
			if mode == "gemini-chunks" {
				padding = strings.Repeat("context ", 310)
			}
			segment := domain.Segment{ID: "numbers", Turns: []domain.Turn{
				{HostID: hosts[0].ID, Text: padding + "It is valued at $15 billion, up 3.7%.", Kind: "fact", SourceIDs: []string{"report"}},
				{HostID: hosts[1].ID, Text: padding + "The round was $250 million in 2026.", Kind: "question"},
			}}
			before, _ := json.Marshal(segment)
			manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
			if _, err := manager.RenderSegment(ctx, segment, hosts); err != nil {
				t.Fatal(err)
			}
			after, _ := json.Marshal(segment)
			if !bytes.Equal(before, after) {
				t.Fatal("speech rewrote original transcript/caption turns")
			}
			want := []string{padding + "It is valued at fifteen billion dollars, up three point seven percent.", padding + "The round was two hundred fifty million dollars in 2026."}
			if !reflect.DeepEqual(received, want) {
				t.Fatalf("speech transport received %#v; want %#v", received, want)
			}
			if _, err := manager.RenderSegment(ctx, segment, hosts); err != nil || len(received) != 2 {
				t.Fatal("cached recording was synthesized again", err)
			}
		})
	}
}
