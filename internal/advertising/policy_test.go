package advertising_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/plans"
)

func configured(basis advertising.Basis) advertising.Settings {
	free, creator, id := int64(2), int64(4), "finalfm-house-card-v1"
	return advertising.Settings{Revision: 1, Policy: advertising.Policy{Enabled: true, Basis: basis, Tiers: advertising.Tiers{Free: advertising.TierPolicy{Interval: &free}, Creator: advertising.TierPolicy{Interval: &creator}, Studio: advertising.TierPolicy{AdFree: true}}, HouseCreativeID: &id}}
}

func TestAdvertisingDefaultsLeaveCadenceUnconfiguredAndPreviewAbsent(t *testing.T) {
	settings := advertising.Settings{Revision: 1, Policy: advertising.DefaultPolicy()}
	if err := advertising.Validate(settings.Policy); err != nil {
		t.Fatal(err)
	}
	for _, tier := range []plans.Tier{plans.Free, plans.Creator, plans.Studio} {
		value, err := advertising.Resolve(settings, tier)
		if err != nil || value.Enabled || value.Interval != nil || value.AdFree != (tier == plans.Studio) {
			t.Fatal("default manufactured a configured break", tier, value, err)
		}
	}
	local := advertising.LocalPolicy(configured(advertising.AudibleTime))
	if local.Enabled || local.EffectiveTier != nil || local.Interval != nil {
		t.Fatal("local headers acquired an inferred plan", local)
	}
	raw, err := json.Marshal(settings)
	if err != nil || !strings.Contains(string(raw), `"interval":null`) || !strings.Contains(string(raw), `"house_creative_id":null`) {
		t.Fatal("unconfigured values were represented as zero", string(raw), err)
	}
}

func TestAdvertisingConfiguredCadenceDiffersByTierWithoutHouseContent(t *testing.T) {
	for _, basis := range []advertising.Basis{advertising.AudibleTime, advertising.CompletedSegments} {
		settings := configured(basis)
		free, err := advertising.Resolve(settings, plans.Free)
		if err != nil {
			t.Fatal(err)
		}
		creator, err := advertising.Resolve(settings, plans.Creator)
		if err != nil {
			t.Fatal(err)
		}
		studio, err := advertising.Resolve(settings, plans.Studio)
		if err != nil {
			t.Fatal(err)
		}
		if !free.Enabled || !creator.Enabled || *free.Interval != 2 || *creator.Interval != 4 || studio.Enabled || studio.Interval != nil {
			t.Fatal("tier cadence changed", basis, free, creator, studio)
		}
		*free.Interval = 100
		if *settings.Tiers.Free.Interval != 2 || *creator.Interval != 4 {
			t.Fatal("resolved values mutated stored policy")
		}
		settings.HouseCreativeID = nil
		missing, err := advertising.Resolve(settings, plans.Free)
		if err != nil {
			t.Fatal("missing inventory blocked useful playback", missing, err)
		}
		settings.Enabled = false
		denied, err := advertising.Resolve(settings, plans.Free)
		if err != nil || denied.Enabled {
			t.Fatal("disabled recurrence became available", denied, err)
		}
	}
}

func TestAdvertisingRejectsInvalidConfigurationAndPreservesAdFreeStudio(t *testing.T) {
	tests := []struct {
		name string
		edit func(*advertising.Policy)
	}{
		{"enabled_unconfigured", func(p *advertising.Policy) { *p = advertising.DefaultPolicy(); p.Enabled = true }},
		{"unknown_basis", func(p *advertising.Policy) { p.Basis = "invented" }},
		{"missing_interval", func(p *advertising.Policy) { p.Tiers.Free.Interval = nil }},
		{"zero_interval", func(p *advertising.Policy) { *p.Tiers.Free.Interval = 0 }},
		{"negative_interval", func(p *advertising.Policy) { *p.Tiers.Free.Interval = -1 }},
		{"unsafe_json_integer", func(p *advertising.Policy) { *p.Tiers.Creator.Interval = 1 << 53 }},
		{"equal_cadence", func(p *advertising.Policy) { *p.Tiers.Creator.Interval = *p.Tiers.Free.Interval }},
		{"more_creator_ads", func(p *advertising.Policy) { *p.Tiers.Creator.Interval = 1 }},
		{"studio_ads", func(p *advertising.Policy) { p.Tiers.Studio.AdFree = false }},
		{"studio_interval", func(p *advertising.Policy) { p.Tiers.Studio.Interval = p.Tiers.Free.Interval }},
		{"free_ad_free", func(p *advertising.Policy) { p.Tiers.Free.AdFree = true }},
		{"creator_ad_free", func(p *advertising.Policy) { p.Tiers.Creator.AdFree = true }},
		{"unknown_creative", func(p *advertising.Policy) { value := "https://example.com/unreviewed.wav"; p.HouseCreativeID = &value }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := configured(advertising.AudibleTime)
			tt.edit(&settings.Policy)
			if err := advertising.Validate(settings.Policy); !errors.Is(err, advertising.ErrInvalidPolicy) {
				t.Fatal("invalid policy accepted", settings, err)
			}
		})
	}
	if _, err := advertising.Resolve(configured(advertising.AudibleTime), "invented"); !errors.Is(err, advertising.ErrInvalidPolicy) {
		t.Fatal("unknown plan acquired a policy", err)
	}
}

