import { existingOnboarding } from "./fixtures/onboarding";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import type { ListeningHeartbeat, ListeningSkip, ListeningWait, ListenerInsights, ListenerPreferences } from "../src/lib/listener-api";
import type { VoiceMap } from "../src/lib/voice-levels";
import type { Article, Segment } from "../src/lib/api";
import { PLAYER_STYLE_IDS, type ListenerPlayerStyle, type PlayerStyle, type TransitionStyle } from "../src/lib/models";
import { FiniteFixture } from "./fixtures/finite-listening";
import { openAccountPage, openSection } from "./fixtures/navigation";
import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";
import { finishStageBoundary, finishStageStory, installStageClock, stagePosition, type StageProbe } from "./fixtures/listen-stage";
import { storyHue } from "../src/lib/story-hues";
import type { PublicRecording } from "../src/lib/public-listening";
import { enablePlayerStyles } from "./fixtures/player-styles";

const stamp = "2026-10-02T12:00:00Z";
const hosts = [
  { id: "mara", name: "Mara", role: "anchor", voice: "marin", personality: "Clear." },
  { id: "jules", name: "Jules", role: "co-host", voice: "cedar", personality: "Curious." },
];
const station = { id: "ai-tech", name: "The AI Signal", description: "Fictional station.", labels: ["AI", "Technology"], hosts, settings_version: 1, owner_id: "system", visibility: "public" };
const segment: Segment = { id: "listener-alpha", story_id: "listener-story", story_version: 1, title: "A fictional listening story", mode: "new", hosts, turns: [{ host_id: "mara", text: "Fictional evidence.", kind: "fact", source_ids: [] }, { host_id: "jules", text: "A fictional follow-up question?", kind: "question", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: 60, writer: "fixture", review: "model-reviewed", channel_id: station.id };
const story = { id: segment.story_id, title: segment.title, summary: "A fictional fixture.", version: 1, latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false, labels: ["AI"], sources: [], latest_segment_id: segment.id };
const show = { id: "listener-show", channel_id: station.id, hosts, created_at: stamp, writer: "fixture", items: [{ position: 0, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: "new", breaking: false, bridge_after: [] }] };

type MotionProbe = RecordingSourcesProbe & { motionAudio: HTMLAudioElement[] };
async function watchAudio(page: Page) {
  await installRecordingSources(page);
  await page.addInitScript(() => {
    const probe = window as MotionProbe;
    probe.motionAudio = [];
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) { super(src); probe.motionAudio.push(this); }
    };
  });
}
async function audioEvent(page: Page, name: string) {
  await page.evaluate(({ id, name }) => {
    const audio = ((window as MotionProbe).motionAudio || (window as StageProbe).stageAudio).find(audio => (window as RecordingSourcesProbe).recordingSource(audio.src).includes(`/segments/${id}/audio`))!;
    audio.dispatchEvent(new Event(name));
  }, { id: segment.id, name });
}

function silence(seconds: number) {
  const size = seconds * 8000 * 2;
  const data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28);
  data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40);
  return data;
}

async function fixture(page: Page, options: { insightsError?: boolean; audioGate?: Promise<void>; segmentAudioGates?: Record<string, Promise<void>>; voiceMap?: VoiceMap; segments?: Segment[]; transitionStyle?: "cue" | "host"; hostGap?: number; deviceSpeech?: boolean; playerStyle?: ListenerPlayerStyle; stationStyle?: PlayerStyle; lostSkipReceipts?: number; lostWaitReceipts?: number; registrationGate?: Promise<void>; editable?: boolean } = {}) {
  const segments = options.segments || [segment];
  const tuned = { ...station, ...(options.stationStyle ? { player_style: options.stationStyle } : {}), ...(options.editable ? { owned: true, can_edit: true } : {}) };
  const queue = () => ({ ...show, items: segments.map((value, position) => ({ ...show.items[0], position, segment_id: value.id, story_id: value.story_id, title: value.title, mode: value.mode })) });
  const preferences: Omit<ListenerPreferences, "transition_style"> & { transition_style: TransitionStyle | "cue" } = { version: 1, favorite_station_ids: [station.id], playback_rate: 1, volume: .8, transition_style: options.transitionStyle || "cue", player_style: options.playerStyle || "station" };
  const report: ListenerInsights = {
    listener_id: "browser", tracking_started_at: stamp, from: stamp, to: stamp, days: 30,
    total: { listened_ms: 240000, sessions: 2, finished_stories: 1, completed_recordings: 2, active_days: 2 },
    stations: [{ station_id: station.id, station_name: station.name, listened_ms: 240000, sessions: 2, finished_stories: 1 }],
    daily: [{ date: "2026-10-01", listened_ms: 60000, sessions: 1, finished_stories: 0 }, { date: "2026-10-02", listened_ms: 180000, sessions: 1, finished_stories: 1 }],
    recent: [{ segment_id: "old-recording", story_id: "old-story", title: "An older completed story", completed_at: stamp, station_id: null, station_name: "", listened_ms: null }, { segment_id: segment.id, story_id: story.id, title: story.title, completed_at: stamp, station_id: station.id, station_name: station.name, listened_ms: 240000 }],
    history_without_listening_time: 1,
  };
  const patches: Record<string, unknown>[] = [];
  const heartbeats: { id: string; body: ListeningHeartbeat; actor: string }[] = [];
  const skips = new Map<string, ListeningSkip>();
  const waits = new Map<string, ListeningWait>();
  const completed: string[] = [];
  const rendered: string[] = [];
  const prepared: string[] = [];
  const voiceMaps: string[] = [];
  const finite = new FiniteFixture(stamp);
  const audioReady = new Set<string>();
  await page.route("**/v1/**", async route => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path === "/v1/auth/session") return json({ mode: "local", authenticated: false });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json([tuned]);
    if (path === "/v1/channels/ai-tech") return json(tuned);
    if (path === "/v1/capabilities") return json({ ai_generated: !options.deviceSpeech, recorded_audio: !options.deviceSpeech, text: { name: "fixture", model: "fictional", mode: options.deviceSpeech ? "preview" : "generated" }, speech: { name: "fixture", model: "fictional", mode: options.deviceSpeech ? "preview" : "generated" }, memory: "local" });
    if (path === "/v1/sources" || path === "/v1/topics") return json([]);
    if (path.endsWith("/news/status") || path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path === "/v1/stories") return json(segments.map(value => ({ ...story, id: value.story_id, title: value.title, latest_segment_id: value.id })));
    if (path === `/v1/stories/${story.id}`) return json({ story, versions: [story], segments: [segment] });
    if (path === "/v1/channels/ai-tech/show" || path === "/v1/shows/listener-show") return json(queue());
    const selectedSegment = segments.find(value => path === `/v1/segments/${value.id}`);
    if (selectedSegment) return json(selectedSegment);
    const listener = path.match(/^\/v1\/listeners\/([^/]+)\//)?.[1];
    const stationRoute = path.match(/^\/v1\/listeners\/[^/]+\/stations\/([^/]+)\/(.+)$/);
    if (stationRoute?.[1] === station.id) {
      const endpoint = stationRoute[2];
      if (endpoint === "selection") return json(finite.selection(listener!, station.id, segments.map(value => finite.candidate(station.id, value, { audio: audioReady.has(value.id) })), request.postDataJSON()));
      if (endpoint === "prepare") {
        const body = request.postDataJSON();
        const value = segments.find(value => finite.coverage(station.id, value).coverage_id === body.expected_coverage_id)!;
        expect(value).toBeTruthy();
        prepared.push(station.id);
        rendered.push(`/v1/segments/${value.id}/audio`);
        await (options.segmentAudioGates?.[value.id] || options.audioGate);
        audioReady.add(value.id);
        return json(finite.prepared(station.id, value, queue()));
      }
      const covered = segments.find(value => endpoint === `segments/${value.id}/coverage`);
      if (covered) return json(finite.coverage(station.id, covered));
    }
    if (path.endsWith("/preferences")) {
      if (request.method() === "PATCH") {
        const patch = request.postDataJSON();
        patches.push(patch);
        Object.assign(preferences, patch, { version: preferences.version + 1 });
      }
      return json(preferences);
    }
    if (path.endsWith("/insights")) return options.insightsError ? json({ error: "unavailable", message: "Listening activity is temporarily unavailable." }, 503) : json({ ...report, days: Number(url.searchParams.get("days")) });
    if (path.includes("/sessions/")) {
      const body: ListeningHeartbeat = request.postDataJSON();
      heartbeats.push({ id: path.split("/").at(-1)!, body, actor: request.headers()["x-finalfm-listener"] });
      // Model the server's first-skip receipt, including a lost response after
      // persistence, so a retry must retain the exact session and event.
      const events = body.skips || [];
      for (const skip of events) {
        expect(body.segments.some(segment => segment.segment_id === skip.segment_id)).toBe(true);
        const key = `${listener}:${path.split("/").at(-1)}:${skip.segment_id}`;
        if (!skips.has(key)) skips.set(key, skip);
      }
      expect((body.waits || []).length).toBeLessThanOrEqual(50);
      for (const wait of body.waits || []) {
        expect(["start", "between"]).toContain(wait.kind);
        expect(Number.isInteger(wait.ms) && wait.ms >= 0 && wait.ms <= 7_200_000).toBe(true);
        expect(body.segments.some(segment => segment.segment_id === wait.segment_id)).toBe(true);
        const key = `${listener}:${path.split("/").at(-1)}:${wait.kind}:${wait.segment_id}`;
        if (!waits.has(key)) waits.set(key, wait);
      }
      if (events.length && options.lostSkipReceipts) { options.lostSkipReceipts--; return route.abort("failed"); }
      if (body.waits?.length && options.lostWaitReceipts) { options.lostWaitReceipts--; return route.abort("failed"); }
      if (!body.ended && body.listened_ms === 0) await options.registrationGate;
      return json({ session_id: path.split("/").at(-1), station_id: body.station_id, started_at: stamp, updated_at: stamp, listened_ms: body.listened_ms, ended: body.ended });
    }
    if (path.endsWith("/completed")) {
      const body = request.postDataJSON(), value = segments.find(value => value.id === body.segment_id)!;
      const result = finite.complete(listener!, body, finite.coverage(station.id, value));
      if (result.first) completed.push(value.id);
      return json(result.receipt);
    }
    if (path.endsWith("/voice-map")) {
      voiceMaps.push(`${path}${url.search}`);
      return options.voiceMap ? json(options.voiceMap) : json({ error: "recording_not_ready", message: "Not recorded." }, 409);
    }
    if (path.endsWith("/audio")) {
      const id = path.match(/\/segments\/([^/]+)\/audio$/)?.[1], transition = path.includes("/transitions/");
      if (request.method() === "HEAD") return route.fulfill({ status: transition ? options.hostGap ? 200 : 409 : audioReady.has(id!) ? 200 : 409 });
      if (request.method() === "POST") { rendered.push(path); await options.audioGate; if (id) audioReady.add(id); return json({ url: path, audio: { duration_seconds: transition ? options.hostGap || 3.5 : 60 } }); }
      const data = silence(transition ? options.hostGap || 3.5 : 60);
      const range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) {
        const start = Number(range[1]);
        const end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1);
        return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) });
      }
      return route.fulfill({ status: 200, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes" }, body: data });
    }
    return json({ error: "unhandled_fixture", path }, 404);
  });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
  return { preferences, report, patches, heartbeats, skips, waits, completed, rendered, prepared, voiceMaps, options };
}

const skipEvents = (state: Awaited<ReturnType<typeof fixture>>) => state.heartbeats.flatMap(heartbeat =>
  (heartbeat.body.skips || []).map(skip => ({ id: heartbeat.id, ...skip })),
);

test("playback waits carry press-to-first-audio once, excluding later buffering and seeking", async ({ page }) => {
  await installStageClock(page);
  await page.clock.resume();
  let releaseAudio!: () => void;
  const state = await fixture(page, { audioGate: new Promise<void>(resolve => { releaseAudio = resolve; }) });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.prepared.length).toBe(1);
  await page.clock.runFor(2500);
  expect(state.heartbeats).toEqual([]);
  releaseAudio();
  await expect.poll(() => state.heartbeats.some(value => value.body.waits?.length)).toBe(true);
  const first = state.heartbeats.find(value => value.body.waits?.length)!;
  expect(first.body.waits).toEqual([{ kind: "start", ms: 2500, segment_id: segment.id }]);
  expect(first.body.segments).toEqual([{ segment_id: segment.id, listened_ms: 0 }]);
  await audioEvent(page, "waiting");
  await page.clock.fastForward(3000);
  await audioEvent(page, "playing");
  await audioEvent(page, "seeking");
  await page.clock.fastForward(2000);
  await audioEvent(page, "playing");
  await page.clock.fastForward(5000);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.some(value => value.body.ended)).toBe(true);
  expect(state.heartbeats.flatMap(value => value.body.waits || [])).toEqual(first.body.waits);
});

