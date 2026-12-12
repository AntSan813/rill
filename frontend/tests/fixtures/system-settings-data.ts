import type { AdvertisingResponse } from "../../src/lib/advertising-api";
import type { DeveloperSettings } from "../../src/lib/developer-settings-api";
import type { ModelSettings } from "../../src/lib/model-settings-api";

export const defaultDeveloperSettings: DeveloperSettings = { revision: 1, prepare_stories: "on_play", preparation_depth: 2, story_length: "normal", show_story_details: true, catalog_refresh_seconds: 120 };

export function previewSystemSettings(stamp: string): { models: ModelSettings; advertising: AdvertisingResponse } {
  return {
    models: {
      settings: { revision: 1, text: { provider: "preview", model: "" }, speech: { provider: "none", model: "" }, updated_at: stamp },
      active: { text: { name: "preview", model: "", mode: "preview" }, speech: { name: "none", model: "", mode: "unavailable" } },
      catalog: {
        text: [{ provider: "preview", model: "", label: "Source excerpt preview", ready: true }],
        speech: [{ provider: "none", model: "", label: "No speech provider", ready: true, voices: [], voice_compatibility: { compatible: true, incompatible_stations: [] } }],
      },
      readiness_scope: "local_configuration", applies_to: "new_jobs",
    },
    advertising: {
      settings: { revision: 1, updated_at: stamp, enabled: false, basis: "unconfigured", tiers: { free: { ad_free: false, interval: null }, creator: { ad_free: false, interval: null }, studio: { ad_free: true, interval: null } }, house_creative_id: null },
      creatives: [],
    },
  };
}
