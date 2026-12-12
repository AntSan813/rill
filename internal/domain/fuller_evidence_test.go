package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFullerEvidenceArticleVariantValidationAndHash(t *testing.T) {
	const policyJSON = `{"enabled":true,"allowed_hosts":["news.example"],"permission_note":"Permitted fixture"}`
	var legacy FullerEvidencePolicy
	if err := json.Unmarshal([]byte(policyJSON), &legacy); err != nil {
		t.Fatal(err)
	}
	source := Source{ID: "fixture", Version: 1, Kind: "rss", Access: "public", URL: "https://news.example/rss", FullerEvidence: &legacy}
	// The serialized shape predates article variants. An omitted setting must
	// preserve every other source's existing capture cache and retry identity.
	wantLegacyHash := SHA256Bytes([]byte(`{"Kind":"rss","URL":"https://news.example/rss","Policy":` + policyJSON + `}`))
	if got := source.FullerEvidencePolicyHash(); got != wantLegacyHash {
		t.Fatalf("omitted article variant changed legacy policy hash: got %s want %s", got, wantLegacyHash)
	}
	for _, variant := range []string{"amp", "", "mobile", "AMP", "../amp", "https://other.example/"} {
		t.Run(variant, func(t *testing.T) {
			var policy FullerEvidencePolicy
			if err := json.Unmarshal([]byte(strings.TrimSuffix(policyJSON, "}")+`,"article_variant":`+string(mustMarshalJSON(t, variant))+`}`), &policy); err != nil {
				t.Fatal(err)
			}
			normalized, err := NormalizeFullerEvidencePolicy(policy)
			if variant != "amp" && variant != "" {
				if err == nil {
					t.Fatalf("unsupported article variant %q accepted", variant)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw := string(mustMarshalJSON(t, normalized))
			changed := source
			changed.FullerEvidence = &normalized
			if variant == "amp" {
				if !strings.Contains(raw, `"article_variant":"amp"`) {
					t.Fatalf("AMP article variant was discarded: %s", raw)
				}
				if changed.FullerEvidencePolicyHash() == wantLegacyHash {
					t.Fatal("article variant failed to invalidate capture/retry policy identity")
				}
				oldCapture := FullerEvidence{SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: wantLegacyHash}
				if !source.AcceptsFullerEvidence(oldCapture) || changed.AcceptsFullerEvidence(oldCapture) {
					t.Fatal("changed article variant inherited an old capture policy")
				}
				if changed.InFeedEvidenceHash() != source.InFeedEvidenceHash() {
					t.Fatal("article variant invalidated original in-feed evidence")
				}
			} else if strings.Contains(raw, "article_variant") || changed.FullerEvidencePolicyHash() != wantLegacyHash {
				t.Fatalf("empty article variant changed legacy policy identity: %s", raw)
			}
		})
	}
}

func mustMarshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestFullerEvidencePermissionIsExplicitAndBounded(t *testing.T) {
	for _, policy := range []FullerEvidencePolicy{
		{Enabled: true},
		{Enabled: true, AllowedHosts: []string{"*.example"}, PermissionNote: "Permission"},
		{Enabled: true, AllowedHosts: []string{"127.0.0.1"}, PermissionNote: "Permission"},
		{Enabled: true, AllowedHosts: []string{"https://news.example"}, PermissionNote: "Permission"},
		{AllowedHosts: []string{"news.example:443"}},
		{PermissionNote: strings.Repeat("x", 501)},
	} {
		if _, err := NormalizeFullerEvidencePolicy(policy); err == nil {
			t.Fatal("invalid article permission accepted", policy)
		}
	}
	policy, err := NormalizeFullerEvidencePolicy(FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{" NEWS.example ", "news.example"}, PermissionNote: " Explicit permission "})
	if err != nil || len(policy.AllowedHosts) != 1 || policy.AllowedHosts[0] != "news.example" || policy.PermissionNote != "Explicit permission" {
		t.Fatal("policy did not normalize", policy, err)
	}
	if _, err := NormalizeFullerEvidencePolicy(FullerEvidencePolicy{}); err != nil {
		t.Fatal("default-off policy rejected", err)
	}
	if inherited, err := NormalizeFullerEvidencePolicy(FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"news.example"}}); err != nil || inherited.PermissionNote != "" {
		t.Fatal("blank source note must inherit the system permission note", inherited, err)
	}
}

