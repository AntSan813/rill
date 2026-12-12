package insights

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCatalogInvariants(t *testing.T) {
	units := []string{"count", "ratio", "milliseconds", "minutes", "usd"}
	counts := []string{"reports", "stories", "judgments", "operations", "segments", "listeners", "completions", "attempts", "fetches", "captures", "reports_filed", "plays", "hours", "errors", "ratings", "listener_publications", "sessions"}
	dayBases := []string{"utc", "station_timezone"}
	// These are the dimensions supported by each store SQL source. Composite
	// sources support only dimensions shared by both underlying relations.
	breakdowns := map[string][]string{
		"reports": {"source", "topic"}, "stories": {"topic"}, "judgments": {"station", "kind", "model"},
		"operations_created": {"station", "outcome", "kind", "code"}, "operations_closed": {"station", "outcome", "kind", "code"},
		"publications": {"station", "format", "source"}, "activity": {"station", "format"}, "completions": {"station", "format"},
		"skips_activity": {"station", "format"}, "waits": {"station", "format"},
		"usage": {"station", "provider", "model", "stage", "outcome"}, "cost_activity": {"station"}, "cost_publications": {"station"}, "sessions": {"station", "length_band"},
		"plays": {"station", "format", "player_style", "client", "control", "end_reason", "guest"}, "plays_ended": {"station", "format", "client", "end_reason", "guest", "band"}, "activity_hours": {"local_band", "local_hour"}, "client_errors": {"kind", "fingerprint", "client", "build"},
		"fetches": {"source"}, "captures": {"source", "code"}, "feedback": {"station", "kind", "status"},
		"listener_reports": {"station", "kind", "category", "status"}, "ratings": {"rating", "reason", "station", "format", "station_reason", "format_reason"}, "rating_participation": {"station", "format"},
	}
	seen := map[string]bool{}
	for _, m := range Catalog() {
		if m.ID == "" || seen[m.ID] {
			t.Fatal("empty or duplicate metric ID", m.ID)
		}
		seen[m.ID] = true
		if m.SmallSampleBelow != SmallSampleBelow {
			t.Fatal("catalog threshold differs from snapshot policy", m.ID, m.SmallSampleBelow)
		}
		if !slices.Contains(units, m.Unit) || !slices.Contains(counts, m.Counts) || !slices.Contains(dayBases, m.DayBasis) {
			t.Fatal("unsupported metadata", m.ID, m.Unit, m.Counts, m.DayBasis)
		}
		supported, ok := breakdowns[m.Source]
		if !ok {
			t.Fatal("unsupported SQL source", m.ID, m.Source)
		}
		for _, by := range m.Breakdowns {
			if !slices.Contains(supported, by) {
				t.Fatal("unsupported breakdown", m.ID, by)
			}
		}
		if (m.Series != "rollup" && m.Series != "live") || strings.TrimSpace(m.SeriesReason) == "" {
			t.Fatal("missing series policy or reason", m.ID)
		}
		if m.Series == "rollup" && (!m.DailyAdditive || m.Percentile) {
			t.Fatal("nonadditive or percentile rollup", m.ID)
		}
	}
}

func TestCatalogIsolationAndPublicMetadata(t *testing.T) {
	first := Catalog()
	first[0].Breakdowns[0] = "mutated"
	first[0].Series = "live"
	second := Catalog()
	original, ok := Lookup("reports_imported")
	if !ok || second[0].Breakdowns[0] == "mutated" || original.Series != "rollup" {
		t.Fatal("caller mutated catalog")
	}
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil || fields["series"] != "rollup" || fields["small_sample_below"] != float64(SmallSampleBelow) {
		t.Fatal("public series policy", string(raw), err)
	}
	for _, field := range []string{"Source", "source", "Measure", "measure", "DailyAdditive", "daily_additive", "Ratio", "Percentile", "NoDenominator", "MissingAmountReason"} {
		if _, exists := fields[field]; exists {
			t.Fatal("internal calculation metadata exposed", field, string(raw))
		}
	}
}
