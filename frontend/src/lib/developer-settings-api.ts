import { request } from "@/lib/http";

export type DeveloperSettings = {
  revision: number;
  prepare_stories: "on_play" | "ahead_of_time";
  preparation_depth: 0 | 1 | 2;
  story_length: "short" | "normal";
  show_story_details: boolean;
  segment_ratings?: boolean;
  catalog_refresh_seconds: number;
  updated_at?: string;
};

export const developerSettingsAPI = {
  get: (signal?: AbortSignal) => request<DeveloperSettings>("/v1/admin/settings/developer", { signal }),
  save: (value: DeveloperSettings, signal?: AbortSignal) => request<DeveloperSettings>("/v1/admin/settings/developer", {
    method: "PATCH", signal, body: JSON.stringify({ revision: value.revision, prepare_stories: value.prepare_stories,
      preparation_depth: value.preparation_depth, story_length: value.story_length, show_story_details: value.show_story_details,
      catalog_refresh_seconds: value.catalog_refresh_seconds, segment_ratings: value.segment_ratings }),
  }),
};
