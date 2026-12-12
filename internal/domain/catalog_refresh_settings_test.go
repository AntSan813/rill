package domain

import (
	"encoding/json"
	"testing"
)

func TestCatalogRefreshDefaultAndBounds(t *testing.T) {
	initial := DefaultDeveloperSettings()
	raw, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if document["catalog_refresh_seconds"] != float64(120) {
		t.Errorf("default catalog refresh = %v, want 120", document["catalog_refresh_seconds"])
	}
	for _, seconds := range []int{-1, 0, 29, 30, 120, 600, 601} {
		var patch DeveloperSettingsPatch
		raw, _ := json.Marshal(map[string]int{"revision": 1, "catalog_refresh_seconds": seconds})
		if err := json.Unmarshal(raw, &patch); err != nil {
			t.Fatal(err)
		}
		next := patch.Apply(initial)
		if next.Valid() != (seconds >= 30 && seconds <= 600) {
			t.Errorf("limit %d validity = %v", seconds, next.Valid())
		}
		if next.CatalogRefreshSeconds != seconds {
			t.Errorf("limit patch %d lost: %+v", seconds, next)
		}
	}
}