test("playback waits exclude a user pause during first-story preparation", async ({ page }) => {
  await installStageClock(page); await page.clock.resume();
  let releaseAudio!: () => void;
  const state = await fixture(page, { audioGate: new Promise<void>(resolve => { releaseAudio = resolve; }) });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.prepared.length).toBe(1);
  await page.clock.runFor(1500);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await page.clock.runFor(5000);
  expect(state.heartbeats).toEqual([]);
  await page.getByRole("button", { name: "Resume listening", exact: true }).click();
  await expect.poll(() => state.prepared.length).toBe(2);
  await page.clock.runFor(700); releaseAudio();
  await expect.poll(() => state.heartbeats.some(value => value.body.waits?.length)).toBe(true);
  expect([...state.waits.values()]).toEqual([{ kind: "start", ms: 2200, segment_id: segment.id }]);
});

test("playback waits exclude a buffered audition started while an empty station is waiting", async ({ page }) => {
  await installStageClock(page); await page.clock.resume();
  const segments: Segment[] = [];
  let releaseAudio!: () => void;
  const state = await fixture(page, { segments, editable: true, audioGate: new Promise<void>(resolve => { releaseAudio = resolve; }) });
  await page.route("**/v1/voices", route => route.fulfill({ json: {
    auditions_available: true, voices: hosts.map(host => ({ id: host.voice, name: host.name, description: "Fixture voice" })),
  } }));
  await page.route("**/v1/channels/ai-tech/voice-auditions", route => route.fulfill({ json: {
    url: "/v1/voice-auditions/listener-sample/audio", hosts, turns: [], description: "Human-scripted fixture audition",
  } }));
  await page.goto("/stations/ai-tech/studio/hosts");
  await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  await page.getByRole("button", { name: "Preview Mara", exact: true }).click();
  const audition = page.getByLabel("Voice audition", { exact: true });
  await expect.poll(() => audition.evaluate((audio: HTMLAudioElement) => audio.readyState >= 3 && !audio.paused)).toBe(true);
  await audition.evaluate((audio: HTMLAudioElement) => audio.pause());
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Listen now", exact: true }).click();
  await expect(page.getByRole("button", { name: "Listening", exact: true })).toBeVisible();
  await page.clock.runFor(1000);
  // Replay the buffered sample so the media play handshake runs in waiting,
  // rather than relying on the initial preview request while the player is idle.
  await audition.evaluate((audio: HTMLAudioElement) => audio.play());
  await expect(page.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
  await page.clock.fastForward(6000);
  segments.push(segment);
  expect(state.heartbeats).toEqual([]);
  expect(state.prepared).toEqual([]);
  await audition.evaluate((audio: HTMLAudioElement) => audio.pause());
  await page.getByRole("button", { name: "Resume", exact: true }).click();
  await expect.poll(() => state.prepared.length).toBe(1);
  await page.clock.runFor(700); releaseAudio();
  await expect.poll(() => state.waits.size).toBe(1);
  expect([...state.waits.values()]).toEqual([{ kind: "start", ms: 1700, segment_id: segment.id }]);
  expect(state.completed).toEqual([]);
});

test("older servers accept listening totals after one retry without waits", async ({ page }) => {
  await installStageClock(page); await page.clock.resume();
  const state = await fixture(page);
  const attempts: { id: string; body: ListeningHeartbeat }[] = [];
  await page.route("**/v1/listeners/*/sessions/*", route => {
    const body: ListeningHeartbeat = route.request().postDataJSON();
    attempts.push({ id: new URL(route.request().url()).pathname.split("/").at(-1)!, body });
    if ("waits" in body) return route.fulfill({ status: 400, json: { error: "invalid_json", message: "Unknown waits field." } });
    return route.fallback();
  });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  expect(attempts[0].body.waits).toEqual([{ kind: "start", ms: 0, segment_id: segment.id }]);
  const { waits, ...withoutWaits } = attempts[0].body;
  expect(waits).toHaveLength(1);
  expect(attempts[1]).toEqual({ id: attempts[0].id, body: withoutWaits });
  await page.clock.fastForward(6200);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.some(value => value.body.ended)).toBe(true);
  expect(state.heartbeats.at(-1)!.body.listened_ms).toBe(6200);
  expect(new Set(attempts.map(value => value.id)).size).toBe(1);
  expect(attempts.slice(1).every(value => !("waits" in value.body))).toBe(true);
});

for (const code of ["invalid_json", "invalid_listening"] as const) test(`invalid_json fallback is bounded and preserves failures for ${code}`, async ({ page }) => {
  await installStageClock(page); await page.clock.resume();
  const state = await fixture(page);
  const attempts: ListeningHeartbeat[] = [];
  let reject = true;
  await page.route("**/v1/listeners/*/sessions/*", route => {
    attempts.push(route.request().postDataJSON());
    return reject ? route.fulfill({ status: 400, json: { error: code, message: "Heartbeat rejected by fixture." } }) : route.fallback();
  });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Heartbeat rejected by fixture.", { exact: false })).toBeVisible();
  expect(attempts).toHaveLength(code === "invalid_json" ? 2 : 1);
  expect(attempts[0].waits).toHaveLength(1);
  if (code === "invalid_json") expect(attempts[1]).not.toHaveProperty("waits");
  expect(state.heartbeats).toEqual([]);
  reject = false;
  await page.clock.runFor(2001);
  await expect.poll(() => state.waits.size).toBe(1);
  expect([...state.waits.values()]).toEqual(attempts[0].waits);
});

test("playback waits after a skip survive failed receipts, retry and the final keepalive", async ({ page }) => {
  test.setTimeout(60_000);
  await installStageClock(page); await page.clock.resume();
  await page.addInitScript(() => {
    const fetch = window.fetch.bind(window);
    window.fetch = (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), location.href);
      if (url.pathname.includes("/sessions/") && init?.keepalive && typeof init.body === "string") {
        const body: ListeningHeartbeat = JSON.parse(init.body);
        if (body.ended && body.waits?.length) sessionStorage.setItem("wait-logging-final", JSON.stringify({ id: url.pathname.split("/").at(-1), keepalive: init.keepalive, body }));
      }
      return fetch(input, init);
    };
  });
  let releaseNext!: () => void;
  const state = await fixture(page, { segments: [segment, nextSegment], segmentAudioGates: { [nextSegment.id]: new Promise<void>(resolve => { releaseNext = resolve; }) } });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 7, segment.id);
  await expect.poll(() => state.waits.size).toBe(1);
  state.options.lostWaitReceipts = 2;
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await page.clock.runFor(1700); releaseNext();
  const between = () => state.heartbeats.flatMap(value => (value.body.waits || []).filter(wait => wait.kind === "between").map(wait => ({ id: value.id, ...wait })));
  await expect.poll(() => between().length).toBe(1);
  expect(between()[0]).toMatchObject({ kind: "between", ms: 1700, segment_id: nextSegment.id });
  await expect(page.getByText("The station is offline. Please try again shortly.", { exact: false })).toBeVisible();
  await page.clock.runFor(2001);
  await expect.poll(() => between().length).toBe(2);
  expect(between()[1]).toEqual(between()[0]);
  await expect(page.getByText("The station is offline. Please try again shortly.", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  // Resume before a reload opens the lazy route and its animation frame work.
  await page.clock.resume(); await page.reload();
  await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible({ timeout: 20_000 });
  const final = await page.evaluate(() => JSON.parse(sessionStorage.getItem("wait-logging-final") || "null"));
  expect(final).toMatchObject({ id: between()[0].id, keepalive: true, body: { ended: true, waits: [{ kind: "between", ms: 1700, segment_id: nextSegment.id }] } });
  expect(state.waits.size).toBe(2);
  expect(state.completed).toEqual([]);
});

for (const transitionStyle of ["cue", "host"] as const) test(`playback waits begin after the ${transitionStyle} ends at a natural story boundary`, async ({ page }) => {
  await installStageClock(page); await page.clock.resume();
  let releaseNext!: () => void;
  const state = await fixture(page, { segments: [segment, nextSegment], transitionStyle, hostGap: transitionStyle === "host" ? 3.5 : undefined,
    segmentAudioGates: { [nextSegment.id]: new Promise<void>(resolve => { releaseNext = resolve; }) } });
  await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 1000)));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 7, segment.id);
  await page.evaluate(nextID => {
    const probe = window as StageProbe & { waitingForStory?: boolean };
    const audio = probe.stageAudio.find(audio => probe.recordingSource(audio.src).includes("/segments/"))!;
    const play = audio.play.bind(audio);
    audio.play = async () => {
      if (probe.recordingSource(audio.src).includes(`/segments/${nextID}/audio`)) {
        probe.waitingForStory = true;
        await new Promise<void>(resolve => window.setTimeout(resolve, 700));
      }
      return play();
    };
  }, nextSegment.id);
  await finishStageStory(page, segment.id);
  await page.clock.runFor(2000); releaseNext();
  await expect.poll(() => page.evaluate(() => {
    const probe = window as StageProbe;
    return probe.stageAudio.some(audio => !audio.paused && (audio.src.startsWith("blob:") && !probe.recordingSources[audio.src] || probe.recordingSource(audio.src).includes("/transitions/")));
  })).toBe(true);
  await page.clock.runFor(transitionStyle === "host" ? 3600 : 1200);
  await expect.poll(() => page.evaluate(() => (window as StageProbe & { waitingForStory?: boolean }).waitingForStory)).toBe(true);
  await page.clock.runFor(700);
  await expect.poll(() => state.waits.size).toBe(2);
  expect([...state.waits.values()].find(wait => wait.kind === "between")).toEqual({ kind: "between", ms: 700, segment_id: nextSegment.id });
});

for (const control of ["Next story", "nexttrack"] as const) test(`skip logging captures exactly one media position through ${control}`, async ({ page }) => {
  await installStageClock(page);
  await page.addInitScript(() => {
    const actions = new Map<MediaSessionAction, MediaSessionActionHandler>();
    Object.assign(window, { skipActions: actions });
    Object.defineProperty(navigator, "mediaSession", { configurable: true, value: { playbackState: "none", setActionHandler: (action: MediaSessionAction, handler: MediaSessionActionHandler | null) => { if (handler) actions.set(action, handler); else actions.delete(action); } } });
  });
  const state = await fixture(page, { segments: [segment, nextSegment] });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  await stagePosition(page, 21, segment.id);
  if (control === "Next story") await page.getByRole("button", { name: control, exact: true }).first().click();
  else await page.evaluate(() => (window as Window & { skipActions: Map<MediaSessionAction, MediaSessionActionHandler> }).skipActions.get("nexttrack")!({ action: "nexttrack" }));
  await expect.poll(() => skipEvents(state).length).toBe(1);
  const skip = skipEvents(state)[0];
  expect(skip.segment_id).toBe(segment.id);
  expect(skip.position_ms).toBeGreaterThanOrEqual(21000);
  expect(skip.position_ms).toBeLessThan(21500);
  expect(skip.duration_ms).toBe(60000);
  expect(state.completed).toEqual([]);
  await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
  await page.clock.fastForward(5500);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.filter(value => value.body.ended).length).toBeGreaterThan(0);
  expect(skipEvents(state)).toHaveLength(1);
  expect(state.skips.size).toBe(1);
});

test("skip logging leaves natural completion, Stop and station departure without skips", async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [segment, nextSegment] });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  await finishStageBoundary(page, segment.id, nextSegment.id);
  await expect.poll(() => state.completed).toEqual([segment.id]);
  await stagePosition(page, 12, nextSegment.id);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.some(value => value.body.ended)).toBe(true);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 17, nextSegment.id);
  await page.reload();
  await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
  expect(skipEvents(state)).toEqual([]);
  expect(state.skips.size).toBe(0);
});

