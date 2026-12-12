import { voiceAt } from "@/lib/stage-story";
import type { Scene } from "@/lib/voice-renderers";

/** Each host's recent loudness for the styles that draw the past few seconds.
 * A measured story reads its history straight from the voice map, so a seek or
 * a pause shows the true past; device voices, transitions and unmeasured
 * recordings keep a short ring buffer of the levels the stage sampled. */
export function levelHistory(seconds = 6) {
  const size = Math.ceil(seconds * 64);
  const times = new Float64Array(size), values = [new Float32Array(size), new Float32Array(size)];
  let head = 0, count = 0, story = "";
  const measured = (scene: Scene) => !!scene.story?.levels && (scene.phase === "playing" || scene.phase === "paused") && !scene.handoff;
  return {
    /** Remembers this frame's levels; a new story starts an empty history. */
    record(scene: Scene) {
      const key = scene.story?.key || "";
      if (key !== story) { story = key; count = 0; }
      if (scene.phase !== "playing" || scene.still) return;
      const last = count ? times[(head - 1 + size) % size] : -Infinity;
      if (scene.time - last < 1 / 64) return;
      times[head] = scene.time; values[0][head] = scene.levels[0]; values[1][head] = scene.levels[1];
      head = (head + 1) % size; count = Math.min(size, count + 1);
    },
    /** The clock that history is measured against: story seconds or animation seconds. */
    now: (scene: Scene) => measured(scene) ? scene.position : scene.time,
    /** A host's loudness this many seconds before now, averaged over a short window. */
    at(scene: Scene, slot: 0 | 1, ago: number, window = .08): number {
      if (measured(scene)) {
        const story = scene.story!, at = scene.position - ago;
        return (voiceAt(story, slot, at) + voiceAt(story, slot, at - window / 2) + voiceAt(story, slot, at - window)) / 3;
      }
      if (!count) return 0;
      const target = scene.time - ago;
      // Samples are in time order from the oldest; find the nearest by bisection.
      let low = 0, high = count - 1;
      const index = (offset: number) => (head - count + offset + size) % size;
      if (target <= times[index(0)]) return target < times[index(0)] - 1 / 30 ? 0 : values[slot][index(0)];
      while (high - low > 1) { const middle = (low + high) >> 1; if (times[index(middle)] <= target) low = middle; else high = middle; }
      return values[slot][index(high)];
    },
  };
}
