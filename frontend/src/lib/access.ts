export type PlanTier = "free" | "creator" | "studio";
export type AccessCapability = "listen" | "read_stories" | "create_stations" | "private_stations" | "create_sources" | "write_scripts" | "publish_scripts" | "host_controls" | "owner_analytics" | "new_production" | "ad_free";
export type AccessGrant = {
  id: string;
  tier: PlanTier;
  starts_at: string;
  expires_at: string;
  revoked_at?: string;
};
export type AccountAccess = {
  base_tier: PlanTier;
  effective_tier: PlanTier;
  grant?: AccessGrant;
  grant_active: boolean;
  capabilities: Record<AccessCapability, boolean>;
};

const capabilities: AccessCapability[] = ["listen", "read_stories", "create_stations", "private_stations", "create_sources", "write_scripts", "publish_scripts", "host_controls", "owner_analytics", "new_production", "ad_free"];
export const planName = (tier: PlanTier) => ({ free: "Free", creator: "Creator", studio: "Studio" })[tier];
export const accessDate = (value: string) => new Date(value).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
const tier = (value: unknown): value is PlanTier => value === "free" || value === "creator" || value === "studio";
const date = (value: unknown): value is string => typeof value === "string" && Number.isFinite(Date.parse(value));

export function parseAccess(value: unknown): AccountAccess {
  if (!value || typeof value !== "object") throw new Error("Rill could not verify your account access.");
  const access = value as Partial<AccountAccess>;
  if (!tier(access.base_tier) || !tier(access.effective_tier) || typeof access.grant_active !== "boolean" ||
    !access.capabilities || capabilities.some(key => typeof access.capabilities?.[key] !== "boolean") || (access.grant_active && !access.grant) ||
    (access.grant && (typeof access.grant.id !== "string" || !tier(access.grant.tier) || !date(access.grant.starts_at) || !date(access.grant.expires_at) || (access.grant.revoked_at !== undefined && !date(access.grant.revoked_at))))) {
    throw new Error("Rill could not verify your account access.");
  }
  return access as AccountAccess;
}

type SessionAuthority = { mode: "local" | "invited"; principal?: { role: "listener" | "admin" }; access?: AccountAccess };

/** Trusted local access has no accounts, so anyone who reaches it administers it. */
export function isAdministrator(session: SessionAuthority) {
  return session.mode === "local" || session.principal?.role === "admin";
}

export function hasCapability(session: SessionAuthority, capability: AccessCapability) {
  return isAdministrator(session) || session.access?.capabilities[capability] === true;
}

/**
 * Who can reach what a station keeps private (drafts, private publications,
 * private links): its owner, plus administrators unless the station itself is
 * private, since administrator authority never reaches a private station.
 */
export const privateReach = (station: { visibility?: string }) => station.visibility === "private" ? "Only you" : "Only you and administrators";