for (const position of [18, 78]) test(`skip logging after Pause uses a zero-time session and an unknown duration estimate at ${position}s`, async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [segment, nextSegment] });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 18, segment.id);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.filter(value => value.body.ended).length).toBe(1);
  const paused = state.heartbeats.find(value => value.body.ended)!;
  await page.evaluate(({ id, position }) => {
    const probe = window as StageProbe;
    const audio = probe.stageAudio.find(audio => probe.recordingSource(audio.src).includes(`/segments/${id}/audio`))!;
    const time = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(audio), "currentTime")!;
    const duration = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(audio), "duration")!;
    const active = () => probe.recordingSource(audio.src).includes(`/segments/${id}/audio`);
    Object.defineProperty(audio, "currentTime", { configurable: true, get() { return active() ? position : time.get!.call(this); }, set(value) { time.set!.call(this, value); } });
    Object.defineProperty(audio, "duration", { configurable: true, get() { return active() ? NaN : duration.get!.call(this); } });
  }, { id: segment.id, position });
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await expect.poll(() => skipEvents(state).length).toBe(1);
  const skip = skipEvents(state)[0];
  expect(skip.id).not.toBe(paused.id);
  expect(skip).toMatchObject({ segment_id: segment.id, position_ms: position * 1000, duration_ms: Math.max(segment.estimated_seconds, position) * 1000 });
  const heartbeat = state.heartbeats.find(value => value.body.skips?.length)!;
  expect(heartbeat.body.listened_ms).toBe(0);
  expect(state.completed).toEqual([]);
});

test("skip logging delivers a paused skip exactly once when reloading before registration responds", async ({ page }) => {
  await installStageClock(page);
  await page.addInitScript(() => {
    const nativeFetch = window.fetch.bind(window);
    window.fetch = (input, init) => {
      // Capture every skip dispatch, including keepalives from the old frame.
      const url = new URL(input instanceof Request ? input.url : String(input), location.href);
      if (url.pathname.includes("/sessions/") && typeof init?.body === "string") {
        const body = JSON.parse(init.body);
        if (body.skips?.length) {
          const sent = JSON.parse(sessionStorage.getItem("skip-logging-dispatches") || "[]");
          sent.push({ id: url.pathname.split("/").at(-1), keepalive: init.keepalive, body });
          sessionStorage.setItem("skip-logging-dispatches", JSON.stringify(sent));
        }
      }
      return nativeFetch(input, init);
    };
  });
  const state = await fixture(page, { segments: [segment, nextSegment] });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 18, segment.id);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.filter(value => value.body.ended).length).toBe(1);
  const paused = state.heartbeats.find(value => value.body.ended)!;
  let releaseRegistration!: () => void;
  state.options.registrationGate = new Promise<void>(resolve => { releaseRegistration = resolve; });
  try {
    await page.getByRole("button", { name: "Next story", exact: true }).first().click();
    await expect.poll(() => state.heartbeats.some(value => value.id !== paused.id)).toBe(true);
    const registration = state.heartbeats.find(value => value.id !== paused.id)!;
    // Reload while the registration response is still held at the server.
    await page.reload();
    await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
    const sent = await page.evaluate(() => JSON.parse(sessionStorage.getItem("skip-logging-dispatches") || "[]"));
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ id: registration.id, keepalive: true, body: { listened_ms: 0, ended: false, segments: [{ segment_id: segment.id, listened_ms: 0 }] } });
    expect(sent[0].body.skips).toEqual([{ segment_id: segment.id, position_ms: expect.any(Number), duration_ms: 60000 }]);
    expect(sent[0].body.skips[0].position_ms).toBeGreaterThanOrEqual(18000);
    expect(sent[0].body.skips[0].position_ms).toBeLessThan(18500);
    expect(registration.body).toEqual(sent[0].body);
    expect(skipEvents(state)).toEqual([{ id: registration.id, ...sent[0].body.skips[0] }]);
    expect(state.skips.size).toBe(1);
    expect(state.completed).toEqual([]);
  } finally {
    state.options.registrationGate = undefined;
    releaseRegistration();
  }
});

test("skip logging retries the exact event and includes it in the final keepalive on reload", async ({ page }) => {
  await installStageClock(page);
  await page.addInitScript(() => {
    const nativeFetch = window.fetch.bind(window);
    window.fetch = (input, init) => {
      // CDP routing cannot fulfill a keepalive after its old frame unloads.
      // Observe the real reload's outgoing request before handing it to fetch.
      const url = new URL(input instanceof Request ? input.url : String(input), location.href);
      if (url.pathname.includes("/sessions/") && init?.keepalive && typeof init.body === "string") {
        const body = JSON.parse(init.body);
        if (body.ended && body.skips?.length) sessionStorage.setItem("skip-logging-final", JSON.stringify({ id: url.pathname.split("/").at(-1), keepalive: init.keepalive, body }));
      }
      return nativeFetch(input, init);
    };
  });
  const state = await fixture(page, { segments: [segment, nextSegment], lostSkipReceipts: 2 });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  await stagePosition(page, 7, segment.id);
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await expect.poll(() => skipEvents(state).length).toBe(1);
  await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
  // The failed receipt leaves the first event pending. The normal retry uses
  // the same immutable position even though the next recording is playing.
  await expect(page.getByText("The station is offline. Please try again shortly.", { exact: false })).toBeVisible();
  await page.clock.fastForward(2500);
  await expect.poll(() => skipEvents(state).length).toBe(2);
  const first = skipEvents(state)[0];
  expect(skipEvents(state)[1]).toEqual(first);
  // Stop closes the listening session while its failed skip is still pending.
  // Reload must flush that ended session as well as an active one.
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  await page.reload();
  await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
  const final = await page.evaluate(() => JSON.parse(sessionStorage.getItem("skip-logging-final") || "null"));
  expect(final).toMatchObject({ id: first.id, keepalive: true, body: { ended: true } });
  expect(final.body.skips).toEqual([{ segment_id: first.segment_id, position_ms: first.position_ms, duration_ms: first.duration_ms }]);
  expect(skipEvents(state).every(skip => JSON.stringify(skip) === JSON.stringify(first))).toBe(true);
  expect(state.skips.size).toBe(1);
  expect(state.completed).toEqual([]);
});

for (const layout of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["light", "dark"] as const) test(`skip logging playback ${layout.name} ${theme} preserves the listening screen`, async ({ page }) => {
  await page.setViewportSize(layout);
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  await installStageClock(page);
  const state = await fixture(page, { segments: [segment, nextSegment] });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await stagePosition(page, 22, segment.id);
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
  await stagePosition(page, 9, nextSegment.id);
  await expect.poll(() => state.skips.size).toBe(1);
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  if (process.env.SKIP_LOGGING_CAPTURE_DIR) {
    await mkdir(process.env.SKIP_LOGGING_CAPTURE_DIR, { recursive: true });
    await page.screenshot({ path: join(process.env.SKIP_LOGGING_CAPTURE_DIR, `listening-${layout.name}-${theme}.png`), animations: "disabled" });
  }
});

test("normal settings shows listening history, favorites and independent playback preferences", async ({ page }) => {
  const state = await fixture(page);
  await openAccountPage(page, "Your listening");
  await expect(page.getByRole("heading", { name: "Your listening", exact: true })).toBeVisible();
  await expect(page.getByTestId("listening-minutes")).toHaveText("4min");
  await expect(page.getByText("Time not tracked", { exact: false })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Recently finished", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Model rates" })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Reported tokens, by model" })).toHaveCount(0);
  await openAccountPage(page, "Preferences");
  await page.getByRole("combobox", { name: "Preferred listening speed" }).selectOption("1.5");
  await expect.poll(() => state.patches).toEqual([{ playback_rate: 1.5 }]);
  expect(state.preferences.favorite_station_ids).toEqual([station.id]);
  await openAccountPage(page, "Your listening");
  await page.getByRole("button", { name: `Remove ${station.name} from favorites` }).click();
  await expect.poll(() => state.patches).toEqual([{ playback_rate: 1.5 }, { favorite_station_ids: [] }]);
  expect(state.preferences.playback_rate).toBe(1.5);
  await expect(page.getByText("No favorites yet.", { exact: true })).toBeVisible();
  expect(state.heartbeats).toEqual([]);
  expect(state.rendered).toEqual([]);
  expect(state.prepared).toEqual([]);
  expect(state.completed).toEqual([]);
});

test("unavailable listening insights do not invent zeros and can be retried", async ({ page }) => {
  await page.clock.install();
  const state = await fixture(page, { insightsError: true });
  let failures = 0;
  page.on("response", response => { if (new URL(response.url()).pathname.endsWith("/insights") && response.status() === 503) failures++; });
  await openAccountPage(page, "Your listening");
  await expect.poll(() => failures).toBe(1);
  await expect(page.getByText("Listening activity is temporarily unavailable.", { exact: false })).toBeVisible();
  await expect(page.getByTestId("listening-minutes")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Recently finished", exact: true })).toHaveCount(0);
  state.options.insightsError = false;
  await page.getByRole("button", { name: "Retry listening activity" }).click();
  await expect(page.getByTestId("listening-minutes")).toHaveText("4min");
});

test("listener clock excludes preparation, seeking and pause and uses a new resume session", async ({ page }) => {
  let releaseAudio!: () => void;
  const gate = new Promise<void>(resolve => { releaseAudio = resolve; });
  const state = await fixture(page, { audioGate: gate });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.rendered.length).toBe(1);
  expect(state.prepared).toEqual([station.id]);
  await page.waitForTimeout(1000);
  expect(state.heartbeats).toEqual([]);
  releaseAudio();
  await expect.poll(() => state.heartbeats.length).toBeGreaterThan(0);
  expect(state.heartbeats[0].body.listened_ms).toBe(0);
  await page.waitForTimeout(1200);
  await page.getByRole("slider", { name: "Playback position" }).first().focus();
  await page.keyboard.press("PageUp");
  await page.keyboard.press("PageUp");
  await page.keyboard.press("PageUp");
  await page.keyboard.press("PageUp");
  await page.waitForTimeout(500);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.filter(entry => entry.body.ended).length).toBe(1);
  const first = state.heartbeats.find(entry => entry.body.ended)!;
  expect(first.body.listened_ms).toBeGreaterThan(500);
  expect(first.body.listened_ms).toBeLessThan(5000);
  expect(first.body.segments.reduce((total, segment) => total + segment.listened_ms, 0)).toBe(first.body.listened_ms);
  const pausedCount = state.heartbeats.length;
  await page.waitForTimeout(1000);
  expect(state.heartbeats).toHaveLength(pausedCount);
  expect(state.completed).toEqual([]);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await page.waitForTimeout(700);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect.poll(() => state.heartbeats.filter(entry => entry.body.ended).length).toBe(2);
  const final = state.heartbeats.filter(entry => entry.body.ended).at(-1)!;
  expect(final.id).not.toBe(first.id);
  expect(final.body.listened_ms).toBeGreaterThan(300);
  expect(final.body.listened_ms).toBeLessThan(3000);
  expect(state.heartbeats.every(entry => entry.actor && entry.actor === state.heartbeats[0].actor)).toBeTruthy();
});

test("the disc traces the speaking host from the recording's voice map", async ({ page }) => {
  // The measured map opens with Jules while the script's estimate opens with Mara.
  await installStageClock(page);
  await page.addInitScript(() => localStorage.setItem("finalfm.lighter-visuals", "on"));
  const state = await fixture(page, { voiceMap: { frame_ms: 50, levels: Array(1200).fill(90), turns: [{ host_id: "jules", start: 0, end: 30 }, { host_id: "mara", start: 30, end: 60 }] }, playerStyle: "lines" });
  const stage = page.locator(".player-stage");
  await expect(stage.locator("canvas")).toHaveAttribute("aria-hidden", "true");
  await playStage(page);
  await expect.poll(() => state.voiceMaps).toEqual([`/v1/segments/${segment.id}/voice-map?key=fixture-${segment.id}`]);
  const traced = () => stage.locator("canvas").evaluate(async (canvas: HTMLCanvasElement) => {
    const { readPalette } = await import("/src/lib/voice-renderers.ts");
    const palette = readPalette(canvas), colors = [palette.first, palette.second], counts = [0, 0];
    const pixels = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
    for (let i = 0; i < pixels.length; i += 4) if (pixels[i + 3] >= 140) colors.forEach((color, slot) => {
      if (color.every((channel, index) => Math.abs(channel - pixels[i + index]) <= 4)) counts[slot]++;
    });
    return counts;
  });
  await stagePosition(page, 12, segment.id);
  await expect(stage).toHaveAttribute("data-speaking", "1");
  const opening = await traced();
  expect(opening[0]).toBe(0); expect(opening[1]).toBeGreaterThan(20);
  await stagePosition(page, 35, segment.id);
  await expect(stage).toHaveAttribute("data-speaking", "0");
  const changed = await traced();
  expect(changed[0]).toBeGreaterThan(20); expect(changed[1]).toBeGreaterThan(20);
  expect(state.voiceMaps).toHaveLength(1);
});

