package api_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

func TestCurationSavePersistsWithoutReplacingTheSelectedShow(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	show := importedShow(t, s, h)
	before := s.Producer.SnapshotChannel()
	body := map[string]any{"settings_version": before.SettingsVersion, "labels": []string{"Research"}, "curation": domain.CurationSettings{StoriesPerShow: 1, MaxAgeHours: 24, MaxSegmentSeconds: 240, Diversity: "priority"}}
	w := request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	var saved domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.SettingsVersion != before.SettingsVersion+1 || saved.CurationSettings().StoriesPerShow != 1 || saved.CurationSettings().MaxSegmentSeconds != 240 || domain.JSONHash(saved.Hosts) != domain.JSONHash(before.Hosts) {
		t.Fatalf("curation save altered cast or version: %+v", saved)
	}
	persisted, err := s.Store.Channel(context.Background(), saved.ID)
	if err != nil || domain.JSONHash(persisted) != domain.JSONHash(saved) {
		t.Fatal("station preferences did not persist")
	}
	active, err := s.Store.LatestShow(context.Background(), saved.ID)
	if err != nil || active.ID != show.ID {
		t.Fatal("settings save replaced the current show")
	}
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 409)
	hostEdits := []map[string]string{}
	for _, host := range before.Hosts {
		hostEdits = append(hostEdits, map[string]string{"id": host.ID, "voice": host.Voice, "delivery": host.Delivery})
	}
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/hosts", map[string]any{"settings_version": before.SettingsVersion, "hosts": hostEdits}, 409)
	configured, err := s.Producer.ProduceConfigured(context.Background())
	if err != nil || len(configured.Items) != 1 {
		t.Fatalf("configured rundown not used: %+v %v", configured, err)
	}
}

func TestInvalidCurationNeverChangesStationSettings(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	before := s.Producer.SnapshotChannel()
	for _, fixture := range []struct {
		labels []string
		policy domain.CurationSettings
	}{
		{nil, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, Diversity: "balanced"}},
		{[]string{"Research", "Research"}, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, Diversity: "balanced"}},
		{[]string{"Research"}, domain.CurationSettings{StoriesPerShow: 16, MaxAgeHours: 24, Diversity: "balanced"}},
		{[]string{"Research"}, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 0, Diversity: "balanced"}},
		{[]string{"Research"}, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, Diversity: "unknown"}},
		{[]string{"Research"}, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, MaxSegmentSeconds: 45, Diversity: "balanced"}},
		{[]string{"Research"}, domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, MaxSegmentSeconds: 601, Diversity: "balanced"}},
	} {
		request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", map[string]any{"settings_version": before.SettingsVersion, "labels": fixture.labels, "curation": fixture.policy}, 400)
	}
	if domain.JSONHash(s.Producer.SnapshotChannel()) != domain.JSONHash(before) {
		t.Fatal("invalid edit mutated station")
	}
}

type unusedMeteredText struct{}

func (unusedMeteredText) Info() providers.Info {
	return providers.Info{Name: "gemini", Model: "gemini-3.5-flash-lite", Mode: "generated", Namespace: domain.Hash("https://generativelanguage.googleapis.com/v1beta")}
}
func (unusedMeteredText) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	panic("settings reads/saves must not call providers")
}

func TestPricingSaveKeepsExactDecimalRates(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	info := s.Producer.Text.Info()
	rate := usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "0.1000000000000000001", OutputPerMillion: "0", CachedInputPerMillion: "0"}
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": 1, "rates": []usage.Rate{rate}}, 200)
	settings, err := s.Store.PricingSettings(context.Background())
	if err != nil || len(settings.Rates) != 1 || settings.Rates[0].InputPerMillion != rate.InputPerMillion {
		t.Fatalf("price lost decimal precision: %+v %v", settings, err)
	}
	if charge := usage.CostMicroUSD(&usage.Tokens{Input: 10}, &settings.Rates[0]); charge == nil || *charge != 2 {
		t.Fatal("saved price changed the exact charge", charge)
	}
}

func TestUsageReadsAndPricingSavesPreserveHistoricalCostSnapshots(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	settings, err := s.Store.PricingSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	at := settings.TrackingStartedAt.Add(time.Second)
	s.Now = func() time.Time { return at.Add(time.Hour) }
	info := s.Producer.Text.Info()
	op := usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, StationID: "ai-tech", Stage: "dialogue"}
	event := usage.Event{Operation: op, At: at, Attempt: 1, Outcome: "response", HTTPStatus: 200, Tokens: &usage.Tokens{Input: 1e6}}
	if err := s.Store.RecordUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	event.Outcome, event.Tokens, event.Attempt = "http_error", nil, 2
	if err := s.Store.RecordUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	rate := usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "2", OutputPerMillion: "3", CachedInputPerMillion: "1"}
	request(t, h, http.MethodGet, "/v1/settings/pricing", nil, 200)
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": settings.Version, "rates": []usage.Rate{rate}}, 200)
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": settings.Version, "rates": []usage.Rate{rate}}, 409)
	event.At, event.Tokens, event.Outcome, event.Attempt = at.Add(time.Minute), &usage.Tokens{Input: 1e6}, "response", 1
	if err := s.Store.RecordUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	w := request(t, h, http.MethodGet, "/v1/usage?days=0&station=ai-tech", nil, 200)
	var result struct {
		usage.Summary
		Recent []usage.Event `json:"recent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if math.Abs(result.Total.EstimatedUSD-2.3) > 1e-12 || result.Total.Requests != 3 || result.Total.UnpricedRequests != 1 || result.Total.UnknownUsage != 1 || result.Total.Retries != 1 {
		t.Fatalf("historical estimates changed or unknown usage became free: %+v", result)
	}
	if len(result.Recent) != 3 || result.Recent[0].Rate.Source != "Custom rate" {
		t.Fatal("rate snapshot missing")
	}
	request(t, h, http.MethodGet, "/v1/usage?days=8", nil, 400)
	request(t, h, http.MethodGet, "/v1/usage?station=missing", nil, 404)
	request(t, h, http.MethodPatch, "/v1/settings/pricing", map[string]any{"version": 2, "rates": []map[string]any{{"provider": info.Name, "model": info.Model, "namespace": info.Namespace, "output_per_million": 3}}}, 400)
}
