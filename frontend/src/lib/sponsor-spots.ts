import { cachedBufferedAudio } from "@/lib/api";
import type { SponsorSpotPolicyEntry } from "@/lib/advertising-api";
import { listenerID, request } from "@/lib/http";
import { authSnapshot } from "@/lib/session";
import { telemetryDeviceID, telemetryID } from "@/lib/telemetry";

export type { SponsorSpotPolicyEntry } from "@/lib/advertising-api";
export type SponsorAdState = { kind: "sponsor"; label: "Advertisement"; sponsor: string; started: true; skippable: false };
export type SponsorHistory = { day: string; counts: Record<string, number>; last: Record<string, number> };
const historyKey = "rill.sponsorSpotPlays";
let memory: SponsorHistory | null = null;
let storageWriteFailed = false;

/** Caps follow the listener's local calendar, including across daylight-saving changes. */
export function sponsorDay(date = new Date()) {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")}`;
}
export function readSponsorHistory(today = sponsorDay()): SponsorHistory {
  let value = memory;
  try {
    const stored: unknown = storageWriteFailed ? null : JSON.parse(localStorage.getItem(historyKey) || "null");
    if (stored && typeof stored === "object" && "day" in stored && "counts" in stored && "last" in stored &&
      typeof stored.day === "string" && stored.counts && typeof stored.counts === "object" && stored.last && typeof stored.last === "object") {
      const counts: Record<string, number> = {}, last: Record<string, number> = {};
      for (const [id, count] of Object.entries(stored.counts)) if (Number.isSafeInteger(count) && count >= 0) counts[id] = count;
      for (const [id, at] of Object.entries(stored.last)) if (typeof at === "number" && Number.isFinite(at) && at >= 0) last[id] = at;
      value = { day: stored.day, counts, last };
    }
  } catch { /* Storage-restricted browsers retain their page-local history. */ }
  memory = value?.day === today ? value : { day: today, counts: {}, last: value?.last ?? {} };
  return memory;
}
export function chooseSponsorSpot(spots: readonly SponsorSpotPolicyEntry[], history: SponsorHistory, today: string) {
  const count = (spot: SponsorSpotPolicyEntry) => history.day === today ? history.counts[spot.id] ?? 0 : 0;
  return spots.filter(spot => count(spot) < spot.daily_cap).sort((a, b) => count(a) - count(b) ||
    (history.last[a.id] ?? 0) - (history.last[b.id] ?? 0) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))[0] ?? null;
}
function rememberPlay(spot: SponsorSpotPolicyEntry) {
  const history = readSponsorHistory();
  history.counts[spot.id] = (history.counts[spot.id] ?? 0) + 1;
  history.last[spot.id] = Date.now();
  memory = history;
  try { localStorage.setItem(historyKey, JSON.stringify(history)); storageWriteFailed = false; }
  catch { storageWriteFailed = true; /* Do not replace newer memory with readable, stale storage. */ }
}

