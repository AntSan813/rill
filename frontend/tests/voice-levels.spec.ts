import { expect, test } from "@playwright/test";
import { estimatedTurns, follow, mappedVoices, rhythmVoices, turnAt, type VoiceFrame } from "../src/lib/voice-levels";

const round = (value: number) => Math.round(value * 1000) / 1000;
const at = (hosts: string[], seconds: number) => {
  const frame = mappedVoices(map, hosts, seconds);
  return { levels: frame.levels.map(round), speaking: frame.speaking };
};
const map = { frame_ms: 50, levels: [0, 50, 100, 100, 20], turns: [{ host_id: "mara", start: 0, end: 0.1 }, { host_id: "jules", start: 0.1, end: 0.25 }] };

test("a voice map gives the turn's host the measured loudness, between frames", () => {
  expect(at(["mara", "jules"], 0.025)).toEqual({ levels: [0.25, 0], speaking: 0 });
  expect(at(["mara", "jules"], 0.175)).toEqual({ levels: [0, 0.6], speaking: 1 });
  // Slots follow the cast order, not the order of the turns.
  expect(at(["jules", "mara"], 0.025)).toEqual({ levels: [0, 0.25], speaking: 1 });
  // After the last turn, or for a host outside the cast, nobody speaks.
  expect(at(["mara", "jules"], 0.3)).toEqual({ levels: [0, 0], speaking: null });
  expect(at(["ada", "jules"], 0.025)).toEqual({ levels: [0, 0], speaking: null });
});

test("the turn at a moment is the one whose span covers it", () => {
  expect([0, 0.099, 0.1, 0.249, 0.25, -1].map(seconds => turnAt(map.turns, seconds))).toEqual([0, 0, 1, 1, -1, -1]);
});

test("estimated turns share the recording by text and end with it", () => {
  const spans = estimatedTurns([{ host_id: "mara", text: "a".repeat(12) }, { host_id: "jules", text: "b".repeat(32) }], 6);
  expect(spans.map(span => [span.host_id, round(span.start), round(span.end)])).toEqual([["mara", 0, 2], ["jules", 2, 6]]);
  expect(spans.at(-1)!.end).toBe(6);
});

test("an unmeasured voice moves only the speaking host", () => {
  for (const seconds of [0.1, 0.37, 1.9]) {
    const { levels } = rhythmVoices(1, seconds);
    expect(levels[0]).toBe(0);
    expect(levels[1]).toBeGreaterThanOrEqual(0);
    expect(levels[1]).toBeLessThanOrEqual(1);
  }
  expect(rhythmVoices(null, 1)).toEqual({ levels: [0, 0], speaking: null });
});

test("displayed levels rise faster than they fall", () => {
  const rising: [number, number] = [0, 0], falling: [number, number] = [1, 0];
  const loud: VoiceFrame = { levels: [1, 0], speaking: 0 }, quiet: VoiceFrame = { levels: [0, 0], speaking: null };
  follow(rising, loud, 0.06);
  follow(falling, quiet, 0.06);
  expect(rising[0]).toBeCloseTo(1 - Math.exp(-1), 5);
  expect(1 - falling[0]).toBeLessThan(rising[0]);
  expect(rising[1]).toBe(0);
});
