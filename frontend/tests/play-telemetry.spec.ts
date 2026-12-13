import { expect, test, type Page, type Route } from "@playwright/test";
import { storyBoundaryFixture, startBoundaryStation, fixtureWave } from "./fixtures/story-boundaries";
import { installStageClock, finishStageBoundary, type StageProbe } from "./fixtures/listen-stage";
import { FiniteFixture } from "./fixtures/finite-listening";
import { fixtureAccess } from "./fixtures/access";

type PlayBody = {
  play_id: string; session_id: string; station_id: string; segment_id: string; publication_id?: string; device_id?: string;
  timezone: string; client: string; control: string; player_style: string; lighter_visuals: boolean; first_audio_ms: number;
  end?: { reason: string; position_ms: number; duration_ms: number; audible_ms: number; covered_mask: number };
};
type Probe = StageProbe & { telemetryKeepalives: boolean[]; mediaActions: Record<string, MediaSessionActionHandler> };
type SpeechProbe = Probe & { stageSpeech: SpeechSynthesisUtterance[] };

async function signedFixture(page: Page, reply?: (route: Route) => Promise<void>, ids = ["a", "b"], deviceSpeech = false) {
  await installStageClock(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(() => {
    localStorage.setItem("finalfm.lighter-visuals", "on");
    const probe = window as Probe; probe.telemetryKeepalives = []; probe.mediaActions = {};
    const fetch = window.fetch;
    window.fetch = (url, init) => { if (String(url).endsWith("/plays")) probe.telemetryKeepalives.push(init?.keepalive ?? false); return fetch(url, init); };
    navigator.mediaSession.setActionHandler = (action, handler) => { if (handler) probe.mediaActions[action] = handler; else delete probe.mediaActions[action]; };
  });
  const state = await storyBoundaryFixture(page, { ids, deviceSpeech, ...(deviceSpeech ? { ready: [] } : {}) });
  state.preferences.player_style = "cover";
  const plays: PlayBody[] = [], sessions: string[] = [];
  page.on("request", request => { if (request.method() === "POST" && request.url().includes("/sessions/")) sessions.push(new URL(request.url()).pathname.split("/").at(-1)!); });
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "invited", authenticated: true, principal: { account_id: "qa-account", listener_id: "qa-listener", role: "listener", handle: "Fixture" }, expires_at: new Date("2027-01-01").toISOString(), access: fixtureAccess("studio") } }));
  await page.route("**/plays", async route => {
    expect(new URL(route.request().url()).pathname).toBe("/v1/listeners/qa-listener/plays");
    expect(route.request().headers()["x-finalfm-listener"]).toBeUndefined();
    plays.push(route.request().postDataJSON());
    return reply ? reply(route) : route.fulfill({ json: { status: "recorded" } });
  });
  return { ...state, plays, sessions };
}

async function tick(page: Page, ms = 1) { await page.clock.fastForward(ms); }

test("signed-in starts and completions have exact bodies, audible bands and the tracker's session", async ({ page }) => {
  const state = await signedFixture(page, undefined, ["a"]);
  await startBoundaryStation(page); await tick(page, 20);
  await expect.poll(() => state.plays.length).toBe(1);
  const first = state.plays[0];
  expect(first.play_id).toMatch(/^[A-Za-z0-9_-]{1,64}$/);
  expect(first).toEqual({ play_id: first.play_id, session_id: state.sessions[0], station_id: "ai-tech", segment_id: "a", publication_id: expect.any(String),
    timezone: await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone), client: "desktop_browser", control: "screen", player_style: "disc", lighter_visuals: true, first_audio_ms: 0 });
  for (let band = 1; band < 20; band++) await tick(page, 3000);
  await tick(page, 2980);
  await expect.poll(async () => { await tick(page); return state.plays.length; }).toBe(2);
  expect(state.plays[1]).toEqual({ ...first, end: { reason: "completed", position_ms: 60_000, duration_ms: 60_000, audible_ms: 60_000, covered_mask: 1_048_575 } });
  expect(state.completions).toHaveLength(1); // Existing fixture validates the exact completion assertion.
  await expect.poll(() => state.heartbeats.some(value => value.listened_ms >= 5000)).toBe(true);
});

