package usage_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func TestBackgroundUsageJSONIsAdditive(t *testing.T) {
	// Both versions decode permissively: existing rows omit the field, and old
	// binaries ignore the new field while retaining all fields they understand.
	legacyJSON := []byte(`{"station_id":"station","stage":"dialogue","at":"2026-10-24T12:00:00Z","attempt":1,"outcome":"response"}`)
	var current usage.Event
	if err := json.Unmarshal(legacyJSON, &current); err != nil || current.Background {
		t.Fatalf("legacy event = %+v, %v", current, err)
	}
	raw, err := json.Marshal(current)
	if err != nil || strings.Contains(string(raw), `"background"`) {
		t.Fatalf("foreground event grew a marker: %s, %v", raw, err)
	}
	current.Background = true
	raw, err = json.Marshal(current)
	if err != nil || !strings.Contains(string(raw), `"background":true`) {
		t.Fatalf("background event has no marker: %s, %v", raw, err)
	}
	var legacy struct {
		usage.Operation
		At      time.Time `json:"at"`
		Attempt int       `json:"attempt"`
		Outcome string    `json:"outcome"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil || legacy.StationID != "station" || legacy.Stage != "dialogue" || legacy.At != current.At || legacy.Attempt != 1 || legacy.Outcome != "response" {
		t.Fatalf("old reader failed new event: %+v, %v", legacy, err)
	}
}