const captionText = "This fictional report follows a small research team as it tests a quieter way to share new findings. The hosts explain the evidence one step at a time, pause to consider what remains uncertain, and compare the result with an earlier experiment before moving to the next question.";
const captionMap: VoiceMap = { frame_ms: 100, levels: Array.from({ length: 600 }, (_, index) => index >= 100 && index < 120 ? 0 : 80), turns: [{ host_id: "mara", start: 0, end: 30 }, { host_id: "jules", start: 30, end: 60 }] };
const captionSegment: Segment = { ...segment, turns: [{ ...segment.turns[0], text: captionText }, { ...segment.turns[1], text: "What will the researchers test next, and which results would change their interpretation?" }] };
const nextSegment: Segment = { ...captionSegment, id: "listener-beta", story_id: "listener-next", title: "A fictional team shares its next research results", reporting_sources: [1, 2].map(id => ({ id: `source-${id}`, publisher: "Fixture Press", title: `Fictional report ${id}`, url: `https://example.test/${id}`, excerpt: "Fictional evidence.", published_at: stamp, retrieved_at: stamp, labels: [] })) };

async function commitStageTicks(page: Page) {
  await page.evaluate(async () => {
    const module = await (await fetch("/src/hooks/use-story-title-transition.ts")).text();
    const path = module.match(/from "([^"]*\/react-dom\.js[^"]*)"/)![1];
    const { default: { flushSync } } = await import(path);
    const frame = window.requestAnimationFrame, interval = window.setInterval, dispatch = HTMLMediaElement.prototype.dispatchEvent;
    // Commit each virtual tick before another tick advances. React's scheduler
    // otherwise chooses different paint points under different machine load.
    window.requestAnimationFrame = callback => frame(now => flushSync(() => callback(now)));
    window.setInterval = (callback, delay, ...args) => typeof callback === "function"
      ? interval(() => flushSync(() => callback(...args)), delay) : interval(callback, delay, ...args);
    HTMLMediaElement.prototype.dispatchEvent = function(event) {
      let accepted = false;
      flushSync(() => { accepted = dispatch.call(this, event); });
      return accepted;
    };
  });
}

async function playStage(page: Page) {
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.clock.runFor(32);
}

test("Listen stage captions advance with voiced words, hold in silence and show only nearby lines", async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment], voiceMap: captionMap });
  await playStage(page);
  await expect.poll(() => state.voiceMaps.length).toBe(1);
  const caption = page.locator(".live-caption");
  await expect(caption).toBeVisible();
  await expect(caption).toHaveAttribute("aria-hidden", "true");
  await expect(caption.locator(".caption-speaker")).toHaveText("Mara");
  await expect(caption.locator(".caption-viewport")).toContainText("This fictional report");
  const opening = Number(await caption.getAttribute("data-word"));
  // Eight seconds is just past the first line break at the caption font's width.
  await stagePosition(page, 8, segment.id);
  expect(Number(await caption.getAttribute("data-word"))).toBeGreaterThan(opening);
  const scrolls = await page.evaluate(() => (window as StageProbe).stageMoves.filter(move => move.target === "caption-track"));
  expect(scrolls).toHaveLength(1);
  expect(scrolls[0].duration).toBe(240);
  expect(scrolls[0].easing).toBe("cubic-bezier(.4, 0, .2, 1)");
  expect(scrolls[0].frames[1].transform).toBe("translateY(-24px)");
  await stagePosition(page, 10.1, segment.id);
  const silent = await caption.getAttribute("data-word");
  await stagePosition(page, 11.7, segment.id);
  await expect(caption).toHaveAttribute("data-word", silent!);
  await stagePosition(page, 17, segment.id);
  await expect(caption.locator(".caption-viewport")).not.toContainText("This fictional report");
  expect((await caption.locator(".caption-viewport").textContent())!.length).toBeLessThan(captionText.length);
  await page.setViewportSize({ width: 390, height: 844 });
  await stagePosition(page, 7, segment.id);
  const currentWord = await caption.locator(".caption-spoken").last().boundingBox();
  const bounds = await caption.locator(".caption-viewport").boundingBox();
  expect(currentWord!.x).toBeGreaterThanOrEqual(bounds!.x);
  expect(currentWord!.x + currentWord!.width).toBeLessThanOrEqual(bounds!.x + bounds!.width);
  expect(currentWord!.y).toBeGreaterThanOrEqual(bounds!.y);
  expect(currentWord!.y + currentWord!.height).toBeLessThanOrEqual(bounds!.y + bounds!.height);
  await stagePosition(page, 31, segment.id);
  await expect(caption.locator(".caption-speaker")).toHaveText("Jules");
  await expect(caption).toHaveAttribute("data-host", "1");
  await expect(caption).toContainText("What will the researchers");
});

for (const transitionStyle of ["cue", "host"] as const) test(`Listen stage disc ${transitionStyle} previews the exact next card and holds it through the boundary`, async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment, { ...nextSegment, mode: "update" }], voiceMap: captionMap, transitionStyle, hostGap: transitionStyle === "host" ? 3.5 : undefined, playerStyle: "lines" });
  await playStage(page);
  await expect.poll(() => state.prepared.length).toBe(2);
  if (transitionStyle === "host") await expect.poll(() => page.evaluate(() => (window as StageProbe).stageAudio.some(audio => (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/transitions/") && audio.readyState >= 3))).toBe(true);
  const card = page.locator(".next-story-card"), stage = page.locator(".player-stage");
  await expect(stage).toHaveAttribute("data-style", "disc");
  await stagePosition(page, 57.4, segment.id);
  await expect(card).toHaveCount(0);
  await stagePosition(page, 57.51, segment.id);
  await expect(card).toBeVisible();
  await expect(card.locator("h3")).toHaveText(nextSegment.title);
  await expect(card.locator("small")).toHaveText("Fixture Press · 2 sources");
  await expect(page.locator(".live-caption")).toHaveCount(0);
  await stagePosition(page, 59.8, segment.id);
  await expect(stage).toHaveAttribute("data-phase", "ending");
  const outgoing = await stage.evaluate(element => getComputedStyle(element).getPropertyValue("--host-first").trim());
  await finishStageStory(page, segment.id);
  await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
  await expect(card.locator(".next-story-progress")).toBeVisible();
  await page.clock.runFor(100);
  await expect(stage).toHaveAttribute("data-phase", "gap");
  await expect(page.locator(".current-story h2")).toHaveText(segment.title);
  await expect(page.locator(".current-story .coverage")).toHaveText("Story");
  const progress = await card.locator("i").evaluate(element => element.style.transform);
  expect(progress).not.toBe("scaleX(0)");
  // The outgoing story keeps its disc and trace until the successor starts.
  await page.clock.runFor(transitionStyle === "host" ? 1800 : 550);
  expect(await stage.evaluate(element => getComputedStyle(element).getPropertyValue("--host-first").trim())).toBe(outgoing);
  await expect(stage.locator(".stage-disc")).toBeVisible();
  await page.clock.runFor(transitionStyle === "host" ? 1660 : 550);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
  await expect(page.locator(".current-story .coverage")).toHaveText("Updated story");
  await expect(card).toBeVisible();
  const moves = await page.evaluate(() => (window as StageProbe).stageMoves.filter(move => move.target.includes("queue-air-indicator")));
  expect(moves).toHaveLength(1);
  expect(moves[0].duration).toBe(240);
  expect(moves[0].easing).toBe("cubic-bezier(.4, 0, .2, 1)");
  expect(moves[0].frames[0].transform).not.toBe("translate(0px, 0px)");
  await stagePosition(page, 1.45, nextSegment.id);
  await expect(card).toBeVisible();
  await stagePosition(page, 1.51, nextSegment.id);
  await expect(card).toHaveCount(0);
  await expect(page.locator(".live-caption")).toBeVisible();
  expect(state.completed).toEqual([segment.id]);
});

test("Listen stage preserves card reading windows and motion duration at faster playback", async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment, nextSegment], voiceMap: captionMap });
  await playStage(page);
  await expect.poll(() => state.prepared.length).toBe(2);
  for (const rate of [1, 1.25, 1.5, 1.75]) await page.getByRole("button", { name: `Playback speed ${rate}x`, exact: true }).click();
  const card = page.locator(".next-story-card"), stage = page.locator(".player-stage");
  await stagePosition(page, 54.9, segment.id);
  await expect(card).toHaveCount(0);
  await stagePosition(page, 55.1, segment.id);
  await expect(card).toBeVisible();
  await stagePosition(page, 59.3, segment.id);
  await expect(stage).toHaveAttribute("data-phase", "ending");
  await finishStageStory(page, segment.id);
  await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
  await expect(card.locator(".next-story-progress")).toBeVisible();
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
  await stagePosition(page, .7, nextSegment.id);
  await expect(stage).toHaveAttribute("data-phase", "starting");
  await stagePosition(page, 2.85, nextSegment.id);
  await expect(card).toBeVisible();
  await stagePosition(page, 3.02, nextSegment.id);
  await expect(card).toHaveCount(0);
  await expect(page.locator(".live-caption")).toBeVisible();
});

for (const replacement of ["arrival", "publication"]) test(`Listen stage prepares and shows a new ${replacement} without replacing the active story`, async ({ page }) => {
  await installStageClock(page);
  const segments = [captionSegment, nextSegment];
  const state = await fixture(page, { segments, voiceMap: captionMap });
  await playStage(page);
  await expect.poll(() => state.prepared.length).toBe(2);
  await stagePosition(page, 58, segment.id);
  await expect(page.locator(".next-story-card h3")).toHaveText(nextSegment.title);
  const arrival = { ...nextSegment, id: "listener-arrival", story_id: replacement === "arrival" ? "listener-arrival-story" : nextSegment.story_id, title: replacement === "arrival" ? "A fictional fresh arrival" : "A fictional revised title" };
  const recorded = page.waitForResponse(async response => new URL(response.url()).pathname.endsWith("/prepare") && (await response.json()).candidate?.segment_id === arrival.id);
  if (replacement === "arrival") segments.unshift(arrival); else segments[1] = arrival;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("button", { name: `Play story: ${arrival.title}`, exact: true })).toBeVisible();
  await expect.poll(() => state.prepared.length).toBe(3);
  expect((await (await recorded).json()).candidate.audio_ready).toBe(true);
  // A pending arrival leaves the recorded successor first. Observe the next
  // readiness selection after recording, without advancing the active audio.
  await expect(async () => {
    const selected = page.waitForRequest(request => new URL(request.url()).pathname.endsWith("/selection"), { timeout: 1000 });
    const [request] = await Promise.all([selected, page.evaluate(() => window.dispatchEvent(new Event("focus")))]);
    const response = await request.response();
    expect(response).not.toBeNull();
    expect((await response!.json()).selected?.segment_id).toBe(arrival.id);
    await response!.finished();
    await page.clock.runFor(32);
  }).toPass({ timeout: 7000 });
  await expect(page.locator(".next-story-card h3")).toHaveText(arrival.title);
  await expect(page.locator(".current-story h2")).toHaveText(captionSegment.title);
  if (replacement === "arrival") await expect(page.getByRole("navigation", { name: "Main navigation", exact: true }).getByRole("link", { name: "Stories 1 new story", exact: true })).toBeVisible();
  await finishStageStory(page, segment.id);
  await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
  // Preparation can hold this status before the cue is ready to advance.
  await expect(page.locator(".next-story-progress")).toBeVisible();
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText(arrival.title);
  expect(state.prepared).toHaveLength(3); expect(state.rendered).toHaveLength(3);
});

