import { e2eOrigin } from "./fixtures/origin";
import { existingOnboarding } from "./fixtures/onboarding";
import { fixtureAccess } from "./fixtures/access";
import { expect, test, type BrowserContext, type Page, type Route } from "@playwright/test";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import type { CompletionAssertion, SelectionRequest, StationCandidate } from "../src/lib/finite-api";
import { PLAYER_STYLE_IDS, type PlayerStyle, type Segment } from "../src/lib/models";
import { FiniteFixture } from "./fixtures/finite-listening";
import { openAccountPage, openSection, openStation } from "./fixtures/navigation";
import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";
import { finishStageBoundary, finishStageStory, installStageClock, stagePosition } from "./fixtures/listen-stage";
import { coverSeed, storyCover } from "../src/lib/story-cover";
import type { ListenerReportInput } from "../src/lib/listener-reports-api";
import { expectErrorMessage } from "./helpers/error-message";
import { storyHue } from "../src/lib/story-hues";
import { enablePlayerStyles } from "./fixtures/player-styles";

const origin = e2eOrigin, cookie = "finite-fixture-account", stamp = "2026-10-04T12:00:00Z";
// Arrivals since the run began are counted on the Stories navigation link.
const newStories = (page: Page) => page.getByRole("navigation", { name: "Main navigation", exact: true }).getByRole("link", { name: "Stories 1 new story", exact: true });
const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
const segment = (id: string, station = "ai-tech"): Segment => ({ id, channel_id: station, story_id: `story-${id}`, story_version: 1, title: `Fictional story ${id.toUpperCase()}`, hosts, mode: "new", turns: [{ host_id: "mara", text: "An attributed fictional browser fixture.", kind: "fact", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: 60, writer: "preview", review: "source-excerpt-preview" });
const station = (id: string) => ({ id, name: id === "ai-tech" ? "The AI Signal" : "Second Station", description: "A fictional station for finite listening checks.", hosts, labels: ["AI"], settings_version: 1, source_mode: "catalog", publication_mode: "automatic", visibility: "public", category: "public", owned: false, can_edit: false, topic_ids: [], source_ids: [], curation: { stories_per_show: 5, max_age_hours: 168, max_segment_seconds: 180, diversity: "balanced" } });
function silence(seconds=60) {
  const size = seconds * 8000 * 2, data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16); data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28); data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40); return data;
}
type Probe = RecordingSourcesProbe & { finiteAudio: HTMLAudioElement[]; finiteStory: HTMLAudioElement | null; blockStoryPlay: boolean; finiteTimeouts: Map<number, number>; finiteUnavailable: boolean };
type MediaProbe = Window & { mediaActions: Map<MediaSessionAction, MediaSessionActionHandler> };
type CompletionLog = { account: string; value: CompletionAssertion };
async function fixture(context: BrowserContext, config: { ids?: string[]; missing?: string[]; cached?: string[]; batchSize?: number; theme?: "light" | "dark"; playerStyle?: PlayerStyle } = {}) {
  const finite = new FiniteFixture(stamp), segments = ["a", "b", "c", "d", "e"].map(id => segment(id)), channels = [station("ai-tech"), station("second")];
  if (config.batchSize) channels[0].curation.stories_per_show = config.batchSize;
  if (config.playerStyle) Object.assign(channels[0], { player_style: config.playerStyle });
  const pools = new Map([ ["ai-tech", config.ids || ["a", "b"]], ["second", ["a"]] ]);
  const scripts = new Set(segments.map(value => value.id).filter(id => !config.missing?.includes(id))), ready = new Set(config.cached || []), preparationNeeded = new Set<string>();
  const state = { offline: false, lostReceipt: false, receiptMismatch: false, completionReject: false, blocked: false, reportingUnavailable: false, incompleteBaseline: false, failPrepareOnce: false, busyPrepares: 0, busyRecordings: 0, busyPublishedRecordings: 0, rateLimitedVoicing: 0, rateLimitedWriting: 0, readDelayMillis: 0, prepareGate: undefined as Promise<void> | undefined, prepareGateID: "", prepareGates: new Map<string, Promise<void>>(), preparations: new Map<string, NonNullable<StationCandidate["preparation"]>>(), postPublicationAudioFailure: false, completionGate: undefined as Promise<void> | undefined, permittedCompletion: "" };
  const prepares: string[] = [], renders: string[] = [], completed: CompletionLog[] = [], accepted: CompletionLog[] = [], selections: { station: string; value: SelectionRequest }[] = [], requests: { path: string; method: string; account: string }[] = [], heartbeats:{station_id:string;segments:{segment_id:string;listened_ms:number}[]}[]=[],errors: string[] = [];
  const reports: ListenerReportInput[] = [];
  const preferences={version:1,favorite_station_ids:[],playback_rate:1,volume:.8,transition_style:"cue"};
  const expiresAt = new Date(Date.now() + 24 * 3_600_000).toISOString();
  const exact = (stationID: string, id: string) => ({ ...segments.find(value => value.id === id)!, channel_id: stationID });
  const pool = (stationID: string, request: SelectionRequest): StationCandidate[] => {
    const values = (pools.get(stationID) || []).map(id => ({ ...finite.candidate(stationID, exact(stationID, id), { script: scripts.has(id), audio: ready.has(id) }), preparation: state.preparations.get(id), preparation_needed: preparationNeeded.has(id) }));
    const arrivals = new Set(request.baseline_complete ? values.filter(value => !(request.known_coverage_ids || []).includes(value.coverage_id)).map(value => value.coverage_id) : []);
    return [...values.filter(value => arrivals.has(value.coverage_id)), ...values.filter(value => !arrivals.has(value.coverage_id))];
  };
  await installRecordingSources(context);
  await context.addCookies([{ name: cookie, value: "a", url: origin, httpOnly: true, sameSite: "Lax" }]);
  await context.addInitScript(theme => {
    localStorage.setItem("finalfm.theme", theme);
    if (!localStorage.getItem("finalfm.station")) localStorage.setItem("finalfm.station", "ai-tech");
    const target = window as Probe; target.finiteAudio = []; target.finiteStory = null; target.blockStoryPlay = false; target.finiteUnavailable = false;
    document.addEventListener("DOMContentLoaded", () => {
      new MutationObserver(() => {
        if ([...document.querySelectorAll(".station-wait h2, .current-story-label")].some(element => element.textContent?.includes("Recording unavailable"))) target.finiteUnavailable = true;
      }).observe(document.body, { childList: true, subtree: true, characterData: true });
    }, { once: true });
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) { super(src); target.finiteAudio.push(this); this.addEventListener("playing", () => { if (target.recordingSource(this.src).includes("/v1/segments/")) target.finiteStory = this; }); }
      override play() { if (target.blockStoryPlay && target.recordingSource(this.src).includes("/v1/segments/")) return Promise.reject(new DOMException("Fixture requires another user gesture", "NotAllowedError")); return super.play(); }
    };
  }, config.theme || "light");
  context.on("page", page => page.on("pageerror", error => errors.push(error.message)));
  await context.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    const account = request.headers().cookie?.match(new RegExp(`(?:^|; )${cookie}=([^;]+)`))?.[1] || "";
    const body = request.postData() ? request.postDataJSON() : undefined;
    requests.push({ path, account, method: request.method() });
    // The runner's response clock continues while the browser's media clock is paused.
    if (state.readDelayMillis && (path === "/v1/capabilities" || path.endsWith("/selection"))) await delay(state.readDelayMillis);
    expect(request.headers()["x-finalfm-listener"]).toBeUndefined(); expect(request.headers()["x-finalfm-admin"]).toBeUndefined(); expect(url.searchParams.has("listener")).toBe(false);
    const json = (value: unknown, status = 200, headers?: Record<string, string>) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(value) });
    const session = (who = account) => who ? { mode: "invited", authenticated: true, principal: { account_id: `account-${who}`, listener_id: `listener-${who}`, role: "listener", handle: who === "a" ? "QuietRiver" : "PaperMoon" }, expires_at: expiresAt, access: fixtureAccess() } : { mode: "invited", authenticated: false };
    if (path === "/v1/auth/session") return json(session());
    if (path === "/v1/auth/logout") return json(session(""), 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    if (path === "/v1/auth/exchange") return json(session("b"), 200, { "Set-Cookie": `${cookie}=b; Path=/; HttpOnly; SameSite=Lax` });
    if (!account) return json({ error: "authentication_required" }, 401);
    if (path === "/v1/reports" && request.method() === "POST") {
      expect(body).toMatchObject({ kind: "problem", category: "content", request_id: expect.any(String), description: expect.any(String) });
      expect(body.description.trim()).not.toBe("");
      const coverage = finite.coverage(body.station_id, exact(body.station_id, body.segment_id));
      expect(body.publication_id).toBe(coverage.publication_id);
      reports.push(body);
      return json({ id: "fixture-report", received_at: stamp }, 201);
    }
    const listener = path.match(/^\/v1\/listeners\/([^/]+)\//)?.[1]; if (listener) expect(listener).toBe(`listener-${account}`);
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json(channels);
    if (path === "/v1/topics" || path === "/v1/sources") return json([]);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" } });
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, last_success: stamp, feed_errors: [] });
    if (path === "/v1/stories") { const stationID = url.searchParams.get("channel_id") || "ai-tech"; return json((pools.get(stationID) || []).map(id => { const value = exact(stationID, id); return { id: value.story_id, title: value.title, summary: "Fictional fixture reporting.", version: 1, labels: ["AI"], sources: [], latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false, ...(scripts.has(id) ? { latest_segment_id: id } : {}) }; })); }
    const storyID=path.match(/^\/v1\/stories\/story-([^/]+)$/)?.[1]; if(storyID){const value=exact("ai-tech",storyID),story={id:value.story_id,title:value.title,summary:"Fictional fixture reporting.",version:1,labels:["AI"],sources:[],latest_published_at:stamp,updated_at:stamp,importance:.5,breaking:false,latest_segment_id:value.id};return json({story,versions:[story],segments:[value]});}
    if (path.endsWith("/preferences")){if(request.method()==="PATCH")Object.assign(preferences,body,{version:preferences.version+1});return json(preferences);}
    if (path.endsWith("/insights")) return json({ listener_id: listener, tracking_started_at: stamp, from: stamp, to: stamp, days: 30, total: { listened_ms: 0, sessions: 0, finished_stories: 0, completed_recordings: 0, active_days: 0 }, stations: [], daily: [], recent: [], history_without_listening_time: 0 });
    if (path.includes("/sessions/")){heartbeats.push(body);return json({ ...body, session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp });}
    const scoped = path.match(/^\/v1\/listeners\/[^/]+\/stations\/([^/]+)\/(.+)$/);
    if (scoped) {
      const stationID = scoped[1], endpoint = scoped[2];
      if (endpoint === "selection") {
        selections.push({ station: stationID, value: body });
        const value = finite.selection(listener!, stationID, pool(stationID, body), body);
        if (config.batchSize) value.upcoming = value.upcoming.slice(0, Math.max(config.batchSize, value.preparation_depth) - 1);
        if (state.reportingUnavailable && !value.selected) value.state = "reporting_unavailable";
        if (state.incompleteBaseline) { value.incoming_count = null; value.incoming = []; value.baseline_complete = false; value.count_unavailable_reason = "fixture incomplete baseline"; }
        if (state.blocked && value.selected) {
          if (!value.selected.audio_ready) value.state = "production_blocked";
          value.production_block = { code: "allowance_exhausted", message: "The station's recording allowance is used for now." };
        }
        return json(value);
      }
      if (endpoint === "prepare") {
        const selection = finite.selection(listener!, stationID, pool(stationID, body.selection || {}), body.selection || {});
        const candidates = body.ahead ? [...selection.production_targets!, ...[selection.selected, ...selection.upcoming].filter(value => value?.audio_ready)] : [selection.selected];
        const selected = candidates.find(value => value?.coverage_id === body.expected_coverage_id);
        expect(selected?.coverage_id).toBe(body.expected_coverage_id);
        const id = selected!.story_id.replace("story-", ""); prepares.push(id);
        if (state.busyPrepares > 0) { state.busyPrepares--; return json({ error: "generation_busy", message: "Production has reached its concurrency limit. Try again after an active job finishes." }, 503); }
        if (state.rateLimitedWriting > 0) { state.rateLimitedWriting--; return json({ error: "provider_busy", message: "The generation service is temporarily busy. Try again shortly." }, 503, { "Retry-After": "3600" }); }
        if (state.failPrepareOnce) { state.failPrepareOnce = false; return json({ error: "selection_changed", message: "The selection changed before preparation. Try again." }, 409); }
        if (state.blocked) return json({ error: "allowance_exhausted", message: "The station's recording allowance is used for now." }, 429);
        await state.prepareGates.get(id);
        if (state.prepareGateID === id) await state.prepareGate;
        scripts.add(id);
        const value = exact(stationID, id), show = { id: `fixture-${stationID}-${id}`, channel_id: stationID, hosts, writer: "preview", created_at: stamp, items: [{ position: 0, segment_id: id, story_id: value.story_id, title: value.title, mode: value.mode, breaking: false, bridge_after: [] }] };
        if (state.rateLimitedVoicing > 0 && id === "b") {
          state.rateLimitedVoicing--;
          return json({ ...finite.prepared(stationID, value, show, false), preparation_error: { code: "recording_delayed", message: "Your next story is taking a little longer. It will play when its recording is ready.", retry_after_seconds: 9 } });
        }
        if (state.busyPublishedRecordings > 0) { state.busyPublishedRecordings--; return json({ ...finite.prepared(stationID, value, show, false), preparation_error: { code: "generation_busy", message: "Production has reached its concurrency limit. Try again after an active job finishes." } }); }
        if (!state.postPublicationAudioFailure) { if (!ready.has(id)) renders.push(id); ready.add(id); }
        return json({ ...finite.prepared(stationID, value, show, !state.postPublicationAudioFailure), ...(state.postPublicationAudioFailure ? { preparation_error: { code: "speech_unavailable", message: "The exact saved transcript is waiting for a recording." } } : {}) });
      }
      const segmentID = endpoint.match(/^segments\/([^/]+)\/coverage$/)?.[1]; if (segmentID) return json(finite.coverage(stationID, exact(stationID, segmentID)));
    }
    if (path.endsWith("/completed")) {
      const value = body as CompletionAssertion; completed.push({ account, value });
      await state.completionGate;
      if (state.offline || state.permittedCompletion && state.permittedCompletion !== value.completion_id) return route.abort("failed");
      if (state.completionReject) return json({ error: "completion_mismatch", message: "This exact association needs reconciliation." }, 409);
      const result = finite.complete(listener!, value, finite.coverage(value.station_id, exact(value.station_id, value.segment_id)));
      if (result.first) accepted.push({ account, value });
      if (state.lostReceipt) { state.lostReceipt = false; return route.abort("failed"); }
      if (state.receiptMismatch) return json({ ...result.receipt, completion: { ...result.receipt.completion, segment_id: "another-segment" } });
      return json(result.receipt);
    }
    const channel = path.match(/^\/v1\/channels\/([^/]+)(?:\/(.*))?$/);
    if (channel) { const value = channels.find(value => value.id === channel[1]); if (!value) return json({ error: "not_found" }, 404); if (!channel[2]) return json(value); if (channel[2] === "show") return json({ error: "not_found" }, 404); if (channel[2] === "options") return json({ topics: [], sources: [], connections: [] }); if (channel[2] === "publications") return json([]);if(channel[2]==="feedback")return json({id:"fixture-report",station_id:value.id,segment_id:body.segment_id,received_at:stamp},201);if(channel[2]?.startsWith("transitions/")){if(request.method()==="HEAD")return route.fulfill({status:200,headers:{"Content-Location":`${path}?key=fixture-segue`}});return route.fulfill({contentType:"audio/wav",body:silence(1)});} }
    const audio = path.match(/^\/v1\/segments\/([^/]+)\/audio$/);
    if (audio) { const id = audio[1]; if (request.method() === "HEAD") return route.fulfill({ status: ready.has(id) ? 200 : 409 }); if (request.method() === "POST") { if (state.busyRecordings > 0) { state.busyRecordings--; return json({ error: "generation_busy", message: "Production has reached its concurrency limit. Try again after an active job finishes." }, 503); } renders.push(id); ready.add(id); return json({ url: path }); } const data = silence(), range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/); if (range) { const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1); return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) }); } return route.fulfill({ contentType: "audio/wav", body: data }); }
    const segmentID = path.match(/^\/v1\/segments\/([^/]+)$/)?.[1]; if (segmentID) return json(segments.find(value => value.id === segmentID));
    return json({ error: "unhandled_fixture", path }, 404);
  });
  return { state, finite, pools, scripts, ready, preparationNeeded, prepares, renders, completed, accepted, selections, requests, reports, heartbeats,errors };
}
async function open(page: Page) { await page.goto("/"); await expect(page.getByRole("heading", { name: "The AI Signal", exact: true })).toBeVisible(); }
async function play(page: Page) { await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); }
async function finish(page: Page) { await expect.poll(() => page.evaluate(() => { const audio = (window as Probe).finiteStory; return !!audio && !audio.paused && !audio.ended && Number.isFinite(audio.duration); })).toBe(true); await page.evaluate(() => { const audio = (window as Probe).finiteStory!; audio.currentTime = audio.duration - .04; }); }
// A boundary whose successor is not ready yet shows the waiting screen, headed by that story.
const preparing = (page: Page) => page.locator('.station-wait[data-wait="preparing"]');
const preparationCopy = "Getting this story ready. It starts on its own when the recording is done.";
async function poll(page: Page) { await page.evaluate(() => window.dispatchEvent(new Event("focus"))); }
async function records(page: Page) { return page.evaluate(() => Object.keys(localStorage).filter(key => key.startsWith("finalfm.completions.v1:")).map(key => { try { return { key, value: JSON.parse(localStorage.getItem(key)!) }; } catch { return { key, value: null }; } })); }

