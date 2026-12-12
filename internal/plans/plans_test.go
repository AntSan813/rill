package plans_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/plans"
)

func TestResolvePlanCapabilitiesAndUnknownState(t *testing.T) {
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	creatorFeatures := []plans.Capability{plans.CreateStations, plans.PrivateStations, plans.CreateSources, plans.WriteScripts, plans.PublishScripts, plans.HostControls, plans.OwnerAnalytics, plans.NewProduction}
	for _, tier := range []plans.Tier{plans.Free, plans.Creator, plans.Studio} {
		t.Run(string(tier), func(t *testing.T) {
			access, err := plans.Resolve(tier, nil, at)
			if err != nil || access.EffectiveTier != tier || !access.Allows(plans.Listen) || !access.Allows(plans.ReadStories) {
				t.Fatalf("valid plan lost listening: %+v %v", access, err)
			}
			for _, feature := range creatorFeatures {
				if got, want := access.Allows(feature), tier != plans.Free; got != want {
					t.Fatalf("%s: got %v, want %v", feature, got, want)
				}
			}
			if access.Allows(plans.AdFree) != (tier == plans.Studio) || access.Allows("admin") || access.Allows("unknown") {
				t.Fatal("plan conferred an unsupported capability")
			}
		})
	}
	for _, state := range []struct {
		base  plans.Tier
		grant *plans.Grant
	}{
		{base: ""}, {base: "enterprise"},
		{base: plans.Free, grant: &plans.Grant{Tier: "unknown", StartsAt: at, ExpiresAt: at.Add(time.Hour)}},
		{base: plans.Studio, grant: &plans.Grant{Tier: plans.Creator, ExpiresAt: at.Add(time.Hour)}},
		{base: plans.Free, grant: &plans.Grant{Tier: plans.Studio, StartsAt: at, ExpiresAt: at}},
	} {
		access, err := plans.Resolve(state.base, state.grant, at)
		if err == nil || access.Allows(plans.Listen) || access.Allows(plans.CreateStations) || access.Capabilities != (plans.Capabilities{}) {
			t.Fatalf("unknown/invalid persisted policy did not fail closed: %+v %v", access, err)
		}
	}
}

func TestGrantBoundariesReturnToBaseWithoutStacking(t *testing.T) {
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	expiry := start.Add(24 * time.Hour)
	grant := plans.Grant{ID: "gift", Tier: plans.Studio, StartsAt: start, ExpiresAt: expiry}
	for _, test := range []struct {
		name   string
		base   plans.Tier
		at     time.Time
		tier   plans.Tier
		active bool
	}{
		{"before start", plans.Free, start.Add(-time.Nanosecond), plans.Free, false},
		{"inclusive start", plans.Free, start, plans.Studio, true},
		{"just before expiry", plans.Creator, expiry.Add(-time.Nanosecond), plans.Studio, true},
		{"exclusive expiry", plans.Free, expiry, plans.Free, false},
		{"paid base remains", plans.Creator, expiry, plans.Creator, false},
		{"strong base remains", plans.Studio, expiry.Add(time.Hour), plans.Studio, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			access, err := plans.Resolve(test.base, &grant, test.at)
			if err != nil || access.EffectiveTier != test.tier || access.GrantActive != test.active || access.Grant == nil || access.Grant.ID != grant.ID {
				t.Fatalf("incorrect boundary: %+v %v", access, err)
			}
		})
	}
	grant.Tier = plans.Creator
	access, err := plans.Resolve(plans.Studio, &grant, start)
	if err != nil || access.EffectiveTier != plans.Studio || !access.GrantActive {
		t.Fatal("lesser grant reduced the base plan", access, err)
	}
	grant.RevokedAt = &start
	access, err = plans.Resolve(plans.Free, &grant, start)
	if err != nil || access.EffectiveTier != plans.Free || access.GrantActive {
		t.Fatal("revoked grant retained capabilities", access, err)
	}
}