test("Listen stage disc caught up holds its trace and waiting controls", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("finalfm.theme", "dark"));
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment], voiceMap: captionMap, playerStyle: "lines" });
  await playStage(page);
  await stagePosition(page, 58, segment.id);
  await expect(page.locator(".next-story-card")).toHaveCount(0);
  await finishStageStory(page, segment.id);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  await page.clock.runFor(1000);
  const stage = page.locator(".player-stage"), canvas = stage.locator("canvas");
  await expect(stage).toHaveAttribute("data-phase", "caught-up");
  const before = await canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL());
  await page.clock.runFor(1000);
  expect(await canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL())).toBe(before);
  await expect(stage).toHaveAttribute("data-animating", "false");
  await expect(page.locator(".station-wait").getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await page.locator(".station-wait").getByRole("button", { name: "Pause", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Listening paused.", exact: true })).toBeVisible();
  await page.clock.runFor(2000);
  await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  expect(state.prepared).toEqual([station.id]); expect(state.completed).toEqual([segment.id]);
});

// Paused freezes where it was and rest holds still; only a playing story, preparation
// or a breathing caught-up style keeps drawing, and a hidden tab stops it.
for (const style of ["cover", "lines"] as const) for (const theme of ["dark", "light"]) for (const motion of ["no-preference", "reduce"] as const) test(`disc with saved ${style} ${theme} ${motion} draws while playing and holds at rest, Pause, Stop and caught up`, async ({ page }) => {
  // Five states, each held for over two seconds of frames.
  test.setTimeout(60_000);
  await page.emulateMedia({ reducedMotion: motion });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  await installStageClock(page, true);
  const state = await fixture(page, { segments: [captionSegment], voiceMap: captionMap, playerStyle: style });
  const stage = page.locator(".player-stage"), canvas = stage.locator("canvas"), reduced = motion === "reduce";
  await expect(stage).toHaveAttribute("data-style", "disc");
  await expect(stage).toHaveAttribute("data-still", String(reduced));
  const sample = () => canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL());
  const holds = async (state: string) => {
    await expect(stage).toHaveAttribute("data-state", state);
    await page.clock.runFor(1000);
    await expect(stage).toHaveAttribute("data-preparing", "false");
    await expect(stage).toHaveAttribute("data-animating", "false");
    const before = await sample(), draws = await stage.getAttribute("data-draws");
    await page.clock.runFor(1500);
    expect(await sample()).toBe(before);
    expect(await stage.getAttribute("data-draws")).toBe(draws);
  };
  await holds("idle");
  await playStage(page);
  await stagePosition(page, 20, segment.id);
  await expect(stage).toHaveAttribute("data-state", "playing");
  if (reduced) {
    // A still is redrawn at most every 500 ms while a story plays, never animated.
    await expect(stage).toHaveAttribute("data-animating", "false");
    const draws = Number(await stage.getAttribute("data-draws"));
    await page.clock.runFor(2000);
    expect(Number(await stage.getAttribute("data-draws")) - draws).toBeLessThanOrEqual(5);
  } else {
    await expect(stage).toHaveAttribute("data-animating", "true");
    const before = await sample(); await page.clock.runFor(1200); expect(await sample()).not.toBe(before);
    await page.evaluate(() => { Object.defineProperty(document, "hidden", { configurable: true, value: true }); document.dispatchEvent(new Event("visibilitychange")); });
    await page.clock.runFor(64);
    await expect(stage).toHaveAttribute("data-animating", "false");
    const hidden = await stage.getAttribute("data-draws"); await page.clock.runFor(1000); expect(await stage.getAttribute("data-draws")).toBe(hidden);
    await page.evaluate(() => { Reflect.deleteProperty(document, "hidden"); document.dispatchEvent(new Event("visibilitychange")); });
    await page.clock.runFor(1200); await expect(stage).toHaveAttribute("data-animating", "true");
  }
  await page.getByRole("button", { name: "Pause", exact: true }).first().click(); await holds("paused");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); await holds("idle");
  await playStage(page); await finishStageStory(page, segment.id);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  await holds("caught-up");
  expect(state.completed).toEqual([segment.id]); expect(state.prepared).toEqual([station.id]);
});

test("Listen stage device captions estimate a turn until real word boundaries arrive", async ({ page }) => {
  await installStageClock(page);
  await page.addInitScript(() => {
    const probe = window as Window & { stageSpeech: SpeechSynthesisUtterance[] };
    probe.stageSpeech = [];
    const speech = {
      paused: false, getVoices: () => [],
      speak: (utterance: SpeechSynthesisUtterance) => { probe.stageSpeech.push(utterance); queueMicrotask(() => utterance.onstart?.(new SpeechSynthesisEvent("start", { utterance }))); },
      cancel: () => { speech.paused = false; }, pause: () => { speech.paused = true; }, resume: () => { speech.paused = false; },
    };
    Object.defineProperty(window, "speechSynthesis", { value: speech });
  });
  const state = await fixture(page, { segments: [{ ...captionSegment, review: "source-excerpt-preview" }], deviceSpeech: true });
  await page.getByRole("button", { name: "Play preview", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.clock.runFor(32);
  const caption = page.locator(".live-caption");
  await expect(caption).toHaveAttribute("data-word", "0");
  await page.clock.runFor(3000);
  expect(Number(await caption.getAttribute("data-word"))).toBeGreaterThan(0);
  const boundary = async (char: number) => {
    await page.evaluate(char => {
      const utterance = (window as Window & { stageSpeech: SpeechSynthesisUtterance[] }).stageSpeech[0];
      utterance.onboundary?.(new SpeechSynthesisEvent("boundary", { utterance, name: "word", charIndex: char }));
    }, char);
    await page.clock.runFor(32);
  };
  await boundary(0);
  await expect(caption).toHaveAttribute("data-word", "0");
  await boundary(captionText.indexOf("quieter"));
  await expect(caption.locator(".caption-spoken").last()).toHaveText("quieter ");
  await page.clock.runFor(1000);
  await expect(caption.locator(".caption-spoken").last()).toHaveText("quieter ");
  expect(state.prepared).toEqual([]);
  expect(state.rendered).toEqual([]);
});

test("Listen stage Stop during a boundary removes the card and fences continuation", async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment, nextSegment], voiceMap: captionMap, transitionStyle: "host", hostGap: 3.5 });
  await playStage(page);
  await expect.poll(() => state.prepared.length).toBe(2);
  await stagePosition(page, 58, segment.id);
  await expect(page.locator(".next-story-card")).toBeVisible();
  await finishStageStory(page, segment.id);
  await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  await page.clock.runFor(5000);
  await expect(page.locator(".next-story-card")).toHaveCount(0);
  await expect(page.locator(".live-caption")).toHaveCount(0);
  await expect(page.getByText("Now playing", { exact: true })).toHaveCount(0);
  // Stop leaves the stage at rest behind the empty state.
  await expect(page.locator(".player-stage")).toHaveAttribute("data-state", "idle");
  await expect(page.locator(".player-stage")).toHaveAttribute("data-animating", "false");
  expect(state.completed).toEqual([segment.id]);
});

