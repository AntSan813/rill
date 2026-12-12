import { voiceAt, type StageStory } from "@/lib/stage-story";
import { hostColor, rgba, type Palette } from "@/lib/voice-renderers";

/* Studio turn track: script turns, edited turns and host changes. */

export type TrackTurn = { slot: 0 | 1 | null; start: number; end: number; number?: number; edited?: boolean; moved?: boolean; current?: boolean };
export type TrackModel = {
  turns: TrackTurn[];
  /** Seconds across the full width; tracks compared side by side share one scale. */
  scale: number;
  /** Loudness 0–1 of a host at a moment, where the recording was measured. */
  envelope?: (slot: 0 | 1, seconds: number) => number;
  numbered?: boolean;
};

export const clock = (seconds: number) => `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, "0")}`;

/** The track model of a published recording: every turn, with its measured loudness. */
export function storyTrack(story: StageStory): TrackModel {
  return { turns: story.turns.map(turn => ({ slot: turn.slot, start: turn.start, end: turn.end })), scale: story.duration, envelope: (slot, seconds) => voiceAt(story, slot, seconds) };
}

/** Draws every script turn into a context sized in CSS pixels. */
export function drawTurnTrack(c: CanvasRenderingContext2D, width: number, height: number, palette: Palette, hosts: readonly [string, string], model: TrackModel) {
  const compact = width < 480, left = compact ? 52 : 64, right = 8, top = 8, axis = 20, laneHeight = (height - top - axis) / 2;
  const scale = Math.max(1, model.scale), x = (seconds: number) => left + Math.max(0, Math.min(1, seconds / scale)) * (width - left - right);
  c.textBaseline = "middle";
  ([0, 1] as const).forEach(slot => {
    const laneTop = top + slot * laneHeight, middle = laneTop + laneHeight / 2, color = hostColor(palette, slot);
    c.font = `600 12px ${palette.font}`; c.textAlign = "left";
    c.fillStyle = rgba(color);
    c.fillText(hosts[slot], 0, middle, left - 8);
    c.strokeStyle = rgba(palette.line); c.lineWidth = 1; c.beginPath(); c.moveTo(left, middle); c.lineTo(width - right, middle); c.stroke();
    model.turns.forEach(turn => {
      if (turn.slot !== slot) return;
      const x1 = x(turn.start) + 1.5, x2 = Math.max(x1 + 2, x(turn.end) - 1.5), y1 = laneTop + 5, y2 = laneTop + laneHeight - 5;
      c.beginPath(); c.roundRect(x1, y1, x2 - x1, y2 - y1, 4);
      c.fillStyle = rgba(color, model.envelope ? .16 : .24); c.fill();
      c.strokeStyle = rgba(color, .55); c.stroke();
      c.save(); c.beginPath(); c.roundRect(x1, y1, x2 - x1, y2 - y1, 4); c.clip();
      if (model.envelope) {
        // Measured loudness: one bar per quarter second, centered on the lane.
        c.fillStyle = rgba(color);
        for (let at = turn.start; at < turn.end; at += .25) {
          const amplitude = Math.max(.08, (model.envelope(slot, at) + model.envelope(slot, at + .12)) / 2) * (y2 - y1 - 6) / 2;
          c.fillRect(x(at), middle - amplitude, Math.max(1, x(at + .25) - x(at) - 1), amplitude * 2);
        }
      }
      if (turn.edited) {
        // Edited since publication: hatched.
        c.strokeStyle = rgba(color, .5); c.lineWidth = 1.5; c.beginPath();
        for (let hatch = x1 - (y2 - y1); hatch < x2; hatch += 6) { c.moveTo(hatch, y2); c.lineTo(hatch + (y2 - y1), y1); }
        c.stroke();
      }
      c.restore();
      if (turn.current) { c.strokeStyle = rgba(palette.text); c.lineWidth = 2; c.beginPath(); c.roundRect(x1 - 1, y1 - 1, x2 - x1 + 2, y2 - y1 + 2, 5); c.stroke(); c.lineWidth = 1; }
      if (model.numbered && turn.number !== undefined && x2 - x1 >= 16) {
        c.font = `650 11px ${palette.font}`; c.textAlign = "center"; c.fillStyle = rgba(palette.text);
        c.fillText(String(turn.number), (x1 + x2) / 2, middle);
      }
      if (turn.moved) {
        // Host changed: a diamond above the turn.
        const cx = (x1 + x2) / 2;
        c.fillStyle = rgba(palette.alert); c.beginPath(); c.moveTo(cx, y1 - 6); c.lineTo(cx + 4.5, y1 - 1.5); c.lineTo(cx, y1 + 3); c.lineTo(cx - 4.5, y1 - 1.5); c.closePath(); c.fill();
      }
    });
  });
  c.font = `500 11px ${palette.font}`; c.fillStyle = rgba(palette.muted);
  [0, .25, .5, .75, 1].forEach(fraction => { c.textAlign = fraction === 0 ? "left" : fraction === 1 ? "right" : "center"; c.fillText(clock(scale * fraction), x(scale * fraction), height - axis / 2 + 2); });
}
