package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestCurationQuickTakeAndNarratorRoundTripWithoutProduction(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.Producer.Text = unusedMeteredText{}
	channel := s.Producer.SnapshotChannel()
	policy := map[string]any{
		"stories_per_show": 5, "max_age_hours": 24, "diversity": "balanced",
		"allowed_formats": []string{"quick_take", "two_host"}, "preferred_depth": "auto",
		"narrator_host_id": channel.Hosts[1].ID,
	}
	body := map[string]any{"settings_version": channel.SettingsVersion, "labels": channel.Labels, "curation": policy}
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	response := request(t, h, http.MethodGet, "/v1/channels/ai-tech", nil, 200)
	var wire struct {
		SettingsVersion int `json:"settings_version"`
		Curation        struct {
			Narrator    string   `json:"narrator_host_id"`
			MaxSeconds  int      `json:"max_segment_seconds"`
			LongSeconds int      `json:"long_form_seconds"`
			Formats     []string `json:"allowed_formats"`
		} `json:"curation"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Curation.Narrator != channel.Hosts[1].ID || len(wire.Curation.Formats) != 2 || wire.Curation.Formats[0] != "quick_take" {
		t.Fatalf("read-compatible presentation not retained: %s", response.Body.String())
	}
	if wire.Curation.MaxSeconds != 0 || wire.Curation.LongSeconds != 0 {
		t.Fatalf("removed time limits were defaulted: %s", response.Body.String())
	}
	persisted, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || persisted.CurationSettings().NarratorHostID != channel.Hosts[1].ID || len(persisted.CurationSettings().AllowedFormats) != 2 {
		t.Fatal("format/narrator save lost persistence", persisted, err)
	}
	body["settings_version"] = wire.SettingsVersion
	policy["allowed_formats"] = []string{domain.FormatQuickTake}
	response = request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil || len(wire.Curation.Formats) != 1 || wire.Curation.Formats[0] != domain.FormatQuickTake {
		t.Fatalf("supported presentation could not be saved: %s %v", response.Body.String(), err)
	}
	body["settings_version"] = wire.SettingsVersion
	same := request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 200)
	var unchanged struct {
		SettingsVersion int `json:"settings_version"`
	}
	if err := json.Unmarshal(same.Body.Bytes(), &unchanged); err != nil || unchanged.SettingsVersion != wire.SettingsVersion {
		t.Fatalf("unchanged uncapped curation save advanced the version: %s %v", same.Body.String(), err)
	}
	policy["narrator_host_id"] = "unknown-host"
	body["settings_version"] = wire.SettingsVersion
	request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", body, 400)
}

func TestCurationDoesNotDefaultDeprecatedTimeLimits(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	channel := s.Producer.SnapshotChannel()
	response := request(t, h, http.MethodPatch, "/v1/channels/ai-tech/curation", map[string]any{
		"settings_version": channel.SettingsVersion, "labels": channel.Labels,
		"curation": map[string]any{"stories_per_show": 5, "max_age_hours": 24, "diversity": "balanced"},
	}, 200)
	var wire map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	policy := wire["curation"].(map[string]any)
	for _, key := range []string{"max_segment_seconds", "long_form_seconds"} {
		if value, exists := policy[key]; exists && value != float64(0) {
			t.Fatalf("deprecated %s was filled: %v", key, value)
		}
	}
}
