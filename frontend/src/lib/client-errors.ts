import { pendingTelemetryItems, registerTelemetryBuffer, sendTelemetry, telemetryClient, telemetryTarget, TelemetryQueueMax, type TelemetryTarget } from "@/lib/telemetry";
import { authSnapshot } from "@/lib/session";
import { REPORT_RECENT_ERRORS_MAX } from "@/lib/listener-reports-api";

// Matches the server's maximum batch, bounding both memory and request size.
export const ClientErrorsPerRequest = 20;
// Periodic delivery keeps errors useful without issuing a request per failure.
export const ClientErrorFlushIntervalMs = 10_000;
// Repeated events from the same failure are one diagnostic per minute.
export const ClientErrorDedupWindowMs = 60_000;
// A noisy page cannot retain an unbounded fingerprint history.
export const ClientErrorDedupMax = 200;
// Inspect only a bounded stack prefix; no stack text leaves this function.
export const ClientErrorStackMaxChars = 8192;
// These bounds mirror the structured server contract.
export const ClientErrorNameMax = 40;
export const ClientErrorCodeMax = 40;
export const ClientErrorFrameMax = 120;
// Vite's bundled asset names use the server's eight-character hash contract.
export const ClientErrorAssetHashLength = 8;
// Match the server's truncated SHA-256 diagnostic group identity.
export const ClientErrorFingerprintHexLength = 16;

export type ClientErrorKind = "js_error" | "unhandled_rejection" | "media_error" | "autoplay_blocked" | "recording_retry_exhausted" | "first_audio_failed";
type ErrorContext = { play_id?: string; station_id?: string; guest?: boolean };
type ClientErrorItem = {
  kind: ClientErrorKind; name: string; code: string; frame: string; route: string; build: string;
  client: ReturnType<typeof telemetryClient>; play_id?: string; station_id?: string;
};
type BufferedError = { target: TelemetryTarget; item: ClientErrorItem };
const kinds = new Set<ClientErrorKind>(["js_error", "unhandled_rejection", "media_error", "autoplay_blocked", "recording_retry_exhausted", "first_audio_failed"]);
// Exact router templates; public routes outside that router use other.
const routeTemplates = new Set([
  "/", "/sign-in", "/stories", "/stations", "/stations/:stationId", "/stations/:stationId/stories", "/stations/:stationId/studio/:section?",
  "/sources", "/you", "/you/preferences", "/you/budget", "/admin", "/admin/production", "/admin/usage-limits", "/admin/ai", "/admin/sources",
  "/admin/pipeline", "/admin/accounts", "/admin/reports", "/admin/reports/:reportId", "/admin/insights", "/admin/advertising", "/admin/developer", "/*",
]);
const assetName = new RegExp(`^[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{${ClientErrorAssetHashLength}}\\.js$`);
const dedup = new Map<string, number>();
let buffer: BufferedError[] = [];
registerTelemetryBuffer(() => buffer.length);
let context: (() => ErrorContext) | null = null;
let route: { pathname: string; template: string } | null = null;
let subscribers = 0;
let detach: (() => void) | undefined;
let recent: { generation: number; fingerprint: Promise<string> }[] = [];

export function clientBuild() {
  const hash = new URL(import.meta.url).pathname.match(new RegExp(`-([A-Za-z0-9_-]{${ClientErrorAssetHashLength}})\\.js$`))?.[1];
  return hash ? `asset.${hash}` : "development";
}

function frame(error: unknown) {
  if (!error || typeof error !== "object" || !("stack" in error) || typeof error.stack !== "string") return "";
  for (const line of error.stack.slice(0, ClientErrorStackMaxChars).split("\n")) {
    // Read only recognizable V8 or Firefox frames, never the error message.
    if (!/^\s*at\s/.test(line) && !/^[^:@\r\n]*@https?:\/\//.test(line)) continue;
    const match = line.match(/(https?:\/\/[^\s()]+?):([0-9]+):([0-9]+)\)?\s*$/);
    if (!match) continue;
    try {
      const url = new URL(match[1]);
      const basename = url.pathname.slice(url.pathname.lastIndexOf("/") + 1);
      if (url.origin !== window.location.origin || url.pathname !== `/assets/${basename}` || !assetName.test(basename)) continue;
      const result = `${basename}:${match[2]}:${match[3]}`;
      if (result.length <= ClientErrorFrameMax) return result;
    } catch { /* A malformed frame cannot discard the remaining safe frames. */ }
  }
  return "";
}

export function clientErrorRoute() {
  if (route?.pathname === window.location.pathname) return route.template;
  return window.location.pathname === "/" || window.location.pathname === "/sign-in" ? window.location.pathname : "other";
}