/** A single cached recording. Call played only after detaching its URL from the main audio element. */
export class SponsorBuffer {
  private spots: readonly SponsorSpotPolicyEntry[] = [];
  private active = false;
  private controller: AbortController | null = null;
  private selected: SponsorSpotPolicyEntry | null = null;
  private buffered: { spot: SponsorSpotPolicyEntry; objectURL: string } | null = null;
  constructor(private guest = false) {}
  update(spots: readonly SponsorSpotPolicyEntry[], active: boolean) {
    this.spots = spots; this.active = active;
    const chosen = active ? chooseSponsorSpot(spots, readSponsorHistory(), sponsorDay()) : null;
    if (chosen?.id === this.selected?.id && chosen?.audio_url === this.selected?.audio_url) {
      if (chosen && this.buffered) this.buffered.spot = chosen;
      return;
    }
    this.release(); this.selected = chosen;
    if (!chosen) return;
    const controller = this.controller = new AbortController();
    const unavailable = () => { if (this.controller === controller) { this.controller = null; this.selected = null; } };
    // Cached reads never attempt preparation or speech, even if an old server returns an error.
    void cachedBufferedAudio(chosen.audio_url, controller.signal, this.guest).then(result => {
      if (controller.signal.aborted) return;
      if (!result) { unavailable(); return; }
      this.buffered = { spot: chosen, objectURL: URL.createObjectURL(result.bytes) };
    }).catch(unavailable); // A missing buffer skips this boundary and retains cadence; a later policy read may retry.
  }
  ready() {
    const value = this.buffered;
    const chosen = this.active ? chooseSponsorSpot(this.spots, readSponsorHistory(), sponsorDay()) : null;
    return value && chosen?.id === value.spot.id && chosen.audio_url === value.spot.audio_url ? value : null;
  }
  played(spot: SponsorSpotPolicyEntry) {
    rememberPlay(spot); this.release(); this.selected = null;
    this.update(this.spots, this.active);
  }
  private release() {
    this.controller?.abort(); this.controller = null;
    if (this.buffered) URL.revokeObjectURL(this.buffered.objectURL);
    this.buffered = null;
  }
  dispose() { this.release(); this.selected = null; this.spots = []; this.active = false; }
}

export const sponsorAudioKey = (spot: SponsorSpotPolicyEntry) => new URL(spot.audio_url, window.location.origin).searchParams.get("key") || "";
export type SponsorPlayPayload = { play_id: string; spot_id: string; audio_key: string; heard_ms: number; completed: boolean };
export function reportSponsorPlay(listener: string, payload: SponsorPlayPayload, keepalive = false, guest = false, generation = authSnapshot().generation) {
  // Defer transport so an ended handler can issue the next play before any network work.
  return Promise.resolve().then(() => request(guest ? "/v1/public/sponsor-plays" : `/v1/listeners/${encodeURIComponent(listener)}/sponsor-plays`, {
      method: "POST", keepalive, accountGeneration: generation,
      publicSponsor: guest,
      body: JSON.stringify({ ...payload, ...(guest ? { device_id: telemetryDeviceID() } : {}) }),
    })).then(() => {}, () => { /* Older binaries and failed reports never affect playback. */ });
}

// Final sponsor reporting gets one short best-effort window before local sign-out.
const sponsorSignOutFlushMillis = 1000;
export async function flushSponsorReceipt(receipt: Promise<void>) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try { await Promise.race([receipt, new Promise<void>(resolve => { timer = setTimeout(resolve, sponsorSignOutFlushMillis); })]); }
  finally { clearTimeout(timer); }
}

/** One occurrence survives pause/resume; only final abandonment or completion closes it. */
export class SponsorPlay {
  private id = telemetryID();
  private heard = 0;
  private at = performance.now();
  private audible = false;
  private closed = false;
  private generation = authSnapshot().generation;
  private listener: string;
  constructor(readonly spot: SponsorSpotPolicyEntry, listener?: string, private guest = false) {
    this.listener = listener ?? (guest ? telemetryDeviceID() : listenerID());
  }
  start() { this.report(false); }
  observe(element: HTMLMediaElement) {
    const now = performance.now();
    if (this.audible) this.heard += Math.max(0, now - this.at);
    this.at = now;
    this.audible = !element.paused && !element.ended && !element.seeking && element.readyState >= 3;
  }
  finish(completed: boolean, keepalive = false) {
    if (this.closed) return;
    if (this.audible) this.heard += Math.max(0, performance.now() - this.at);
    this.audible = false; this.closed = true;
    return this.report(completed, keepalive);
  }
  private report(completed: boolean, keepalive = false) {
    return reportSponsorPlay(this.listener, { play_id: this.id, spot_id: this.spot.id, audio_key: sponsorAudioKey(this.spot),
      heard_ms: Math.floor(Math.max(0, Math.min(this.spot.duration_seconds * 1000, this.heard))), completed }, keepalive, this.guest, this.generation);
  }
}
