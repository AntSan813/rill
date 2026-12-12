import type { AccountAccess, PlanTier } from "../../src/lib/access";

// These explicit response fixtures describe released API capabilities. They
// are transport data; backend policy tests own tier ordering and expiry rules.
export function fixtureAccess(tier: PlanTier = "studio"): AccountAccess {
  const creator = tier !== "free";
  return { base_tier: tier, effective_tier: tier, grant_active: false, capabilities: {
    listen: true, read_stories: true, create_stations: creator, private_stations: creator,
    create_sources: creator, write_scripts: creator, publish_scripts: creator,
    host_controls: creator, owner_analytics: creator, new_production: creator, ad_free: tier === "studio",
  } };
}
