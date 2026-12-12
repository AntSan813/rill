import type { CSSProperties } from "react";
import { coverSeed } from "@/lib/story-cover";

/** Fixed theme-token pairs: enough variety to recognize stories without a new color system. */
export const STORY_HUES = ["rose", "ember", "ochre", "moss", "teal", "blue", "indigo", "orchid"] as const;

/** Use story identity, never a publication, cast or playback occurrence. */
// Adjacent stories may share a hue so each story keeps its color across every surface and session.
export const storyHue = (storyID: string) => STORY_HUES[coverSeed(storyID) % STORY_HUES.length];

/** Scope the story's two speaker shades to playback and its transcript. */
export function storyHueStyle(storyID?: string | null): CSSProperties | undefined {
  if (!storyID) return undefined;
  const hue = storyHue(storyID);
  return {
    "--host-first": `var(--story-${hue}-first)`,
    "--host-second": `var(--story-${hue}-second)`,
    "--host-first-surface": "color-mix(in srgb, var(--host-first) 16%, var(--card))",
    "--host-second-surface": "color-mix(in srgb, var(--host-second) 16%, var(--card))",
    "--mark-disc": "var(--host-first)",
    "--mark-groove": "var(--background)",
  } as CSSProperties;
}
