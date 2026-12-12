import { accountAuthority, authSnapshot, discoverSession, expireSession, isCurrentAccount, subscribeAuth } from "@/lib/session";
import { referencedError, requestReference } from "@/lib/request-reference";
import { fetchWithTransientRetry, retryAfterMillis } from "@/lib/transient-retry";
import { composeAbortSignals } from "@/lib/abort-signals";

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public requestId?: string,
    public retryAfterMs = 0,
  ) { super(message); }
}

// No server response was received; a mutation's outcome remains uncertain.
export class NetworkUnavailableError extends Error {
  constructor() { super("The station is offline. Please try again shortly."); this.name = "NetworkUnavailableError"; }
}

const base = (import.meta.env.VITE_API_URL || "").replace(/\/$/, "");
export function audioURL(path: string): string {
  if (accountAuthority().session.mode === "local") return `${base}${path}`;
  const url = new URL(path, window.location.origin);
  if (url.origin !== window.location.origin) throw new Error("This recording has an invalid address.");
  url.searchParams.delete("listener");
  return `${url.pathname}${url.search}${url.hash}`;
}

let adminMode = false;
let adminGeneration = -1;
export function setAdminMode(enabled: boolean) {
  adminMode = enabled;
  adminGeneration = authSnapshot().generation;
}

let memoryListenerID: string | undefined;
export function listenerID(): string {
  const { session } = accountAuthority();
  if (session.mode === "invited") return session.principal.listener_id;
  if (memoryListenerID) return memoryListenerID;
  try {
    const existing = localStorage.getItem("finalfm.listener");
    if (existing && /^[a-zA-Z0-9_-]{1,80}$/.test(existing)) return (memoryListenerID = existing);
  } catch { /* Private browsing can disable storage. */ }
  const id = typeof crypto.randomUUID === "function"
    ? crypto.randomUUID()
    : Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, "0")).join("");
  try { localStorage.setItem("finalfm.listener", id); } catch { /* An in-memory profile still supports local playback. */ }
  return (memoryListenerID = id);
}

// Interactive reads expose their Retry action immediately. Only unattended
// recording reads opt in; listening production/polling owns its own retries.
export type ActorRequestInit = RequestInit & { accountGeneration?: number; retryTransientRead?: boolean; publicSponsor?: boolean };
const changedAccount = () => new DOMException("The listener account changed.", "AbortError");
const currentRequest = (generation: number, publicSponsor: boolean) => publicSponsor
  ? authSnapshot().generation === generation && authSnapshot().status === "ready" : isCurrentAccount(generation);

// Body readers must consume inside this scope so account cancellation remains
// connected until all bytes arrive, then fallback parent listeners are released.
export function fetchWithActor(path: string, init?: ActorRequestInit): Promise<Response>;
export function fetchWithActor<T>(path: string, init: ActorRequestInit, consume: (response: Response) => Promise<T>): Promise<T>;
export async function fetchWithActor<T>(path: string, init: ActorRequestInit = {}, consume?: (response: Response) => Promise<T>): Promise<Response | T> {
  const { accountGeneration, retryTransientRead = false, publicSponsor = false, ...options } = init;
  if (publicSponsor) {
    // Anonymous sponsor transport is limited to cached bytes and its dedicated play receipt.
    const url = new URL(path, window.location.origin), method = options.method ?? "GET";
    if (url.origin !== window.location.origin || !(method === "POST" && url.pathname === "/v1/public/sponsor-plays" ||
      ["GET", "HEAD"].includes(method) && /^\/v1\/sponsor-spots\/[^/]+\/audio$/.test(url.pathname))) throw new Error("This sponsor request has an invalid address.");
    const generation = accountGeneration ?? authSnapshot().generation;
    if (!currentRequest(generation, true)) throw changedAccount();
    const controller = new AbortController();
    const unsubscribe = subscribeAuth(() => { if (!currentRequest(generation, true)) controller.abort(); });
    const composition = composeAbortSignals(options.signal ? [options.signal, controller.signal] : [controller.signal]);
    try {
      const fetchRead = retryTransientRead ? fetchWithTransientRetry : fetch;
      const response = await fetchRead(`${url.pathname}${url.search}`, { ...options, credentials: "same-origin", signal: composition.signal,
        headers: { ...(options.body ? { "Content-Type": "application/json" } : {}), ...Object.fromEntries(new Headers(options.headers)) } });
      if (composition.signal.aborted || !currentRequest(generation, true)) throw changedAccount();
      return consume ? await consume(response) : response;
    } finally { composition.dispose(); unsubscribe(); }
  }
  const account = accountAuthority();
  if (accountGeneration !== undefined && accountGeneration !== account.generation) throw changedAccount();
  if (account.session.mode === "invited" && Date.parse(account.session.expires_at) <= Date.now()) {
    expireSession(account.generation);
    throw changedAccount();
  }
  const headers = new Headers(options.body ? { "Content-Type": "application/json" } : {});
  if (account.session.mode === "local") {
    headers.set("X-FinalFM-Listener", listenerID());
    if (adminMode && adminGeneration === account.generation) headers.set("X-FinalFM-Admin", "true");
  }
  new Headers(options.headers).forEach((value, name) => headers.set(name, value));
  if (account.session.mode === "invited") {
    headers.delete("X-FinalFM-Listener");
    headers.delete("X-FinalFM-Admin");
  }
  const url = audioURL(path);
  const { signal, dispose } = composeAbortSignals(options.signal ? [account.signal, options.signal] : [account.signal]);
  try {
    let response: Response;
    try {
      const fetchRead = retryTransientRead ? fetchWithTransientRetry : fetch;
      response = await fetchRead(url, { ...options, credentials: "same-origin", headers, signal });
    } catch (error) {
      if (signal.aborted) throw changedAccount();
      throw error instanceof ApiError ? error : new NetworkUnavailableError();
    }
    if (signal.aborted || !isCurrentAccount(account.generation)) throw changedAccount();
    if (response.status === 401 && account.session.mode === "invited") {
      expireSession(account.generation);
      throw new ApiError(401, "authentication_required", "Your session has ended. Sign in again.");
    }
    return consume ? await consume(response) : response;
  } finally { dispose(); }
}

export async function request<T>(path: string, init: ActorRequestInit = {}): Promise<T> {
  const generation = init.accountGeneration ?? (init.publicSponsor ? authSnapshot().generation : accountAuthority().generation);
  return fetchWithActor(path, { ...init, accountGeneration: generation }, async response => {
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      if (!currentRequest(generation, !!init.publicSponsor)) throw changedAccount();
      if (body.error === "plan_required") void discoverSession();
      throw new ApiError(response.status, body.error || "request_failed", referencedError(body.message || "The station could not complete this request.", response, response.status >= 500 || body.error === "production_failed"), requestReference(response), retryAfterMillis(response.headers.get("Retry-After")));
    }
    const value = await response.json() as T;
    if (!currentRequest(generation, !!init.publicSponsor)) throw changedAccount();
    return value;
  });
}

// Invited media uses the same-origin HttpOnly cookie. The query convention
// remains available only to recording reads in the trusted local prototype.
export function recordingURL(path: string): string {
  if (accountAuthority().session.mode === "invited") return audioURL(path);
  const separator = path.includes("?") ? "&" : "?";
  return audioURL(`${path}${separator}listener=${encodeURIComponent(listenerID())}`);
}
