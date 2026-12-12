package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/providers"
)

func TestModelAuditionUsesSelectedModelAndCachesOnlyMatchingIdentity(t *testing.T) {
	s, handler := setup(t, providers.DisabledSpeech{})
	var mu sync.Mutex
	models := []string{}
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		mu.Lock()
		models = append(models, payload.Model)
		mu.Unlock()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 4800))), Request: request}, nil
	})}
	const oldModel = "configured-audition-model"
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "openai", SpeechModel: oldModel, OpenAIKey: "fixture-key"}, client)
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	setFixtureModelRates(t, s, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel})
	path := "/v1/channels/ai-tech/voice-auditions"
	body := map[string]any{"hosts": []map[string]string{{"id": "mara", "voice": "marin"}}}
	decode := func(response *httptest.ResponseRecorder) (audio.Asset, string) {
		t.Helper()
		var value struct {
			Audio audio.Asset `json:"audio"`
			URL   string      `json:"url"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || value.Audio.Key == "" || value.URL == "" {
			t.Fatal("invalid audition response", response.Body.String(), err)
		}
		return value.Audio, value.URL
	}
	before, oldURL := decode(secureRequest(t, handler, nil, "POST", path, body, 200, admin))
	if before.Provider.Name != "openai" || before.Provider.Model != oldModel {
		t.Fatal("initial audition used another model", before)
	}
	updated := decodeModels(t, secureRequest(t, handler, nil, "PUT", modelSettingsPath, modelUpdate(1, providers.ModelSelection{Provider: "preview"}, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel}, false), 200, admin))
	after, newURL := decode(secureRequest(t, handler, nil, "POST", path, body, 200, admin))
	if after.Provider != updated.Active.Speech || after.Provider.Model != providers.DefaultOpenAISpeechModel || after.Key == before.Key || newURL == oldURL {
		t.Fatal("model switch reused the old model's audition", before, after)
	}
	again, cachedURL := decode(secureRequest(t, handler, nil, "POST", path, body, 200, admin))
	if again.Key != after.Key || again.Provider != after.Provider || cachedURL != newURL {
		t.Fatal("same selected identity lost its cached audition", after, again)
	}
	secureRequest(t, handler, nil, "GET", oldURL, nil, 200, admin)
	mu.Lock()
	captured := append([]string(nil), models...)
	mu.Unlock()
	if len(captured) != 2 || captured[0] != oldModel || captured[1] != providers.DefaultOpenAISpeechModel {
		t.Fatal("audition/cache/settings dispatched unexpected transport work", captured)
	}
}
