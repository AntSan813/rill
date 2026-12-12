import { parseAccess, type AccountAccess } from "@/lib/access";
import { referencedError } from "@/lib/request-reference";
import { composeAbortSignals } from "@/lib/abort-signals";

export type Principal = {
  account_id: string;
  listener_id: string;
  role: "listener" | "admin";
  handle: string;
};
export type LocalSession = { mode: "local"; authenticated: false };
export type InvitedSession = { mode: "invited"; authenticated: false; recovery_available?: boolean };
export type SignedSession = {
  mode: "invited";
  authenticated: true;
  principal: Principal;
  expires_at: string;
  recovery_available?: boolean;
  access: AccountAccess;
};
export type ActiveSession = LocalSession | SignedSession;
export type AuthSession = ActiveSession | InvitedSession;
type Snapshot = {
  status: "checking" | "ready" | "error" | "signing-out";
  session: AuthSession | null;
  generation: number;
  error: string;
  retry: "session" | "logout";
};

const noticeKey = "finalfm.auth-notice";
const subscribers = new Set<() => void>();
let snapshot: Snapshot = { status: "checking", session: null, generation: 0, error: "", retry: "session" };
let authority = new AbortController();
let operation: Promise<void> | null = null;
let operationRevision = 0;
let expiryTimer: number | undefined;
let accessTimer: number | undefined;
let invitedSeen = false;

export const authSnapshot = () => snapshot;
export function subscribeAuth(subscriber: () => void) {
  subscribers.add(subscriber);
  return () => { subscribers.delete(subscriber); };
}
export function activeSession(session: AuthSession | null): session is ActiveSession {
  return !!session && (session.mode === "local" || session.authenticated);
}
const identity = (value: Snapshot) => value.status === "ready" && activeSession(value.session)
  ? value.session.mode === "local" ? "local" : JSON.stringify([value.session.principal, value.session.expires_at])
  : "";

function update(value: Omit<Snapshot, "generation">) {
  const next = { ...value, generation: snapshot.generation };
  if (identity(next) !== identity(snapshot)) {
    authority.abort();
    authority = new AbortController();
    next.generation++;
  }
  snapshot = next;
  if (expiryTimer !== undefined) window.clearTimeout(expiryTimer);
  if (accessTimer !== undefined) window.clearTimeout(accessTimer);
  expiryTimer = undefined;
  accessTimer = undefined;
  if (snapshot.status === "ready" && snapshot.session?.authenticated) {
    const generation = snapshot.generation;
    const expires = Date.parse(snapshot.session.expires_at);
    const watchExpiry = () => {
      if (!isCurrentAccount(generation)) return;
      const remaining = expires - Date.now();
      if (remaining <= 0) expireSession(generation);
      else expiryTimer = window.setTimeout(watchExpiry, Math.min(remaining, 2_147_483_647));
    };
    watchExpiry();
    const grant = snapshot.session.access?.grant;
    if (snapshot.session.access?.grant_active && grant) {
      const remaining = Date.parse(grant.expires_at) - Date.now();
      if (remaining > 0) accessTimer = window.setTimeout(() => { if (isCurrentAccount(generation)) void discoverSession(); }, Math.min(remaining + 50, 2_147_483_647));
    }
  }
  subscribers.forEach(subscriber => subscriber());
}

export function isCurrentAccount(generation: number) {
  return snapshot.generation === generation && snapshot.status === "ready" && activeSession(snapshot.session);
}
export function accountAuthority() {
  if (!isCurrentAccount(snapshot.generation) || !activeSession(snapshot.session)) {
    throw new DOMException("The listener account changed.", "AbortError");
  }
  return { session: snapshot.session, generation: snapshot.generation, signal: authority.signal };
}
export function expireSession(generation: number) {
  if (!isCurrentAccount(generation) || snapshot.session?.mode !== "invited") return;
  operationRevision++;
  const recovery = snapshot.session.recovery_available;
  update({ status: "ready", session: { mode: "invited", authenticated: false, recovery_available: recovery }, error: "Your session has ended. Sign in again.", retry: "session" });
}

