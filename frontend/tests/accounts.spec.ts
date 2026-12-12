import { e2eOrigin } from "./fixtures/origin";
import { existingOnboarding } from "./fixtures/onboarding";
import { withoutModernAbortSignals } from "./fixtures/older-browser";
import { fixtureAccess } from "./fixtures/access";
import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import type { Principal } from "../src/lib/session";
import type { AccountAccess } from "../src/lib/access";
import type { ListenerPreferences, ListeningHeartbeat } from "../src/lib/listener-api";
import { FiniteFixture } from "./fixtures/finite-listening";
import { adminNavigation, expectNoAdminEntry, openAccountPage, openAdmin, openSection } from "./fixtures/navigation";

const origin = e2eOrigin;
const cookieName = "finalfm-fixture-session";
const stamp = "2026-10-04T12:00:00Z";
const principals: Record<string, Principal> = {
  a: { account_id: "account-a", listener_id: "listener-a", role: "listener", handle: "QuietRiver" },
  b: { account_id: "account-b", listener_id: "listener-b", role: "listener", handle: "PaperMoon" },
  admin: { account_id: "account-admin", listener_id: "listener-admin", role: "admin", handle: "StationDesk" },
};
const hosts = [
  { id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." },
  { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." },
];
const station = { id: "ai-tech", name: "The AI Signal", description: "Fictional station for account boundary checks.", labels: ["AI"], hosts, settings_version: 1, owner_id: "system", visibility: "public", owned: false, can_edit: false, topic_ids: ["topic-ai"], source_ids: ["curated-source"] };
const topic = { id: "topic-ai", version: 1, name: "AI", description: "Fictional research.", keywords: ["model"], enabled: true };
const source = { id: "curated-source", version: 1, name: "Curated research", kind: "rss", categories: ["AI"], access: "public", enabled: true };
const segments = ["a", "b"].map(id => ({ id: `account-segment-${id}`, story_id: `account-story-${id}`, story_version: 1, channel_id: station.id, title: `Fictional account story ${id}`, hosts, mode: "new", turns: [{ host_id: "mara", text: "Fictional fixture text, never provider speech.", kind: "fact", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: 30, writer: "fixture", review: "source-excerpt-preview" }));
const stories = segments.map(segment => ({ id: segment.story_id, title: segment.title, summary: "A fictional browser fixture.", version: 1, labels: ["AI"], sources: [], latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false, latest_segment_id: segment.id }));
const show = { id: "account-show", channel_id: station.id, hosts, writer: "fixture", created_at: stamp, items: segments.map((segment, position) => ({ position, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: "new", breaking: false, bridge_after: [] })) };

function silence() {
  const size = 30 * 8000 * 2;
  const data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28);
  data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40);
  return data;
}
type RequestLog = { account: string; method: string; path: string; url: string; listenerHeader?: string; adminHeader?: string };
type AudioProbe = Window & { accountAudio: HTMLAudioElement[] };

async function fixture(page: Page, options: {
  initial?: "a" | "b" | "admin";
  access?: AccountAccess;
  discoveryGate?: Promise<void>;
  audioGate?: (path: string) => Promise<void> | undefined;
  preferencesGate?: Promise<void>;
  patchGate?: Promise<void>;
  stalePreference401?: boolean;
  failHeartbeat?: boolean;
} = {}) {
  await page.addInitScript(() => {
    localStorage.setItem("finalfm.listener", "spoofed-local-listener");
    const probe = window as AudioProbe;
    probe.accountAudio = [];
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) { super(src); probe.accountAudio.push(this); }
    };
  });
  if (options.initial) await page.context().addCookies([{ name: cookieName, value: options.initial, url: origin, httpOnly: true, sameSite: "Lax" }]);
  const control = { access: options.access || fixtureAccess(), discoveryError: false, force401: false, audio401: false, insights401: false, logoutFailure: false };
  const requests: RequestLog[] = [], violations: string[] = [], completed: { account: string; segment: string }[] = [], failed: string[] = [], pageErrors: string[] = [];
  const prepared: { account: string; segment: string; path: string }[] = [];
  const heartbeats: { account: string; listener: string; id: string; body: ListeningHeartbeat }[] = [];
  const patches: { account: string; body: Record<string, unknown> }[] = [];
  const preferences: Record<string, ListenerPreferences> = {
    a: { version: 9, favorite_station_ids: [station.id], playback_rate: 1.5, volume: .3, transition_style: "cue" },
    b: { version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" },
    admin: { version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" },
  };
  const usedCodes = new Set<string>(), ready = new Set<string>();
  const finite = new FiniteFixture(stamp);
  let expiresAt = "";
  page.on("pageerror", error => { pageErrors.push(error.message); });
  page.on("requestfailed", request => { if (new URL(request.url()).pathname.startsWith("/v1/")) failed.push(new URL(request.url()).pathname); });
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname, headers = request.headers();
    const token = headers.cookie?.match(new RegExp(`(?:^|; )${cookieName}=([^;]+)`))?.[1] || "";
    const principal = control.force401 ? undefined : principals[token];
    const account = principal ? token : "";
    requests.push({ account, method: request.method(), path, url: url.href, listenerHeader: headers["x-finalfm-listener"], adminHeader: headers["x-finalfm-admin"] });
    const json = (value: unknown, status = 200, extraHeaders: Record<string, string> = {}) => route.fulfill({ status, contentType: "application/json", headers: extraHeaders, body: JSON.stringify(value) });
    const session = () => {
      if (!principal) return { mode: "invited", authenticated: false };
      if (!expiresAt) expiresAt = new Date(Date.now() + 3_600_000).toISOString();
      return { mode: "invited", authenticated: true, principal, expires_at: expiresAt, access: control.access };
    };
    if (headers["x-finalfm-listener"] || headers["x-finalfm-admin"] || url.searchParams.has("listener")) violations.push(`${request.method()} ${path}`);
    if (path === "/v1/auth/session") {
      await options.discoveryGate;
      return control.discoveryError ? json({ error: "offline" }, 503) : json(session());
    }
    if (path === "/v1/auth/exchange") {
      const code = request.postDataJSON().code as string;
      const next = code.replace(/^invite-/, "");
      if (!code.startsWith("invite-") || !principals[next] || usedCodes.has(code)) return json({ error: "invalid_login_code" }, 401);
      usedCodes.add(code); control.force401 = false;
      expiresAt = new Date(Date.now() + 3_600_000).toISOString();
      // Cookie transport is emulated on localhost. Secure-cookie deployment is
      // separately verified by backend/HTTPS checks, not these UI fixtures.
      return json({ mode: "invited", authenticated: true, principal: principals[next], expires_at: expiresAt, access: control.access }, 200, { "Set-Cookie": `${cookieName}=${next}; Path=/; HttpOnly; SameSite=Lax` });
    }
    if (path === "/v1/auth/logout") {
      if (control.logoutFailure) return json({ error: "unavailable" }, 503);
      return json({ mode: "invited", authenticated: false }, 200, { "Set-Cookie": `${cookieName}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    }
    if (!principal) return json({ error: "authentication_required" }, 401);
    if (headers["x-finalfm-listener"] || headers["x-finalfm-admin"] || url.searchParams.has("listener")) return json({ error: "prototype_actor_forbidden" }, 400);
    if (path.startsWith("/v1/admin/")) return json({ error: "fixture_admin_unavailable", message: "Fixture administration unavailable." }, principal.role === "admin" ? 503 : 403);
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json([station]);
    if (path === `/v1/channels/${station.id}`) return json(station);
    if (path.endsWith("/options")) return json({ topics: [topic], sources: [source], connections: [], can_catalog_edit: false });
    if (path === "/v1/topics") return json([topic]);
    if (path === "/v1/sources") return json([source]);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" }, memory: "local" });
    if (path === "/v1/stories") return json(stories);
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path.endsWith("/show") || path === `/v1/shows/${show.id}`) return json(show);
    const listener = path.match(/^\/v1\/listeners\/([^/]+)\//)?.[1];
    if (listener && listener !== principal.listener_id) { violations.push(`wrong listener ${listener} for ${account}`); return json({ error: "listener_forbidden" }, 403); }
    const stationRoute = path.match(/^\/v1\/listeners\/[^/]+\/stations\/([^/]+)\/(.+)$/);
    if (stationRoute?.[1] === station.id) {
      const endpoint = stationRoute[2];
      if (endpoint === "selection") return json(finite.selection(listener!, station.id, segments.map(segment => finite.candidate(station.id, segment, { audio: !control.audio401 && ready.has(`/v1/segments/${segment.id}/audio`) })), request.postDataJSON()));
      if (endpoint === "prepare") {
        const body = request.postDataJSON(), segment = segments.find(segment => finite.coverage(station.id, segment).coverage_id === body.expected_coverage_id);
        expect(segment, "Preparation must pin a canonical station coverage key").toBeTruthy();
        const selection = finite.selection(listener!, station.id, segments.map(segment => finite.candidate(station.id, segment, { audio: !control.audio401 && ready.has(`/v1/segments/${segment.id}/audio`) })), body.selection);
        expect(body.expected_coverage_id, "Preparation must request the selected coverage").toBe(selection.selected?.coverage_id);
        prepared.push({ account, segment: segment!.id, path });
        if (control.audio401) { control.force401 = true; return json({ error: "authentication_required" }, 401); }
        const audioPath = `/v1/segments/${segment!.id}/audio`;
        if (!ready.has(audioPath)) { await options.audioGate?.(audioPath); ready.add(audioPath); }
        return json(finite.prepared(station.id, segment!, show));
      }
      const segment = segments.find(segment => endpoint === `segments/${segment.id}/coverage`);
      if (segment) return json(finite.coverage(station.id, segment));
    }
    if (path.endsWith("/preferences")) {
      if (request.method() === "PATCH") {
        const body = request.postDataJSON(); patches.push({ account, body });
        if (account === "a") await options.patchGate;
        Object.assign(preferences[account], body, { version: preferences[account].version + 1 });
      } else if (account === "a") {
        await options.preferencesGate;
        if (options.stalePreference401) return json({ error: "authentication_required" }, 401);
      }
      return json(preferences[account]);
    }
    if (path.endsWith("/insights")) {
      if (control.insights401) { control.force401 = true; return json({ error: "authentication_required" }, 401); }
      return json({ listener_id: principal.listener_id, tracking_started_at: stamp, from: stamp, to: stamp, days: 30, total: { listened_ms: 0, sessions: 0, finished_stories: 0, completed_recordings: 0, active_days: 0 }, stations: [], daily: [], recent: [], history_without_listening_time: 0 });
    }
    if (path.includes("/sessions/")) {
      const body: ListeningHeartbeat = request.postDataJSON();
      heartbeats.push({ account, listener: listener!, id: path.split("/").at(-1)!, body });
      return options.failHeartbeat && account === "a" ? json({ error: "unavailable" }, 503) : json({ ...body, session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp });
    }
    if (path.endsWith("/completed")) {
      const body = request.postDataJSON(), segment = segments.find(segment => segment.id === body.segment_id);
      expect(segment).toBeTruthy();
      const result = finite.complete(listener!, body, finite.coverage(station.id, segment!));
      if (result.first) completed.push({ account, segment: segment!.id });
      return json(result.receipt);
    }
    if (path.endsWith("/audio")) {
      if (request.method() === "HEAD") return route.fulfill({ status: ready.has(path) ? 200 : 409, headers: ready.has(path) ? { "Content-Location": `${path}?key=fixture&listener=obsolete-local-id` } : {} });
      if (request.method() === "POST") {
        if (control.audio401) { control.force401 = true; return json({ error: "authentication_required" }, 401); }
        await options.audioGate?.(path); ready.add(path);
        return json({ url: `${path}?key=fixture&listener=obsolete-local-id`, audio: { duration_seconds: 30 } });
      }
      const data = silence(), range = headers.range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) { const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1); return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) }); }
      return route.fulfill({ contentType: "audio/wav", headers: { "Accept-Ranges": "bytes" }, body: data });
    }
    const segment = segments.find(segment => path === `/v1/segments/${segment.id}`);
    if (segment) return json(segment);
    const story = stories.find(story => path === `/v1/stories/${story.id}`);
    if (story) return json({ story, versions: [story], segments: segments.filter(segment => segment.story_id === story.id) });
    return json({ error: "unhandled_fixture", path }, 404);
  });
  return { control, requests, violations, completed, prepared, heartbeats, patches, preferences, failed, pageErrors };
}
const signedIn = (page: Page) => expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
async function login(page: Page, account: "a" | "b" | "admin") {
  const useCode = page.getByRole("button", {name:"Use an operator code", exact:true}), code = page.getByLabel("Operator code", { exact: true });
  // isVisible() does not wait: right after sign-out the gate may not have rendered yet.
  await expect(useCode.or(code)).toBeVisible();
  if (await useCode.isVisible()) await useCode.click();
  await code.fill(`invite-${account}`);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  // Signing in again returns to the page that asked for it; these checks continue from Listen.
  await expect(page.getByRole("button", { name: /^Account: / })).toBeVisible();
  if (new URL(page.url()).pathname !== "/") await openSection(page, "Listen");
  await signedIn(page);
}
async function logout(page: Page, account: "a" | "b" | "admin") {
  await page.getByRole("button", { name: `Account: ${principals[account].handle}`, exact: true }).click();
  await page.getByRole("menuitem", { name: "Sign out", exact: true }).click();
}
const noPlayingAudio = (page: Page) => expect.poll(() => page.evaluate(() => (window as AudioProbe).accountAudio.every(audio => audio.paused && !audio.getAttribute("src")))).toBeTruthy();
function assertInvitedRequests(state: Awaited<ReturnType<typeof fixture>>) {
  expect(state.violations).toEqual([]);
  expect(state.pageErrors).toEqual([]);
  expect(state.requests.every(request => new URL(request.url).origin === origin)).toBeTruthy();
  expect(state.requests.filter(request => request.method === "POST" && request.path.endsWith("/produce"))).toEqual([]);
}

test("session discovery gates listener effects and connection failure never enables local mode", async ({ page }) => {
  await page.clock.install();
  let release!: () => void;
  const discoveryGate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { discoveryGate });
  state.control.discoveryError = true;
  await page.goto("/sign-in");
  await expect(page.getByText("Checking your session", { exact: true })).toBeVisible();
  expect(state.requests.map(request => request.path)).toEqual(["/v1/auth/session"]);
  release();
  await expect(page.getByRole("button", { name: "Retry connection" })).toBeVisible();
  expect(state.requests).toHaveLength(1);
  expect(state.requests.every(request => request.path === "/v1/auth/session")).toBeTruthy();
  state.control.discoveryError = false;
  await page.getByRole("button", { name: "Retry connection" }).click();
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  expect(state.requests.every(request => request.path === "/v1/auth/session")).toBeTruthy();
  assertInvitedRequests(state);
});

test("operator exchange rejects invalid or reused codes and selects cookie account identity", async ({ page }) => {
  const state = await fixture(page);
  await page.goto("/sign-in");
  await page.getByRole("button", {name:"Use an operator code",exact:true}).click();
  await page.getByLabel("Operator code", { exact: true }).fill("invalid-code");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveText("This operator code is invalid, expired or already used.");
  expect(state.requests.some(request => request.path === "/v1/channels")).toBe(false);
  await login(page, "a");
  await expectNoAdminEntry(page);
  await expect.poll(() => state.requests.some(request => request.path === "/v1/listeners/listener-a/preferences")).toBeTruthy();
  expect(await page.evaluate(() => localStorage.getItem("finalfm.listener"))).toBe("spoofed-local-listener");
  await openSection(page, "Stations");
  await page.getByRole("link", { name: `Open ${station.name}`, exact: true }).click();
  await expect(page.locator(".station-detail-heading h1")).toHaveText(station.name);
  await expect(page.locator(".station-source-template")).toHaveCount(0);
  await expect(page.locator(".station-source-list a")).toHaveCount(0);
  await logout(page, "a");
  await page.getByRole("button", {name:"Use an operator code",exact:true}).click();
  await page.getByLabel("Operator code", { exact: true }).fill("invite-a");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveText("This operator code is invalid, expired or already used.");
  assertInvitedRequests(state);
});

test("only an invited administrator sees the Admin toggle, without prototype admin headers", async ({ page }) => {
  await page.clock.install();
  const state = await fixture(page, { initial: "admin" });
  await page.goto("/");
  await signedIn(page);
  let pipelineFailures = 0;
  page.on("response", response => { if (new URL(response.url()).pathname === "/v1/admin/pipeline" && response.status() === 503) pipelineFailures++; });
  await openAdmin(page, "Pipeline");
  await expect(adminNavigation(page)).toBeVisible();
  await expect.poll(() => pipelineFailures).toBe(1);
  await expect(page.getByRole("alert")).toContainText("Fixture administration unavailable.");
  expect(state.requests.some(request => request.path === "/v1/admin/pipeline" && request.account === "admin")).toBeTruthy();
  assertInvitedRequests(state);
});

test("logout and account switching cancel playback, one-ahead preparation and old heartbeat retries", async ({ page }) => {
  await withoutModernAbortSignals(page);
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { initial: "a", failHeartbeat: true, audioGate: path => path.includes("segment-b") ? pending : undefined });
  await page.goto("/");
  await signedIn(page);
  await expect(page.getByRole("button", { name: "Playback speed 1.5x", exact: true }).first()).toBeVisible();
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect.poll(() => state.prepared.some(request => request.account === "a" && request.segment === segments[1].id)).toBeTruthy();
  expect(state.prepared.map(request => request.segment)).toEqual(segments.map(segment => segment.id));
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  const media = state.requests.filter(request => request.path.endsWith("/audio") && request.method === "GET");
  expect(media.length).toBeGreaterThan(0);
  expect(media.every(request => !new URL(request.url).searchParams.has("listener") && new URL(request.url).searchParams.get("key") === "fixture")).toBeTruthy();
  await logout(page, "a");
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await noPlayingAudio(page);
  const stoppedHeartbeats = state.heartbeats.length;
  await login(page, "b");
  await expect(page.getByRole("button", { name: "Playback speed 1x", exact: true }).first()).toBeVisible();
  release();
  await expect.poll(() => state.failed.includes(`/v1/listeners/listener-a/stations/${station.id}/prepare`)).toBeTruthy();
  await page.waitForTimeout(2300); // Cross the first old-account retry deadline.
  expect(state.heartbeats.length).toBe(stoppedHeartbeats);
  expect(stoppedHeartbeats).toBeGreaterThan(0);
  expect(state.heartbeats[0].listener).toBe("listener-a");
  expect(state.completed).toEqual([]);
  expect(state.prepared.every(request => request.account === "a")).toBeTruthy();
  expect(state.requests.some(request => request.account === "b" && request.path.endsWith("/audio") && request.method === "GET")).toBe(false);
  await noPlayingAudio(page);
  await openAccountPage(page, "Preferences");
  await expect(page.getByRole("combobox", { name: "Preferred listening speed" })).toHaveValue("1");
  await openAccountPage(page, "Your listening");
  await expect(page.getByText("No favorites yet.", { exact: true })).toBeVisible();
  assertInvitedRequests(state);
});

test("pending preference mutations cannot affect a newer account", async ({ page }) => {
  let releasePatch!: () => void;
  const patchGate = new Promise<void>(resolve => { releasePatch = resolve; });
  const state = await fixture(page, { initial: "a", patchGate });
  await page.goto("/");
  await signedIn(page);
  await page.getByRole("button", { name: "Playback speed 1.5x", exact: true }).first().click();
  await expect.poll(() => state.patches.length).toBe(1);
  await page.getByRole("button", { name: /^Playback speed / }).first().click();
  await logout(page, "a");
  await login(page, "b");
  releasePatch();
  await expect.poll(() => state.failed.some(path => path.endsWith("/preferences"))).toBeTruthy();
  await openAccountPage(page, "Preferences");
  await expect(page.getByRole("combobox", { name: "Preferred listening speed" })).toHaveValue("1");
  expect(state.patches).toHaveLength(1);
  expect(state.patches[0].account).toBe("a");
  expect(state.preferences.b.playback_rate).toBe(1);
  assertInvitedRequests(state);
});

test("logout during active recording preparation cannot autoplay its late result for another account", async ({ page }) => {
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { initial: "a", audioGate: () => pending });
  await page.goto("/");
  await signedIn(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.prepared.some(request => request.account === "a" && request.segment === segments[0].id)).toBeTruthy();
  await logout(page, "a");
  await login(page, "b");
  release();
  await expect.poll(() => state.failed.includes(`/v1/listeners/listener-a/stations/${station.id}/prepare`)).toBeTruthy();
  await noPlayingAudio(page);
  expect(state.heartbeats).toEqual([]);
  expect(state.completed).toEqual([]);
  expect(state.requests.some(request => request.path.endsWith("/audio") && request.method === "GET")).toBe(false);
  assertInvitedRequests(state);
});

test("a late 401 from an older account cannot sign out the current account", async ({ page }) => {
  let release!: () => void;
  const preferencesGate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { initial: "a", preferencesGate, stalePreference401: true });
  await page.goto("/");
  await signedIn(page);
  await expect.poll(() => state.requests.some(request => request.path === "/v1/listeners/listener-a/preferences")).toBeTruthy();
  await logout(page, "a");
  await login(page, "b");
  release();
  await expect.poll(() => state.failed.includes("/v1/listeners/listener-a/preferences")).toBeTruthy();
  await openAccountPage(page, "Preferences");
  await expect(page.getByRole("combobox", { name: "Preferred listening speed" })).toHaveValue("1");
  await expect(page.getByRole("button", { name: "Account: PaperMoon", exact: true })).toBeVisible();
  await expect(page.getByLabel("Email", { exact: true })).toHaveCount(0);
  assertInvitedRequests(state);
});

test("a 401 during playback or preparation removes the player without a completion", async ({ page }) => {
  const state = await fixture(page, { initial: "a" });
  await page.goto("/");
  await signedIn(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  state.control.insights401 = true;
  await openAccountPage(page, "Your listening");
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await expect(page.getByRole("alert")).toContainText("Your session has ended.");
  await noPlayingAudio(page);
  expect(state.completed).toEqual([]);
  // Signing in returns to Your listening, so its expired-session response must end with the old session.
  state.control.insights401 = false;
  await login(page, "b");
  state.control.audio401 = true;
  // The selection exposes a missing recording so the explicit authenticated
  // station preparation receives the 401, including when the cache is shared.
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await noPlayingAudio(page);
  expect(state.completed).toEqual([]);
  expect(state.prepared.some(request => request.account === "b")).toBeTruthy();
  assertInvitedRequests(state);
});

test("session expiry and return-to-tab discovery keep the invited gate closed", async ({ page }) => {
  await page.clock.install();
  const state = await fixture(page, { initial: "a" });
  const sessionResponse = page.waitForResponse(response => new URL(response.url()).pathname === "/v1/auth/session");
  await page.goto("/");
  const { expires_at: expiresAt } = await (await sessionResponse).json();
  await signedIn(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.clock.pauseAt(new Date(expiresAt));
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await noPlayingAudio(page);
  expect(state.completed).toEqual([]);
  await page.clock.setSystemTime(Date.now());
  await page.clock.resume();
  await login(page, "b");
  state.control.discoveryError = true;
  let discoveryFailures = 0;
  page.on("response", response => { if (new URL(response.url()).pathname === "/v1/auth/session" && response.status() === 503) discoveryFailures++; });
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect.poll(() => discoveryFailures).toBe(1);
  await expect(page.getByRole("button", { name: "Retry connection" })).toBeVisible();
  await expect(adminNavigation(page)).toHaveCount(0);
  await noPlayingAudio(page);
  state.control.discoveryError = false;
  state.control.force401 = true;
  await page.getByRole("button", { name: "Retry connection" }).click();
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  assertInvitedRequests(state);
});

test("failed logout stops playback and requires revocation retry before another sign-in", async ({ page }) => {
  const state = await fixture(page, { initial: "a" });
  await page.goto("/");
  await signedIn(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  state.control.logoutFailure = true;
  await logout(page, "a");
  await expect(page.getByRole("button", { name: "Retry sign out" })).toBeVisible();
  await expect(page.getByLabel("Email", { exact: true })).toHaveCount(0);
  await noPlayingAudio(page);
  state.control.logoutFailure = false;
  await page.getByRole("button", { name: "Retry sign out" }).click();
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  expect(state.completed).toEqual([]);
  assertInvitedRequests(state);
});

for (const view of [{ label: "desktop-light", width: 1440, height: 900, theme: "Light" }, { label: "mobile-dark", width: 390, height: 844, theme: "Dark" }]) {
  test(`invited sign-in and account controls fit the ${view.label} viewport`, async ({ page }) => {
    await page.setViewportSize({ width: view.width, height: view.height });
    const state = await fixture(page);
    await page.goto("/sign-in");
    await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Color theme", exact: true }).click();
    await page.getByRole("menuitemradio", { name: view.theme, exact: true }).click();
    await expect(page.getByRole("menu", { name: "Color theme" })).toHaveCount(0);
    const captures = process.env.FINALFM_AUTH_CAPTURE_DIR;
    if (captures) await page.screenshot({ path: join(captures, `invited-sign-in-${view.label}.png`), animations: "disabled" });
    await login(page, "a");
    await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click();
    await expect(page.getByRole("menuitem", { name: "Sign out", exact: true })).toBeVisible();
    if (captures) await page.screenshot({ path: join(captures, `invited-account-${view.label}.png`), animations: "disabled" });
    const dimensions = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight }));
    expect(dimensions.width).toBe(dimensions.viewportWidth);
    expect(dimensions.height).toBe(dimensions.viewportHeight);
    assertInvitedRequests(state);
  });
}


test("grant expiry refreshes authority while preserving active playback", async ({ page }) => {
  await page.clock.install();
  const deadline = new Date(Date.now() + 30_000).toISOString();
  const grant = { id: "timed-fixture-grant", tier: "studio" as const, starts_at: new Date().toISOString(), expires_at: deadline };
  const state = await fixture(page, { initial: "a", access: { ...fixtureAccess(), base_tier: "free", grant, grant_active: true } });
  await page.goto("/"); await signedIn(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  // Now playing precedes the permitted successor request. Observe both exact
  // preparations before checking that expiry admits no additional work.
  await expect.poll(() => state.prepared.map(request => request.segment)).toEqual(segments.map(segment => segment.id));
  const preparations = state.prepared.length;
  state.control.access = { ...fixtureAccess("free"), grant, grant_active: false };
  await page.clock.fastForward(31_000);
  await expect(page.getByRole("note", { name: "Complimentary plan" })).toHaveCount(0);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.prepared).toHaveLength(preparations);
  await openSection(page, "Stations");
  await expect(page.getByRole("button", { name: "Create station", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click();
  await expect(page.locator(".account-access-summary")).toContainText("Free plan");
  expect(state.completed).toEqual([]); assertInvitedRequests(state);
});
