/** Sleeve's generated story covers: a deep gradient, a soft light and a fine stream
 * of lines. A cover is a pure function of the story's identity, so a story keeps its
 * cover in every view, across reloads and on every device. */

export type StoryCover = {
  /** Gradient end, gradient start and the light/line color. */
  deep: string;
  mid: string;
  light: string;
  /** Center of the soft light, in the cover's 0–100 view box. */
  glow: { x: number; y: number };
  /** Seven stream lines as SVG path data; the third is the bright one. */
  lines: string[];
};

export const coverPalettes = [
  ["#2B1846", "#8E3B8C", "#F7C04A"],
  ["#0E3540", "#1F7A7A", "#F2E3BC"],
  ["#3A1630", "#C2456E", "#FFD3C2"],
  ["#14293F", "#3E6FB0", "#C9E7FF"],
  ["#2D2410", "#B07A1E", "#FFE6A8"],
] as const;

/** FNV-1a: a stable 32-bit seed from any identity string. */
export function coverSeed(identity: string): number {
  let hash = 0x811c9dc5;
  for (let index = 0; index < identity.length; index++) {
    hash ^= identity.charCodeAt(index);
    hash = Math.imul(hash, 0x01000193);
  }
  return hash >>> 0;
}

/** Mulberry32: integer arithmetic only, so every engine draws the same cover. */
function random(seed: number) {
  let state = seed;
  return () => {
    state = (state + 0x6d2b79f5) | 0;
    let value = Math.imul(state ^ (state >>> 15), 1 | state);
    value = (value + Math.imul(value ^ (value >>> 7), 61 | value)) ^ value;
    return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
  };
}

const round = (value: number) => Math.round(value * 100) / 100;

export function storyCover(identity: string): StoryCover {
  const seed = coverSeed(identity);
  const [deep, mid, light] = coverPalettes[seed % coverPalettes.length];
  const next = random(seed);
  const glow = { x: round(30 + next() * 40), y: round(28 + next() * 12) };
  const phase = next() * Math.PI * 2;
  const lines = Array.from({ length: 7 }, (_, line) => {
    const base = 58 + line * 4.2, amplitude = 5 + next() * 3;
    return Array.from({ length: 21 }, (_, point) => `${point ? "L" : "M"}${point * 5} ${round(base + Math.sin(point * 0.42 + phase + line * 0.35) * amplitude)}`).join(" ");
  });
  return { deep, mid, light, glow, lines };
}