function parseSession(value: unknown): AuthSession {
  if (!value || typeof value !== "object") throw new Error("Rill could not verify your session.");
  const session = value as { mode?: unknown; authenticated?: unknown; principal?: Partial<Principal>; expires_at?: unknown; recovery_available?: unknown; access?: unknown };
  if (session.mode === "local" && session.authenticated === false && !invitedSeen) {
    return { mode: "local", authenticated: false };
  }
  if (session.mode !== "invited") throw new Error("Rill could not verify its account settings. Reload and try again.");
  invitedSeen = true;
  const recovery = typeof session.recovery_available === "boolean" ? { recovery_available: session.recovery_available } : {};
  if (session.authenticated === false) return { mode: "invited", authenticated: false, ...recovery };
  const principal = session.principal;
  if (session.authenticated !== true || !principal ||
    ![principal.account_id, principal.listener_id].every(value => typeof value === "string" && /^[a-zA-Z0-9_-]{1,80}$/.test(value)) ||
    (principal.role !== "listener" && principal.role !== "admin") || typeof principal.handle !== "string" || !principal.handle.trim() ||
    typeof session.expires_at !== "string" || !Number.isFinite(Date.parse(session.expires_at))) {
    throw new Error("Rill could not verify your session.");
  }
  if (Date.parse(session.expires_at) <= Date.now()) return { mode: "invited", authenticated: false };
  return { mode: "invited", authenticated: true, principal: principal as Principal, expires_at: session.expires_at, ...recovery, access: parseAccess(session.access) };
}

async function publicAccountRequest(path: string, body?: object, signal?: AbortSignal) {
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 12_000);
  const composition = composeAbortSignals(signal ? [signal, controller.signal] : [controller.signal]);
  try {
    const response = await fetch(path, {
      method: body ? "POST" : "GET",
      credentials: "same-origin",
      cache: "no-store",
      headers: body ? { "Content-Type": "application/json" } : undefined,
      body: body ? JSON.stringify(body) : undefined,
      signal: composition.signal,
    });
    const value = await response.json().catch(() => null);
    if (signal?.aborted) throw new DOMException("The account request was canceled.", "AbortError");
    if (!response.ok) {
      if (response.status === 401 && path.endsWith("/exchange")) throw new Error("This operator code is invalid, expired or already used.");
      if (response.status === 401 && path.endsWith("/sign-in")) throw new Error("The email or password is incorrect.");
      if (response.status === 401 && path.endsWith("/invitations/accept")) throw new Error("This invitation is invalid, expired or already used. Request a new invitation from your administrator.");
      if (response.status === 401 && path.endsWith("/password/reset")) throw new Error("This recovery code is invalid, expired or already used. Request a new recovery link.");
      if (response.status === 409 && path.endsWith("/invitations/accept")) throw new Error("That public handle is unavailable. Choose another handle.");
      if (response.status === 503 && path.endsWith("/password/forgot")) throw new Error("Email recovery is unavailable. Ask your administrator for a recovery link.");
      if (response.status === 429) throw new Error("Too many account requests. Wait a moment and try again.");
      if (response.status === 400) throw new Error("Check your email, public handle and password. New passwords need 15–128 characters.");
      throw new Error(referencedError("Rill could not complete this account request. Please try again.", response));
    }
    return value as unknown;
  } catch (error) {
    if (signal?.aborted) throw new DOMException("The account request was canceled.", "AbortError");
    if (error instanceof TypeError || controller.signal.aborted) {
      throw new Error("Rill could not connect. Please try again.");
    }
    throw error;
  } finally { composition.dispose(); window.clearTimeout(timeout); }
}
const authRequest = async (path: string, body?: object, signal?: AbortSignal) => parseSession(await publicAccountRequest(path, body, signal));
const message = (error: unknown) => error instanceof Error ? error.message : "Rill could not verify your session. Please try again.";
function announceChange() {
  try { localStorage.setItem(noticeKey, `${Date.now()}:${Math.random()}`); } catch { /* Session cookies still work without storage. */ }
}

export function discoverSession(suspend = false): Promise<void> {
  if (operation) {
    if (!suspend) return operation;
    operationRevision++;
    update({ status: "checking", session: null, error: "", retry: "session" });
    return operation.catch(() => {}).then(() => discoverSession(true));
  }
  const revision = ++operationRevision;
  if (suspend) update({ status: "checking", session: null, error: "", retry: "session" });
  const task = authRequest("/v1/auth/session").then(session => {
    if (revision === operationRevision) update({ status: "ready", session, error: "", retry: "session" });
  }).catch(error => {
    if (revision === operationRevision) update({ status: "error", session: null, error: message(error), retry: "session" });
  }).finally(() => { if (operation === task) operation = null; });
  operation = task;
  return task;
}