async function freezeClock(page: Page) {
  const time = new Date(); await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await page.addInitScript(() => {
    const timers = (window as Probe).finiteTimeouts = new Map<number, number>();
    const schedule = window.setTimeout.bind(window), clear = window.clearTimeout.bind(window);
    window.setTimeout = (handler, delay, ...args) => {
      const id = schedule(typeof handler === "function" ? () => { timers.delete(id); handler(...args); } : handler, delay);
      timers.set(id, delay || 0); return id;
    };
    window.clearTimeout = id => { timers.delete(id!); clear(id); };
  });
}
async function waitForRetry(page: Page, delay: number) {
  // Request logs precede response consumption. Wait for the retry to be
  // scheduled before advancing time, including on a heavily loaded machine.
  await expect.poll(() => page.evaluate(delay => [...(window as Probe).finiteTimeouts.values()].includes(delay), delay)).toBe(true);
}

const longSessionMillis = 3 * 60 * 60 * 1000;
async function waitCaughtUp(page: Page, context: BrowserContext, theme?: "dark" | "light") {
  const state = await fixture(context, { ids: [], cached: ["a"], theme });
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  return state;
}
async function installMediaSession(page: Page) {
  await page.addInitScript(() => {
    const probe = window as MediaProbe; probe.mediaActions = new Map();
    Object.defineProperty(navigator, "mediaSession", { configurable: true, value: { playbackState: "none", setActionHandler: (action: MediaSessionAction, handler: MediaSessionActionHandler | null) => { if (handler) probe.mediaActions.set(action, handler); else probe.mediaActions.delete(action); } } });
  });
}
async function mediaAction(page: Page, action: MediaSessionAction, details: Partial<MediaSessionActionDetails> = {}) {
  await page.evaluate(({ action, details }) => (window as MediaProbe).mediaActions.get(action)!({ action, ...details }), { action, details });
}

test("station listening is independent of source browsing modules and requests", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], cached: ["a"] });
  const sourceModules: string[] = [];
  // Cover both Vite modules and the built route chunk. An unavailable source
  // screen must not prevent the listener from opening and playing a station.
  await page.route(/\/(?:src\/(?:pages\/sources|components\/(?:source-card|source-preview|owned-sources))\.tsx|assets\/(?:sources|source-card|source-preview|owned-sources)-[^/]+\.js)(?:\?.*)?$/, route => {
    sourceModules.push(route.request().url()); return route.abort();
  });
  await open(page); await play(page);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(sourceModules).toEqual([]);
  expect(state.requests.filter(request => /^\/v1\/(?:sources(?:\/|$)|admin\/(?:sources|source-search|feed-preview))/.test(request.path))).toEqual([]);
  expect(state.errors).toEqual([]);
});

test("Play requests replacement preparation while retaining ready cached audio", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], cached: ["a"] });
  state.preparationNeeded.add("a");
  await open(page);
  const reads = state.selections.length;
  // The heading can appear while the initial poll is still in flight. Focus
  // deliberately coalesces with that read; retry once the poll can run again.
  await expect.poll(async () => { await poll(page); return state.selections.length; }).toBeGreaterThan(reads);
  expect(state.prepares).toEqual([]);
  expect(state.renders).toEqual([]);
  await play(page);
  await expect.poll(() => state.prepares).toEqual(["a"]);
  expect(state.renders).toEqual([]);
  await poll(page);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.prepares).toEqual(["a"]);
  expect(state.accepted).toEqual([]);
  expect(state.errors).toEqual([]);
});

test("cached fallback successors do not expand the bounded production window", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "d", "e"], cached: ["a", "b", "c"], missing: ["d", "e"] });
  for (const id of ["a", "b", "c"]) state.preparationNeeded.add(id);
  await open(page);
  expect(state.prepares).toEqual([]);
  await play(page);
  await expect.poll(() => [...state.prepares].sort()).toEqual(["a", "d", "e"]);
  await poll(page);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.prepares.filter(id => id === "b" || id === "c")).toEqual([]);
  expect(state.renders.sort()).toEqual(["d", "e"]);
  expect(state.errors).toEqual([]);
});

test("caught-up listening stays active beyond two hours and an arrival resumes until explicit Stop", async ({ page, context }) => {
  const state = await waitCaughtUp(page, context);
  await page.clock.fastForward(longSessionMillis);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]); expect(state.accepted).toEqual([]);
  state.pools.set("ai-tech", ["a"]); await poll(page);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  state.pools.set("ai-tech", ["b", "a"]); await poll(page); await page.clock.fastForward(longSessionMillis);
  await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
});

test("playing beyond two hours keeps successor preparation and exact completion until explicit Stop", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"], missing: ["b"] }); let release = () => {};
  state.state.prepareGateID = "b"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await freezeClock(page); await open(page); await play(page); await expect.poll(() => state.prepares).toEqual(["b"]);
  try {
    await page.clock.fastForward(longSessionMillis);
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(state.accepted).toEqual([]); release();
    await expect.poll(() => state.renders).toEqual(["b"]);
    await finish(page);
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    await page.clock.fastForward(longSessionMillis);
    await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  } finally { release(); }
  expect(state.errors).toEqual([]);
});