for (const reason of ["completed", "paused", "unknown"] as const) test(`70-second device speech with a 60-second estimate sends a valid ${reason} end`, async ({ page }) => {
  const state = await signedFixture(page, undefined, ["a"], true);
  await page.addInitScript(() => {
    const probe = window as SpeechProbe; probe.stageSpeech = [];
    const speech = {
      paused: false, getVoices: () => [],
      speak: (utterance: SpeechSynthesisUtterance) => { probe.stageSpeech.push(utterance); queueMicrotask(() => utterance.onstart?.(new SpeechSynthesisEvent("start", { utterance }))); },
      cancel: () => { speech.paused = false; }, pause: () => { speech.paused = true; }, resume: () => { speech.paused = false; },
    };
    Object.defineProperty(window, "speechSynthesis", { value: speech });
  });
  await page.goto("/");
  await page.getByRole("button", { name: "Play preview", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  // Observe several speech updates before exceeding the estimate, so an
  // estimated coverage mask cannot hide behind an out-of-range final update.
  await tick(page, 35_000); await tick(page, 35_000);
  await expect.poll(() => state.plays.length).toBe(1);
  if (reason === "paused") await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  else await page.evaluate(reason => {
    if (reason === "unknown") window.dispatchEvent(new PageTransitionEvent("pagehide"));
    else {
      const utterance = (window as SpeechProbe).stageSpeech[0];
      utterance.onend?.(new SpeechSynthesisEvent("end", { utterance }));
    }
  }, reason);
  await expect.poll(async () => { await tick(page); return state.plays.length; }).toBe(2);
  const end = state.plays[1].end!;
  expect(state.plays[1]).toEqual({ ...state.plays[0], end: { reason, position_ms: 70_000, duration_ms: 0, audible_ms: 70_000, covered_mask: 0 } });
  // internal/store/listener_plays.go: Play.Validate rejects this predicate.
  expect(end.duration_ms > 0 && end.position_ms > end.duration_ms + 2000).toBe(false);
  expect(state.prepares).toEqual([]); expect(state.audioPrepares).toEqual([]);
});

test("end duration preserves the server tolerance boundary and becomes unknown above it", async ({ page }) => {
  const state = await signedFixture(page);
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  await page.evaluate(async () => {
    const { discoverSession } = await import("/src/lib/session.ts");
    await discoverSession();
    const { PlayTelemetry } = await import("/src/lib/play-telemetry.ts");
    const telemetry = new PlayTelemetry(() => ({ session_id: "tolerance-session", player_style: "cover", lighter_visuals: true }));
    for (const position of [62, 62.001]) {
      telemetry.observe({ phase: "playing", audible: true, transition: false, station: true,
        entry: { segment: { id: "a", channel_id: "ai-tech" } }, elapsed: 0, duration: 60 });
      telemetry.timeupdate(position, 60);
      telemetry.end("completed");
    }
  });
  await expect.poll(async () => { await tick(page); return state.plays.length; }).toBe(4);
  expect(state.plays[1]).toEqual({ ...state.plays[0], end: { reason: "completed", position_ms: 62_000, duration_ms: 60_000, audible_ms: 0, covered_mask: 0 } });
  expect(state.plays[3]).toEqual({ ...state.plays[2], end: { reason: "completed", position_ms: 62_001, duration_ms: 0, audible_ms: 0, covered_mask: 0 } });
});

test("skip, pause/resume, replay, station change and Stop close distinct playback occurrences", async ({ page }) => {
  const state = await signedFixture(page);
  const other = { ...state.station, id: "other", name: "Other fixture station" };
  await page.route("**/v1/channels", route => route.fulfill({ json: [state.station, other] }));
  await page.route("**/v1/channels/other", route => route.fulfill({ json: other }));
  await page.route("**/stations/other/selection", route => route.fulfill({ json: new FiniteFixture("2026-10-13T12:00:00Z").selection("qa-listener", "other", [], route.request().postDataJSON()) }));
  await startBoundaryStation(page); await tick(page, 1000);
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B"); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.find(value => value.end)?.end?.reason; }).toBe("skipped");
  await page.getByRole("button", { name: "Pause", exact: true }).first().click(); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => value.end).at(-1)?.end?.reason; }).toBe("paused");
  await page.getByRole("button", { name: /^(Play|Resume listening)$/ }).first().click(); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => !value.end).length; }).toBe(3);
  const starts = state.plays.filter(value => !value.end);
  expect(starts).toHaveLength(3); expect(new Set(starts.map(value => value.play_id)).size).toBe(3);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click(); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => value.end).at(-1)?.end?.reason; }).toBe("stopped");
  // Starting the station again receives another random ID.
  await page.getByRole("button", { name: "Play", exact: true }).first().click(); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => !value.end).length; }).toBe(4);
  expect(state.plays.filter(value => !value.end).at(-1)?.play_id).not.toBe(starts.at(-1)?.play_id);
  // Lazy route commits use React timers; this journey no longer needs a frozen clock.
  await page.clock.resume();
  await page.getByRole("link", { name: "Stations", exact: true }).first().click();
  await page.getByRole("link", { name: "Open Other fixture station", exact: true }).click();
  await page.getByRole("button", { name: "Listen now", exact: true }).click(); await tick(page);
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => value.end).at(-1)?.end?.reason; }).toBe("station_changed");
});

