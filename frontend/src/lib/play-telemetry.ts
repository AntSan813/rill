import type { ListeningObservation } from "@/lib/editorial-observation";
import type { PlayerStyle } from "@/lib/models";
import { recordClientError, setClientErrorContext } from "@/lib/client-errors";
import { flushTelemetry, sendTelemetry, telemetryClient, telemetryID, telemetryTarget, type TelemetryTarget } from "@/lib/telemetry";

// The server accepts clocks up to six hours; nonfinite media clocks stay zero.
export const PlayClockMaxMs = 6 * 60 * 60 * 1000;
// Match internal/insights/limits.go: PlayPositionToleranceMS for media-clock rounding.
export const PlayPositionToleranceMS = 2000;
// One bit for each 5% band actually observed during audible playback.
export const PlayCoverageBands = 20;
export type PlayEndReason = "completed" | "skipped" | "paused" | "stopped" | "station_changed" | "error" | "unknown";
type Control = "screen" | "lock_screen" | "unknown";
type Context = { session_id: string; player_style: PlayerStyle; lighter_visuals: boolean };
type Coverage = { station_id: string; publication_id?: string };
type Observation = Omit<ListeningObservation, "entry"> & {
  entry: { segment: { id: string; channel_id?: string | null }; coverage?: Coverage; item?: { coverage?: Coverage } } | null;
  elapsed: number; duration: number;
};
type Play = { target: TelemetryTarget | null; body: object; id: string; audible: number; mask: number };
let control: Control = "screen";

/** Media Session labels only the synchronous action. Its request retains that
 * origin across asynchronous preparation. CarPlay uses these same handlers. */
export function withTelemetryControl(origin: Control, action: () => void) {
  const previous = control; control = origin;
  try { action(); } finally { control = previous; }
}

const milliseconds = (seconds: number) => Number.isFinite(seconds) ? Math.floor(Math.max(0, Math.min(PlayClockMaxMs, seconds * 1000))) : 0;

/** Observational only: never owns media, completion receipts or heartbeats. */
export class PlayTelemetry {
  private active: Play | null = null;
  private requestedAt: number | null = null;
  private requestedControl: Control = "unknown";
  private intent: { at: number; control: Control } | null = null;
  private observedAt = 0;
  private audible = false;
  private position = 0;
  private duration = 0;
  private station = "";
  private lastPlay: { id: string; segment: string } | null = null;
  private guestSession = telemetryID();
  constructor(private context: () => Context | null, private guest = false) {}

  configure(context: () => Context | null) { this.context = context; }

  /** Retain the occurrence after pause/end, without associating it with a replacement story. */
  snapshot(segmentID?: string) {
    return { position_ms: milliseconds(this.position), ...(this.lastPlay && this.lastPlay.segment === segmentID ? { play_id: this.lastPlay.id } : {}) };
  }

  request(at = performance.now(), replace = true) {
    try {
      if (replace || this.requestedAt === null) {
        this.requestedAt = at;
        this.requestedControl = this.intent?.at === at ? this.intent.control : control;
        this.intent = { at, control: this.requestedControl };
      }
    } catch { /* Telemetry cannot fail a player action. */ }
  }

  private settle(now: number) {
    if (this.active && this.audible) this.active.audible += Math.max(0, now - this.observedAt);
    this.observedAt = now;
  }

  observe(value: Observation) {
    try {
      const now = performance.now(); this.settle(now);
      this.position = value.elapsed; this.duration = value.duration;
      const entry = value.entry, coverage = entry?.coverage || entry?.item?.coverage;
      this.station = coverage?.station_id || entry?.segment.channel_id || "";
      if (value.wait) this.request(value.wait.at, value.wait.kind === "play");
      this.audible = value.phase === "playing" && value.audible && !value.transition && !value.adBreak;
      if (this.audible && !this.active && entry && this.station) {
        const context = this.context();
        const session = this.guest ? this.guestSession : context?.session_id;
        if (!session) return;
        const id = telemetryID(), timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
        const body = {
          play_id: id, session_id: session, station_id: this.station, segment_id: entry.segment.id,
          ...(coverage?.publication_id ? { publication_id: coverage.publication_id } : {}),
          timezone: timezone === "Local" ? "UTC" : timezone, client: telemetryClient(), control: this.requestedControl,
          player_style: context?.player_style || "disc", lighter_visuals: context?.lighter_visuals || false,
          first_audio_ms: milliseconds((now - (this.requestedAt ?? now)) / 1000),
        };
        this.active = { target: telemetryTarget("plays", this.guest), body, id, audible: 0, mask: 0 };
        this.lastPlay = { id, segment: entry.segment.id };
        sendTelemetry(this.active.target, body);
        this.requestedAt = null;
      }
      if (value.phase === "paused") this.end("paused");
    } catch { /* Media observations always remain usable. */ }
  }

  timeupdate(position: number, duration: number, audible = true) {
    try {
      this.position = position; this.duration = duration;
      if (this.active && this.audible && audible && Number.isFinite(position) && Number.isFinite(duration) && duration > 0 && position >= 0 && position <= duration) {
        this.active.mask |= 1 << Math.min(PlayCoverageBands - 1, Math.floor(position / duration * PlayCoverageBands));
      }
    } catch { /* Unknown media clocks cannot establish coverage. */ }
  }

  end(reason: PlayEndReason, position = this.position, duration = this.duration, keepalive = false) {
    try {
      this.settle(performance.now());
      const active = this.active;
      this.active = null; this.audible = false; this.requestedAt = null;
      if (!active) return;
      const positionMS = milliseconds(position);
      let durationMS = milliseconds(duration);
      if (durationMS > 0 && positionMS > durationMS + PlayPositionToleranceMS) durationMS = 0;
      sendTelemetry(active.target, { ...active.body, end: {
        reason, position_ms: positionMS, duration_ms: durationMS,
        audible_ms: milliseconds(active.audible / 1000), covered_mask: active.mask,
      } }, keepalive);
    } catch { /* An end receipt never participates in playback control. */ }
  }

  failure(kind: "media_error" | "autoplay_blocked" | "recording_retry_exhausted", error?: unknown, code?: string) {
    try {
      recordClientError(kind, error, code);
      if (kind === "autoplay_blocked" && !this.active && this.requestedAt !== null) recordClientError("first_audio_failed", error);
    } catch { /* Collector failures are silent. */ }
  }

  failed(error: unknown) {
    try {
      if (!this.active && this.requestedAt !== null) recordClientError("first_audio_failed", error);
      this.end("error");
    } catch { /* Failure reporting must preserve the original player outcome. */ }
  }

  attach() {
    const leave = () => { this.end("unknown", this.position, this.duration, true); flushTelemetry(); };
    const cleanupContext = setClientErrorContext(() => ({ guest: this.guest, play_id: this.active?.id, station_id: this.station || undefined }));
    window.addEventListener("pagehide", leave);
    window.addEventListener("beforeunload", leave);
    return () => {
      leave(); cleanupContext();
      window.removeEventListener("pagehide", leave);
      window.removeEventListener("beforeunload", leave);
    };
  }
}
