package domain_test

import (
	"slices"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestPlayerStyleCatalogAndValidation(t *testing.T) {
	want := []string{"cover", "neon", "disc", "lines"}
	if !slices.Equal(domain.PlayerStyleIDs, want) {
		t.Fatalf("player style catalog = %v, want %v", domain.PlayerStyleIDs, want)
	}
	for _, style := range want {
		if !domain.ValidPlayerStyle(style) {
			t.Fatalf("available player style %q rejected", style)
		}
	}
	for _, style := range []string{"track", "scope", "wire", "atlas", "", "station", "unknown", "Cover", " neon "} {
		if domain.ValidPlayerStyle(style) {
			t.Fatalf("unsupported player style %q accepted", style)
		}
	}
}
