package domain_test

import (
	"slices"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestTransitionSoundCatalogAndValidation(t *testing.T) {
	want := []string{"chime", "ident", "classic", "host"}
	if !slices.Equal(domain.TransitionSoundIDs, want) {
		t.Fatalf("transition sound catalog = %v, want %v", domain.TransitionSoundIDs, want)
	}
	for _, sound := range want {
		if !domain.ValidTransitionSound(sound) || domain.NormalizeTransitionStyle(sound) != sound {
			t.Fatalf("available transition sound %q rejected or changed", sound)
		}
	}
	for _, sound := range []string{"", "station", "cue", "unknown", "Chime", " ident "} {
		if domain.ValidTransitionSound(sound) {
			t.Fatalf("unsupported station sound %q accepted", sound)
		}
	}
	if domain.NormalizeTransitionStyle("cue") != "station" || domain.NormalizeTransitionStyle("station") != "station" {
		t.Fatal("legacy cue must follow the station")
	}
}