for (const style of ["cover", "disc", "lines"] as const) test(`Listen stage ${style} reduced motion skips caption scrolling, travel, split and card fades`, async ({ page }) => {
  await enablePlayerStyles(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await installStageClock(page);
  const state = await fixture(page, { segments: [captionSegment, nextSegment], voiceMap: captionMap, playerStyle: style });
  await playStage(page);
  await expect(page.locator(".player-stage")).toHaveAttribute("data-style", style);
  await expect.poll(() => state.prepared.length).toBe(2);
  await stagePosition(page, 17, segment.id);
  await expect(page.locator(".live-caption")).toBeVisible();
  const running = () => page.evaluate(() => document.getAnimations().filter(animation => animation.playState === "running").length);
  expect(await running()).toBe(0);
  await stagePosition(page, 58, segment.id);
  await expect(page.locator(".next-story-card")).toBeVisible();
  expect(await page.locator(".next-story-card").evaluate(element => getComputedStyle(element).animationName)).toBe("none");
  await finishStageStory(page, segment.id);
  await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
  await page.clock.runFor(100);
  await expect(page.locator(".player-stage")).toHaveAttribute("data-animating", "false");
  await expect(page.locator(".next-story-progress")).toBeHidden();
  expect(await running()).toBe(0);
  await page.clock.runFor(1000);
  await stagePosition(page, 1.6, nextSegment.id);
  await expect(page.locator(".live-caption")).toBeVisible();
  expect(await page.evaluate(() => (window as StageProbe).stageMoves)).toEqual([]);
  expect(await running()).toBe(0);
});

const captureDirectory = process.env.W5_CAPTURE_DIR;
const captureGap = process.env.W5_CAPTURE_GAP === "cue" ? "cue" : "host";
if (captureDirectory) for (const style of ["lines", "cover"] as const) for (const layout of [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
]) test(`W5 capture ${style} ${layout.name} ${captureGap}`, async ({ page }) => {
  test.setTimeout(240_000);
  await enablePlayerStyles(page);
  const directory = join(captureDirectory, style, `${layout.name}${test.info().repeatEachIndex ? "-repeat" : ""}`);
  await mkdir(directory, { recursive: true });
  await page.setViewportSize(layout);
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
  await installStageClock(page, true);
  const state = await fixture(page, { segments: [captionSegment, nextSegment].map(value => ({ ...value, review: "source-excerpt-preview" })), voiceMap: captionMap, transitionStyle: captureGap, hostGap: 3.5, playerStyle: style });
  await commitStageTicks(page);
  await playStage(page);
  await expect(page.locator(".player-stage")).toHaveAttribute("data-style", style);
  await expect.poll(() => state.prepared.length).toBe(2);
  await expect.poll(() => state.voiceMaps.length).toBe(1);
  if (captureGap === "host") await expect.poll(() => page.evaluate(() => (window as StageProbe).stageAudio.some(audio => (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/transitions/") && audio.readyState >= 3))).toBe(true);
  const measured = () => page.evaluate(async () => {
    const path = "/src/lib/voice-map.ts";
    const maps = await import(path);
    const audio = (window as StageProbe).stageAudio.find(audio => !audio.paused && (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/segments/"))!;
    await maps.loadVoiceMap(maps.voiceMapPath(window as RecordingSourcesProbe).recordingSource(audio.src));
  });
  await measured();
  await page.evaluate(() => document.fonts.ready);
  const snapshot = async (name: string) => {
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: layout.width, height: layout.height });
    await page.screenshot({ path: join(directory, `${name}.png`) });
  };
  const frames = async (name: string, count: number) => {
    const folder = join(directory, name);
    await mkdir(folder, { recursive: true });
    for (let frame = 0; frame < count; frame++) {
      await page.screenshot({ path: join(folder, `${String(frame).padStart(3, "0")}.png`) });
      await page.clock.runFor(100);
    }
  };
  if (captureGap === "host") {
    await stagePosition(page, 7, segment.id);
    await page.clock.runFor(240);
    await snapshot("caption");
    const caption = page.locator(".caption-viewport");
    expect(await caption.evaluate(element => element.clientHeight)).toBe(layout.width === 390 ? 24 : 48);
    if (style === "lines") {
      await stagePosition(page, 13.3, segment.id);
      await page.clock.runFor(240);
      await frames("caption-frames", 60);
    }
  }
  await stagePosition(page, 56.6, segment.id);
  const boundaryFrames = join(directory, "boundary-frames");
  await mkdir(boundaryFrames, { recursive: true });
  for (let frame = 0; frame < (captureGap === "host" ? 90 : 60); frame++) {
    await page.screenshot({ path: join(boundaryFrames, `${String(frame).padStart(3, "0")}.png`) });
    if (frame === 10) await snapshot("up-next");
    if (frame === 32) await snapshot("ending");
    if (frame === (captureGap === "host" ? 51 : 36)) await snapshot("gap");
    if (frame === (captureGap === "host" ? 70 : 40)) await snapshot("starting");
    if (frame === (captureGap === "host" ? 86 : 58)) await snapshot("next-story");
    await page.clock.runFor(100);
    if (frame === 33) {
      await expect(page.locator(".current-story-label").getByText("Up next", { exact: true })).toBeVisible();
      await page.evaluate(() => { (window as StageProbe).stageAudio.find(audio => !audio.paused && ((window as RecordingSourcesProbe).recordingSource(audio.src).startsWith("blob:") || (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/transitions/")))!.currentTime = 0; });
    }
    if (frame === (captureGap === "host" ? 69 : 39)) {
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      await page.evaluate(() => { (window as StageProbe).stageAudio.find(audio => !audio.paused && (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/segments/"))!.currentTime = 0; });
      await measured();
    }
  }
  if (captureGap === "host") {
    await finishStageStory(page, nextSegment.id);
    await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
    await page.clock.runFor(1600);
    await snapshot("caught-up-breath");
    await page.clock.runFor(2200);
    await snapshot("caught-up-rest");
  }
});

test("the transcript follows the turn being spoken in a recorded story", async ({ page }) => {
  await fixture(page, { voiceMap: { frame_ms: 50, levels: Array(1200).fill(80), turns: [{ host_id: "mara", start: 0, end: 1 }, { host_id: "jules", start: 1, end: 60 }] } });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  const position = page.getByRole("slider", { name: "Playback position" }).first();
  const spoken = async () => {
    await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
    await page.getByRole("tab", { name: "Transcript", exact: true }).click();
    const active = page.locator(".transcript-turn.turn-active");
    await expect(active).toHaveCount(1);
    const turn = { host: await active.getAttribute("data-host"), text: await active.locator("p").textContent() };
    await page.keyboard.press("Escape");
    return turn;
  };
  await position.focus();
  await page.keyboard.press("Home");
  expect(await spoken()).toEqual({ host: "0", text: "Fictional evidence." });
  // Past the measured handoff at one second, the highlight moves to Jules.
  await position.focus();
  for (let step = 0; step < 3; step++) await page.keyboard.press("PageUp");
  expect(await spoken()).toEqual({ host: "1", text: "A fictional follow-up question?" });
});

const transcriptSources: Article[] = ["Fixture Wire", "Fixture Journal", "Fixture Background", "Fixture Archive"].map((publisher, index) => ({ id: `citation-${index}`, publisher, url: `https://example.test/citation-${index}`, title: `Fictional report from ${publisher}`, excerpt: "Fictional source evidence for motion testing.", published_at: stamp, retrieved_at: stamp, labels: [] }));
const citedSegment: Segment = {
  ...segment,
  sources: [transcriptSources[0], transcriptSources[2]],
  reporting_sources: transcriptSources.slice(0, 2),
  memories: [{ story_id: "earlier-fixture", title: "An earlier fictional story", summary: "Fictional background.", as_of: stamp, reason: "background", sources: [transcriptSources[3]] }],
  turns: [
    { host_id: "mara", text: "This fictional report describes a quieter way to share research findings. Two publishers explain what the team tested.", kind: "fact", source_ids: ["citation-0", "missing", "citation-1", "citation-0"] },
    { host_id: "jules", text: "What does that result tell us? The second publisher gives the details, and earlier reporting helps explain what the team still needs to check before drawing a conclusion. The hosts compare the saved evidence with the earlier experiment and ask which observations would change that interpretation.", kind: "question", source_ids: ["citation-1", "citation-2"] },
    { host_id: "mara", text: "The fictional evidence is still limited. These links preserve the reporting behind this explanation.", kind: "fact", source_ids: ["citation-0", "citation-3"] },
    { host_id: "jules", text: captionText.repeat(4), kind: "commentary", source_ids: [] },
    { host_id: "mara", text: "This fictional turn has no resolved citation.", kind: "fact", source_ids: ["missing"] },
    { host_id: "jules", text: "The frozen background remains available to read.", kind: "commentary", source_ids: ["citation-3"] },
  ],
};
const transcriptMap: VoiceMap = { frame_ms: 100, levels: Array(600).fill(80), turns: citedSegment.turns.map((turn, index) => ({ host_id: turn.host_id, start: index * 10, end: (index + 1) * 10 })) };

async function openPlayingTranscript(page: Page) {
  const state = await fixture(page, { segments: [citedSegment], voiceMap: transcriptMap });
  await page.evaluate(() => document.fonts.ready);
  if (process.env.CAPTURE_TRANSCRIPT_MOTION) await commitStageTicks(page);
  await playStage(page);
  await expect.poll(() => state.voiceMaps.length).toBe(1);
  if (process.env.CAPTURE_TRANSCRIPT_MOTION) {
    await page.evaluate(async () => {
      const maps = await import("/src/lib/voice-map.ts");
      const audio = (window as StageProbe).stageAudio.find(audio => (window as RecordingSourcesProbe).recordingSource(audio.src).includes("/segments/"))!;
      await maps.loadVoiceMap(maps.voiceMapPath(window as RecordingSourcesProbe).recordingSource(audio.src)!);
    });
  }
  await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
  await page.getByRole("tab", { name: "Transcript", exact: true }).click();
  await page.clock.runFor(1200);
  await expect(page.locator(".transcript-turn.turn-active")).toHaveAttribute("data-host", "0");
}

async function expectTranscriptHighlight(page: Page) {
  await expect(page.locator(".transcript-highlight")).toHaveCount(1);
  const bounds = await page.locator(".transcript").evaluate(element => {
    const marker = element.querySelector(".transcript-highlight")!.getBoundingClientRect(), turn = element.querySelector(".turn-active")!.getBoundingClientRect();
    return { top: Math.abs(marker.top - turn.top), height: Math.abs(marker.height - turn.height) };
  });
  expect(bounds.top).toBeLessThan(1);
  expect(bounds.height).toBeLessThan(1);
}

for (const layout of [{ width: 1440, height: 900, name: "desktop" }, { width: 390, height: 844, name: "phone" }]) for (const theme of ["dark", "light"]) test(`transcript highlight glides alone between measured turns ${layout.name} ${theme}`, async ({ page }) => {
  if (process.env.CAPTURE_TRANSCRIPT_MOTION) test.setTimeout(180_000);
  await page.setViewportSize(layout);
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  await installStageClock(page, true);
  await openPlayingTranscript(page);
  const marker = page.locator(".transcript-highlight"), turns = page.locator(".transcript-turn");
  await expectTranscriptHighlight(page);
  // Record centering separately from the moving highlight; smooth scroll would
  // give the transcript a second, independent motion at every handoff.
  await page.evaluate(() => {
    const probe = window as StageProbe & { transcriptScrolls: ScrollIntoViewOptions[] };
    probe.stageMoves = []; probe.transcriptScrolls = [];
    const scroll = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function(options) {
      if (this.classList.contains("transcript-turn")) probe.transcriptScrolls.push(options as ScrollIntoViewOptions);
      scroll.call(this, options);
    };
  });
  const directory = process.env.CAPTURE_TRANSCRIPT_MOTION;
  const folder = directory && join(directory, `${layout.name}-${theme}-frames`);
  let frame = 0;
  if (folder) await mkdir(folder, { recursive: true });
  const frames = async (count: number, handoff = false) => {
    if (!folder) return;
    if (handoff) await page.evaluate(() => {
      const probe = window as StageProbe & { transcriptAnimations: Animation[] };
      probe.transcriptAnimations = document.getAnimations().filter(animation => {
        const target = (animation.effect as KeyframeEffect).target;
        return target instanceof Element && target.closest(".transcript") && animation.effect!.getComputedTiming().progress !== null;
      });
    });
    for (let index = 0; index < count; index++) {
      // CSS transitions start on Chromium's paint clock; pin their capture
      // time to the same handoff as the positioned highlight.
      if (handoff) await page.evaluate(index => (window as StageProbe & { transcriptAnimations: Animation[] }).transcriptAnimations.forEach(animation => { animation.currentTime = index * 40; }), index);
      await page.screenshot({ path: join(folder, `${String(frame++).padStart(3, "0")}.png`) });
      await page.clock.runFor(40);
    }
  };
  if (directory) await page.screenshot({ path: join(directory, `transcript-${layout.name}-${theme}.png`) });
  await frames(10);
  for (const index of [1, 2]) {
    await stagePosition(page, index * 10 + .1, segment.id);
    await expect(turns.nth(index)).toHaveClass(/turn-active/);
    await expect(marker).toHaveAttribute("data-host", String(index % 2));
    const moves = await page.evaluate(() => (window as StageProbe).stageMoves.filter(move => move.target === "transcript-highlight"));
    expect(moves).toHaveLength(index);
    const motion = await page.evaluate(async () => (await import("/src/lib/motion.ts")).readMotion());
    expect(moves[index - 1].duration).toBe(motion.standard);
    expect(moves[index - 1].easing).toBe(motion.easeMove);
    expect(moves[index - 1].frames[0].transform).not.toBe(moves[index - 1].frames[1].transform);
    expect(moves[index - 1].frames[0].height).not.toBe(moves[index - 1].frames[1].height);
    await expect(marker).toHaveCount(1);
    expect(await turns.nth(index).evaluate(element => ({ background: getComputedStyle(element).backgroundColor, shadow: getComputedStyle(element).boxShadow }))).toEqual({ background: "rgba(0, 0, 0, 0)", shadow: "none" });
    await frames(20, true);
    await page.clock.runFor(motion.standard + 32);
    await expectTranscriptHighlight(page);
  }
  const scrolls = await page.evaluate(() => (window as StageProbe & { transcriptScrolls: ScrollIntoViewOptions[] }).transcriptScrolls);
  expect(scrolls).toEqual([{ block: "center", behavior: "instant" }, { block: "center", behavior: "instant" }]);
  if (directory) {
    for (const [tab, name] of [["Sources 2", "sources"], ["Related coverage", "related"]]) {
      await page.getByRole("tab", { name: tab, exact: true }).click();
      await page.clock.runFor(240);
      await page.screenshot({ path: join(directory, `${name}-${layout.name}-${theme}.png`) });
    }
  }
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: layout.width, height: layout.height });
});

test("transcript publisher chips resolve exact saved citations and light in the speaking host's color", async ({ page }) => {
  await installStageClock(page, true);
  await openPlayingTranscript(page);
  const turns = page.locator(".transcript-turn"), chips = turns.locator(".turn-citations a");
  const publishers = [["Fixture Wire", "Fixture Journal"], ["Fixture Journal", "Fixture Background"], ["Fixture Wire", "Fixture Archive"], [], [], ["Fixture Archive"]];
  for (const [index, names] of publishers.entries()) {
    await expect(turns.nth(index).locator(".turn-citations a")).toHaveText(names);
    if (!names.length) await expect(turns.nth(index).locator(".turn-citations")).toHaveCount(0);
  }
  for (const chip of await chips.all()) {
    const publisher = await chip.textContent();
    const source = transcriptSources.find(source => source.publisher === publisher)!;
    await expect(chip).toHaveAttribute("href", source.url);
    await expect(chip).toHaveAttribute("rel", "noopener noreferrer");
  }
  const lit = async (index: number) => {
    const active = turns.nth(index);
    await expect(active).toHaveClass(/turn-active/);
    const motion = await page.evaluate(async () => (await import("/src/lib/motion.ts")).readMotion());
    await page.clock.runFor(motion.quick + 32);
    const colors = await active.evaluate(element => ({ host: getComputedStyle(element).getPropertyValue("--host-ink").trim(), chips: Array.from(element.querySelectorAll(".turn-citations a")).map(chip => getComputedStyle(chip).color) }));
    const expected = await active.evaluate((element, color) => { const sample = document.createElement("span"); sample.style.color = color; element.append(sample); const value = getComputedStyle(sample).color; sample.remove(); return value; }, colors.host);
    expect(colors.chips).toEqual(Array(colors.chips.length).fill(expected));
    expect(colors.chips.length).toBeGreaterThan(0);
    return expected;
  };
  const mara = await lit(0);
  expect(await turns.nth(1).locator(".turn-citations a").first().evaluate(element => getComputedStyle(element).color)).not.toBe(mara);
  await stagePosition(page, 10.1, segment.id);
  const jules = await lit(1);
  expect(jules).not.toBe(mara);
  expect(await turns.nth(0).locator(".turn-citations a").first().evaluate(element => getComputedStyle(element).color)).not.toBe(mara);
});

test("Sources and Related coverage highlight only rows cited by the active transcript turn", async ({ page }) => {
  await installStageClock(page, true);
  await openPlayingTranscript(page);
  const cited = page.locator(".source-list .source-cited"), publishers = cited.locator(".publisher-line strong");
  await page.getByRole("tab", { name: "Sources 2", exact: true }).click();
  await expect(publishers).toHaveText(["Fixture Wire", "Fixture Journal"]);
  expect(await cited.first().evaluate(element => getComputedStyle(element).backgroundColor)).not.toBe("rgba(0, 0, 0, 0)");
  await stagePosition(page, 10.1, segment.id);
  await expect(publishers).toHaveText(["Fixture Journal"]);
  await expect(cited).toHaveAttribute("data-host", "1");
  await page.getByRole("tab", { name: "Related coverage", exact: true }).click();
  await expect(publishers).toHaveText(["Fixture Background"]);
  await expect(cited).toHaveAttribute("data-host", "1");
  await stagePosition(page, 20.1, segment.id);
  await expect(publishers).toHaveText(["Fixture Archive"]);
  await expect(cited).toHaveAttribute("data-host", "0");
  await stagePosition(page, 30.1, segment.id);
  await expect(cited).toHaveCount(0);
});

for (const preference of ["initial", "during glide"]) test(`transcript reduced motion jumps without animations when requested ${preference}`, async ({ page }) => {
  await installStageClock(page, true);
  if (preference === "initial") await page.emulateMedia({ reducedMotion: "reduce" });
  await openPlayingTranscript(page);
  await stagePosition(page, 10.1, segment.id);
  if (preference === "during glide") {
    expect(await page.locator(".transcript-highlight").evaluate(element => element.getAnimations().length)).toBe(1);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await expect.poll(() => page.locator(".transcript-highlight").evaluate(element => element.getAnimations().length)).toBe(0);
    await expectTranscriptHighlight(page);
    await page.clock.runFor(32);
  }
  await expect.poll(() => page.evaluate(() => document.getAnimations().filter(animation => animation.playState !== "finished").length)).toBe(0);
  await expectTranscriptHighlight(page);
  await stagePosition(page, 20.1, segment.id);
  await expectTranscriptHighlight(page);
  expect(await page.locator(".evidence-tabs").evaluate(element => element.getAnimations({ subtree: true }).length)).toBe(0);
  const moves = await page.evaluate(() => (window as StageProbe).stageMoves.filter(move => move.target === "transcript-highlight"));
  expect(moves).toHaveLength(preference === "initial" ? 0 : 1);
});

test("transcript reader scrolling pauses centering for four seconds without pausing the highlight", async ({ page }) => {
  await installStageClock(page, true);
  await page.setViewportSize({ width: 390, height: 844 });
  await openPlayingTranscript(page);
  const panel = page.getByRole("tabpanel");
  await page.locator(".transcript").dispatchEvent("wheel", { deltaY: 100 });
  await panel.evaluate(element => { element.scrollTop = 40; });
  await stagePosition(page, 50.1, segment.id);
  await page.clock.runFor(300);
  expect(await panel.evaluate(element => element.scrollTop)).toBe(40);
  await expectTranscriptHighlight(page);
  await page.clock.fastForward(4000);
  await stagePosition(page, 40.1, segment.id);
  expect(await panel.evaluate(element => element.scrollTop)).toBeGreaterThan(40);
  await page.clock.runFor(300);
  await expectTranscriptHighlight(page);
});

test("the idle player has no host tag or status row and defaults to Disc ring", async ({ page }) => {
  await fixture(page);
  await expect(page.locator(".stage-body")).toHaveAttribute("data-style", "disc");
  await expect(page.locator(".player-stage .stage-disc")).toBeVisible();
  await expect(page.locator(".host-names, .current-story-label")).toHaveCount(0);
  await expect(page.locator(".stage-story-detail")).toHaveCount(0);
  await expect(page.getByText("Ready when you are", { exact: true })).toHaveCount(0);
  await expect.poll(() => page.locator(".player-stage canvas").evaluate(async (canvas: HTMLCanvasElement) => {
    const { readPalette } = await import("/src/lib/voice-renderers.ts");
    const { first } = readPalette(canvas);
    const pixels = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
    let count = 0;
    for (let i = 0; i < pixels.length; i += 4) if (pixels[i + 3] >= 80 && first.every((channel, index) => Math.abs(channel - pixels[i + index]) <= 4)) count++;
    return count;
  }), { message: "The idle disc edge carries the story hue too" }).toBeGreaterThan(20);
});

for (const theme of ["dark", "light"] as const) test(`public and signed-in playback resolve the same story hue in ${theme}`, async ({ page }) => {
  test.slow(); // Compares the signed-in player and three public views in one journey.
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  await installStageClock(page);
  const state = await fixture(page);
  await playStage(page);
  const colors = (selector: string) => page.locator(selector).evaluate(element => {
    const style = getComputedStyle(element);
    return ["--host-first", "--host-second"].map(name => style.getPropertyValue(name).trim());
  });
  const signedIn = await colors(".stage-body");
  expect(storyHue(segment.id)).not.toBe(storyHue(segment.story_id));
  expect(signedIn).toEqual(await page.evaluate(hue => {
    const style = getComputedStyle(document.documentElement);
    return ["first", "second"].map(slot => style.getPropertyValue(`--story-${hue}-${slot}`).trim());
  }, storyHue(segment.story_id)));
  const recording = {
    id: segment.id, story_id: segment.story_id, title: segment.title, summary: "Fictional public story.", published_at: stamp,
    duration_seconds: 60, audio_url: `/v1/public/stations/${station.id}/segments/${segment.id}/audio`, hosts,
    transcript: segment.turns.map(turn => ({ host_id: turn.host_id, speaker: hosts.find(host => host.id === turn.host_id)!.name, text: turn.text })),
    sources: [], writer: segment.writer, review: segment.review, audio_provider: { name: "fixture", model: "silence", mode: "generated" },
  } satisfies PublicRecording;
  await page.route("**/v1/public/**", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/v1/public/stations") return route.fulfill({ json: { stations: [{ ...station, recorded_count: 1 }] } });
    if (path === `/v1/public/stations/${station.id}`) return route.fulfill({ json: { station: { ...station, recorded_count: 1 }, segments: [recording] } });
    if (path === `/v1/public/stations/${station.id}/segments/${segment.id}`) return route.fulfill({ json: { segment: recording } });
    if (path.endsWith("/audio")) return route.fulfill({ contentType: "audio/wav", body: silence(60) });
    if (path.endsWith("/voice-map")) return route.fulfill({ json: transcriptMap });
    if (["/v1/public/plays", "/v1/public/client-errors"].includes(path)) return route.fulfill({ json: { status: "recorded" } });
    return route.fulfill({ json: { enabled: false } });
  });
  await page.goto(`/listen/${station.id}/${segment.id}`);
  await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect(page.getByRole("status")).toHaveText("Now playing");
  await expect(page.locator(".listen-now .style-preview")).toHaveAttribute("data-style", "disc");
  expect(await colors(".listen-now .style-preview")).toEqual(signedIn);
  expect(await colors(".public-evidence")).toEqual(signedIn);
  await page.goto("/listen");
  await expect(page.locator(".listen-card-art .style-preview")).toHaveAttribute("data-style", "disc");
  expect(await colors(".listen-card-art .style-preview")).toEqual(signedIn);
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "invited", authenticated: false } }));
  await page.goto("/");
  await expect(page.locator(".crate-card .style-preview")).toHaveAttribute("data-style", "disc");
  expect(await colors(".crate-card .style-preview")).toEqual(signedIn);
  expect(state.patches).toEqual([]);
});

for (const style of PLAYER_STYLE_IDS) test(`saved ${style} choices draw Disc ring without changing saved styles`, async ({ page }) => {
  await installStageClock(page);
  const state = await fixture(page, { segments: [citedSegment], voiceMap: transcriptMap, playerStyle: style, stationStyle: "neon" });
  await playStage(page);
  await expect.poll(() => state.voiceMaps.length).toBe(1);
  await stagePosition(page, 12, segment.id);
  await page.clock.runFor(1200);
  const stage = page.locator(".player-stage");
  await expect(stage).toHaveAttribute("data-style", "disc");
  await expect(stage).toHaveAttribute("aria-hidden", "true");
  await expect(stage).toHaveAttribute("data-state", "playing");
  await expect(stage.locator("canvas")).toHaveAttribute("aria-hidden", "true");
  const painted = await stage.locator("canvas").evaluate((canvas: HTMLCanvasElement) => {
    const data = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
    let count = 0; for (let i = 3; i < data.length; i += 4) if (data[i] > 0) count++;
    return count / (canvas.width * canvas.height);
  });
  expect(painted).toBeGreaterThan(.01);
  await expect(stage.locator(".stage-disc")).toBeVisible();
  await expect(page.locator(".live-caption")).toBeVisible();
  expect(state.preferences.player_style).toBe(style);
  expect(state.patches).toEqual([]);
});

test("AI conversations omit the host tag, retain transcript names and disclose AI voices in the menu dialog", async ({ page }) => {
  await installStageClock(page);
  await fixture(page);
  await playStage(page);
  await expect(page.locator(".host-names, .host-tag")).toHaveCount(0);
  await expect(page.getByText("AI hosts", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Player menu", exact: true }).click();
  await page.getByRole("menuitem", { name: "About these voices", exact: true }).click();
  const info = page.getByRole("dialog");
  await expect(info).toContainText("Mara & Jules are AI voices");
  await expect(info).toContainText("recorded, synthetic voices");
  await info.getByRole("button", { name: "Got it", exact: true }).click();
  await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
  await page.getByRole("tab", { name: "Transcript", exact: true }).click();
  await expect(page.locator(".transcript-turn strong")).toHaveText(["Mara", "Jules"]);
});

for (const exception of [
  { writer: "creator", review: "creator-authored-unreviewed", label: "A creator's conversation · Unreviewed", detail: "wrote or edited this transcript. It is unreviewed." },
  { writer: "creator", review: "creator-edited-unreviewed", label: "A creator's conversation · Unreviewed", detail: "wrote or edited this transcript. It is unreviewed." },
  { writer: "preview", review: "source-excerpt-preview", label: "Excerpt preview", detail: "These scripts are source-excerpt previews." },
]) test(`the player labels ${exception.review} conversations`, async ({ page }) => {
  await fixture(page, { segments: [{ ...segment, writer: exception.writer, review: exception.review }] });
  await expect(page.locator(".host-tag")).toHaveText(exception.label);
  await page.getByRole("button", { name: `${exception.label}: about these voices`, exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText(exception.detail);
});

test("Preferences hides styles and saves other preferences without clearing the saved choice", async ({ page }) => {
  const state = await fixture(page, { stationStyle: "lines", playerStyle: "neon" });
  await openAccountPage(page, "Preferences");
  await expect(page.getByRole("radiogroup", { name: "Player style", exact: true })).toHaveCount(0);
  await expect(page.locator(".style-preference, .style-preference-preview")).toHaveCount(0);
  await page.getByRole("combobox", { name: "Preferred listening speed", exact: true }).selectOption("1.25");
  await expect.poll(() => state.patches).toEqual([{ playback_rate: 1.25 }]);
  expect(state.preferences.player_style).toBe("neon");
  await page.reload();
  await expect(page.getByRole("combobox", { name: "Preferred listening speed", exact: true })).toHaveValue("1.25");
  await openSection(page, "Listen");
  await expect(page.locator(".player-stage")).toHaveAttribute("data-style", "disc");
  expect(state.preferences.player_style).toBe("neon");
  expect(state.rendered).toEqual([]);
});

for (const size of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["light", "dark"]) {
  test(`Preferences hides the style picker on ${size.name} in ${theme}`, async ({ page }) => {
    await page.setViewportSize(size);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
    const state = await fixture(page, { playerStyle: "neon" });
    await openAccountPage(page, "Preferences");
    await expect(page.getByRole("radiogroup", { name: "Player style", exact: true })).toHaveCount(0);
    await expect(page.locator(".style-preference, .style-preference-preview")).toHaveCount(0);
    await expect(page.getByRole("switch", { name: "Lighter visuals", exact: true })).toBeVisible();
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: size.width, height: size.height });
    expect(state.patches).toEqual([]);
    expect(state.rendered).toEqual([]);
    expect(state.preferences.player_style).toBe("neon");
  });
}

test("story shades follow the disc, captions, transcript and mini player across stories and themes", async ({ page }) => {
  await installStageClock(page);
  await page.addInitScript(() => { localStorage.setItem("finalfm.theme", "dark"); localStorage.setItem("finalfm.lighter-visuals", "on"); });
  await fixture(page, { segments: [citedSegment, nextSegment], voiceMap: transcriptMap });
  const palette = (selector: string) => page.locator(selector).evaluate(async element => {
    const { readPalette } = await import("/src/lib/voice-renderers.ts");
    const { first, second } = readPalette(element as HTMLElement);
    return { first, second };
  });
  const assertTraceColors = async () => {
    const colors = await palette(".player-stage");
    expect(colors.first).not.toEqual(colors.second);
    const colored = await page.locator(".player-stage canvas").evaluate((canvas: HTMLCanvasElement, colors) => {
      const pixels = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
      let count = 0;
      for (let i = 0; i < pixels.length; i += 4) if (pixels[i + 3] >= 140 && [colors.first, colors.second].some(color => color.every((channel, index) => Math.abs(channel - pixels[i + index]) <= 4))) count++;
      return count;
    }, colors);
    expect(colored, "the canvas must draw the current story's speaker shades").toBeGreaterThan(20);
    return colors;
  };
  await playStage(page);
  await stagePosition(page, 12, segment.id);
  const first = await assertTraceColors();
  expect(await palette(".live-caption")).toEqual(first);
  await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
  await page.getByRole("tab", { name: "Transcript", exact: true }).click();
  await expect(page.locator(".turn-active")).toBeVisible();
  expect(await palette(".transcript-highlight")).toEqual(first);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await openSection(page, "Stories");
  expect(await palette(".persistent-player")).toEqual(first);
  await expect(page.locator(".persistent-story > .rill-mark")).toBeVisible();
  await openSection(page, "Listen");
  expect(await palette(".player-stage")).toEqual(first);
  await finishStageBoundary(page, segment.id, nextSegment.id);
  await stagePosition(page, 12, nextSegment.id);
  const second = await assertTraceColors();
  expect(second).not.toEqual(first);
  expect(await palette(".live-caption")).toEqual(second);
  await page.evaluate(async () => { const { setTheme } = await import("/src/lib/theme.ts"); setTheme("light"); });
  await page.clock.runFor(64);
  const light = await assertTraceColors();
  expect(light).not.toEqual(second);
  expect(await page.locator(".stage-body").evaluate(element => getComputedStyle(element).getPropertyValue("--host-first").trim())).toBe(await page.evaluate(hue => getComputedStyle(document.documentElement).getPropertyValue(`--story-${hue}-first`).trim(), storyHue(nextSegment.story_id)));
});

for (const size of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["light", "dark"]) {
  test(`player cleanup ${size.name} ${theme} stays uncluttered at idle and across two stories`, async ({ page }) => {
    test.setTimeout(60_000);
    await page.setViewportSize(size);
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
    await installStageClock(page, true);
    await fixture(page, { segments: [captionSegment, nextSegment], voiceMap: captionMap });
    const capture = async (state: string) => {
      // Capture a settled caption rather than the middle of its line glide.
      await page.clock.runFor(500);
      expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: size.width, height: size.height });
      if (process.env.PLAYER_CLEANUP_CAPTURE_DIR) {
        await mkdir(process.env.PLAYER_CLEANUP_CAPTURE_DIR, { recursive: true });
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: join(process.env.PLAYER_CLEANUP_CAPTURE_DIR, `${size.name}-${theme}-${state}.png`) });
      }
    };
    await expect(page.locator(".host-names, .current-story-label")).toHaveCount(0);
    await capture("idle");
    await playStage(page);
    await stagePosition(page, 12, segment.id);
    await expect(page.locator(".host-names")).toHaveCount(0);
    await expect(page.locator(".player-stage .stage-disc")).toBeVisible();
    const first = await page.locator(".stage-body").evaluate(element => getComputedStyle(element).getPropertyValue("--host-first"));
    await capture("playing-story-1");
    await finishStageBoundary(page, segment.id, nextSegment.id);
    await stagePosition(page, 12, nextSegment.id);
    await expect(page.locator(".current-story h2")).toHaveText(nextSegment.title);
    expect(await page.locator(".stage-body").evaluate(element => getComputedStyle(element).getPropertyValue("--host-first"))).not.toBe(first);
    await capture("playing-story-2");
  });
}

test("Lighter visuals is remembered on this device only", async ({ page }) => {
  await fixture(page, { playerStyle: "neon" });
  await openAccountPage(page, "Preferences");
  const lighter = page.getByRole("switch", { name: "Lighter visuals", exact: true });
  await expect(lighter).not.toBeChecked();
  await lighter.click();
  await expect(lighter).toBeChecked();
  expect(await page.evaluate(() => localStorage.getItem("finalfm.lighter-visuals"))).toBe("on");
  await page.reload();
  await expect(page.getByRole("switch", { name: "Lighter visuals", exact: true })).toBeChecked();
  // A failing storage keeps the in-memory choice instead of breaking the page.
  await page.evaluate(() => { Storage.prototype.setItem = () => { throw new Error("Storage is disabled."); }; });
  await page.getByRole("switch", { name: "Lighter visuals", exact: true }).click();
  await expect(page.getByRole("switch", { name: "Lighter visuals", exact: true })).not.toBeChecked();
});

test("listener settings stays inside mobile viewport with internal scrolling", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await fixture(page);
  await openAccountPage(page, "Your listening");
  await expect(page.getByTestId("listening-minutes")).toBeVisible();
  await page.getByRole("heading", { name: "Favorite stations" }).scrollIntoViewIfNeeded();
  const dimensions = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight }));
  expect(dimensions.width).toBe(dimensions.viewportWidth);
  expect(dimensions.height).toBe(dimensions.viewportHeight);
  await expect(page.getByRole("contentinfo", { name: "Persistent player" })).toBeVisible();
});

for (const style of ["cover", "lines"] as const) {
  test(`${style} marks preparation until audio is audible and reduced motion holds the scene still`, async ({ page }) => {
    await watchAudio(page);
    let release!: () => void;
    const state = await fixture(page, { audioGate: new Promise<void>(resolve => { release = resolve; }), playerStyle: style });
    const canvas = page.locator(".player-stage");
    await expect(canvas).toHaveAttribute("data-style", "disc");
    await expect(canvas).toHaveAttribute("data-preparing", "false");
    await page.getByRole("button", { name: "Play", exact: true }).click();
    await expect.poll(() => state.prepared.length).toBe(1);
    await expect(canvas).toHaveAttribute("data-preparing", "true");
    await expect(canvas).toHaveAttribute("data-still", "false");
    await page.waitForTimeout(900);
    await expect(canvas).toHaveAttribute("data-animating", "true");
    await page.emulateMedia({ reducedMotion: "reduce" });
    await expect(canvas).toHaveAttribute("data-still", "true");
    await expect(canvas).toHaveAttribute("data-animating", "false");
    const running = () => page.evaluate(() => document.getAnimations().filter(animation => animation.playState === "running").length);
    await expect.poll(running).toBe(0);
    release();
    const control = page.locator(".transport-play");
    await expect(control).toHaveAccessibleName("Pause");
    await expect(control).toHaveAttribute("data-audible", "true");
    expect(await control.evaluate(element => getComputedStyle(element).transitionProperty)).toBe("none");
    await expect(canvas).toHaveAttribute("data-preparing", "false");
    expect(await running()).toBe(0);
    await control.click();
    await expect(control).toHaveAccessibleName("Play");
    await expect(control).toHaveAttribute("data-audible", "false");
    expect(await running()).toBe(0);
  });
}

test("the on-air glow follows audible audio, including buffering, pause and Stop", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await watchAudio(page);
  let release!: () => void;
  await fixture(page, { audioGate: new Promise<void>(resolve => { release = resolve; }) });
  const control = page.locator(".transport-play");
  const glow = () => control.evaluate(element => getComputedStyle(element, "::before").opacity);
  expect(await glow()).toBe("0");
  await control.click();
  await expect(page.locator(".player-stage")).toHaveAttribute("data-preparing", "true");
  release();
  await expect(control).toHaveAccessibleName("Pause");
  await expect.poll(glow).toBe("1");
  await audioEvent(page, "waiting");
  await expect(page.getByText("Loading audio", { exact: true })).toBeVisible();
  await expect(control).toHaveAccessibleName("Pause");
  await expect.poll(glow).toBe("0");
  await audioEvent(page, "playing");
  await expect.poll(glow).toBe("1");
  await control.click();
  await expect(control).toHaveAccessibleName("Play");
  await expect.poll(glow).toBe("0");
  await control.click();
  await expect.poll(glow).toBe("1");
  await page.getByRole("button", { name: "Stop listening", exact: true }).click();
  await expect(control).toHaveAccessibleName("Play");
  await expect.poll(glow).toBe("0");
});