test("replaying an already heard story uses a new play ID", async ({ page }) => {
  const state = await signedFixture(page);
  await startBoundaryStation(page); await tick(page);
  await expect.poll(() => state.plays.length).toBe(1);
  const id = state.plays[0].play_id;
  await finishStageBoundary(page, "a", "b"); await tick(page);
  await page.getByRole("button", { name: /Already heard/ }).click();
  await page.getByRole("button", { name: "Replay story: Boundary story A", exact: true }).click(); await tick(page);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
  await expect.poll(async () => { await tick(page); return state.plays.filter(value => !value.end && value.segment_id === "a").length; }).toBe(2);
  const replay = state.plays.filter(value => !value.end && value.segment_id === "a").at(-1)!;
  expect(replay.play_id).not.toBe(id);
});

test("seeking does not fill skipped bands, buffering does not add audible time, and pagehide uses keepalive", async ({ page }) => {
  const state = await signedFixture(page);
  await startBoundaryStation(page); await tick(page, 1000);
  await page.evaluate(() => {
    const probe = window as Probe, audio = probe.stageAudio.find(value => probe.recordingSource(value.src).includes("/segments/a/audio"))!;
    audio.dispatchEvent(new Event("seeking")); audio.currentTime = 54;
    audio.dispatchEvent(new Event("waiting"));
  });
  await tick(page, 1000);
  await page.evaluate(() => {
    const probe = window as Probe, audio = probe.stageAudio.find(value => probe.recordingSource(value.src).includes("/segments/a/audio"))!;
    audio.currentTime = 57; audio.dispatchEvent(new Event("playing"));
    audio.dispatchEvent(new Event("timeupdate"));
    window.dispatchEvent(new PageTransitionEvent("pagehide"));
  });
  await expect.poll(() => state.plays.some(value => value.end)).toBe(true);
  expect(state.plays.find(value => value.end)).toEqual({ ...state.plays[0], end: { reason: "unknown", position_ms: 57_000, duration_ms: 60_000, audible_ms: 1000, covered_mask: 1 | (1 << 19) } });
  expect(await page.evaluate(() => (window as Probe).telemetryKeepalives.at(-1))).toBe(true);
});

test("Media Session initiation is labelled lock_screen, including CarPlay actions", async ({ page }) => {
  const state = await signedFixture(page);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  let requested = false;
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  await page.route("**/v1/stories?*", async route => { requested = true; await gate; await route.fallback(); });
  await page.evaluate(() => (window as Probe).mediaActions.play({ action: "play" }));
  await expect.poll(() => requested).toBe(true);
  await tick(page, 100); release();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await tick(page);
  await expect.poll(() => state.plays.length).toBe(1);
  expect(state.plays[0].control).toBe("lock_screen");
  expect(state.plays[0].first_audio_ms).toBe(100);
});

