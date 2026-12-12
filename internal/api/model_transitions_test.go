package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

func TestModelSwitchRetainsSharedHostSegueWriterSpeechAndPinnedURL(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	_, segments, path := publishedTransition(t, s, "ai-tech", false)
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	models := []string{}
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		mu.Lock()
		models = append(models, payload.Model)
		mu.Unlock()
		if strings.HasSuffix(request.URL.Path, "/responses") {
			close(started)
			select {
			case <-release:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
			var brief editorial.TransitionBrief
			if err := json.Unmarshal([]byte(payload.Input), &brief); err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(editorial.TransitionDialogue{HostID: brief.Host.ID, Text: fixtureSegue})
			return modelJSONResponse(request, raw), nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 4800))), Request: request}, nil
	})}
	attachModelRuntime(t, s, providers.Config{TextProvider: "openai", TextModel: "fixture-old-segue-writer", SpeechProvider: "openai", SpeechModel: "fixture-old-segue-speech", OpenAIKey: "fixture", GeminiKey: "fixture"}, client)
	result := asyncTransition(h, context.Background(), "alice", path)
	transitionAwait(t, started)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	setFixtureModelRates(t, s, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel})
	decodeModels(t, secureRequest(t, h, nil, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "gemini", Model: providers.DefaultGeminiTextModel}, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel}, false), 200, admin))
	close(release)
	response := transitionAwait(t, result)
	if response.Code != 200 {
		t.Fatal("in-flight host segue failed", response.Body.String())
	}
	var segue struct {
		Writer providers.Info `json:"writer"`
		Audio  audio.Asset    `json:"audio"`
		URL    string         `json:"url"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &segue); err != nil || segue.Writer.Model != "fixture-old-segue-writer" || segue.Audio.Provider.Model != "fixture-old-segue-speech" {
		t.Fatal("segue identity changed", response.Body.String(), err)
	}
	mu.Lock()
	captured := append([]string(nil), models...)
	mu.Unlock()
	if len(captured) != 2 || captured[0] != "fixture-old-segue-writer" || captured[1] != "fixture-old-segue-speech" {
		t.Fatal("segue used switched transports", captured)
	}
	actorRequest(t, h, "alice", "GET", segue.URL, nil, 200)
	// A different immutable pair cannot use this existing line key as an
	// arbitrary asset read, even after the active model selection changes.
	other := strings.Replace(segue.URL, segments[0].ID, segments[1].ID, 1)
	actorRequest(t, h, "alice", "GET", other, nil, 400)
	mu.Lock()
	count := len(models)
	mu.Unlock()
	if count != 2 {
		t.Fatal("pinned segue read generated provider work")
	}
}
