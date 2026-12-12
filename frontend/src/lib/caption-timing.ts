import type { TurnSpan, VoiceMap } from "./voice-levels";

export type CaptionWord = { text: string; char: number; start: number; end: number };

/** Words share only voiced time, weighted by length. Silent frames hold the
 * caption; a missing map uses the elapsed share of the turn instead. */
export function captionWords(text: string, span: TurnSpan, map?: VoiceMap | null): CaptionWord[] {
  const words = [...text.matchAll(/\S+/gu)].map(match => ({ text: match[0], char: match.index }));
  const windows: { start: number; end: number }[] = [];
  if (map && map.frame_ms > 0) {
    const step = map.frame_ms / 1000;
    for (let frame = Math.max(0, Math.floor(span.start / step)); frame * step < span.end && frame < map.levels.length; frame++) {
      if (map.levels[frame] > 5) windows.push({ start: Math.max(span.start, frame * step), end: Math.min(span.end, (frame + 1) * step) });
    }
  } else windows.push({ start: span.start, end: span.end });
  const voiced = windows.reduce((sum, window) => sum + window.end - window.start, 0);
  const length = words.reduce((sum, word) => sum + [...word.text].length, 0);
  const timeAt = (share: number) => {
    let remaining = share * voiced;
    for (const window of windows) {
      const duration = window.end - window.start;
      if (remaining < duration - 1e-9) return window.start + remaining;
      remaining -= duration;
    }
    return span.end;
  };
  let used = 0;
  return words.map(word => {
    const start = timeAt(used / length);
    used += [...word.text].length;
    return { ...word, start, end: timeAt(used / length) };
  });
}

/** Real browser word boundaries take precedence over estimated speech time. */
export function captionWordAt(words: CaptionWord[], seconds: number, char: number | null = null): number {
  let active = -1;
  words.forEach((word, index) => { if (char === null ? word.start <= seconds : word.char <= char) active = index; });
  return active;
}
