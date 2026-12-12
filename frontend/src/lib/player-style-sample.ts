import type { StageStory } from "@/lib/stage-story";

/* Fictional timing and loudness for player style previews in Studio and Preferences.
 * Human-written placeholders for layout only, never a recording or reviewed dialogue. */

const lengths = [9, 7.5, 11, 5, 8.5, 12, 6, 9.5, 7, 10, 6.5, 13, 8, 9.5, 12.5, 9.5];

const FRAME = .05;
const hash = (x: number) => { const s = Math.sin(x * 127.1) * 43758.5453; return s - Math.floor(s); };

/** The same sample for every preview. */
export const sampleStory: StageStory = (() => {
  let start = 0;
  const turns = lengths.map((length, index) => { const turn = { slot: (index % 2) as 0 | 1, start, end: start + length }; start += length; return turn; });
  // Speech-like loudness: syllable pulses, phrase dips and a soft edge at each turn.
  const levels = Array.from({ length: Math.ceil(start / FRAME) }, (_, frame) => {
    const t = frame * FRAME, turn = turns.find(value => t >= value.start && t < value.end);
    if (!turn) return 0;
    const host = turns.indexOf(turn) % 2, edge = Math.min(1, (t - turn.start) / .25, (turn.end - t) / .3);
    const syllable = .55 + .45 * Math.abs(Math.sin(t * 9.3 + host * 1.7)) * (.6 + .4 * Math.sin(t * 2.1));
    const phrase = hash(Math.floor(t * 1.6) + host * 31) < .16 ? .15 : 1;
    return Math.round(Math.max(0, Math.min(1, edge * syllable * phrase * (.75 + .25 * hash(Math.floor(t * 12))))) * 100);
  });
  return { key: "player-style-sample", duration: start, turns, levels, frame: FRAME };
})();

/** Where previews start and reduced motion holds them: mid-conversation, the first host speaking. */
export const SAMPLE_START = 56;