test("preparation beyond two hours stays active and explicit Stop fences a late result", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] }); let release = () => {};
  state.state.prepareGateID = "a"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await freezeClock(page); await open(page); await playBlocked(page); await expect.poll(() => state.prepares).toEqual(["a"]);
  try {
    await page.clock.fastForward(longSessionMillis);
    await expect(preparing(page).getByRole("heading", { name: "Fictional story A", exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    release(); await page.clock.fastForward(60_000); await poll(page);
    await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
    expect(state.prepares).toEqual(["a"]); expect(state.accepted).toEqual([]);
  } finally { release(); }
  expect(state.errors).toEqual([]);
});

for (const canceled of [false, true]) test(`durable preparation uses one start and status reads${canceled ? ", and Stop cancels polling" : " until the exact recording is ready"}`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] });
  const operationID = "1234567890abcdef12345678", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  const pending = { preparation: { id: operationID, state: "running", stage: "review", message: "This story is being checked.", status_url: path, retry_after_seconds: 2 } };
  let starts = 0, reads = 0, release!: () => void;
  const receiptGate = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++; expect(route.request().method()).toBe("POST");
    await route.fulfill({ status: 202, json: pending });
  });
  await page.route(`**${path}`, async route => {
    reads++; expect(route.request().method()).toBe("GET");
    if (reads === 1) { await receiptGate; return route.fulfill({ status: 202, json: pending }); }
    state.scripts.add("a"); state.ready.add("a");
    const value = segment("a"), show = { id: "durable-fixture-a", channel_id: "ai-tech", hosts, writer: "preview", created_at: stamp, items: [{ position: 0, segment_id: "a", story_id: value.story_id, title: value.title, mode: value.mode, breaking: false, bridge_after: [] }] };
    return route.fulfill({ json: state.finite.prepared("ai-tech", value, show) });
  });
  // Selection polling has the same backoff as receipt polling. A matching
  // timer does not prove this receipt's response was consumed. Advance the
  // paused clock until the observable status read, without real-time sleeps.
  const advanceToRead = async (expected: number, step: number) => {
    await expect.poll(async () => {
      if (reads < expected) await page.clock.fastForward(step);
      return reads;
    }).toBe(expected);
  };
  await freezeClock(page); await open(page); await playBlocked(page);
  try {
    await expect.poll(() => starts).toBe(1);
    await advanceToRead(1, 2000);
    // Exercise the response ordering that defeated the old timer wait:
    // selection can back off while the exact receipt is still in flight.
    await page.clock.fastForward(4000);
    if (canceled) {
      const aborted = page.waitForEvent("requestfailed", {
        predicate: request => new URL(request.url()).pathname === path && request.method() === "GET",
        timeout: 7000,
      });
      await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
      await aborted; release(); await page.clock.fastForward(10_000); await poll(page);
      expect(reads).toBe(1); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
    } else {
      release(); await advanceToRead(2, 4000);
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      await expect(page.locator(".current-story h2")).toHaveText("Fictional story A"); expect(reads).toBe(2);
      await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    }
    expect(starts).toBe(1); expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
  } finally { release(); }
});

test("temporary durable preparation waits on its exact receipt while ready playback continues, then resumes", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b"], missing: ["a"], cached: ["b"] });
  const operationID = "abcdef1234567890abcdef12", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  const message = "Waiting for the recording provider. Other ready stories can still play.";
  const pending = { preparation: { id: operationID, state: "waiting", stage: "recording", code: "provider_busy", message, status_url: path, retry_after_seconds: 2 } };
  let starts = 0, reads = 0;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++;
    await route.fulfill({ status: 202, json: pending });
  });
  await page.route(`**${path}`, async route => {
    reads++; expect(route.request().method()).toBe("GET");
    state.state.preparations.set("a", pending.preparation);
    if (reads === 1) return route.fulfill({ status: 422, json: { error: "provider_busy", message } });
    if (reads === 2) return route.fulfill({ status: 202, json: pending });
    state.scripts.add("a"); state.ready.add("a"); state.state.preparations.delete("a");
    const value = segment("a"), show = { id: "durable-fixture-a", channel_id: "ai-tech", hosts, writer: "preview", created_at: stamp, items: [{ position: 0, segment_id: "a", story_id: value.story_id, title: value.title, mode: value.mode, breaking: false, bridge_after: [] }] };
    return route.fulfill({ json: state.finite.prepared("ai-tech", value, show) });
  });
  await freezeClock(page); await open(page); await play(page);
  await expect.poll(() => starts).toBe(1); await waitForRetry(page, 2000);
  await page.clock.fastForward(2000); await expect.poll(() => reads).toBe(1);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await waitForRetry(page, 2000); await page.clock.fastForward(2000); await expect.poll(() => reads).toBe(2);
  await waitForRetry(page, 4000); await page.clock.fastForward(4000); await expect.poll(() => reads).toBe(3);
  await poll(page); await finish(page);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(starts).toBe(1);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["b"]); expect(state.errors).toEqual([]);
});

for (const stopped of [false, true]) test(`a ready arrival replaces a durable listener wait${stopped ? " and Stop fences its late result" : " without restarting production"}`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a", "b"] });
  const operationID = "abcdef1234567890abcdef12", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  const message = "Waiting for the recording provider.";
  const pending = { preparation: { id: operationID, state: "waiting", stage: "recording", code: "provider_busy", message, status_url: path, retry_after_seconds: 2 } };
  state.state.preparations.set("a", pending.preparation);
  let starts = 0, reads = 0, release!: () => void;
  const response = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++;
    expect(route.request().postDataJSON().expected_coverage_id).toBe(state.finite.coverage("ai-tech", segment("a")).coverage_id);
    await route.fulfill({ status: 202, json: pending });
  });
  await page.route(`**${path}`, async route => {
    reads++; await response;
    state.scripts.add("a"); state.ready.add("a"); state.state.preparations.delete("a");
    const value = segment("a"), show = { id: "late-durable-fixture-a", channel_id: "ai-tech", hosts, writer: "preview", created_at: stamp, items: [{ position: 0, segment_id: "a", story_id: value.story_id, title: value.title, mode: value.mode, breaking: false, bridge_after: [] }] };
    await route.fulfill({ json: state.finite.prepared("ai-tech", value, show) });
  });
  await freezeClock(page); await open(page); await playBlocked(page);
  try {
    await expect.poll(() => starts).toBe(1); await waitForRetry(page, 2000);
    await page.clock.fastForward(2000); await expect.poll(() => reads).toBe(1);
    state.scripts.add("b"); state.ready.add("b"); state.pools.set("ai-tech", ["a", "b"]);
    await waitForRetry(page, 4000); await page.clock.fastForward(4000);
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    if (stopped) await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    release(); await page.clock.fastForward(10_000);
    expect(starts).toBe(1); expect(reads).toBe(1); expect(state.accepted).toEqual([]);
    if (stopped) await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
    else {
      await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    }
    expect(state.errors).toEqual([]);
  } finally { release(); }
});

test("a ready selection of the same coverage replaces an obsolete durable wait immediately", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] });
  const operationID = "abcdef1234567890abcdef12", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  const pending = { preparation: { id: operationID, state: "waiting", stage: "dialogue", code: "selection_changed", message: "The saved station settings have changed.", status_url: path, retry_after_seconds: 2 } };
  state.state.preparations.set("a", pending.preparation);
  let starts = 0, reads = 0;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++; await route.fulfill({ status: 202, json: pending });
  });
  await page.route(`**${path}`, async route => {
    reads++; await route.fulfill({ status: 202, json: pending });
  });
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => starts).toBe(1);
  await waitForRetry(page, 2000); await page.clock.fastForward(2000);
  await expect.poll(() => reads).toBe(1);
  const original = state.finite.coverage("ai-tech", segment("a"));
  const replacement = { ...segment("a"), id: "a-current", title: "Fictional story A after settings changed" };
  const candidate = state.finite.candidate("ai-tech", replacement, { audio: true });
  expect(candidate.coverage_id).toBe(original.coverage_id);
  expect(candidate.publication_id).not.toBe(original.publication_id);
  await page.route("**/v1/segments/a-current", route => route.fulfill({ json: replacement }));
  await page.route("**/v1/listeners/*/stations/ai-tech/selection", route => {
    const request = route.request().postDataJSON(); state.selections.push({ station: "ai-tech", value: request });
    return route.fulfill({ json: state.finite.selection("listener-a", "ai-tech", [candidate], request) });
  });
  state.ready.add("a-current");
  // A display read already has the current publication. It must wake the wait
  // without advancing time or polling the obsolete operation again.
  await poll(page);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(replacement.title);
  expect(state.selections.at(-1)?.value.known_coverage_ids).toContain(candidate.coverage_id);
  expect(starts).toBe(1); expect(reads).toBe(1); expect(state.accepted).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.errors).toEqual([]);
});

test("unchanged durable listener waits back off selection and status reads and reset on progress", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] });
  const operationID = "abcdef1234567890abcdef12", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  let pending = { preparation: { id: operationID, state: "waiting", stage: "dialogue", code: "provider_busy", message: "Waiting for the writing provider.", status_url: path, retry_after_seconds: 2 } };
  state.state.preparations.set("a", pending.preparation);
  let starts = 0, reads = 0;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++; await route.fulfill({ status: 202, json: pending });
  });
  await page.route(`**${path}`, async route => {
    reads++; await route.fulfill({ status: 202, json: pending });
  });
  await page.route("**/v1/listeners/*/stations/ai-tech/selection", route => {
    const request = route.request().postDataJSON(); state.selections.push({ station: "ai-tech", value: request });
    const observation = state.selections.length, at = new Date(Date.parse(stamp) + observation * 2000).toISOString();
    const candidate = { ...state.finite.candidate("ai-tech", segment("a"), { script: state.scripts.has("a"), audio: state.ready.has("a") }), preparation: state.state.preparations.get("a") };
    candidate.selection.age_hours = observation / 1800;
    candidate.selection.score.freshness -= observation / 1000; candidate.selection.score.total -= observation / 1000;
    const value = state.finite.selection("listener-a", "ai-tech", [candidate], request);
    value.at = at;
    value.source_health.connections = [{ source_id: "fixture-source", topic_id: "fixture-topic", state: "available", last_success: at, next_due: at }];
    return route.fulfill({ json: value });
  });
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => starts).toBe(1);
  // Keep ordinary display polling out of the measured preparation intervals.
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: true }));
  const initialSelections = state.selections.length;
  for (const [index, interval] of [2000, 4000, 8000, 10_000].entries()) {
    await waitForRetry(page, interval);
    await page.clock.fastForward(interval - 1); await delay(50);
    expect(reads).toBe(index); expect(state.selections).toHaveLength(initialSelections + index);
    await page.clock.fastForward(1);
    await expect.poll(() => reads).toBe(index + 1);
    await expect.poll(() => state.selections.length).toBe(initialSelections + index + 1);
  }
  await waitForRetry(page, 10_000);
  pending = { preparation: { ...pending.preparation, stage: "review", code: "review_pending", message: "The script is being checked." } };
  state.state.preparations.set("a", pending.preparation);
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: false }));
  await poll(page); await expect.poll(() => state.selections.length).toBe(initialSelections + 5);
  await waitForRetry(page, 2000);
  await page.clock.fastForward(2000);
  await expect.poll(() => state.selections.length).toBe(initialSelections + 6);
  expect(reads).toBe(4);
  // The status response observes the same progress at its next scheduled read,
  // then also returns to the short interval without another admission request.
  await page.clock.fastForward(8000); await expect.poll(() => reads).toBe(5);
  await waitForRetry(page, 2000); await page.clock.fastForward(2000);
  await expect.poll(() => reads).toBe(6);
  for (const [index, interval] of [4000, 8000].entries()) {
    await waitForRetry(page, interval); await page.clock.fastForward(interval);
    await expect.poll(() => reads).toBe(7 + index);
  }
  await waitForRetry(page, 10_000);
  state.scripts.add("a"); state.ready.add("a"); state.state.preparations.delete("a");
  // An already observed ready publication starts immediately even when both
  // production polls have reached their maximum delay.
  await poll(page); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(reads).toBe(8);
  expect(starts).toBe(1); expect(state.accepted).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.errors).toEqual([]);
});