test("a native media failure closes the play and batches its structured diagnostic", async ({ page }) => {
  const state = await signedFixture(page);
  const batches: unknown[] = [];
  await page.route("**/client-errors", route => { batches.push(route.request().postDataJSON()); return route.fulfill({ json: { accepted: 1, dropped: 0 } }); });
  await startBoundaryStation(page); await tick(page);
  await page.evaluate(() => {
    const probe = window as Probe, audio = probe.stageAudio.find(value => probe.recordingSource(value.src).includes("/segments/a/audio"))!;
    Object.defineProperty(audio, "error", { configurable: true, value: { name: "MediaError", code: 3, message: "private decoder text https://private.test/?secret=1" } });
    audio.dispatchEvent(new Event("error"));
  });
  await tick(page, 10_001);
  await expect.poll(async () => { await tick(page); return batches.length; }).toBe(1);
  const expectedBuild = process.env.FINALFM_E2E_BUILT === "1" ? expect.stringMatching(/^asset\.[A-Za-z0-9_-]{8}$/) : "development";
  expect(batches[0]).toEqual({ errors: [{ kind: "media_error", name: "MediaError", code: "3", frame: "", route: "/", build: expectedBuild, client: "desktop_browser", play_id: state.plays[0].play_id, station_id: "ai-tech" }] });
  expect(state.plays.find(value => value.end)?.end?.reason).toBe("error");
  expect(JSON.stringify(batches)).not.toMatch(/private|message|stack|https?:/);
});

test("blocked autoplay reports the failure and failed first audio without creating a play", async ({ page }) => {
  const state = await signedFixture(page);
  const batches: { errors: { kind: string }[] }[] = [];
  await page.route("**/client-errors", route => { batches.push(route.request().postDataJSON()); return route.fulfill({ json: { accepted: 2, dropped: 0 } }); });
  await page.addInitScript(() => { window.Audio.prototype.play = () => Promise.reject(new DOMException("private blocked text", "NotAllowedError")); });
  await page.goto("/");
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Recording ready. Press play to listen.")).toBeVisible();
  await tick(page, 10_001);
  await expect.poll(async () => { await tick(page); return batches.length; }).toBe(1);
  expect(batches[0].errors.map(value => value.kind)).toEqual(["autoplay_blocked", "first_audio_failed"]);
  expect(state.plays).toEqual([]);
  expect(JSON.stringify(batches)).not.toMatch(/private|message|stack|https?:/);
});

for (const status of [400, 401, 404]) test(`telemetry ${status} is silent and never retried; unsupported endpoints stay disabled`, async ({ page }) => {
  const state = await signedFixture(page, route => route.fulfill({ status, json: { error: "fixture_telemetry_failure" } }));
  const firstPlay = page.waitForResponse(value => new URL(value.url()).pathname.endsWith("/plays") && value.status() === status);
  await startBoundaryStation(page); await tick(page);
  await firstPlay;
  await expect.poll(() => state.plays.length).toBe(1);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click(); await tick(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await tick(page, 20_001);
  await expect.poll(() => state.heartbeats.some(value => value.listened_ms >= 5000)).toBe(true);
  const startID = state.plays[0].play_id;
  expect(state.plays.filter(value => value.play_id === startID && !value.end)).toHaveLength(1);
  if (status !== 400) expect(state.plays).toHaveLength(1);
});

for (const status of [429, 500, "network"] as const) test(`telemetry ${status} has at most one delayed retry`, async ({ page }) => {
  const state = await signedFixture(page, route => status === "network" ? route.abort("failed") : route.fulfill({ status, json: { error: "fixture_telemetry_failure" } }));
  await startBoundaryStation(page); await tick(page);
  await expect.poll(() => state.plays.length).toBe(1);
  await tick(page, 9998); expect(state.plays).toHaveLength(1);
  await tick(page, 4); await expect.poll(() => state.plays.length).toBe(2);
  expect(state.plays[1]).toEqual(state.plays[0]);
  await tick(page, 20_000); expect(state.plays).toHaveLength(2);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
});

test("page departure cannot bypass a pending retry's delay", async ({ page }) => {
  const state = await signedFixture(page, route => route.fulfill({ status: 500, json: { error: "transient_fixture" } }));
  const response = page.waitForResponse(value => new URL(value.url()).pathname.endsWith("/plays") && value.status() === 500);
  await startBoundaryStation(page); await tick(page);
  await response;
  await tick(page, 500);
  const id = state.plays[0].play_id;
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide")));
  await expect.poll(() => state.plays.some(value => value.play_id === id && value.end?.reason === "unknown")).toBe(true);
  expect(state.plays.filter(value => value.play_id === id && !value.end)).toHaveLength(1);
  await tick(page, 10_001);
  expect(state.plays.filter(value => value.play_id === id && !value.end)).toHaveLength(1);
});

test("10-second telemetry responses never hold playback, skipping or heartbeats", async ({ page }) => {
  let responses = 0;
  const state = await signedFixture(page, async route => {
    await new Promise(resolve => setTimeout(resolve, 10_000));
    responses++;
    await route.fulfill({ json: { status: "recorded" } }).catch(() => {});
  });
  await startBoundaryStation(page); await tick(page);
  await expect.poll(() => state.plays.length).toBe(1);
  await tick(page, 5001);
  await expect.poll(() => state.heartbeats.some(value => value.listened_ms >= 5000)).toBe(true);
  await page.getByRole("button", { name: "Next story", exact: true }).first().click();
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.completions).toEqual([]);
  expect(responses).toBe(0);
});

