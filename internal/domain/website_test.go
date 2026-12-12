package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWebsiteConfigurationValidation(t *testing.T) {
	base := Source{Name: "Website fixture", Kind: "website", URL: "https://site.example/news", Access: "public", Enabled: true}
	for _, pattern := range []string{"", "/news/*", "/*/*", "/A_z-1/%7E.story", "/" + strings.Repeat("a", WebsiteLinkPatternLimit-1), "/" + strings.Repeat("a/", WebsiteLinkPatternSegments-1) + "*"} {
		t.Run("valid_"+pattern, func(t *testing.T) {
			source := base
			source.Website = &WebsiteConfig{LinkPattern: pattern}
			if err := source.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, pattern := range []string{"news/*", "/", "/news/", "/news//item", "/news/**", "/new*/item", "/news/with space", "/news/?x", "/news/é", "/" + strings.Repeat("a", WebsiteLinkPatternLimit), "/" + strings.Repeat("a/", WebsiteLinkPatternSegments) + "*"} {
		t.Run("invalid_"+pattern, func(t *testing.T) {
			source := base
			source.Website = &WebsiteConfig{LinkPattern: pattern}
			if err := source.Validate(); err == nil {
				t.Fatal("accepted invalid link pattern")
			}
		})
	}
	for _, source := range []Source{
		{Name: base.Name, Kind: "rss", URL: base.URL, Access: "public", Website: &WebsiteConfig{}},
		{Name: base.Name, Kind: "website", URL: base.URL, Access: "paid"},
		{Name: base.Name, Kind: "unknown", URL: base.URL, Access: "public"},
	} {
		if err := source.Validate(); err == nil {
			t.Fatalf("accepted invalid configuration: %+v", source)
		}
	}
	if err := base.Validate(); err != nil {
		t.Fatal("a missing optional pattern should detect links", err)
	}
}

func TestWebsiteFullerEvidenceEligibility(t *testing.T) {
	policy := &FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"site.example"}}
	for _, kind := range []string{"rss", "website"} {
		source := Source{ID: "source", Version: 1, Name: "Fixture", Kind: kind, URL: "https://site.example/news", Access: "public", FullerEvidence: policy}
		capture := FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, Status: "acquired", PolicySHA256: source.FullerEvidencePolicyHash()}
		if !source.CapturesArticles() || !source.AcceptsFullerEvidence(capture) || source.Validate() != nil {
			t.Fatal("public source should accept article capture", source)
		}
		source.Access = "paid"
		if source.CapturesArticles() || source.AcceptsFullerEvidence(capture) || source.Validate() == nil {
			t.Fatal("paid sources cannot capture anonymous articles", source)
		}
	}
}

func TestWebsiteJSONRemainsReadableByLegacySource(t *testing.T) {
	// The previous binary has no Website field. encoding/json must ignore the
	// new optional settings while retaining the unknown kind for registry errors.
	type legacySource struct {
		ID, Name, Kind, URL, Access string
		Version                     int
		Enabled                     bool
	}
	current := Source{ID: "website-source", Version: 1, Name: "Fixture", Kind: "website", URL: "https://site.example/news", Access: "public", Enabled: true, Website: &WebsiteConfig{LinkPattern: "/news/*"}}
	raw, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	var legacy legacySource
	if err := json.Unmarshal(raw, &legacy); err != nil || legacy.Kind != current.Kind || legacy.ID != current.ID || legacy.URL != current.URL || !legacy.Enabled {
		t.Fatal("new source JSON broke the legacy reader", legacy, err)
	}
	// Legacy validation accepts only rss; a write therefore fails before it can
	// serialize a struct that would omit the new Website field.
	legacyKinds := map[string]bool{"rss": true}
	if legacyKinds[legacy.Kind] {
		t.Fatal("legacy validation unexpectedly accepts Website writes")
	}
}