for (const outcome of ["rejected", "expired"] as const) test(`a durable ${outcome} receipt ends its wait without another start`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] });
  const operationID = "abcdef1234567890abcdef12", path = `/v1/listeners/listener-a/stations/ai-tech/preparations/${operationID}`;
  let starts = 0, reads = 0;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    starts++;
    await route.fulfill({ status: 202, json: { preparation: { id: operationID, state: "running", stage: "review", message: "This story is being checked.", status_url: path, retry_after_seconds: 2 } } });
  });
  await page.route(`**${path}`, async route => {
    reads++;
    await route.fulfill({ status: outcome === "rejected" ? 422 : 409, json: { error: outcome === "rejected" ? "editorial_review_rejected" : "preparation_expired", message: outcome === "rejected" ? "This story did not pass editorial review." : "Preparation expired. Play to try again." } });
  });
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => starts).toBe(1); await waitForRetry(page, 2000);
  await page.clock.fastForward(2000); await expect.poll(() => reads).toBe(1);
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toBeVisible();
  await page.clock.fastForward(60_000);
  expect(starts).toBe(1); expect(reads).toBe(1); expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) test(`saved rejected stories remain visible and unheard while usable preparation continues on ${viewport.name}`, async ({ page, context }, testInfo) => {
  await page.setViewportSize(viewport);
  const state = await fixture(context, { ids: ["a", "b", "c"], cached: ["a"], missing: ["b", "c"] });
  const message = "This story did not pass editorial review after a correction. Other ready stories can still play.";
  state.state.preparations.set("b", { id: "0123456789abcdef01234567", state: "rejected", stage: "review_revision", code: "editorial_review_rejected", message });
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => state.prepares).toEqual(["c"]); await poll(page);
  const failed = page.getByRole("complementary", { name: "Up next", exact: true }).locator(".queue-list > li").filter({ has: page.getByText("Fictional story B", { exact: true }) });
  await expect(failed.getByText("Unavailable", { exact: true })).toBeVisible();
  await expect(failed.getByRole("button", { name: "Play story: Fictional story B", exact: true })).toBeDisabled();
  await finishStageBoundary(page, "a", "c");
  await finishStageStory(page, "c");
  await expect(page.getByRole("heading", { name: "Story unavailable.", exact: true })).toBeVisible();
  await expect(page.locator(".station-wait").getByText(message, { exact: true })).toBeVisible();
  await expect(page.locator(".station-wait").getByText("Usually about a minute", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Check for ready stories", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Story unavailable.", exact: true })).toBeVisible();
  expect(state.prepares).toEqual(["c"]); expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a", "c"]);
  const failedCoverage = state.finite.coverage("ai-tech", segment("b")).coverage_id;
  expect(state.selections.every(value => !value.value.passed_coverage_ids?.includes(failedCoverage))).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath(`saved-failure-${viewport.name}.png`) });
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) test(`lookahead skips rejected and waiting operations while other stories use its window on ${viewport.name}`, async ({ page, context }, testInfo) => {
  await page.setViewportSize(viewport);
  const state = await fixture(context, { ids: ["a", "b", "c", "d"], cached: ["a"], missing: ["b", "c", "d"] });
  const preparation = { id: "0123456789abcdef01234567", state: "waiting", stage: "recording", code: "provider_busy", message: "Waiting for the recording provider." };
  state.state.preparations.set("b", preparation);
  state.state.preparations.set("c", { ...preparation, state: "rejected", code: "editorial_review_rejected", message: "This story did not pass editorial review." });
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => state.prepares).toEqual(["d"]);
  await poll(page);
  expect(state.prepares).toEqual(["d"]);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await expect(page.getByRole("complementary", { name: "Up next", exact: true }).getByText("Waiting", { exact: true })).toBeVisible();
  await expect(page.getByRole("complementary", { name: "Up next", exact: true }).getByText(preparation.message, { exact: true })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath(`waiting-${viewport.name}.png`) });
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
});

test("pending review shows its saved safe status without claiming recording has started", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] });
  const message = "This story is being checked against its saved reporting.";
  state.state.preparations.set("a", { id: "0123456789abcdef01234567", state: "running", stage: "review", message });
  let release = () => {};
  state.state.prepareGateID = "a"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await installStageClock(page); await open(page); await playBlocked(page);
  try {
    await expect(preparing(page).getByText(message, { exact: true })).toBeVisible();
    await expect(page.getByRole("complementary", { name: "Up next", exact: true }).getByText("Checking facts", { exact: true })).toBeVisible();
    await expect(preparing(page).locator('[aria-current="step"]')).toHaveText("Checking facts");
    await expect(preparing(page).getByText("Usually about a minute", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  } finally { release(); }
  expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
});

test("Media Session mirrors Play, Pause, seek, Next and Stop during station playback", async ({ page, context }) => {
  await installMediaSession(page); const state = await fixture(context, { cached: ["a", "b"] }); await freezeClock(page); await open(page);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A"); await page.locator(".host-names").click();
  await mediaAction(page, "play"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await mediaAction(page, "pause"); await expect(page.getByText("Paused", { exact: true })).toBeVisible();
  const position = () => page.evaluate(() => (window as Probe).finiteStory!.currentTime);
  await mediaAction(page, "seekto", { seekTime: 15 }); await expect.poll(position).toBe(15);
  await mediaAction(page, "seekforward", { seekOffset: 5 }); await expect.poll(position).toBe(20);
  await mediaAction(page, "seekbackward", { seekOffset: 5 }); await expect.poll(position).toBe(15);
  await mediaAction(page, "play"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await mediaAction(page, "previoustrack"); await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await mediaAction(page, "nexttrack"); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await mediaAction(page, "stop"); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  await page.clock.fastForward(longSessionMillis); expect(state.accepted).toEqual([]);
  expect(state.errors).toEqual([]);
});

test("a single-story library replay still stops after its selected story", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], cached: ["a"] }); await freezeClock(page); await open(page);
  await page.getByRole("button", { name: "Search stories", exact: true }).click(); await page.getByRole("textbox", { name: "Search the story library" }).fill("story A");
  await page.locator(".library-story").getByRole("button", { name: "Listen", exact: true }).click(); await openSection(page, "Listen");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.clock.fastForward(longSessionMillis); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await finish(page); await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
  await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  expect(state.prepares).toEqual([]); expect(state.errors).toEqual([]);
});

for (const size of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["dark", "light"] as const) test(`long-session waiting stage ${size.name} ${theme} stays inside the viewport`, async ({ page, context }, testInfo) => {
  await page.setViewportSize(size); await page.emulateMedia({ reducedMotion: "reduce" });
  const state = await waitCaughtUp(page, context, theme); await page.clock.fastForward(longSessionMillis);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  await expect(page.locator(".station-wait").getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: process.env.W11_SCREENSHOT_DIR ? join(process.env.W11_SCREENSHOT_DIR, `waiting-${size.name}-${theme}.png`) : testInfo.outputPath(`waiting-${size.name}-${theme}.png`) });
  expect(state.errors).toEqual([]);
});

test("busy preparation waits through two capacity rejections and plays without a click", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] }); state.state.busyPrepares = 2;
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => state.prepares.length).toBe(1);
  await expect(preparing(page).getByRole("heading", { name: "Fictional story A", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Retry recording", exact: true })).toHaveCount(0);
  await waitForRetry(page, 3000);
  await page.clock.fastForward(2999); expect(state.prepares).toEqual(["a"]);
  await page.clock.fastForward(1); await expect.poll(() => state.prepares.length).toBe(2);
  await waitForRetry(page, 6000);
  await page.clock.fastForward(5999); expect(state.prepares).toEqual(["a", "a"]);
  await page.clock.fastForward(1); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.prepares).toEqual(["a", "a", "a"]); expect(state.renders).toEqual(["a"]); expect(state.accepted).toEqual([]);
  expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("busy speech in a saved preparation retries the exact publication without a click", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] }); state.state.busyPublishedRecordings = 1;
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => state.prepares.length).toBe(1); await expect(preparing(page).getByRole("heading", { name: "Fictional story A", exact: true })).toBeVisible();
  await waitForRetry(page, 3000);
  await page.clock.fastForward(3000); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.prepares).toEqual(["a", "a"]); expect(state.renders).toEqual(["a"]);
  expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("busy recording requests retry with backoff while the selected story remains pinned", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); state.state.busyRecordings = 2;
  await freezeClock(page); await open(page);
  await page.getByRole("button", { name: "Search stories", exact: true }).click(); await page.getByRole("textbox", { name: "Search the story library" }).fill("story A");
  await page.locator(".library-story").getByRole("button", { name: "Listen", exact: true }).click(); await openSection(page, "Listen");
  const attempts = () => state.requests.filter(value => value.path === "/v1/segments/a/audio" && value.method === "POST");
  await expect.poll(() => attempts().length).toBe(1); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveCount(0);
  await waitForRetry(page, 3000);
  await page.clock.fastForward(3000); await expect.poll(() => attempts().length).toBe(2);
  await waitForRetry(page, 6000);
  await page.clock.fastForward(6000); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(attempts()).toHaveLength(3); expect(state.renders).toEqual(["a"]); expect(state.prepares).toEqual([]);
  expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  await finish(page); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0); expect(state.errors).toEqual([]);
});