test("play controls share the morph and retain names while preparing, playing and paused", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  let release!: () => void;
  const state = await fixture(page, { audioGate: new Promise<void>(resolve => { release = resolve; }) });
  await openSection(page, "Stories");
  const row = page.locator(".library-play"), bar = page.locator(".persistent-player .transport-play");
  await expect(row).toHaveAccessibleName("Listen");
  await expect(row.locator(".play-pause-icon")).toHaveAttribute("data-playing", "false");
  await row.click();
  await expect(bar).toHaveAccessibleName("Cancel audio preparation");
  for (const control of [row, bar]) {
    await expect(control).toHaveAttribute("data-preparing", "true");
    await expect(control.locator(".loading-indicator")).toHaveCount(0);
    await expect(control.locator(".play-pause-icon")).toHaveAttribute("data-playing", "true");
  }
  release();
  await expect(row).toHaveAccessibleName("Pause story");
  await expect(bar).toHaveAccessibleName("Pause");
  await page.locator(".library-title").click();
  const action = page.getByRole("dialog").locator(".story-listen-action");
  await expect(action).toHaveAccessibleName("Pause story");
  await expect(action.locator("path").first()).toHaveAttribute("d", "M6 4L10 4L10 20L6 20Z");
  await action.click();
  await expect(action).toHaveAccessibleName("Resume story");
  await expect(action.locator("path").first()).toHaveAttribute("d", "M7 4L13 8L13 16L7 20Z");
  await expect(row).toHaveAttribute("aria-label", "Resume story");
  await expect(bar).toHaveAttribute("aria-label", "Play");
  for (const control of [row, bar, action]) await expect(control.locator(".play-pause-icon")).toHaveAttribute("data-playing", "false");
  await action.click();
  for (const control of [row, bar, action]) await expect(control.locator(".play-pause-icon")).toHaveAttribute("data-playing", "true");
  expect(state.rendered).toHaveLength(1);
  expect(await page.evaluate(() => document.getAnimations().filter(animation => animation.playState === "running").length)).toBe(0);
});