/** Copy the incident-time trail before awaiting hashes; later errors cannot enter it. */
export function recentClientErrorFingerprints() {
  const generation = authSnapshot().generation;
  return Promise.all(recent.filter(item => item.generation === generation).map(item => item.fingerprint)).then(values => values.filter(Boolean));
}

export function setClientErrorRoute(template: string) {
  try { route = { pathname: window.location.pathname, template: routeTemplates.has(template) ? template : "other" }; }
  catch { /* Route diagnostics must not affect navigation. */ }
}

export function setClientErrorContext(provider: () => ErrorContext) {
  context = provider;
  return () => { if (context === provider) context = null; };
}

function flush(keepalive = false) {
  try {
    const ready = buffer; buffer = [];
    const groups = new Map<string, { target: TelemetryTarget; errors: ClientErrorItem[] }>();
    for (const { target, item } of ready) {
      if (!target.current()) continue;
      let group = groups.get(target.key);
      if (!group) { group = { target, errors: [] }; groups.set(target.key, group); }
      group.errors.push(item);
    }
    for (const { target, errors } of groups.values()) sendTelemetry(target, { errors }, keepalive, errors.length);
  } catch { /* The collector never reports its own failures. */ }
}

export function recordClientError(kind: ClientErrorKind, error?: unknown, code = "") {
  try {
    if (!kinds.has(kind) || pendingTelemetryItems() >= TelemetryQueueMax) return;
    const envelope = context?.() ?? {};
    const target = telemetryTarget("client-errors", envelope.guest);
    if (!target) return;
    const rawName = error && typeof error === "object" && "name" in error ? error.name : undefined;
    const name = typeof rawName === "string" && new RegExp(`^[A-Z][A-Za-z0-9]{0,${ClientErrorNameMax - 1}}$`).test(rawName) ? rawName : "Other";
    const normalizedCode = typeof code !== "string" ? "" : kind === "media_error" ? /^[1-4]$/.test(code) ? code : ""
      : new RegExp(`^[a-z][a-z0-9_]{0,${ClientErrorCodeMax - 1}}$`).test(code) ? code : "";
    const assetFrame = frame(error);
    const fingerprint = [kind, name, normalizedCode, assetFrame.replace(/:[0-9]+$/, "")].join("|");
    const now = Date.now(), previous = dedup.get(fingerprint);
    if (previous !== undefined && now - previous < ClientErrorDedupWindowMs) return;
    dedup.delete(fingerprint);
    if (dedup.size >= ClientErrorDedupMax) dedup.delete(dedup.keys().next().value!);
    dedup.set(fingerprint, now);
    const digest = crypto.subtle.digest("SHA-256", new TextEncoder().encode(fingerprint)).then(value =>
      Array.from(new Uint8Array(value), byte => byte.toString(16).padStart(2, "0")).join("").slice(0, ClientErrorFingerprintHexLength), () => "");
    const generation = authSnapshot().generation;
    recent = [...recent.filter(item => item.generation === generation), { generation, fingerprint: digest }].slice(-REPORT_RECENT_ERRORS_MAX);
    const item: ClientErrorItem = { kind, name, code: normalizedCode, frame: assetFrame, route: clientErrorRoute(), build: clientBuild(), client: telemetryClient() };
    if (typeof envelope.play_id === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(envelope.play_id)) item.play_id = envelope.play_id;
    if (typeof envelope.station_id === "string" && /^[A-Za-z0-9_-]{1,80}$/.test(envelope.station_id)) item.station_id = envelope.station_id;
    buffer.push({ target, item });
    if (buffer.length >= ClientErrorsPerRequest) flush();
  } catch { /* Hostile error getters and browser failures stay local. */ }
}

export function installClientErrors() {
  try {
    if (subscribers++ === 0) {
      const onError = (event: ErrorEvent) => recordClientError("js_error", event.error);
      const onRejection = (event: PromiseRejectionEvent) => recordClientError("unhandled_rejection", event.reason);
      const leaving = () => flush(true);
      const visibility = () => { if (document.hidden) leaving(); };
      const timer = window.setInterval(() => flush(), ClientErrorFlushIntervalMs);
      window.addEventListener("error", onError);
      window.addEventListener("unhandledrejection", onRejection);
      window.addEventListener("pagehide", leaving);
      document.addEventListener("visibilitychange", visibility);
      detach = () => {
        window.clearInterval(timer);
        window.removeEventListener("error", onError);
        window.removeEventListener("unhandledrejection", onRejection);
        window.removeEventListener("pagehide", leaving);
        document.removeEventListener("visibilitychange", visibility);
      };
    }
    let active = true;
    return () => {
      try { if (active) { active = false; if (--subscribers === 0) { detach?.(); detach = undefined; flush(); } } }
      catch { /* Collector cleanup cannot affect the app. */ }
    };
  } catch { return () => {}; }
}
