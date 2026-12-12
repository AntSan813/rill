package domain

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
)

const fixtureBlueskyDID = "did:plc:abcdefghijklmnopqrstuvwx"

func TestBlueskyIdentityAndHandleValidation(t *testing.T) {
	for _, test := range []struct {
		value string
		valid bool
	}{
		{fixtureBlueskyDID, true},
		{"did:plc:234567abcdefghijklmnopqr", true},
		{"did:web:example.com", true},
		{"did:web:news.example.com", true},
		{"did:plc:short", false},
		{"did:plc:abcdefghijklmnopqrstuvw1", false},
		{"did:plc:ABCDEFGHIJKLMNOPQRSTUVWX", false},
		{"did:web:example.com:users:alice", false},
		{"did:web:" + strings.Repeat("a", 254), false},
		{"did:key:abcd", false},
	} {
		if got := ValidBlueskyDID(test.value); got != test.valid {
			t.Errorf("DID %q valid=%t, want %t", test.value, got, test.valid)
		}
	}
	for _, test := range []struct {
		value string
		valid bool
	}{
		{"example.com", true},
		{"news.example.com", true},
		{"1-news.bsky.social", true},
		{"Example.COM", true},
		{strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61), true},
		{"example", false},
		{"@example.com", false},
		{"example.123", false},
		{"-example.com", false},
		{"example-.com", false},
		{"example.c-", false},
		{"example..com", false},
		{"example.com.", false},
		{"éxample.com", false},
		{strings.Repeat("a", 64) + ".com", false},
		{strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 62), false},
	} {
		if got := ValidBlueskyHandle(test.value); got != test.valid {
			t.Errorf("handle %q valid=%t, want %t", test.value, got, test.valid)
		}
	}
}

func TestBlueskyURLsRoundTrip(t *testing.T) {
	for _, did := range []string{fixtureBlueskyDID, "did:web:news.example.com"} {
		profile := BlueskyProfileURL(did)
		if got, ok := BlueskyDID(profile); !ok || got != did {
			t.Fatal("profile lost its DID", profile, got, ok)
		}
		for _, address := range []string{profile, BlueskyPostURL(did, "3synthetic-post")} {
			if canonical, err := CanonicalURL(address); err != nil || canonical != address {
				t.Fatal("canonicalization changed Bluesky identity", address, canonical, err)
			}
			if err := acquisitionurl.Validate(address); err != nil {
				t.Fatal("profile or post is not a public address", address, err)
			}
		}
	}
	for _, address := range []string{"https://bsky.app/profile/example.com", BlueskyPostURL(fixtureBlueskyDID, "post"), "https://other.example/profile/" + fixtureBlueskyDID, "https://bsky.app/profile/"} {
		if _, ok := BlueskyDID(address); ok {
			t.Fatal("accepted an address without a DID profile identity", address)
		}
	}
	for _, key := range []string{"", ".", "..", "a/b", "a?b", "a#b", "%2f", strings.Repeat("a", 513)} {
		if got := BlueskyPostURL(fixtureBlueskyDID, key); got != "" {
			t.Fatal("record key can change permalink path", key, got)
		}
	}
}

func TestBlueskySourceValidationAndCapturePolicy(t *testing.T) {
	base := Source{Name: "Synthetic News", Kind: "bluesky", URL: BlueskyProfileURL(fixtureBlueskyDID), Access: "public"}
	for _, config := range []*BlueskyConfig{nil, {Handle: "news.example"}} {
		source := base
		source.Bluesky = config
		if err := source.Validate(); err != nil {
			t.Fatal("canonical source must support both server-first save shapes", err)
		}
	}
	for _, test := range []struct {
		name string
		edit func(*Source)
	}{
		{"paid", func(s *Source) { s.Access = "paid" }},
		{"handle identity", func(s *Source) { s.URL = "https://bsky.app/profile/news.example" }},
		{"query", func(s *Source) { s.URL += "?view=all" }},
		{"fragment", func(s *Source) { s.URL += "#profile" }},
		{"http", func(s *Source) { s.URL = strings.Replace(s.URL, "https:", "http:", 1) }},
		{"encoded DID", func(s *Source) { s.URL = strings.Replace(s.URL, "did:", "did%3A", 1) }},
		{"bad handle", func(s *Source) { s.Bluesky = &BlueskyConfig{Handle: "@news.example"} }},
		{"rss settings", func(s *Source) { s.Kind = "rss"; s.Bluesky = &BlueskyConfig{Handle: "news.example"} }},
		{"website settings", func(s *Source) { s.Website = &WebsiteConfig{} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := base
			test.edit(&source)
			if err := source.Validate(); err == nil {
				t.Fatal("accepted invalid Bluesky source", source)
			}
		})
	}
	base.FullerEvidence = &FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"news.example"}}
	if !base.CapturesArticles() || base.Validate() != nil {
		t.Fatal("public Bluesky sources must permit explicitly allowed article capture")
	}
	base.Access = "paid"
	if base.CapturesArticles() {
		t.Fatal("paid sources must not capture articles")
	}
}