func TestAdvertisingGrantExpiryChangesPolicyThroughEffectiveServerPlan(t *testing.T) {
	now := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	grant := &plans.Grant{Tier: plans.Studio, StartsAt: now.Add(-time.Hour), ExpiresAt: now}
	settings := configured(advertising.CompletedSegments)
	before, err := plans.Resolve(plans.Free, grant, now.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	prior, err := advertising.Resolve(settings, before.EffectiveTier)
	if err != nil || !prior.AdFree || prior.Enabled {
		t.Fatal("active grant did not retain Studio", prior, err)
	}
	after, err := plans.Resolve(plans.Free, grant, now)
	if err != nil {
		t.Fatal(err)
	}
	next, err := advertising.Resolve(settings, after.EffectiveTier)
	if err != nil || next.AdFree || !next.Enabled || *next.EffectiveTier != plans.Free || *next.Interval != 2 {
		t.Fatal("expiry did not resolve current base plan", next, err)
	}
}

func TestGooglePlacementConfigurationAndStudioExclusion(t *testing.T) {
	settings := configured(advertising.CompletedSegments)
	settings.Google = &advertising.GoogleConfig{AudioEnabled: true, DisplayEnabled: true, AudioTagURL: "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast", DisplayClient: "ca-pub-0000000000000000", DisplaySlot: "0000000000"}
	if err := advertising.Validate(settings.Policy); err != nil {
		t.Fatal(err)
	}
	free, err := advertising.Resolve(settings, plans.Free)
	if err != nil || free.Google == nil || !free.Google.AudioEnabled || !free.Google.DisplayEnabled {
		t.Fatal(free, err)
	}
	studio, err := advertising.Resolve(settings, plans.Studio)
	if err != nil || studio.Google != nil {
		t.Fatal("Studio received network placements", studio, err)
	}
	if advertising.LocalPolicy(settings).Google != nil {
		t.Fatal("trusted-local identity inferred commercial access")
	}
	settings.Enabled = false
	disabled, err := advertising.Resolve(settings, plans.Free)
	if err != nil || disabled.Google.AudioEnabled || !disabled.Google.DisplayEnabled {
		t.Fatal("recurring audio and independent display flags changed", disabled, err)
	}
	if !settings.Google.AudioEnabled {
		t.Fatal("resolution mutated persisted configuration")
	}
}

func TestGoogleRejectsNonAudioTagsAndPrivateTargeting(t *testing.T) {
	const tag = "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast"
	for _, value := range []string{strings.Replace(tag, "https:", "http:", 1), strings.Replace(tag, "pubads.g.doubleclick.net", "evil.example", 1), strings.Replace(tag, "ad_type=audio", "ad_type=audio_video", 1), strings.Replace(tag, "env=instream", "env=vp", 1), tag + "&cust_params=private_story", tag + "&description_url=https://rill.example/private", tag + "&iu=another", tag + "&cust_params=%zz", tag + "&gdpr_consent=fictional", strings.Replace(tag, "output=vast", "output=xml_vast_nonsense", 1), strings.Replace(tag, "vpmute=0", "vpmute=1", 1)} {
		p := advertising.DefaultPolicy()
		p.Google = &advertising.GoogleConfig{AudioTagURL: value}
		if !errors.Is(advertising.Validate(p), advertising.ErrInvalidPolicy) {
			t.Fatal("accepted incompatible tag", value)
		}
	}
	for _, g := range []*advertising.GoogleConfig{{AudioEnabled: true}, {DisplayEnabled: true}, {DisplayClient: "not-a-publisher"}, {DisplaySlot: "<script>"}} {
		p := advertising.DefaultPolicy()
		p.Google = g
		if !errors.Is(advertising.Validate(p), advertising.ErrInvalidPolicy) {
			t.Fatal("accepted invalid placement", g)
		}
	}
}