test("a pending successor holds its up-next card and preparing light until it plays without a click", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"], missing: ["b"] }); let release = () => {};
  state.state.prepareGateID = "b"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await installStageClock(page); await open(page); await play(page); await expect.poll(() => state.prepares).toEqual(["b"]);
  const card = page.locator(".next-story-card"), canvas = page.locator(".player-stage");
  try {
    await stagePosition(page, 58, "a"); await expect(card.locator("h3")).toHaveText("Fictional story B");
    await finishStageStory(page, "a"); await expect.poll(() => state.prepares).toEqual(["b", "b"]);
    await page.clock.runFor(64); await expect(canvas).toHaveAttribute("data-preparing", "true");
    await expect(canvas).toHaveAttribute("data-phase", "gap");
    await expect(preparing(page).getByRole("heading", { name: "Fictional story B", exact: true })).toBeVisible();
    await expect(preparing(page).getByText(preparationCopy, { exact: true })).toBeVisible();
    await expect(preparing(page).locator('[aria-current="step"]')).toHaveText("Writing");
    await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toHaveCount(0);
    await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toHaveCount(0);
    for (let i = 0; i < 2; i++) {
      const response = page.waitForResponse(value => new URL(value.url()).pathname.endsWith("/ai-tech/selection")); await poll(page);
      const selection = await (await response).json(); expect(selection.state).toBe("preparing"); expect(selection.selected.script_ready).toBe(false);
      await page.clock.runFor(1000); await expect(preparing(page).getByRole("heading", { name: "Fictional story B", exact: true })).toBeVisible();
      await expect(canvas).toHaveAttribute("data-preparing", "true");
    }
    release(); await expect(card.locator(".next-story-progress")).toBeVisible();
    await page.clock.runFor(1200);
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect(canvas).toHaveAttribute("data-preparing", "false");
  } finally { release(); }
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
  expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("a busy successor keeps the held card while preparation retries automatically", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"], missing: ["b"] }); let release = () => {};
  state.state.prepareGateID = "b"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await freezeClock(page); await open(page); await play(page); await expect.poll(() => state.prepares).toEqual(["b"]);
  state.state.busyPrepares = 2;
  try {
    await finish(page); await expect.poll(() => state.prepares).toEqual(["b", "b"]);
    const card = preparing(page);
    await expect(card.getByRole("heading", { name: "Fictional story B", exact: true })).toBeVisible();
    await waitForRetry(page, 3000); await page.clock.fastForward(3000);
    await expect.poll(() => state.prepares).toEqual(["b", "b", "b"]); await expect(card).toBeVisible();
    await waitForRetry(page, 6000); release(); await page.clock.fastForward(6000);
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
    await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toHaveCount(0);
    expect(state.prepares).toEqual(["b", "b", "b", "b"]); expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
    expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  } finally { release(); }
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

for (const action of ["Stop listening", "Pause"]) test(`${action} during the held handoff cancels preparation and fences its late response`, async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"], missing: ["b"] }); let release = () => {};
  state.state.prepareGateID = "b"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await installStageClock(page); await open(page); await play(page); await expect.poll(() => state.prepares).toEqual(["b"]);
  try {
    await finishStageStory(page, "a"); await expect.poll(() => state.prepares).toEqual(["b", "b"]);
    await expect(preparing(page).getByRole("heading", { name: "Fictional story B", exact: true })).toBeVisible();
    const canceled = page.waitForEvent("requestfailed", { predicate: request => new URL(request.url()).pathname.endsWith("/ai-tech/prepare") && request.method() === "POST", timeout: 7000 });
    await preparing(page).getByRole("button", { name: action, exact: true }).click();
    await canceled; release(); await page.clock.fastForward(120_000);
    expect(state.prepares).toEqual(["b", "b"]); await expect(preparing(page)).toHaveCount(0);
    await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
    if (action === "Pause") {
      await expect(page.getByRole("heading", { name: "Listening paused.", exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Resume listening", exact: true }).click();
      await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    }
  } finally { release(); }
  expect(state.errors).toEqual([]);
});

for (const action of ["Stop listening", "Pause"]) test(`${action} cancels busy retries after the backoff reaches its cap`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] }); state.state.busyPrepares = 100;
  await freezeClock(page); await open(page); await playBlocked(page);
  await expect.poll(() => state.prepares.length).toBe(1); await expect(preparing(page).getByRole("heading", { name: "Fictional story A", exact: true })).toBeVisible();
  for (const [index, delay] of [3000, 6000, 12_000, 24_000, 30_000, 30_000].entries()) {
    await waitForRetry(page, delay);
    await page.clock.fastForward(delay - 1); expect(state.prepares).toHaveLength(index + 1);
    await page.clock.fastForward(1); await expect.poll(() => state.prepares.length).toBe(index + 2);
  }
  await waitForRetry(page, 30_000);
  await page.getByRole("button", { name: action, exact: true }).first().click();
  await expect.poll(() => page.evaluate(() => [...(window as Probe).finiteTimeouts.values()].includes(30_000))).toBe(false);
  if (action === "Pause") await expect(page.getByRole("heading", { name: "Listening paused.", exact: true })).toBeVisible();
  await page.clock.fastForward(120_000); expect(state.prepares).toHaveLength(7); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  if (action === "Pause") {
    state.state.busyPrepares = 0; await page.getByRole("button", { name: "Resume listening", exact: true }).click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  }
  expect(state.errors).toEqual([]);
});

for (const visual of PLAYER_STYLE_IDS) for (const [size, theme] of [[{ name: "desktop", width: 1440, height: 900 }, "dark"], [{ name: "phone", width: 390, height: 844 }, "light"]] as const) test(`idle and held handoff ${size.name} ${theme} ${visual} stay inside the viewport`, async ({ page, context }, testInfo) => {
  await page.setViewportSize(size);
  await enablePlayerStyles(page);
  const state = await fixture(context, { cached: ["a"], missing: ["b"], theme, playerStyle: visual }); let release = () => {};
  state.state.prepareGateID = "b"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await installStageClock(page, true); await open(page);
  const canvas = page.locator(".stage-body"), card = page.locator(".next-story-card");
  const screenshot = (name: string) => page.screenshot({ path: process.env.W9_SCREENSHOT_DIR ? join(process.env.W9_SCREENSHOT_DIR, `${name}.png`) : testInfo.outputPath(`${name}.png`) });
  const fits = () => expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await expect(canvas).toHaveAttribute("data-style", visual);
  await page.clock.runFor(1000); await fits(); await screenshot(`idle-${size.name}-${theme}-${visual}`);
  try {
    await play(page); await expect.poll(() => state.prepares).toEqual(["b"]);
    await stagePosition(page, 58, "a"); await expect(card).toBeVisible();
    await finishStageStory(page, "a"); await expect.poll(() => state.prepares).toEqual(["b", "b"]);
    await page.clock.runFor(1000); await expect(preparing(page).getByText(preparationCopy, { exact: true })).toBeVisible();
    await expect(page.locator(".player-stage")).toHaveAttribute("data-preparing", "true");
    await fits(); await screenshot(`hold-${size.name}-${theme}-${visual}`);
    const sequence = !!process.env.W9_SCREENSHOT_DIR && size.name === "desktop" && theme === "dark" && visual === "lines";
    if (sequence) for (let frame = 1; frame <= 4; frame++) { await screenshot(`hold-resolving-${String(frame).padStart(2, "0")}`); await page.clock.runFor(200); }
    release(); await expect(card.locator(".next-story-progress")).toBeVisible();
    if (sequence) for (let frame = 5; frame <= 10; frame++) { await page.clock.runFor(200); await screenshot(`hold-resolving-${String(frame).padStart(2, "0")}`); }
    else await page.clock.runFor(1200);
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  } finally { release(); }
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("ready unheard playback starts while fresher stories prepare and they take a later boundary", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b"], missing: ["a", "c"], cached: ["b"] });
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  state.state.prepareGates.set("a", gate); state.state.prepareGates.set("c", gate);
  await installStageClock(page); await open(page);
  expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]);
  try {
    await play(page); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await expect.poll(() => state.prepares).toEqual(["a"]);
    state.pools.set("ai-tech", ["c", "a", "b"]); await poll(page);
    const count = newStories(page); await expect(count).toBeVisible(); await poll(page); await expect(count).toBeVisible();
    await expect.poll(() => new Set(state.prepares)).toEqual(new Set(["a", "c"]));
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); expect(state.accepted).toEqual([]);
    release(); await expect.poll(() => new Set(state.renders)).toEqual(new Set(["a", "c"])); await poll(page);
    await expect(count).toBeVisible();
    await finishStageBoundary(page, "b", "c");
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story C"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["b"]); await expect(count).toHaveCount(0);
    await finishStageBoundary(page, "c", "a");
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
  } finally { release(); }
});

test("a ready recording beyond the lineup batch starts while only two pending stories prepare", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "d", "e"], missing: ["a", "b", "c", "d"], cached: ["e"], batchSize: 1 });
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  state.state.prepareGates.set("a", gate); state.state.prepareGates.set("b", gate);
  await installStageClock(page); await open(page); await play(page);
  try {
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story E");
    await expect.poll(() => [...state.prepares].sort()).toEqual(["a", "b"]);
    await poll(page); await page.clock.fastForward(30_000);
    expect([...state.prepares].sort()).toEqual(["a", "b"]); expect(state.accepted).toEqual([]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    expect(state.errors).toEqual([]);
  } finally { release(); }
});

test("completed stories wait, arrivals continue an active run, and Pause or Stop prevents automatic restart", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); await open(page); await play(page); await finish(page);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible(); await expect(page.locator('[data-story-status="played"]')).toHaveCount(1);
  expect(state.prepares).toEqual(["a"]); await page.locator(".station-wait").getByRole("button", { name: "Pause", exact: true }).click();
  state.pools.set("ai-tech", ["b", "a"]); await poll(page); await expect(page.getByRole("heading", { name: "Listening paused.", exact: true })).toBeVisible(); expect(state.prepares).toEqual(["a"]);
  await page.getByRole("button", { name: "Resume listening", exact: true }).click(); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); state.pools.set("ai-tech", ["c", "b", "a"]); await poll(page);
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a"]); expect(state.prepares).toEqual(["a", "b"]); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  await play(page); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect.poll(() => state.prepares).toEqual(["a", "b", "c"]);
  await finish(page); await expect(page.locator(".current-story h2")).toHaveText("Fictional story C");
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a", "b"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("Up next numbers the server's order with each story's readiness, and a story keeps its cover, tint and disc hue across views", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "d"], cached: ["a", "b"], missing: ["d"], playerStyle: "cover" });
  // C's recording never finishes here, so its row keeps its true state.
  state.state.prepareGateID = "c"; state.state.prepareGate = new Promise<void>(() => {});
  state.state.prepareGates.set("d", new Promise<void>(() => {}));
  await open(page); await play(page);
  const panel = page.getByRole("complementary", { name: "Up next", exact: true });
  const rows = () => panel.locator(".queue-list > li").evaluateAll(items => items.map(item => [item.getAttribute("data-story-status"), item.querySelector(".queue-position")!.textContent, item.querySelector("strong")!.textContent, item.querySelector(".queue-state")?.textContent || ""]));
  await expect.poll(rows).toEqual([
    ["current", "", "Fictional story A", ""],
    ["queued", "1", "Fictional story B", "Ready"],
    ["queued", "2", "Fictional story C", "Being recorded"],
    ["queued", "3", "Fictional story D", "Being written"],
  ]);
  await expect(panel.getByRole("button", { name: "Play story: Fictional story C", exact: true })).toHaveAccessibleDescription("Queued. Being recorded.");
  await expect(panel.getByRole("button", { name: "Play story: Fictional story D", exact: true })).toBeDisabled();
  const seed = String(coverSeed("story-a"));
  await expect(page.locator(".stage-body")).toHaveAttribute("data-style", "disc");
  await expect(page.locator(".stage-disc")).toBeVisible();
  const hues = (selector: string) => page.locator(selector).evaluate(element => {
    const style = getComputedStyle(element);
    return ["--host-first", "--host-second"].map(name => style.getPropertyValue(name).trim());
  });
  const expected = await page.evaluate(hue => {
    const style = getComputedStyle(document.documentElement);
    return ["first", "second"].map(slot => style.getPropertyValue(`--story-${hue}-${slot}`).trim());
  }, storyHue("story-a"));
  expect(await hues(".stage-body")).toEqual(expected);
  await expect(panel.locator('[data-story-status="current"] .story-cover')).toHaveAttribute("data-cover", seed);
  const [r, g, b] = storyCover("story-a").mid.match(/\w\w/g)!.map(value => parseInt(value, 16));
  await expect.poll(() => page.locator(".listening-wash").evaluate(element => getComputedStyle(element).getPropertyValue("--artwork-tint").trim())).toBe(`rgb(${r}, ${g}, ${b})`);
  await openSection(page, "Stories");
  await expect(page.locator(".persistent-player .rill-mark")).toBeVisible();
  expect(await hues(".persistent-player")).toEqual(expected);
  await expect(page.locator(`.library-story .story-cover[data-cover="${seed}"]`)).toBeVisible();
  // Cached B uses no production slot; C and D fill the two-story window.
  expect([...state.prepares].sort()).toEqual(["c", "d"]);
  await page.locator(".persistent-player").getByRole("button", { name: "Stop listening", exact: true }).click(); expect(state.errors).toEqual([]);
});

