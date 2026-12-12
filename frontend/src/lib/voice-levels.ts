/** A recording's loudness per frame (0–100) and turn timing, as the server measures them. */
export type VoiceMap = { frame_ms: number; levels: number[]; turns: TurnSpan[] };
export type TurnSpan = { host_id: string; start: number; end: number };
/** Each host's loudness (0–1) at one moment, and which host holds the turn. */
export type VoiceFrame = { readonly levels: readonly [number, number]; readonly speaking: 0 | 1 | null };

export const silence: VoiceFrame = { levels: [0, 0], speaking: null };

/** The loudness of whoever holds the turn, or zero between turns. */
export const speakerLevel = (frame: VoiceFrame) => frame.speaking === null ? 0 : frame.levels[frame.speaking];

/** A host's slot, first or second in cast order, which sets their color and visualizer line. */
export function hostSlot(hosts: string[], id: string | undefined): 0 | 1 | null {
  const index = id === undefined ? -1 : hosts.indexOf(id);
  return index === 0 || index === 1 ? index : null;
}

/** The index of the turn that covers this moment, or -1 between or after turns. */
export function turnAt(spans: TurnSpan[], seconds: number): number {
  return spans.findIndex(span => seconds >= span.start && seconds < span.end);
}

/** The host whose turn covers this moment. */
export function speakerAt(spans: TurnSpan[], hosts: string[], seconds: number): 0 | 1 | null {
  return hostSlot(hosts, spans[turnAt(spans, seconds)]?.host_id);
}

/** Who speaks at this moment of a recording, and how loudly, from its measured voice map. */
export function mappedVoices(map: VoiceMap, hosts: string[], seconds: number): VoiceFrame {
  const speaking = speakerAt(map.turns, hosts, seconds);
  if (speaking === null || !map.levels.length) return { ...silence, speaking };
  const position = Math.max(0, seconds * 1000 / map.frame_ms);
  const frame = Math.floor(position), fraction = position - frame;
  const level = (index: number) => map.levels[Math.min(index, map.levels.length - 1)] / 100;
  const levels: [number, number] = [0, 0];
  levels[speaking] = level(frame) * (1 - fraction) + level(frame + 1) * fraction;
  return { levels, speaking };
}

/** Turn spans estimated from each turn's share of the script, as the server
 * starts its own estimate, for recordings without a voice map. */
export function estimatedTurns(turns: { host_id: string; text: string }[], duration: number): TurnSpan[] {
  const weights = turns.map(turn => [...turn.text].length + 8);
  const total = weights.reduce((sum, weight) => sum + weight, 0);
  let elapsed = 0;
  return turns.map((turn, index) => {
    const start = elapsed;
    elapsed += weights[index] / total * duration;
    return { host_id: turn.host_id, start, end: index === turns.length - 1 ? duration : elapsed };
  });
}

/** A speech-like rhythm of syllables and words for the host who holds the
 * turn, where nothing measured the voice: device speech and transitions. */
export function rhythmVoices(speaking: 0 | 1 | null, seconds: number): VoiceFrame {
  const levels: [number, number] = [0, 0];
  if (speaking === null) return { levels, speaking };
  const phase = speaking ? 2.1 : 0.4;
  const syllable = Math.max(0, Math.sin(seconds * 4.6 * 2 * Math.PI + phase)) ** 1.4;
  const word = 0.55 + 0.45 * Math.sin(seconds * 1.7 + phase * 3) * Math.sin(seconds * 0.9 + phase);
  levels[speaking] = (0.3 + 0.7 * syllable) * (0.55 + 0.45 * word);
  return { levels, speaking };
}

/** Moves displayed levels toward a frame's levels: voices rise quickly and
 * fall back gently, like a meter's ballistics. */
export function follow(levels: [number, number], target: VoiceFrame, dt: number) {
  levels.forEach((value, index) => {
    const goal = target.levels[index];
    levels[index] = value + (goal - value) * (1 - Math.exp(-dt / (goal > value ? 0.06 : 0.22)));
  });
}
