import { editorialAudible, type EditorialObservation } from "@/lib/editorial-observation";
import type { ListeningWait } from "@/lib/listener-api";

// Match the server's per-heartbeat bound and rotate sessions before retaining more.
export const maxListeningWaits = 50;
// The server rejects waits over two hours; discard them rather than blocking activity.
export const maxListeningWaitMS = 2 * 60 * 60 * 1000;

export type PlaybackWaitEvent = { kind: "play" | "boundary"; at: number };
const validWait = (wait: ListeningWait) => (wait.kind === "start" || wait.kind === "between")
  && typeof wait.segment_id === "string" && wait.segment_id.length > 0
  && Number.isInteger(wait.ms) && wait.ms >= 0 && wait.ms <= maxListeningWaitMS;
const key = (wait: ListeningWait) => `${wait.kind}:${wait.segment_id}`;

// A deterministic clock shared by player events and heartbeat observations.
// Only explicit play/boundary events arm it; buffering within a story cannot.
export class PlaybackWaitClock {
  private pending: { kind: ListeningWait["kind"]; ms: number; since: number | null } | null = null;
  private heard = false;
  private paused = false;
  private phase = "idle";

  observe(value: EditorialObservation, now: number, event?: PlaybackWaitEvent): ListeningWait | null {
    if (!Number.isFinite(now) || event && (!Number.isFinite(event.at) || event.at > now)) {
      this.pending = null;
      return null;
    }
    const changed = this.phase !== value.phase;
    this.phase = value.phase;
    this.settle(now);
    if (!event && (value.phase === "idle" || value.phase === "error")) {
      this.pending = null; this.heard = false; this.paused = false;
      return null;
    }
    if (event) {
      if (!this.pending) this.pending = { kind: event.kind === "boundary" && this.heard ? "between" : "start", ms: 0, since: event.at };
      else if (this.paused) this.pending.since = event.at;
      this.paused = false;
      this.settle(now);
    } else if (changed && value.phase === "paused") this.paused = true;

    const excluded = value.transition || !!value.adBreak;
    // Punctuation defines a new boundary: report silence after it ends, never
    // the earlier preparation delay or time occupied by the sound/house card.
    if (this.pending) {
      if (excluded) this.pending.ms = 0;
      this.pending.since = !this.paused && !excluded ? now : null;
    }
    if (!editorialAudible(value)) return null;
    this.heard = true;
    const pending = this.pending;
    this.pending = null;
    if (!pending) return null;
    const wait = { kind: pending.kind, ms: Math.floor(pending.ms), segment_id: value.entry?.segment.id || "" };
    return validWait(wait) ? wait : null;
  }

  private settle(now: number) {
    if (this.pending?.since === null || !this.pending) return;
    this.pending.ms += Math.max(0, now - this.pending.since);
    this.pending.since = now;
  }
}

// Mirror skips: first observation wins; only a successful heartbeat acknowledges
// it. A failed request, superseding snapshot or final keepalive retains it.
export class ListeningWaitBuffer {
  private waits = new Map<string, ListeningWait>();
  private delivered = new Set<string>();
  get size() { return this.waits.size; }

  add(wait: ListeningWait) {
    if (validWait(wait) && !this.waits.has(key(wait)) && this.size < maxListeningWaits) this.waits.set(key(wait), { ...wait });
  }
  pending(segments: Iterable<string>): ListeningWait[] {
    const included = new Set(segments);
    return [...this.waits.values()].filter(wait => validWait(wait) && included.has(wait.segment_id) && !this.delivered.has(key(wait)));
  }
  acknowledge(waits: ListeningWait[]) {
    waits.forEach(wait => this.delivered.add(key(wait)));
  }
}