test("a healthy waiting station resumes when a new exact conversation arrives without replaying completed coverage", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); await open(page); await play(page); await finish(page);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible(); state.pools.set("ai-tech", ["b", "a"]); await poll(page);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); expect(state.prepares).toEqual(["a", "b"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("pause fences preparation while new arrivals replace the active two-story targets", async ({ page, context }) => {
  const state = await fixture(context); let release = () => {}; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; }); state.state.prepareGateID = "b";
  await open(page); await play(page); await expect.poll(() => state.prepares).toEqual(["a", "b"]);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click(); state.pools.set("ai-tech", ["c", "a", "b"]); await poll(page);
  expect(state.prepares).toEqual(["a", "b"]); release(); await expect.poll(() => state.ready.has("b")).toBe(true);
  await page.getByRole("button", { name: "Play", exact: true }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect.poll(() => state.prepares.includes("c")).toBe(true);
  state.pools.set("ai-tech", ["d", "c", "a", "b"]); await poll(page); await expect.poll(() => state.prepares.includes("d")).toBe(true);
  expect(state.accepted).toEqual([]); await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await finish(page); await expect(page.locator(".current-story h2")).toHaveText("Fictional story D"); await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("pending arrivals retain their count while a ready fallback plays and the final boundary waits", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a", "b"] }); let release = () => {};
  state.state.prepareGateID = "c"; state.state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await installStageClock(page); await open(page); await play(page); await expect.poll(() => state.selections.some(value => !!value.value.active_publication_id)).toBe(true);
  state.pools.set("ai-tech", ["a", "b", "c"]); await poll(page); await expect(newStories(page)).toBeVisible();
  await finishStageBoundary(page, "a", "b");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect(newStories(page)).toBeVisible();
  await finishStageStory(page, "b"); await expect(preparing(page).getByRole("heading", { name: "Fictional story C", exact: true })).toBeVisible();
  await poll(page); await expect(newStories(page)).toBeVisible(); release();
  await expect.poll(() => page.evaluate(() => (window as Probe).finiteAudio.some(audio =>
    audio.src.startsWith("blob:") && !(window as Probe).recordingSources[audio.src] && !audio.paused && !audio.ended,
  ))).toBe(true);
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story C"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  // Each real boundary may join C's same durable job; no other story is produced.
  expect(new Set(state.prepares)).toEqual(new Set(["c"])); expect(state.prepares.length).toBeLessThanOrEqual(3);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("a published transcript without a recording stays pinned and blocked until deliberate retry", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], missing: ["a"] }); state.state.postPublicationAudioFailure = true;
  await open(page); await page.getByRole("button", { name: "Start listening", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toBeVisible(); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0); expect(state.renders).toEqual([]); expect(state.accepted).toEqual([]);
  await expect(page.locator(".station-wait").getByText("Usually about a minute", { exact: true })).toHaveCount(0);
  state.pools.set("ai-tech", ["c", "a", "b"]); await poll(page); expect(state.prepares).toEqual(["a"]);
  state.state.postPublicationAudioFailure = false; await page.getByRole("button", { name: "Retry recording", exact: true }).first().click();
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); expect(state.renders[0]).toBe("a"); await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("an incoming published story with failed audio keeps its arrival count until playable acceptance", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"], cached: ["a"], missing: ["c"] });
  await installStageClock(page); await open(page); await play(page);
  state.state.postPublicationAudioFailure = true; state.pools.set("ai-tech", ["c", "a"]); await poll(page);
  await expect.poll(() => state.prepares.includes("c")).toBe(true); await expect(newStories(page)).toBeVisible();
  await finishStageStory(page, "a");
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toBeVisible();
  const failed = state.finite.coverage("ai-tech", segment("c"));
  const selected = page.waitForRequest(request => new URL(request.url()).pathname.endsWith("/selection"));
  await poll(page); const request = (await selected).postDataJSON() as SelectionRequest;
  expect(request.active_publication_id).not.toBe(failed.publication_id);
  expect(request.known_coverage_ids).not.toContain(failed.coverage_id);
  expect(request.passed_coverage_ids).not.toContain(failed.coverage_id);
  await expect(newStories(page)).toBeVisible();
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("a blocked successor waits for a recovery poll without repeating selection or preparing audio", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"] });
  const pollSelection = async () => {
    const response = page.waitForResponse(value => new URL(value.url()).pathname === "/v1/listeners/listener-a/stations/ai-tech/selection");
    await poll(page);
    await (await response).finished();
    // A request count is recorded before fetch/JSON and the coordinator's
    // in-flight guard settle. Observe a rendered frame before another poll.
    await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => resolve())));
  };
  state.state.blocked = true;
  await open(page); await play(page);
  const current = state.finite.coverage("ai-tech", segment("a"));
  const activeSelections = () => state.selections.filter(value => value.value.active_publication_id === current.publication_id);
  await expect.poll(() => activeSelections().length).toBe(1);
  await page.waitForTimeout(500);
  expect(activeSelections()).toHaveLength(1);
  expect(state.prepares).toEqual([]);
  await pollSelection();
  expect(activeSelections()).toHaveLength(2);
  expect(state.prepares).toEqual([]);
  state.state.blocked = false;
  await pollSelection();
  await expect.poll(() => state.prepares).toEqual(["b"]);
  expect(state.renders).toEqual(["b"]);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("cached ready playback continues while production is blocked and only resumes work after recovery", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c"], cached: ["a", "b"], missing: ["c"] });
  const refresh = async (blocked: boolean) => {
    await expect(async () => {
      const selected = page.waitForRequest(request => new URL(request.url()).pathname.endsWith("/selection"), { timeout: 1000 });
      const [request] = await Promise.all([selected, poll(page)]);
      const response = await request.response();
      expect(response).not.toBeNull();
      expect(!!(await response!.json()).production_block).toBe(blocked);
      await response!.finished();
      await page.clock.runFor(32);
    }).toPass({ timeout: 7000 });
  };
  state.state.blocked = true;
  await installStageClock(page); await open(page); await play(page); await refresh(true);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]);
  state.state.blocked = false; await refresh(false);
  await expect.poll(() => state.prepares).toEqual(["c"]);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
});

test("passed stories remain unheard, persistently completed stories stay suppressed only in their station", async ({ page, context }) => {
  // Three complete page loads and real media completions share this workflow.
  test.setTimeout(60_000);
  const state = await fixture(context); await open(page); await play(page); await page.getByRole("button", { name: "Next story", exact: true }).first().click(); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await finish(page);
  await expect(page.getByRole("heading", { name: "You've passed for now.", exact: true })).toBeVisible(); expect(state.accepted.map(value => value.value.segment_id)).toEqual(["b"]);
  await page.reload(); await play(page); await expect(page.locator(".current-story h2")).toHaveText("Fictional story A"); await finish(page); await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  await page.evaluate(() => localStorage.setItem("finalfm.station", "second")); await page.reload(); await expect(page.getByRole("heading", { name: "Second Station", exact: true })).toBeVisible(); await play(page);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A"); await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("an accepted completion with a lost response retries its same exact ID after reload and never replays it", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); state.state.lostReceipt = true; await open(page); await play(page); await finish(page);
  await expect(page.getByRole("button", { name: "Retry history sync", exact: true })).toBeVisible(); await expect.poll(async () => (await records(page)).length).toBe(1);
  const assertion = state.completed[0].value; state.state.offline = true; await page.reload(); await expect(page.getByRole("button", { name: "Retry history sync", exact: true })).toBeVisible();
  // Hold successful retries until the deliberate click finishes: an automatic
  // retry can otherwise acknowledge the receipt and detach its button mid-click.
  let release = () => {};
  state.state.completionGate = new Promise<void>(resolve => { release = resolve; });
  state.state.offline = false;
  try { await page.getByRole("button", { name: "Retry history sync", exact: true }).click(); } finally { release(); }
  await expect.poll(async () => (await records(page)).length).toBe(0);
  expect(state.accepted).toHaveLength(1); expect(state.completed.every(value => JSON.stringify(value.value) === JSON.stringify(assertion))).toBe(true); await page.getByRole("button", { name: "Start listening", exact: true }).click(); await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
});

test("a mismatched receipt remains visible and durable rather than discarding the exact completion", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); state.state.receiptMismatch = true; await open(page); await play(page); await finish(page);
  await expect(page.getByRole("alert").filter({ hasText: "receipt did not match" })).toBeVisible(); await expect.poll(async () => (await records(page)).length).toBe(1);
  const assertion = state.completed[0].value; await page.reload(); await expect(page.getByRole("alert").filter({ hasText: "exact completion is retained" })).toBeVisible(); expect(state.completed).toHaveLength(1);
  state.state.receiptMismatch = false; await page.getByRole("button", { name: "Retry history sync", exact: true }).click(); await expect.poll(async () => (await records(page)).length).toBe(0); expect(state.completed[1].value).toEqual(assertion);
});

test("two same-account tabs keep separate offline completions and acknowledgment removes only the accepted record", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); state.state.offline = true; await open(page);
  const other = await context.newPage(); await other.goto("/"); await expect(other.getByRole("heading", { name: "The AI Signal", exact: true })).toBeVisible();
  await play(page); await play(other); await finish(page); await finish(other);
  await expect.poll(async () => (await records(page)).length).toBe(2); const saved = await records(page); expect(new Set(saved.map(item => item.value.item.value.completion_id)).size).toBe(2);
  await other.close(); await page.reload(); state.state.offline = false; state.state.permittedCompletion = saved[0].value.item.value.completion_id; await page.getByRole("button", { name: "Retry history sync", exact: true }).click();
  await expect.poll(async () => (await records(page)).length).toBe(1); expect((await records(page))[0].value.item.value.completion_id).toBe(saved[1].value.item.value.completion_id);
  state.state.permittedCompletion = ""; await page.getByRole("button", { name: "Retry history sync", exact: true }).click(); await expect.poll(async () => (await records(page)).length).toBe(0); expect(new Set(state.accepted.map(value => value.value.completion_id)).size).toBe(2);
});

test("corrupt browser records are disclosed and retained; logout never sends another account's outbox", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); state.state.offline = true; await open(page); await play(page); await finish(page); await expect.poll(async () => (await records(page)).length).toBe(1);
  const saved = await records(page); await page.evaluate(() => localStorage.setItem("finalfm.completions.v1:account:account-a:listener-a:corrupt", "{broken")); await page.reload(); await expect(page.getByRole("button", { name: "Retry history sync", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click(); await page.getByRole("menuitem", { name: "Sign out", exact: true }).click(); await page.getByRole("button", { name: "Use an operator code", exact: true }).click(); await page.getByLabel("Operator code", { exact: true }).fill("b"); await page.getByRole("button", { name: "Sign in", exact: true }).click(); await expect(page.getByRole("button", { name: "Account: PaperMoon", exact: true })).toBeVisible();
  state.state.offline = false; await poll(page); expect(state.completed.filter(value => value.account === "b")).toEqual([]); expect((await records(page)).some(item => item.key === saved[0].key)).toBe(true);
  expect(await page.evaluate(() => localStorage.getItem("finalfm.completions.v1:account:account-a:listener-a:corrupt"))).toBe("{broken");
});

test("Playing requires actual media playback; blocked gestures never count as listening or complete", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a"] }); await open(page); await page.evaluate(() => { (window as Probe).blockStoryPlay = true; });
  await page.getByRole("button", { name: "Play", exact: true }).first().click(); await expectErrorMessage(page.getByRole("alert"), "Recording ready. Press play to listen."); await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0); expect(state.accepted).toEqual([]); expect(state.heartbeats).toEqual([]);
  await page.evaluate(() => { (window as Probe).blockStoryPlay = false; }); await page.getByRole("button", { name: "Play", exact: true }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.accepted).toEqual([]);
});

for (const action of ["stop", "next story"] as const) test(`a late recording resume rejection cannot replace ${action}`, async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a", "b"] }); await open(page); await play(page);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await page.evaluate(() => {
    const audio = (window as Probe).finiteStory!;
    const play = audio.play.bind(audio);
    audio.play = () => {
      audio.play = play;
      return new Promise<void>((_, reject) => {
        (window as Window & { rejectResume: () => void }).rejectResume = () => reject(new DOMException("Old resume failed", "AbortError"));
      });
    };
  });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await page.getByRole("button", { name: action === "stop" ? "Stop listening" : "Next story", exact: true }).first().click();
  if (action === "next story") {
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  }
  await page.evaluate(async () => {
    (window as Window & { rejectResume: () => void }).rejectResume();
    await Promise.resolve(); await Promise.resolve();
  });
  await expect(page.getByText("Old resume failed", { exact: true })).toHaveCount(0);
  if (action === "next story") await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  else await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  expect(state.accepted).toEqual([]); expect(state.errors).toEqual([]);
});