func TestArticleHostAllowedUsesStrictASCIIIdentity(t *testing.T) {
	for _, fixture := range []struct {
		name, host, allowed string
		want                bool
	}{
		{name: "ASCII-case-control", host: "WWW.THEHILL.COM", allowed: "thehill.com", want: true},
		{name: "Unicode-lowercase-lookalike", host: "thehİll.com", allowed: "thehill.com"},
		{name: "Unicode-host-ASCII-policy", host: "bücher.example", allowed: "xn--bcher-kva.example", want: true},
		{name: "ASCII-host-Unicode-policy", host: "xn--bcher-kva.example", allowed: "bücher.example", want: true},
		{name: "Unicode-case-uses-IDNA", host: "thehİll.com", allowed: "xn--thehill-bie.com", want: true},
		{name: "malformed-empty-ACE", host: "xn--.thehill.com", allowed: "thehill.com"},
		{name: "malformed-ASCII-ACE", host: "xn--abc-.thehill.com", allowed: "thehill.com"},
		{name: "malformed-disallowed-ACE", host: "xn--a.thehill.com", allowed: "thehill.com"},
		{name: "invalid-policy-ACE", host: "xn--a.example", allowed: "xn--a.example"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			if got := ArticleHostAllowed(fixture.host, []string{fixture.allowed}); got != fixture.want {
				t.Fatalf("ArticleHostAllowed(%q, %q) = %v, want %v", fixture.host, fixture.allowed, got, fixture.want)
			}
		})
	}
}

func TestFullerEvidencePolicyCanonicalizesStrictIDNA(t *testing.T) {
	policy, err := NormalizeFullerEvidencePolicy(FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"bücher.example", "XN--BCHER-KVA.EXAMPLE"}})
	if err != nil || len(policy.AllowedHosts) != 1 || policy.AllowedHosts[0] != "xn--bcher-kva.example" {
		t.Fatalf("valid IDN did not normalize to one ASCII identity: %+v, %v", policy, err)
	}
	for _, host := range []string{"xn--.example", "xn--abc-.example", "xn--a.example"} {
		if _, err := NormalizeFullerEvidencePolicy(FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{host}}); err == nil {
			t.Errorf("malformed ACE policy %q was accepted", host)
		}
	}
}

func TestInFeedEvidenceValidatesItsOriginAndExtractor(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	source := Source{ID: "feed-source", Version: 1, Kind: "rss", Access: "public", URL: "https://news.example/rss"}
	capture := FullerEvidence{Status: "in_feed", SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.InFeedEvidenceHash(), URL: "https://news.example/article", CheckedAt: now, AcquiredAt: now, Extractor: "feed-text-v1", Text: "Frozen feed article", ContentSHA256: SHA256Bytes([]byte("<p>Frozen feed article</p>")), TextSHA256: SHA256Bytes([]byte("Frozen feed article"))}
	if err := capture.Validate(); err != nil || !source.AcceptsFullerEvidence(capture) || !capture.HasText() {
		t.Fatal("feed capture requires an unrelated article-fetch permission", err)
	}
	capture.FeedExcerptSHA256 = SHA256Bytes([]byte("former feed excerpt"))
	if err := capture.Validate(); err != nil {
		t.Fatal("valid former feed excerpt hash rejected", err)
	}
	for _, change := range []func(*FullerEvidence){
		func(c *FullerEvidence) { c.Extractor = "html-main-v1" },
		func(c *FullerEvidence) { c.Text += " changed" },
		func(c *FullerEvidence) { c.SourceID = "" },
		func(c *FullerEvidence) { c.SourceVersion = 0 },
		func(c *FullerEvidence) { c.FeedExcerptSHA256 = "invalid digest" },
		func(c *FullerEvidence) { c.Status, c.Extractor = "acquired", "html-main-v1" },
		func(c *FullerEvidence) {
			c.Text = strings.Repeat("x", FullerEvidenceTextLimit+1)
			c.TextSHA256 = SHA256Bytes([]byte(c.Text))
		},
	} {
		invalid := capture
		change(&invalid)
		if err := invalid.Validate(); err == nil {
			t.Fatal("invalid feed provenance/capture accepted", invalid)
		}
	}
	changed := source
	changed.Version++
	changed.FullerEvidence = &FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"other.example"}}
	if !changed.AcceptsFullerEvidence(capture) {
		t.Fatal("article request policy invalidated original feed evidence")
	}
	changed.URL = "https://news.example/other-rss"
	if changed.AcceptsFullerEvidence(capture) {
		t.Fatal("different feed inherited the capture")
	}
}

func TestFullerEvidenceObservationClocksDoNotChangeStableSnapshot(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	a := Article{RetrievedAt: now, FullerEvidence: &FullerEvidence{CheckedAt: now, AcquiredAt: now, Status: "acquired", Text: "frozen text", ContentSHA256: SHA256Bytes([]byte("body"))}}
	b := a
	copy := *a.FullerEvidence
	b.FullerEvidence = &copy
	b.RetrievedAt, b.FullerEvidence.CheckedAt, b.FullerEvidence.AcquiredAt = now.Add(time.Hour), now.Add(time.Hour), now.Add(time.Hour)
	if JSONHash(a.StableEvidence()) != JSONHash(b.StableEvidence()) || a.FullerEvidence.AcquiredAt != now {
		t.Fatal("observation clocks changed stable evidence or mutated frozen input")
	}
	b.FullerEvidence.Text = "changed text"
	if JSONHash(a.StableEvidence()) == JSONHash(b.StableEvidence()) {
		t.Fatal("different article text lost its evidence identity")
	}
}
