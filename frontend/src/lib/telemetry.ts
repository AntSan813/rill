import { listenerID } from "@/lib/http";
import { authSnapshot, isCurrentAccount } from "@/lib/session";

// Includes in-flight sends and buffered error items, keeping outages bounded.
export const TelemetryQueueMax = 50;
// One delayed retry absorbs a transient failure without a retry loop.
export const TelemetryRetryDelayMs = 10_000;
// Each failed receipt gets at most one further attempt.
export const TelemetryMaxRetries = 1;
// Stalled telemetry must release its memory and connection budget.
export const TelemetryTimeoutMs = 15_000;
// Two ordinary sends allow an end to leave while its start is still in flight.
export const TelemetryConcurrency = 2;
// Coarse-pointer browsers below this CSS width are classified as phones.
export const TelemetryPhoneBreakpoint = 768;

export type TelemetryClient = "installed_app" | "phone_browser" | "tablet_browser" | "desktop_browser" | "unknown";
export type TelemetryTarget = { key: string; path: string; device_id?: string; headers: Record<string, string>; current: () => boolean };
type Pending = { target: TelemetryTarget; body: object; weight: number; keepalive: boolean; attempts: number; ready: number; sending: boolean };
const pending = new Set<Pending>();
const buffers = new Set<() => number>();
const unsupported = new Set<string>();
let timer: number | undefined;
let deviceID: string | undefined;

export function telemetryID() {
  try {
    return typeof crypto.randomUUID === "function" ? crypto.randomUUID()
      : Array.from(crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2, "0")).join("");
  } catch { return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`; }
}

export function telemetryDeviceID() {
  if (deviceID) return deviceID;
  try {
    const saved = localStorage.getItem("finalfm.device-id");
    if (saved && /^[A-Za-z0-9_-]{1,64}$/.test(saved)) return (deviceID = saved);
  } catch { /* A page-local identity supports storage-restricted browsers. */ }
  deviceID = telemetryID();
  try { localStorage.setItem("finalfm.device-id", deviceID); } catch { /* Keep the page-local identity. */ }
  return deviceID;
}

export function telemetryClient(): TelemetryClient {
  try {
    if (matchMedia("(display-mode: standalone)").matches || (navigator as Navigator & { standalone?: boolean }).standalone) return "installed_app";
    if (!matchMedia("(pointer: coarse)").matches) return "desktop_browser";
    return matchMedia(`(width < ${TelemetryPhoneBreakpoint}px)`).matches ? "phone_browser" : "tablet_browser";
  } catch { return "unknown"; }
}

export function telemetryTarget(endpoint: "plays" | "client-errors", guest = false): TelemetryTarget | null {
  try {
    const snapshot = authSnapshot(), generation = snapshot.generation;
    if (snapshot.status !== "ready" || !snapshot.session) return null;
    const anonymous = guest || !isCurrentAccount(generation);
    const path = anonymous ? `/v1/public/${endpoint}` : `/v1/listeners/${encodeURIComponent(listenerID())}/${endpoint}`;
    return {
      key: `${generation}:${path}`, path,
      ...(anonymous ? { device_id: telemetryDeviceID() } : {}),
      headers: !anonymous && snapshot.session.mode === "local" ? { "X-FinalFM-Listener": listenerID() } : {},
      current: () => authSnapshot().generation === generation && authSnapshot().status === "ready" && (anonymous || isCurrentAccount(generation)),
    };
  } catch { return null; }
}

export const pendingTelemetryItems = () => [...pending].reduce((total, item) => total + item.weight, 0) + [...buffers].reduce((total, size) => total + size(), 0);
export function registerTelemetryBuffer(size: () => number) {
  buffers.add(size);
  return () => { buffers.delete(size); };
}

function schedule() {
  if (timer !== undefined) clearTimeout(timer);
  timer = undefined;
  const waiting = [...pending].filter(item => !item.sending);
  if (!waiting.length) return;
  const active = [...pending].filter(item => item.sending).length;
  if (active >= TelemetryConcurrency) return;
  timer = window.setTimeout(drain, Math.max(0, Math.min(...waiting.map(item => item.ready)) - Date.now()));
}

function drain() {
  timer = undefined;
  for (const item of pending) {
    if (!item.target.current() || unsupported.has(item.target.path)) { pending.delete(item); continue; }
    if (!item.sending && item.ready <= Date.now() && [...pending].filter(value => value.sending).length < TelemetryConcurrency) send(item);
  }
  schedule();
}

function send(item: Pending) {
  item.sending = true; item.attempts++;
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), TelemetryTimeoutMs);
  const failed = () => {
    if (item.attempts <= TelemetryMaxRetries && !item.keepalive && item.target.current() && !unsupported.has(item.target.path)) {
      item.ready = Date.now() + TelemetryRetryDelayMs; item.sending = false;
    } else pending.delete(item);
  };
  // Deliberately bypass request()/fetchWithActor(): a telemetry 401 must never
  // expire the account, change playback, or enter the ordinary API retry path.
  void Promise.resolve().then(() => fetch(`${(import.meta.env.VITE_API_URL || "").replace(/\/$/, "")}${item.target.path}`, {
    method: "POST", credentials: "same-origin", cache: "no-store", keepalive: item.keepalive,
    headers: { "Content-Type": "application/json", ...item.target.headers },
    body: JSON.stringify({ ...item.body, ...(item.target.device_id ? { device_id: item.target.device_id } : {}) }),
    signal: controller.signal,
  })).then(response => {
    if (response.status === 401 || response.status === 404) {
      unsupported.add(item.target.path);
      for (const queued of pending) if (queued.target.path === item.target.path) pending.delete(queued);
    } else if (response.status === 429 || response.status >= 500) failed();
    else pending.delete(item);
  }, failed).finally(() => { clearTimeout(timeout); schedule(); }).catch(() => { pending.delete(item); });
}

export function sendTelemetry(target: TelemetryTarget | null, body: object, keepalive = false, weight = 1) {
  try {
    if (!target || !target.current() || unsupported.has(target.path) || pendingTelemetryItems() + weight > TelemetryQueueMax) return;
    const item = { target, body, weight, keepalive, attempts: 0, ready: Date.now(), sending: false };
    pending.add(item);
    // Ended observations must not schedule transport before the next src/play.
    if (keepalive) send(item); else queueMicrotask(schedule);
  } catch { /* All telemetry is best effort, including setup failures. */ }
}

export function flushTelemetry() {
  try {
    for (const item of pending) {
      if (!item.target.current() || unsupported.has(item.target.path)) { pending.delete(item); continue; }
      if (!item.sending) {
        // Departure cannot turn backoff into an immediate retry. This receipt
        // remains best effort; a separate end can still upsert the play.
        if (item.attempts > 0 && item.ready > Date.now()) { pending.delete(item); continue; }
        item.keepalive = true; send(item);
      }
    }
  } catch { /* Leaving a page must never depend on telemetry. */ }
}