test("replaying a completed standalone allocates a new exact occurrence and stops again",async({page,context})=>{
  const state=await fixture(context);await open(page);await page.getByRole("button",{name:"Search stories",exact:true}).click();await page.getByRole("textbox",{name:"Search the story library"}).fill("story A");await page.locator(".library-story").getByRole("button",{name:"Listen",exact:true}).click();await expect(page).toHaveURL(/\/stories$/);await openSection(page,"Listen");await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await finish(page);await expect.poll(()=>state.accepted.length).toBe(1);
  await page.getByRole("button",{name:"Play",exact:true}).first().click();await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await finish(page);await expect.poll(()=>state.accepted.length).toBe(2);await expect(page.getByText("Now playing",{exact:true})).toHaveCount(0);await expect(page.getByRole("button",{name:"Play",exact:true}).first()).toBeVisible();
  expect(new Set(state.accepted.map(value=>value.value.completion_id)).size).toBe(2);expect(state.accepted.every(value=>value.value.segment_id==="a")).toBe(true);expect(state.renders).toEqual(["a"]);expect(state.prepares).toEqual([]);
});

test("deliberate played-story replay and Next after Stop start a new active station run",async({page,context})=>{
  const state=await fixture(context,{ids:["a"]});await open(page);await play(page);await finish(page);await expect(page.getByRole("heading",{name:"You're caught up.",exact:true})).toBeVisible();await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();
  await page.getByRole("button",{name:/^Already heard/}).click();await page.getByRole("button",{name:"Replay story: Fictional story A",exact:true}).click();await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await finish(page);await expect(page.getByRole("heading",{name:"You're caught up.",exact:true})).toBeVisible();await expect.poll(()=>state.accepted.length).toBe(2);expect(new Set(state.accepted.map(value=>value.value.completion_id)).size).toBe(2);
  await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();state.pools.set("ai-tech",["a","b"]);await page.getByRole("button",{name:"Next story",exact:true}).first().click();await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await finish(page);await expect(page.getByRole("heading",{name:"You're caught up.",exact:true})).toBeVisible();expect(state.accepted.map(value=>value.value.segment_id)).toEqual(["a","a","b"]);
});

test("a permanent completion rejection after a storage merge is retained once without an automatic retry loop",async({page,context})=>{
  const state=await fixture(context,{ids:["a"]});state.state.completionReject=true;let release=()=>{};state.state.completionGate=new Promise<void>(resolve=>{release=resolve;});await open(page);await play(page);await finish(page);await expect.poll(()=>state.completed.length).toBe(1);const saved=(await records(page))[0];
  await page.evaluate(({key})=>{const value=localStorage.getItem(key)!;window.dispatchEvent(new StorageEvent("storage",{key,newValue:value,storageArea:localStorage}));},{key:saved.key});release();await expect(page.getByRole("alert").filter({hasText:"association needs reconciliation"})).toBeVisible();await expect.poll(async()=>!!(await records(page))[0].value.item.error).toBe(true);
  await poll(page);expect(state.completed).toHaveLength(1);state.state.completionReject=false;state.state.completionGate=undefined;await page.getByRole("button",{name:"Retry history sync",exact:true}).click();await expect.poll(async()=>(await records(page)).length).toBe(0);expect(state.completed[1].value).toEqual(state.completed[0].value);
});

test("unavailable completion storage is visible while in-memory history retries its exact receipt",async({page,context})=>{
  const state=await fixture(context,{ids:["a"]});state.state.offline=true;await page.addInitScript(()=>{const write=Storage.prototype.setItem;Storage.prototype.setItem=function(key,value){if(key.startsWith("finalfm.completions.v1:"))throw new DOMException("Fixture storage unavailable","QuotaExceededError");return write.call(this,key,value);};});await open(page);await play(page);await finish(page);await expect(page.getByRole("alert").filter({hasText:"could not store your listening history"})).toBeVisible();expect(await records(page)).toEqual([]);
  const assertion=state.completed[0].value;state.state.offline=false;await page.getByRole("button",{name:"Retry history sync",exact:true}).click();await expect.poll(()=>state.accepted.length).toBe(1);expect(state.accepted[0].value).toEqual(assertion);expect(await records(page)).toEqual([]);
});

test("an incomplete incoming baseline discloses an unknown count without claiming the old backlog is new",async({page,context})=>{
  const state=await fixture(context);state.state.incompleteBaseline=true;await open(page);await expect(page.getByRole("navigation",{name:"Main navigation",exact:true}).getByRole("link",{name:"Stories New-story count unavailable",exact:true})).toBeVisible();await expect(page.getByRole("link",{name:/^Stories \d+ new/})).toHaveCount(0);expect(state.prepares).toEqual([]);expect(state.renders).toEqual([]);
});

test("reused legacy segments attribute sessions, completions, reports and Host segue paths to the exact listening station",async({page,context})=>{
  // Scheduled display polls must not overlap the exact-publication read count.
  await freezeClock(page);
  const state=await fixture(context,{cached:["a","b"]});state.pools.set("second",["a","b"]);await page.addInitScript(()=>localStorage.setItem("finalfm.station","second"));await page.goto("/");await expect(page.getByRole("heading",{name:"Second Station",exact:true})).toBeVisible();await openAccountPage(page,"Preferences");await page.getByRole("radio",{name:/^Host segue/}).check();await openSection(page,"Listen");await play(page);
  await expect.poll(()=>state.heartbeats.length).toBeGreaterThan(0);expect(state.heartbeats.every(value=>value.station_id==="second")).toBe(true);await expect.poll(()=>state.requests.some(value=>value.path==="/v1/channels/second/transitions/a/b/0/audio")).toBe(true);expect(state.requests.some(value=>value.path.startsWith("/v1/channels/ai-tech/transitions/"))).toBe(false);
  await page.getByRole("button",{name:"Transcript & sources",exact:true}).click();await page.getByRole("button",{name:"Report a problem",exact:true}).click();
  const report = page.getByRole("dialog", { name: "Report a problem or idea", exact: true });
  await report.getByLabel("What happened?", { exact: true }).fill("A fictional concern about this exact station recording.");
  await report.getByRole("button", { name: "Send report", exact: true }).click();
  const receipt = page.getByRole("dialog", { name: "Thanks. We have your report.", exact: true });
  await expect(receipt.getByRole("status")).toContainText("Report received");
  expect(state.reports).toHaveLength(1);
  expect(state.reports[0]).toMatchObject({ station_id: "second", segment_id: "a", publication_id: state.finite.coverage("second", segment("a")).publication_id });
  expect(state.requests.some(value => value.path.endsWith("/feedback"))).toBe(false);
  await page.keyboard.press("Escape");await expect(receipt).toHaveCount(0);await page.keyboard.press("Escape");await expect(page.getByRole("dialog")).toHaveCount(0);await finish(page);await expect.poll(()=>state.accepted.length).toBe(1);expect(state.accepted[0].value.station_id).toBe("second");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await page.waitForTimeout(500);const current=state.finite.coverage("second",segment("b"));expect(state.selections.filter(value=>value.value.active_publication_id===current.publication_id)).toHaveLength(1);
  await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();expect(state.heartbeats.every(value=>value.station_id==="second")).toBe(true);
  await page.getByRole("button",{name:"Search stories",exact:true}).click();await page.getByRole("textbox",{name:"Search the story library"}).fill("story A");await page.locator(".library-story").getByRole("button",{name:"Listen",exact:true}).click();await expect(page).toHaveURL(/\/stories$/);await openSection(page,"Listen");await expect(page.getByText("Now playing",{exact:true})).toBeVisible();await expect(page.getByRole("heading",{name:"Second Station",exact:true})).toBeVisible();
  expect(state.requests.some(value=>value.path==="/v1/listeners/listener-a/stations/second/segments/a/coverage")).toBe(true);expect(state.requests.some(value=>value.path.startsWith("/v1/listeners/listener-a/stations/ai-tech/segments/"))).toBe(false);await finish(page);await expect.poll(()=>state.accepted.length).toBe(2);expect(state.accepted.every(value=>value.value.station_id==="second")).toBe(true);expect(state.heartbeats.every(value=>value.station_id==="second")).toBe(true);await expect(page.getByText("Now playing",{exact:true})).toHaveCount(0);
});

for (const viewport of [{ name: "desktop-light", width: 1440, height: 900, theme: "light" as const }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" as const }]) {
  test(`${viewport.name} waiting, reporting failure and blocked states stay inside the viewport`, async ({ page, context }, testInfo) => {
    await page.setViewportSize(viewport); const state = await fixture(context, { ids: ["a"], theme: viewport.theme }); await open(page); await play(page); await finish(page); await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`finite-${viewport.name}-waiting.png`) });
    state.state.reportingUnavailable = true; await poll(page); await expect(page.getByRole("heading", { name: "Reporting is unavailable.", exact: true })).toBeVisible(); await page.screenshot({ path: testInfo.outputPath(`finite-${viewport.name}-reporting.png`) });
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); state.state.reportingUnavailable = false; state.pools.set("ai-tech", ["b", "a"]); state.state.blocked = true; await poll(page); await playBlocked(page);
    await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toBeVisible(); await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true); await page.screenshot({ path: testInfo.outputPath(`finite-${viewport.name}-blocked.png`) });
  });
}
async function playBlocked(page: Page) { await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click(); }

test("two successors start preparation when playback starts, before the media clock advances", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "d"], cached: ["a"], missing: ["b", "c", "d"] });
  await installStageClock(page); await open(page);
  expect(state.prepares).toEqual([]);
  await play(page);
  await expect.poll(() => [...state.prepares].sort()).toEqual(["b", "c"]);
  await expect.poll(() => [...state.renders].sort()).toEqual(["b", "c"]);
  expect(await page.evaluate(() => (window as Probe).finiteStory!.currentTime)).toBe(0);
  expect(state.scripts.has("d")).toBe(false);
  // Readiness polls and pause/resume preserve the same occurrence's allowance;
  // successful B/C production cannot automatically refill its slots with D.
  await poll(page); await poll(page);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await poll(page);
  expect([...state.prepares].sort()).toEqual(["b", "c"]); expect(state.scripts.has("d")).toBe(false);
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

for (const pendingSecond of [false, true]) test(`lookahead immediately prepares a changed selection while hidden${pendingSecond ? ", despite a pending second preparation" : ""}, without waiting for a display poll`, async ({ page, context }) => {
  const state = await fixture(context, { ids: pendingSecond ? ["a", "b", "d"] : ["a", "b"], cached: ["a"], missing: ["b", "c", "d"] });
  let release = () => {};
  state.state.prepareGates.set("d", new Promise<void>(resolve => { release = resolve; }));
  const displaced = state.finite.coverage("ai-tech", segment("b")).coverage_id;
  let changes = 0;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    if (route.request().postDataJSON().expected_coverage_id !== displaced) return route.fallback();
    changes++; state.pools.set("ai-tech", pendingSecond ? ["a", "c", "d"] : ["a", "c"]);
    await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "selection_changed", message: "The storyline now supplies a different exact conversation." }) });
  });
  await installStageClock(page); await open(page);
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, get: () => true }));
  await play(page);
  try {
    await expect.poll(() => state.renders).toEqual(["c"]);
    expect(changes).toBe(1); expect(state.prepares.filter(id => id === "c")).toEqual(["c"]);
    expect(await page.evaluate(() => (window as Probe).finiteStory!.currentTime)).toBe(0);
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
    expect(state.accepted).toEqual([]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    expect(state.errors).toEqual([]);
  } finally { release(); }
});

