import { listenerID, request } from "@/lib/http";
import type { PlanTier } from "@/lib/access";

export type AdBasis = "unconfigured" | "audible_time" | "completed_segments";
export type GoogleAdConfig = { audio_enabled: boolean; display_enabled: boolean; audio_tag_url: string; display_client: string; display_slot: string };
export const emptyGoogleAds: GoogleAdConfig = { audio_enabled: false, display_enabled: false, audio_tag_url: "", display_client: "", display_slot: "" };
export type AdvertisingSettings = {
  google?: GoogleAdConfig;
  revision: number; updated_at: string; enabled: boolean; basis: AdBasis;
  tiers: { free: { ad_free: false; interval: number | null }; creator: { ad_free: false; interval: number | null }; studio: { ad_free: true; interval: null } };
  house_creative_id: string | null;
};
export type AdvertisingResponse = { settings: AdvertisingSettings; creatives: unknown[] };
export type AdvertisingUpdate = Omit<AdvertisingSettings, "updated_at">;
export type SponsorSpotPolicyEntry = { id: string; sponsor: string; audio_url: string; duration_seconds: number; daily_cap: number };
export type ListenerAdPolicy = { google?: GoogleAdConfig; sponsor_spots?: SponsorSpotPolicyEntry[]; revision: number; effective_tier: PlanTier | null; enabled: boolean; basis: AdBasis; interval: number | null; ad_free: boolean };
const path = "/v1/admin/settings/advertising";
const checked = (value: AdvertisingResponse) => {
  if (!Number.isSafeInteger(value?.settings?.revision) || !value.settings.tiers?.studio?.ad_free || !Array.isArray(value.creatives)) throw new Error("Advertising settings could not be loaded. Try again.");
  return value;
};
export const advertisingAPI = {
  read: (signal: AbortSignal) => request<AdvertisingResponse>(path, { signal }).then(checked),
  save: (value: AdvertisingUpdate, signal: AbortSignal) => request<AdvertisingResponse>(path, { method: "PUT", body: JSON.stringify(value), signal }).then(checked),
  policy: (signal: AbortSignal) => request<ListenerAdPolicy>(`/v1/listeners/${encodeURIComponent(listenerID())}/ad-policy`, { signal, cache: "no-store" }),
};

/** The Google placements a policy allows: none for Studio, ad-free or tierless policies. */
export function eligibleGoogleAds(policy: ListenerAdPolicy | null) {
  return policy && !policy.ad_free && (policy.effective_tier === "free" || policy.effective_tier === "creator") ? policy.google ?? null : null;
}
export function adBreakDue(policy: ListenerAdPolicy, audibleMillis: number, completedSegments: number) {
  if (!policy.enabled || policy.ad_free || policy.effective_tier === "studio" || !["free", "creator"].includes(policy.effective_tier || "") ||
    !Number.isSafeInteger(policy.interval) || policy.interval! <= 0 ) return false;
  return policy.basis === "audible_time" ? audibleMillis >= policy.interval! : policy.basis === "completed_segments" && completedSegments >= policy.interval!;
}

export type SponsorRecording = { audio_key: string; duration_seconds: number; fingerprint: string; recorded_at: string };
export type SponsorReport = { plays: number; completed: number; listeners: number; plays_7d: number; completed_7d: number };
export type SponsorSpot = {
  id: string; revision: number; sponsor: string; script: string; voice: string; starts_at: string; ends_at: string | null;
  daily_cap: number; enabled: boolean; recording: SponsorRecording | null; recording_current: boolean; report?: SponsorReport;
};
export type SponsorSpotUpdate = Pick<SponsorSpot, "sponsor" | "script" | "voice" | "starts_at" | "ends_at" | "daily_cap" | "enabled">;
export type SponsorLimits = { max_script_words: number; max_daily_cap: number; default_daily_cap: number; max_seconds: number };
export type SponsorSpotsResponse = { spots: SponsorSpot[]; limits: SponsorLimits };
const sponsorPath = "/v1/admin/sponsor-spots";
export const sponsorSpotsAPI = {
  list: (signal: AbortSignal) => request<SponsorSpotsResponse>(sponsorPath, { signal, cache: "no-store" }),
  create: (value: SponsorSpotUpdate, signal: AbortSignal) => request<SponsorSpot>(sponsorPath, { method: "POST", body: JSON.stringify(value), signal }),
  save: (id: string, revision: number, value: SponsorSpotUpdate, signal: AbortSignal) => request<SponsorSpot>(`${sponsorPath}/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify({ ...value, revision }), signal }),
  record: (id: string, revision: number, signal: AbortSignal) => request<SponsorSpot>(`${sponsorPath}/${encodeURIComponent(id)}/recording`, { method: "POST", body: JSON.stringify({ revision }), signal }),
};

export const sponsorAudioPath = (spot: SponsorSpot) => `/v1/sponsor-spots/${encodeURIComponent(spot.id)}/audio?key=${encodeURIComponent(spot.recording!.audio_key)}`;
