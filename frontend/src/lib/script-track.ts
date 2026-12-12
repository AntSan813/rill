import type { Turn } from "@/lib/models";
import { storyTrack, type TrackModel } from "@/lib/renderers/turn-track";
import type { StageStory } from "@/lib/stage-story";
import { hostSlot } from "@/lib/voice-levels";

/** The station word ceiling's speaking pace, 150 words a minute. Recordings vary,
 * so every duration from a script is labeled an estimate. */
export const WORDS_PER_SECOND = 2.5;

export const wordCount = (text: string) => text.trim() ? text.trim().split(/\s+/).length : 0;
export const estimatedSeconds = (text: string) => Math.max(1, wordCount(text) / WORDS_PER_SECOND);

export type ScriptTrack = TrackModel & { seconds: number; changed: number; shares: [number, number] };

/**
 * A script's turns laid out by estimated speaking time. Against the published
 * transcript it marks each turn whose text changed (edited) and each turn whose
 * host changed (moved); turns beyond the published ones count as edited.
 */
export function scriptTrack(turns: Turn[], hosts: string[], options: { published?: Turn[] | null; current?: number; scale?: number } = {}): ScriptTrack {
  let start = 0, changed = 0;
  const words = [0, 0];
  const placed = turns.map((turn, index) => {
    const seconds = estimatedSeconds(turn.text), before = options.published?.[index], slot = hostSlot(hosts, turn.host_id);
    const moved = !!before && before.host_id !== turn.host_id, edited = !!options.published && (!before || moved || before.text.trim() !== turn.text.trim());
    if (edited) changed++;
    if (slot !== null) words[slot] += wordCount(turn.text);
    const value = { slot, start, end: start + seconds, number: index + 1, edited, moved, current: index === options.current };
    start += seconds;
    return value;
  });
  if (options.published) changed += Math.max(0, options.published.length - turns.length);
  const total = words[0] + words[1] || 1;
  return { turns: placed, scale: options.scale ?? start, numbered: true, seconds: start, changed, shares: [Math.round(words[0] / total * 100), Math.round(words[1] / total * 100)] };
}

/** A published recording's turns as measured from its voice map. */
export function recordingTrack(story: StageStory): TrackModel {
  const model = storyTrack(story);
  return { ...model, numbered: true, turns: model.turns.map((turn, index) => ({ ...turn, number: index + 1 })) };
}
