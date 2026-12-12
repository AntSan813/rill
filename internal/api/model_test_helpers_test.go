package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func setFixtureModelRates(t *testing.T, s *api.Server, selections ...providers.ModelSelection) {
	t.Helper()
	settings, err := s.Store.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, selection := range selections {
		for _, status := range s.Models.ProviderStatuses() {
			if status.Provider == selection.Provider {
				settings.Rates = append(settings.Rates, usage.Rate{Provider: selection.Provider, Model: selection.Model, Namespace: status.Namespace, InputPerMillion: "1", OutputPerMillion: "5", CachedInputPerMillion: "0.1", Source: "Explicit fixture rate"})
			}
		}
	}
	if _, err := s.Store.SavePricing(context.Background(), settings, settings.Version); err != nil {
		t.Fatal(err)
	}
}

func modelListResponse(request *http.Request, model string) *http.Response {
	var value any = map[string]any{"data": []map[string]string{{"id": model}}}
	if request.Header.Get("x-goog-api-key") != "" {
		value = map[string]any{"models": []map[string]any{{"name": "models/" + providers.DefaultGeminiTextModel, "supportedGenerationMethods": []string{"generateContent"}}}}
	}
	data, _ := json.Marshal(value)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: request}
}