function signInRequest(path: string, body: object, signal?: AbortSignal): Promise<void> {
  if (operation) return Promise.reject(new Error("Please wait for the current account request."));
  const revision = ++operationRevision;
  const task = authRequest(path, body, signal).then(session => {
    if (session.mode !== "invited" || !session.authenticated) throw new Error("Rill could not verify your sign-in. Please try again.");
    if (revision === operationRevision) update({ status: "ready", session, error: "", retry: "session" });
    if (revision === operationRevision) announceChange();
  }).finally(() => { if (operation === task) operation = null; });
  operation = task;
  return task;
}

export const exchangeCode = (code: string, signal?: AbortSignal) => signInRequest("/v1/auth/exchange", { code: code.trim() }, signal);
export const signIn = (email: string, password: string, signal?: AbortSignal) => signInRequest("/v1/auth/sign-in", { email: email.trim(), password }, signal);
export const acceptInvitation = (token: string, handle: string, password: string, signal?: AbortSignal) => signInRequest("/v1/auth/invitations/accept", { token: token.trim(), handle: handle.trim(), password }, signal);
export async function requestPasswordRecovery(email: string, signal?: AbortSignal) {
  const value = await publicAccountRequest("/v1/auth/password/forgot", { email: email.trim() }, signal) as { status?: string } | null;
  if (value?.status !== "accepted") throw new Error("Rill could not request password recovery. Please try again.");
}
export async function resetPassword(token: string, password: string, signal?: AbortSignal) {
  if (operation) throw new Error("Please wait for the current account request.");
  const revision = ++operationRevision;
  const task = publicAccountRequest("/v1/auth/password/reset", { token: token.trim(), password }, signal).then(value => {
    if ((value as { status?: string } | null)?.status !== "password_reset") throw new Error("Rill could not reset your password. Please try again.");
    if (revision === operationRevision) {
      update({ status: "ready", session: { mode: "invited", authenticated: false, recovery_available: snapshot.session?.mode === "invited" && snapshot.session.recovery_available }, error: "", retry: "session" });
      announceChange();
    }
  }).finally(() => { if (operation === task) operation = null; });
  operation = task;
  return task;
}

export function signOut(): Promise<void> {
  const revision = ++operationRevision;
  // Revoke browser authority before waiting for the server, which also unmounts
  // the player. A failed logout stays behind the gate until revocation succeeds.
  update({ status: "signing-out", session: null, error: "", retry: "logout" });
  if (operation) return operation.catch(() => {}).then(() => signOut());
  const task = authRequest("/v1/auth/logout", {}).then(session => {
    if (session.mode !== "invited" || session.authenticated) throw new Error("Rill could not complete sign-out. Please try again.");
    if (revision === operationRevision) update({ status: "ready", session, error: "", retry: "session" });
    announceChange();
  }).catch(error => {
    if (revision === operationRevision) update({ status: "error", session: null, error: message(error), retry: "logout" });
  }).finally(() => { if (operation === task) operation = null; });
  operation = task;
  return task;
}

export function watchSession() {
  const focus = () => { if (snapshot.retry !== "logout") void discoverSession(); };
  const visible = () => { if (!document.hidden) focus(); };
  const storage = (event: StorageEvent) => { if (event.key === noticeKey && snapshot.retry !== "logout") void discoverSession(true); };
  const restored = (event: PageTransitionEvent) => { if (event.persisted && snapshot.retry !== "logout") void discoverSession(true); };
  window.addEventListener("focus", focus);
  document.addEventListener("visibilitychange", visible);
  window.addEventListener("storage", storage);
  window.addEventListener("pageshow", restored);
  const refresh = window.setInterval(() => { if (!document.hidden && snapshot.status === "ready" && snapshot.session?.authenticated && snapshot.retry !== "logout") void discoverSession(); }, 60_000);
  return () => {
    window.removeEventListener("focus", focus);
    document.removeEventListener("visibilitychange", visible);
    window.removeEventListener("storage", storage);
    window.removeEventListener("pageshow", restored);
    window.clearInterval(refresh);
  };
}