async function guestFixture(page: Page) {
  const station = { id: "public-fixture", name: "Public fixture", description: "Local fixture", hosts: [{ id: "mara", name: "Mara" }], recorded_count: 1 };
  const recording = { id: "public-a", title: "Public story", summary: "Fixture", published_at: "2026-10-26T12:00:00Z", duration_seconds: 60,
    audio_url: "/v1/public/stations/public-fixture/segments/public-a/audio", hosts: station.hosts, transcript: [], sources: [], writer: "fixture", review: "fixture", audio_provider: { name: "fixture", model: "fixture", mode: "fixture" } };
  const plays: PlayBody[] = [];
  await page.route("**/v1/**", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "invited", authenticated: false } });
    if (path === "/v1/public/stations") return route.fulfill({ json: { stations: [station] } });
    if (path === "/v1/public/stations/public-fixture") return route.fulfill({ json: { station, segments: [recording] } });
    if (path.endsWith("/segments/public-a")) return route.fulfill({ json: { segment: recording } });
    if (path === "/v1/public/plays") { plays.push(route.request().postDataJSON()); return route.fulfill({ json: { status: "recorded" } }); }
    if (path.endsWith("/audio")) return route.fulfill({ contentType: "audio/wav", body: fixtureWave(60) });
    return route.fulfill({ status: 404, json: { error: "not_found" } });
  });
  return plays;
}

for (const status of [401, 404]) test(`an older guest telemetry ${status} disables further sends without interrupting audio`, async ({ page }) => {
  await guestFixture(page);
  let requests = 0;
  await page.route("**/v1/public/plays", route => { requests++; return route.fulfill({ status, json: { error: "unsupported_fixture" } }); });
  await page.goto("/listen/public-fixture"); await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect.poll(() => requests).toBe(1);
  await page.getByRole("button", { name: "Pause recording", exact: true }).click();
  await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect(page.getByRole("status")).toHaveText("Now playing");
  await expect.poll(() => page.locator("audio").evaluate(audio => !audio.paused)).toBe(true);
  expect(requests).toBe(1);
});

test("guest plays use the public endpoint and keep the device ID across reloads", async ({ page }) => {
  const plays = await guestFixture(page);
  await page.goto("/listen/public-fixture"); await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect.poll(() => plays.length).toBe(1);
  const id = await page.evaluate(() => localStorage.getItem("finalfm.device-id"));
  expect(plays[0]).toMatchObject({ device_id: id, station_id: "public-fixture", segment_id: "public-a", player_style: "disc", client: "desktop_browser" });
  await page.reload(); await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect.poll(() => plays.filter(value => !value.end).length).toBe(2);
  expect(plays.filter(value => !value.end).at(-1)?.device_id).toBe(id);
  expect(plays.filter(value => !value.end).at(-1)?.play_id).not.toBe(plays[0].play_id);
});

test("guest playback works with a page-local device ID when storage throws", async ({ page }) => {
  await page.addInitScript(() => {
    Storage.prototype.getItem = () => { throw new Error("Storage disabled"); };
    Storage.prototype.setItem = () => { throw new Error("Storage disabled"); };
  });
  const plays = await guestFixture(page);
  await page.goto("/listen/public-fixture"); await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect.poll(() => plays.length).toBe(1);
  await page.getByRole("button", { name: "Pause recording", exact: true }).click();
  await expect.poll(() => plays.length).toBe(2);
  expect(plays[1].device_id).toBe(plays[0].device_id); expect(plays[1].end?.reason).toBe("paused");
});