test("motion tokens drive script timings, the icon morph and the single audible fade", async ({ page }) => {
  await fixture(page);
  const motion = await page.evaluate(async () => (await import("/src/lib/motion.ts")).readMotion());
  expect(motion).toEqual({ quick: 140, standard: 240, gentle: 420, easeOut: "cubic-bezier(.2, .65, .3, 1)", easeMove: "cubic-bezier(.4, 0, .2, 1)" });
  await page.getByRole("button", { name: "Play", exact: true }).click();
  const control = page.locator(".transport-play");
  await expect(control).toHaveAccessibleName("Pause");
  await page.evaluate(() => {
    document.documentElement.style.setProperty("--motion-quick", "10s");
    document.documentElement.style.setProperty("--motion-gentle", "12s");
  });
  await control.evaluate(element => (element as HTMLButtonElement).click());
  await expect(control).toHaveAccessibleName("Play");
  const transitions = await control.evaluate(element => {
    const animations = element.getAnimations({ subtree: true }).filter(animation => animation instanceof CSSTransition);
    animations.forEach(animation => animation.pause());
    return animations.map(animation => ({ property: (animation as CSSTransition).transitionProperty, ...animation.effect!.getTiming() }));
  });
  const morphs = transitions.filter(animation => animation.property === "d");
  expect(morphs).toHaveLength(2);
  expect(morphs.every(animation => animation.duration === 10000 && animation.easing === "cubic-bezier(0.4, 0, 0.2, 1)")).toBe(true);
  const halfway = await control.locator("path").first().evaluate(element => {
    const morph = element.getAnimations()[0];
    morph.currentTime = 5000;
    return getComputedStyle(element).d;
  });
  expect(halfway).not.toBe('path("M 7 4 L 13 8 L 13 16 L 7 20 Z")');
  expect(halfway).not.toBe('path("M 6 4 L 10 4 L 10 20 L 6 20 Z")');
  await control.evaluate(element => {
    element.getAnimations({ subtree: true }).forEach(animation => animation.finish());
    (element as HTMLButtonElement).click();
  });
  await expect(control).toHaveAccessibleName("Pause");
  const fade = await control.evaluate(element => {
    const animation = element.getAnimations({ subtree: true }).find(animation => animation instanceof CSSTransition && animation.transitionProperty === "opacity");
    animation?.pause();
    return animation?.effect!.getTiming();
  });
  expect(fade?.duration).toBe(12000);
  expect(fade?.iterations).toBe(1);
  const changed = await page.evaluate(async () => (await import("/src/lib/motion.ts")).readMotion());
  expect(changed.quick).toBe(10000);
  expect(changed.gentle).toBe(12000);
});