func TestPostReportNormalizationAndCaptureURL(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	base := Article{URL: BlueskyPostURL(fixtureBlueskyDID, "3synthetic"), Publisher: "Synthetic News", Title: "A synthetic news report", Excerpt: "Fictional evidence for a local test.", PublishedAt: now}
	for _, test := range []struct {
		name, kind, linked string
		valid              bool
	}{
		{"article", "", "", true},
		{"text post", "post", "", true},
		{"linked post", "post", "https://news.example/story?utm_source=bluesky#top", true},
		{"unknown type", "video", "", false},
		{"article link", "", "https://news.example/story", false},
		{"invalid link", "post", "file:///etc/passwd", false},
		{"long link", "post", "https://news.example/" + strings.Repeat("x", 2001), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := base
			input.Type, input.LinkedURL = test.kind, test.linked
			got, err := NormalizeArticle(input, now)
			if !test.valid {
				if err == nil {
					t.Fatal("accepted invalid report", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := base.URL
			if test.kind == "post" {
				want = ""
				if test.linked != "" {
					want = "https://news.example/story"
				}
			}
			if got.CaptureURL() != want {
				t.Fatal("capture URL does not identify the article", got.CaptureURL(), want)
			}
			before, _ := json.Marshal(got)
			again, err := NormalizeArticle(got, now)
			after, _ := json.Marshal(again)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("canonical report normalization is not byte stable", string(before), string(after), err)
			}
		})
	}
}

func TestRSSArticleJSONMatchesLegacyBytes(t *testing.T) {
	// This is Article's exact pre-Bluesky wire shape and order. Adding optional
	// fields must not change JSON hashes or report versions for existing feeds.
	type legacyArticle struct {
		AcquisitionScope string          `json:"acquisition_scope,omitempty"`
		ID               string          `json:"id"`
		URL              string          `json:"url"`
		Publisher        string          `json:"publisher"`
		Title            string          `json:"title"`
		Excerpt          string          `json:"excerpt"`
		PublishedAt      time.Time       `json:"published_at"`
		RetrievedAt      time.Time       `json:"retrieved_at"`
		Labels           []string        `json:"labels"`
		FullerEvidence   *FullerEvidence `json:"fuller_evidence,omitempty"`
	}
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for _, scope := range []string{"", "owner"} {
		legacy := legacyArticle{AcquisitionScope: scope, URL: "https://news.example/report", Publisher: "Synthetic News", Title: "A synthetic report", Excerpt: "Existing RSS evidence.", PublishedAt: at.Add(-time.Hour), RetrievedAt: at, Labels: []string{"Technology"}}
		legacy.ID = Hash(legacy.URL)
		if scope != "" {
			legacy.ID = Hash("report", scope, legacy.URL)
		}
		before, _ := json.Marshal(legacy)
		var current Article
		if err := json.Unmarshal(before, &current); err != nil {
			t.Fatal(err)
		}
		current, err := NormalizeArticle(current, at)
		after, _ := json.Marshal(current)
		if err != nil || !bytes.Equal(before, after) || bytes.Contains(after, []byte(`"type"`)) || bytes.Contains(after, []byte(`"linked_url"`)) {
			t.Fatal("unchanged RSS report JSON changed", string(before), string(after), err)
		}
	}
}