for (const action of ["Pause", "Stop listening", "station change"] as const) test(`${action} cancels both preparation waits and fences their late results`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "d"], cached: ["a"], missing: ["b", "c", "d"] });
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  state.state.prepareGates.set("b", gate); state.state.prepareGates.set("c", gate);
  const canceled: string[] = [];
  page.on("requestfailed", request => { if (new URL(request.url()).pathname.endsWith("/ai-tech/prepare")) canceled.push(request.postDataJSON().expected_coverage_id); });
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => [...state.prepares].sort()).toEqual(["b", "c"]);
  try {
    if (action === "station change") {
      await openSection(page, "Stations"); await openStation(page, "Second Station");
      await page.getByRole("button", { name: "Listen now", exact: true }).click();
      await expect(page.getByRole("heading", { name: "Second Station", exact: true })).toBeVisible();
    } else await page.getByRole("button", { name: action, exact: true }).first().click();
    await expect.poll(() => new Set(canceled).size).toBe(2);
    release(); await expect.poll(() => [...state.renders].sort()).toEqual(["b", "c"]);
    await page.clock.fastForward(120_000);
    expect([...state.prepares].sort()).toEqual(["b", "c"]);
    expect(state.accepted.some(value => ["b", "c"].includes(value.value.segment_id))).toBe(false);
    if (action === "station change") {
      expect(state.accepted.every(value => value.value.station_id === "second")).toBe(true);
      await expect(page.getByRole("heading", { name: "Second Station", exact: true })).toBeVisible();
    } else {
      await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
      expect(state.accepted).toEqual([]);
    }
    expect(state.errors).toEqual([]);
  } finally { release(); }
});

test("budget refusal during lookahead preserves playback, stops retries, and recovers through a read-only poll", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a"], missing: ["b"] });
  const pattern = "**/v1/listeners/*/stations/ai-tech/prepare";
  let refusals = 0;
  const deny = async (route: Route) => {
    refusals++; state.state.blocked = true;
    await route.fulfill({ status: 429, contentType: "application/json", body: JSON.stringify({ error: "allowance_exhausted", message: "The station's recording allowance is used for now." }) });
  };
  await page.route(pattern, deny);
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => refusals).toBe(1);
  await poll(page); await page.clock.fastForward(10_000);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(refusals).toBe(1); expect(state.renders).toEqual([]); expect(state.accepted).toEqual([]);
  await page.unroute(pattern, deny);
  state.state.blocked = false; await poll(page);
  await expect.poll(() => state.prepares).toEqual(["b"]);
  expect(state.renders).toEqual(["b"]);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(state.errors).toEqual([]);
});

test("an injected arrival plays next and retained preparations follow without new writing", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c"], cached: ["a"], missing: ["b", "c", "d"] });
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => [...state.renders].sort()).toEqual(["b", "c"]);
  state.pools.set("ai-tech", ["a", "b", "c", "d"]); await poll(page);
  await expect.poll(() => state.renders.includes("d")).toBe(true);
  // Production dispatch alone is not a confirmed handoff. Its completed
  // readiness refresh must select and warm D while A is still playing.
  await expect.poll(() => page.evaluate(() => {
    const probe = window as Probe;
    return probe.finiteAudio.some(audio => probe.recordingSource(audio.src).includes("/segments/d/audio") && audio.readyState >= 3);
  })).toBe(true);
  state.state.readDelayMillis = 150;
  await finishStageBoundary(page, "a", "d");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story D");
  state.pools.set("ai-tech", ["c", "b", "d", "a"]); await poll(page);
  await finishStageBoundary(page, "d", "b");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await finishStageBoundary(page, "b", "c");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story C");
  await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["a", "d", "b"]);
  expect([...state.prepares].sort()).toEqual(["b", "c", "d"]); expect([...state.renders].sort()).toEqual(["b", "c", "d"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("a displaced preparation stays ordered outside a small lineup batch", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b", "c", "e"], cached: ["a"], missing: ["b", "c", "d", "e"], batchSize: 1 });
  await installStageClock(page); await open(page); await play(page);
  await expect.poll(() => [...state.renders].sort()).toEqual(["b", "c"]);
  state.pools.set("ai-tech", ["e", "c", "b", "d", "a"]); await poll(page);
  await expect.poll(() => state.renders.includes("d")).toBe(true);
  // Production dispatch alone is not a confirmed handoff. Its completed
  // readiness refresh must select and warm D while A is still playing.
  await expect.poll(() => page.evaluate(() => {
    const probe = window as Probe;
    return probe.finiteAudio.some(audio => probe.recordingSource(audio.src).includes("/segments/d/audio") && audio.readyState >= 3);
  })).toBe(true);
  expect(state.scripts.has("e")).toBe(false);
  state.state.readDelayMillis = 150;
  await finishStageBoundary(page, "a", "d");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story D");
  const retained = state.finite.coverage("ai-tech", segment("c")).coverage_id, active = state.finite.coverage("ai-tech", segment("d")).publication_id;
  await expect.poll(() => state.selections.some(value => value.value.active_publication_id === active && value.value.prepared_coverage_ids?.includes(retained))).toBe(true);
  // D is a new playback occurrence, so it may prepare E while the retained
  // ready B/C recordings keep their place in the next listening order.
  await finishStageBoundary(page, "d", "b");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await finishStageBoundary(page, "b", "c");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story C");
  await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["a", "d", "b"]);
  expect([...state.prepares].filter(id => ["b", "c", "d"].includes(id)).sort()).toEqual(["b", "c", "d"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["dark", "light"] as const) test(`rate-limited voicing holds and retries on ${viewport.name} in ${theme}`, async ({ page, context }, testInfo) => {
  await page.setViewportSize(viewport);
  const state = await fixture(context, { ids: ["a", "b"], cached: ["a"], missing: ["b"], theme }); state.state.rateLimitedVoicing = 3;
  await freezeClock(page); await open(page); await play(page);
  await expect.poll(() => state.prepares).toEqual(["b"]); await waitForRetry(page, 9000);
  await finish(page); await expect.poll(() => state.prepares).toEqual(["b", "b"]); await waitForRetry(page, 9000);
  const card = preparing(page);
  await expect(card.getByRole("heading", { name: "Fictional story B", exact: true })).toBeVisible();
  await expect(card.getByText(preparationCopy, { exact: true })).toBeVisible();
  // The script is saved and only its recording is pending.
  await expect(card.locator('[aria-current="step"]')).toHaveText("Recording");
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.screenshot({ path: join(process.env.FINALFM_PREPARE_AHEAD_CAPTURE_DIR || testInfo.outputDir, `hold-${viewport.name}-${theme}.png`) });
  await page.clock.fastForward(8999); expect(state.prepares).toEqual(["b", "b"]);
  await page.clock.fastForward(1); await expect.poll(() => state.prepares.length).toBe(3); await waitForRetry(page, 9000);
  await page.clock.fastForward(9000); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  expect(state.renders).toEqual(["b"]); expect(await page.evaluate(() => (window as Probe).finiteUnavailable)).toBe(false);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

test("rate-limited writing honors the bounded Retry-After header through a held boundary", async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b"], cached: ["a"], missing: ["b"] }); state.state.rateLimitedWriting = 2;
  await freezeClock(page); await open(page); await play(page);
  await expect.poll(() => state.prepares).toEqual(["b"]); await waitForRetry(page, 300_000);
  expect(state.scripts.has("b")).toBe(false);
  await finish(page); await expect.poll(() => state.prepares).toEqual(["b", "b"]); await waitForRetry(page, 300_000);
  await expect(preparing(page).getByText(preparationCopy, { exact: true })).toBeVisible();
  await expect(preparing(page).locator('[aria-current="step"]')).toHaveText("Writing");
  await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toHaveCount(0);
  await page.clock.fastForward(299_999); expect(state.prepares).toEqual(["b", "b"]);
  await page.clock.fastForward(1); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); expect(state.renders).toEqual(["b"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); expect(state.errors).toEqual([]);
});

for (const cancel of [false, true]) test(`a dropped boundary selection ${cancel ? "stays canceled after Stop" : "recovers without a pause/play gesture"}`, async ({ page, context }) => {
  const state = await fixture(context, { ids: ["a", "b"], cached: ["a", "b"] });
  await open(page); await play(page);
  await expect.poll(() => state.requests.some(value => value.path === "/v1/segments/b" && value.method === "GET")).toBe(true);
  await expect.poll(() => page.evaluate(() => {
    const probe = window as Probe;
    return probe.finiteAudio.some(audio => probe.recordingSource(audio.src).includes("/segments/b/audio") && audio.readyState >= 3);
  })).toBe(true);
  let failed = 0, resumed = 0, offline = true;
  await page.route("**/v1/listeners/*/stations/ai-tech/selection", async route => {
    if (offline) { failed++; await route.abort("internetdisconnected"); }
    else { resumed++; await route.fallback(); }
  });
  await finish(page);
  await expect.poll(() => failed).toBeGreaterThan(0);
  await expect.poll(() => state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
  // Confirmed bytes continue before fresh selection can recover. Network
  // recovery is no longer a prerequisite for the next story's first audio.
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(resumed).toBe(0);
  await expect(page.getByRole("button", { name: "Stop listening", exact: true }).first()).toBeVisible();
  if (cancel) await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  offline = false;
  if (cancel) {
    // A stopped station can still refresh its read-only display after focus.
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect.poll(() => resumed).toBeGreaterThan(0);
    await page.waitForTimeout(3500);
    await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
    await expect.poll(() => page.evaluate(() => { const audio = (window as Probe).finiteStory; return !audio || audio.paused || audio.ended; })).toBe(true);
  } else {
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  }
  expect(state.accepted.map(value => value.value.segment_id)).toEqual(["a"]);
  expect(state.renders).toEqual([]); expect(state.errors).toEqual([]);
});

test("an initial preview committed during Start listening cannot displace the first story", async ({ page, context }) => {
  const state = await fixture(context, { cached: ["a", "b"] });
  await installStageClock(page);
  await page.addInitScript(() => {
    const probe = window as Window & { previewStartCount: number };
    probe.previewStartCount = 0;
    let previewConsumed = false;
    const json = Response.prototype.json;
    Response.prototype.json = async function() {
      const value = await json.call(this);
      if (new URL(this.url).pathname === "/v1/segments/a") previewConsumed = true;
      return value;
    };
    // The browser schedules preview rendering and its passive adoption in
    // separate message callbacks. Insert one user click at that boundary.
    const message = Object.getOwnPropertyDescriptor(MessagePort.prototype, "onmessage")!;
    Object.defineProperty(MessagePort.prototype, "onmessage", {
      ...message,
      set(callback: ((event: MessageEvent) => void) | null) {
        message.set!.call(this, callback && ((event: MessageEvent) => {
          callback.call(this, event);
          if (!previewConsumed || probe.previewStartCount) return;
          const button = [...document.querySelectorAll("button")].find(button => button.textContent?.trim() === "Start listening");
          if (button && !button.disabled) { probe.previewStartCount++; button.click(); }
        }));
      },
    });
  });
  let release = () => {};
  const initialPreview = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/segments/a", async route => { await initialPreview; await route.fallback(); });
  try {
    await open(page);
    await expect(page.getByRole("button", { name: "Start listening", exact: true })).toBeEnabled();
    release();
    await expect.poll(() => page.evaluate(() => (window as Window & { previewStartCount: number }).previewStartCount)).toBe(1);
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect(page.locator(".current-story h2")).toHaveText("Fictional story A");
    await expect.poll(() => page.evaluate(() => (window as Window & { stageAudio: HTMLAudioElement[] }).stageAudio.some(audio =>
      (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/segments/a/audio") && !audio.paused && !audio.ended,
    ))).toBe(true);
    expect(state.selections[1].value.active_publication_id).toBeUndefined();
    expect(state.completed).toEqual([]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
    expect(state.errors).toEqual([]);
  } finally { release(); }
});
