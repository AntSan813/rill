package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func TestDecisionRatesAreEditableWithoutGenerationAndPreserveSnapshots(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	w := request(t, h, http.MethodGet, "/v1/settings/pricing", nil, 200)
	var response struct {
		Settings usage.PricingSettings `json:"settings"`
		Models   []struct {
			providers.Info
			Role     string      `json:"role"`
			Rate     *usage.Rate `json:"rate"`
			Tracking bool        `json:"tracking_available"`
		} `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	rates := []usage.Rate{}
	for _, model := range response.Models {
		if model.Name != "openrouter" {
			continue
		}
		if !strings.HasSuffix(model.Role, " comparison") || !model.Tracking || model.Rate == nil || !model.Rate.Valid() || !strings.Contains(model.Rate.Source, "verified 2026-10-08") {
			t.Fatalf("decision rate unavailable: %+v", model)
		}
		rates = append(rates, *model.Rate)
	}
	if len(rates) != 3 {
		t.Fatal("Costs omitted a comparison model", len(rates))
	}
	at := response.Settings.TrackingStartedAt.Add(time.Second)
	event := usage.Event{Operation: usage.Operation{Provider: rates[0].Provider, Model: rates[0].Model, Namespace: rates[0].Namespace, StationID: "ai-tech", Stage: "decision_topic"}, At: at, Attempt: 1, Outcome: "response", HTTPStatus: 200, Tokens: &usage.Tokens{Input: 1e6}}
	if err := s.Store.RecordUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	rates[0].InputPerMillion = "0.084"
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": response.Settings.Version, "rates": rates}, 200)
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": response.Settings.Version, "rates": rates}, 409)
	event.At = at.Add(time.Second)
	if err := s.Store.RecordUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	events, err := s.Store.UsageEvents(context.Background(), at, "")
	if err != nil || len(events) != 2 || events[0].EstimatedUSD == nil || *events[0].EstimatedUSD != 0.084 || *events[1].EstimatedUSD != 0.042 || events[0].Rate.Source != "Custom rate" {
		t.Fatalf("rate save rewrote history: %+v %v", events, err)
	}
	rates[0].Namespace = "different-endpoint"
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": response.Settings.Version + 1, "rates": rates[:1]}, 400)
}
