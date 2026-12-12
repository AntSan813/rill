import { estimatedTurns, hostSlot, rhythmVoices, type VoiceMap } from "@/lib/voice-levels";

/** One turn as the stage draws it: who holds it and when. */
export type StageTurn = { slot: 0 | 1 | null; start: number; end: number };

/** Everything a player style knows about the story on air, fixed for that recording.
 * A measured story carries the server's loudness per frame; an unmeasured one
 * estimates its turns from the script and gives the speaker a speech-like rhythm. */
export type StageStory = {
  /** Changes whenever the story or its recording changes, so per-story state resets. */
  key: string;
  duration: number;
  turns: StageTurn[];
  /** Loudness 0–100 per frame, or null where nothing was measured. */
  levels: readonly number[] | null;
  /** Seconds per measured frame. */
  frame: number;
};

/** Builds the stage's view of a story from its script and, when measured, its voice map. */
export function stageStory(segment: { id: string; turns: { host_id: string; text: string }[]; estimated_seconds?: number }, hosts: string[], map: VoiceMap | null, duration: number): StageStory {
  const measured = !!map && map.frame_ms > 0 && map.levels.length > 0;
  const length = measured ? Math.max(map.levels.length * map.frame_ms / 1000, map.turns.at(-1)?.end || 0) : duration > 0 ? duration : segment.estimated_seconds || 60;
  const spans = map?.turns.length ? map.turns : estimatedTurns(segment.turns, length);
  const turns = spans.map(span => ({ slot: hostSlot(hosts, span.host_id), start: span.start, end: span.end }));
  return { key: `${segment.id}:${measured ? "measured" : "estimated"}:${Math.round(length * 10)}`, duration: length, turns, levels: measured ? map.levels : null, frame: measured ? map.frame_ms / 1000 : 0 };
}

/** The index of the turn on air at this moment, or -1 between and after turns. */
export const stageTurnAt = (story: StageStory, seconds: number) => story.turns.findIndex(turn => seconds >= turn.start && seconds < turn.end);

/** Who holds the turn at this moment of the story. */
export function stageSpeakerAt(story: StageStory, seconds: number): 0 | 1 | null {
  return story.turns[stageTurnAt(story, seconds)]?.slot ?? null;
}

/** One host's loudness (0–1) at a moment of the story: measured where the server
 * measured it, otherwise the speech-like rhythm of whoever holds the turn. */
export function voiceAt(story: StageStory, slot: 0 | 1, seconds: number): number {
  if (seconds < 0 || seconds > story.duration || stageSpeakerAt(story, seconds) !== slot) return 0;
  if (!story.levels) return rhythmVoices(slot, seconds).levels[slot];
  const position = seconds / story.frame, frame = Math.floor(position), fraction = position - frame;
  const at = (index: number) => story.levels![Math.min(index, story.levels!.length - 1)] / 100;
  return at(frame) * (1 - fraction) + at(frame + 1) * fraction;
}

export type TraceBin = { slot: 0 | 1 | null; amount: number };
const traces = new WeakMap<StageStory, Map<number, TraceBin[]>>();

/** The story in equal bins, each with its speaker and average loudness. A trace
 * never changes for one story, so it is computed once per story and bin count. */
export function traceBins(story: StageStory, count: number): TraceBin[] {
  let cached = traces.get(story);
  if (!cached) { cached = new Map(); traces.set(story, cached); }
  let bins = cached.get(count);
  if (!bins) {
    const width = story.duration / count;
    bins = Array.from({ length: count }, (_, index) => {
      const start = index * width, slot = stageSpeakerAt(story, start + width / 2);
      const amount = slot === null ? 0 : (voiceAt(story, slot, start) + voiceAt(story, slot, start + width / 3) + voiceAt(story, slot, start + width * 2 / 3)) / 3;
      return { slot, amount };
    });
    cached.set(count, bins);
  }
  return bins;
}

/** One bar per half second, as the trace styles specify, up to a ceiling that keeps
 * long stories legible around the stage. */
export const traceBinCount = (story: StageStory) => Math.max(24, Math.min(360, Math.ceil(story.duration * 2)));
