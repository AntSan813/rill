import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { readFileSync } from "node:fs";
import type { PublicRecording, PublicStation } from "../src/lib/public-listening";
import type { AdBasis, SponsorSpotPolicyEntry } from "../src/lib/advertising-api";
import { fixtureAccess } from "./fixtures/access";
import { googleFixture, placement, type Probe } from "./fixtures/google-ads";
import { withoutModernAbortSignals } from "./fixtures/older-browser";
import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";

const hosts = [{ id: "mara", name: "Mara" }, { id: "jules", name: "Jules" }];
const station: PublicStation = { id: "public-fixture", name: "Fictional public station", description: "Local browser fixtures. These are not real news or reviewed provider speech.", hosts, recorded_count: 2 };
// Animated layout and multi-page checks include software shader startup on loaded hosts.
const PUBLIC_LAYOUT_TIMEOUT = 60_000;
const recordings: PublicRecording[] = ["a", "b", "older"].map(id => ({ id, story_id: `public-story-${id}`, title: `Fictional public story ${id}`, summary: "An explicitly fictional public-listening fixture.", published_at: "2026-10-15T12:00:00Z", duration_seconds: 30, audio_url: `/v1/public/stations/${station.id}/segments/${id}/audio?key=frozen-${id}`, hosts, transcript: [{ host_id: "mara", speaker: "Mara", text: `Frozen fictional transcript ${id}.` }, { host_id: "jules", speaker: "Jules", text: "This is local fixture audio, never provider speech." }], sources: [{ title: `Frozen fictional source ${id}`, url: `https://fixture.example/public-${id}` }], writer: "fixture", review: "source-excerpt-preview", audio_provider: { name: "fixture", model: "silence", mode: "generated" } }));
function silence() {
  const size = 30 * 8000 * 2, wave = Buffer.alloc(44 + size);
  wave.write("RIFF", 0); wave.writeUInt32LE(36 + size, 4); wave.write("WAVEfmt ", 8); wave.writeUInt32LE(16, 16);
  wave.writeUInt16LE(1, 20); wave.writeUInt16LE(1, 22); wave.writeUInt32LE(8000, 24); wave.writeUInt32LE(16000, 28);
  wave.writeUInt16LE(2, 32); wave.writeUInt16LE(16, 34); wave.write("data", 36); wave.writeUInt32LE(size, 40);
  return wave;
}
/** A measured voice map for a fixture recording: Mara's turn, ten seconds with no one speaking, then Jules's. */
const voiceMap = { frame_ms: 50, levels: Array.from({ length: 600 }, (_, frame) => frame % 6 < 3 ? 85 : 20), turns: [{ host_id: "mara", start: 0, end: 10 }, { host_id: "jules", start: 20, end: 30 }] };
/** Stations around the fixture's for the directory: one whose recordings can't be read, then playable extras. */
const brokenStation: PublicStation = { ...station, id: "public-withdrawn", name: "Withdrawn fixture station", recorded_count: 1 };
const extraStation = (index: number): PublicStation => ({ ...station, id: `public-extra-${index}`, name: `Extra fixture station ${index}`, recorded_count: 1 });
async function fixture(page: Page, options: { empty?: boolean; failure?: boolean; detailFailure?: boolean; audioFailure?: boolean; extraStations?: number; signedIn?: boolean; configuredAds?: boolean; audioAds?: { basis: AdBasis; interval: number }; opus?: boolean; sponsorSpots?: SponsorSpotPolicyEntry[]; googleAudio?: boolean } = {}) {
  const requests: { path: string; method: string; url: string }[] = [], errors: string[] = [], violations: string[] = [], sponsorPlays: { play_id: string; spot_id: string; heard_ms: number; completed: boolean; device_id: string }[] = [], editorialPlays: { segment_id: string; end?: { audible_ms: number; reason: string } }[] = [];
  const withDuration = (recording: PublicRecording) => options.opus ? { ...recording, duration_seconds: 2 } : recording;
  const control = { failure: !!options.failure, detailFailure: !!options.detailFailure, audioFailure: !!options.audioFailure, signedIn: !!options.signedIn, unmeasured: new Set<string>() };
  const extras = Array.from({ length: options.extraStations ?? 0 }, (_, index) => extraStation(index + 1));
  let sdk = 0;
  page.on("pageerror", error => errors.push(error.message));
  await page.route("https://pagead2.googlesyndication.com/**", route => { sdk++; return route.fulfill({ contentType: "application/javascript", body: "window.adsbygoogle={push(){}}; // Fictional local SDK; no advertiser request." }); });
  await page.route("**/v1/**", route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    requests.push({ path, method: request.method(), url: url.href });
    if (request.headers()["x-finalfm-listener"] || request.headers()["x-finalfm-admin"] || url.searchParams.has("listener")) violations.push(path);
    const json = (value: unknown, status = 200) => route.fulfill({ status, json: value });
    if (path === "/v1/auth/session") return json(control.signedIn ? { mode: "invited", authenticated: true, principal: { account_id: "public-account", listener_id: "public-listener", handle: "PublicFixture", role: "listener" }, expires_at: new Date(Date.now() + 3600000).toISOString(), access: fixtureAccess("studio") } : { mode: "invited", authenticated: false });
    if (path === "/v1/public/plays" || path === "/v1/public/client-errors") {
      expect(request.method()).toBe("POST");
      expect(request.postDataJSON().device_id).toMatch(/^[A-Za-z0-9_-]{1,64}$/);
      if (path === "/v1/public/plays") editorialPlays.push(request.postDataJSON());
      return json({ status: "recorded" });
    }
    if (path === "/v1/public/sponsor-plays") {
      expect(request.method()).toBe("POST");
      const body = request.postDataJSON(); expect(body.device_id).toMatch(/^[A-Za-z0-9_-]{1,64}$/);
      sponsorPlays.push(body); return json({ status: "recorded" });
    }
    if (/^\/v1\/sponsor-spots\/[^/]+\/audio$/.test(path)) return route.fulfill({ contentType: "audio/wav", headers: { "Accept-Ranges": "bytes" }, body: silence() });
    if (path === "/v1/public/stations") return control.failure ? json({ error: "fixture_unavailable" }, 503) : json({ stations: options.empty ? [] : extras.length ? [station, brokenStation, ...extras] : [station] });
    const extra = extras.find(item => path === `/v1/public/stations/${item.id}`);
    if (extra) return json({ station: extra, segments: recordings.slice(0, 1) });
    if (path === `/v1/public/stations/${station.id}`) return control.detailFailure ? json({ error: "fixture_unavailable" }, 503) : json({ station, segments: recordings.slice(0, 2).map(withDuration) });
    if (path === "/v1/public/ad-policy") return json({ revision: 1, effective_tier: "free", enabled: !!options.audioAds, basis: options.audioAds?.basis ?? "unconfigured", interval: options.audioAds?.interval ?? null, ad_free: false, sponsor_spots: options.sponsorSpots ?? [], google: { ...placement, audio_enabled: options.googleAudio ?? (!!options.audioAds && !options.sponsorSpots), display_enabled: !!options.configuredAds } });
    const exact = path.match(new RegExp(`^/v1/public/stations/${station.id}/segments/([^/]+)(/audio|/voice-map)?$`));
    if (exact) {
      const recording = recordings.find(item => item.id === exact[1]);
      if (!recording) return json({ error: "not_found" }, 404);
      if (!exact[2]) return json({ segment: withDuration(recording) });
      expect(url.searchParams.get("key")).toBe(`frozen-${recording.id}`);
      if (exact[2] === "/voice-map") return control.unmeasured.has(recording.id) ? json({ error: "not_found" }, 404) : json(voiceMap);
      if (control.audioFailure) return json({ error: "fixture_unavailable" }, 503);
      // Like the server, answer byte ranges so the browser can seek the recording.
      const wave = options.opus ? readFileSync(new URL("./fixtures/opus-tone.mp4", import.meta.url)) : silence(), range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      const contentType = options.opus ? "audio/mp4" : "audio/wav";
      if (!range) return route.fulfill({ contentType, headers: { "Accept-Ranges": "bytes" }, body: wave });
      const start = Number(range[1]), end = range[2] ? Math.min(Number(range[2]), wave.length - 1) : wave.length - 1;
      return route.fulfill({ status: 206, contentType, headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${wave.length}` }, body: wave.subarray(start, end + 1) });
    }
    if (path.startsWith("/v1/public/stations/")) return json({ error: "not_found" }, 404);
    violations.push(`${request.method()} ${path}`);
    return json({ error: "protected_fixture" }, 401);
  });
  return { requests, errors, violations, control, sponsorPlays, editorialPlays, sdk: () => sdk };
}
function publicOnly(value: Awaited<ReturnType<typeof fixture>>) {
  expect(value.violations).toEqual([]); expect(value.errors).toEqual([]);
  expect(value.requests.every(request => request.method === "GET" && (request.path === "/v1/auth/session" || request.path.startsWith("/v1/public/")) || ["GET", "HEAD"].includes(request.method) && request.path.startsWith("/v1/sponsor-spots/") || request.method === "POST" && ["/v1/public/plays", "/v1/public/client-errors", "/v1/public/sponsor-plays"].includes(request.path))).toBeTruthy();
}
async function play(page: Page) { await page.getByRole("button", { name: "Play recording", exact: true }).click(); await expect(page.getByRole("status")).toHaveText("Now playing"); }

/** Count request initiation in the browser: virtual time can outrun route events in Node. */
async function watchPublicReads(page: Page, path: string) {
  await page.addInitScript(path => {
    const original = window.fetch;
    let reads = 0;
    Object.defineProperty(window, "fixturePublicReads", { get: () => reads });
    window.fetch = (input, init) => {
      if (new URL(input instanceof Request ? input.url : String(input), location.href).pathname === path) reads++;
      return original(input, init);
    };
  }, path);
  return () => page.evaluate(() => (window as Window & { fixturePublicReads: number }).fixturePublicReads);
}

test("public recordings from an older server remain playable without story identity", async ({ page }) => {
  const state = await fixture(page);
  await page.route(`**/v1/public/stations/${station.id}`, route => route.fulfill({ json: {
    station, segments: recordings.slice(0, 2).map(recording => ({ ...recording, story_id: undefined })),
  } }));
  await page.goto(`/listen/${station.id}`);
  await expect(page.locator(".listen-now .style-preview")).toHaveAttribute("data-style", "disc");
  await expect(page.locator(".stage-disc")).toBeVisible();
  await play(page);
  await expect(page.getByText(recordings[0].transcript[0].text, { exact: true })).toBeVisible();
  publicOnly(state);
});

/** WCAG contrast between an element's text color and its own background color. */
function contrast(locator: Locator) {
  return locator.evaluate(element => {
    const style = getComputedStyle(element);
    const luminance = (color: string) => {
      const values = color.match(/[0-9.]+/g)!.slice(0, 3).map(Number).map(value => { const channel = value / 255; return channel <= .04045 ? channel / 12.92 : ((channel + .055) / 1.055) ** 2.4; });
      return values[0] * .2126 + values[1] * .7152 + values[2] * .0722;
    };
    const foreground = luminance(style.color), background = luminance(style.backgroundColor);
    return (Math.max(foreground, background) + .05) / (Math.min(foreground, background) + .05);
  });
}
async function noDocumentScroll(page: Page) { expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize()); }

for (const landing of [false, true]) test(`public ${landing ? "landing" : "recording"} plays genuine Opus on its exact timeline`, async ({ page }) => {
  const state = await fixture(page, { opus: true });
  await page.goto(landing ? "/" : `/listen/${station.id}`);
  await page.getByRole("button", { name: landing ? "Start listening" : "Play recording", exact: true }).click();
  const audio = page.locator("audio");
  await expect.poll(() => audio.evaluate(audio => !audio.paused && Number.isFinite(audio.duration))).toBe(true);
  expect(await audio.evaluate(audio => audio.duration)).toBeCloseTo(2, 4);
  await audio.evaluate(audio => audio.pause());
  if (!landing) await expect(page.locator(".public-time")).toContainText("/ 0:02");
  for (const seconds of [1, 1.8, .3]) {
    expect(await audio.evaluate((audio, seconds) => new Promise<number>(resolve => {
      audio.addEventListener("seeked", () => resolve(audio.currentTime), { once: true }); audio.currentTime = seconds;
    }), seconds)).toBeCloseTo(seconds, 1);
  }
  publicOnly(state);
});

for (const landing of [false, true]) for (const opus of [false, true]) test(`public ${landing ? "landing" : "recording"} ${opus ? "reports a native playback failure" : "preserves WAV playback"} when canPlayType denies Opus`, async ({ page }) => {
  await withoutModernAbortSignals(page);
  if (opus) await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(opus => {
    const canPlay = HTMLMediaElement.prototype.canPlayType;
    HTMLMediaElement.prototype.canPlayType = function(type) { return type === 'audio/mp4; codecs="opus"' ? "" : canPlay.call(this, type); };
    // Chromium decodes Opus; emulate the native rejection from an older device.
    if (opus) HTMLMediaElement.prototype.play = function() { return Promise.reject(new DOMException("Unsupported codec", "NotSupportedError")); };
  }, opus);
  const state = await fixture(page, { opus });
  await page.goto(landing ? "/" : `/listen/${station.id}`);
  await page.getByRole("button", { name: landing ? "Start listening" : "Play recording", exact: true }).click();
  if (opus) {
    await expect(page.locator(landing ? ".crate-now" : ".public-audio-error")).toContainText("This recording couldn’t play.");
    expect(state.requests.filter(request => request.method === "HEAD")).toEqual([]);
    expect(state.violations).toEqual([]); expect(state.errors).toEqual([]);
    expect(state.requests.every(request => ["GET", "HEAD"].includes(request.method) && (request.path === "/v1/auth/session" || request.path.startsWith("/v1/public/")) || request.method === "POST" && ["/v1/public/plays", "/v1/public/client-errors"].includes(request.path))).toBe(true);
    await noDocumentScroll(page);
  } else {
    await expect(landing ? page.locator(".crate-now") : page.getByRole("status")).toContainText("Now playing");
    await expect(page.getByText(/couldn’t play/)).toHaveCount(0);
    publicOnly(state);
  }
});

test("signed-out landing plays the newest recording, continues on its station and preserves sign-in access", async ({ page }) => {
  const state = await fixture(page);
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Keep up. Then get on with your day.", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: `Play ${recordings[1].title}`, exact: true })).toBeVisible();
  // The landing names no hosts and adds no generated-content badge.
  await expect(page.locator(".crate")).not.toContainText(/Mara|Jules|AI-hosted/);
  expect(state.requests.some(request => request.path.endsWith("/audio"))).toBeFalsy(); expect(state.sdk()).toBe(0);
  await page.getByRole("button", { name: "Start listening", exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[0].title);
  await expect(page.locator('.crate-card[data-playing]')).toHaveCount(1);
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/a/audio?key=frozen-a");
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(page.locator(".crate-now")).toContainText("Paused");
  await page.getByRole("button", { name: "Resume", exact: true }).click();
  await expect(page.locator(".crate-now")).toContainText("Now playing");
  // A finished story continues with the next recording on the same station.
  await page.locator("audio").evaluate(audio => { audio.pause(); audio.dispatchEvent(new Event("ended")); });
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/b/audio?key=frozen-b");
  await page.getByRole("link", { name: "Transcript and sources", exact: true }).click();
  await expect(page.getByText("Frozen fictional transcript b.", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: /Frozen fictional source b/ })).toHaveAttribute("href", "https://fixture.example/public-b");
  await page.goto("/");
  await page.getByRole("banner").getByRole("link", { name: "Sign in", exact: true }).click();
  await expect(page).toHaveURL(/\/sign-in$/); await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Set your password with an invitation", exact: true }).click();
  await expect(page.getByLabel("Invitation code", { exact: true })).toBeVisible();
  publicOnly(state);
});

test("a station page seeks, pauses, continues to the next story and follows it in the address", async ({ page }) => {
  const state = await fixture(page);
  await page.goto(`/listen/${station.id}`); await play(page);
  // Playing the story already shown gives the address its permalink too.
  await expect(page).toHaveURL(new RegExp(`/listen/${station.id}/a$`));
  await page.getByLabel("Seek recording", { exact: true }).evaluate(input => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "6"); input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await expect.poll(() => page.locator("audio").evaluate(audio => Math.floor(audio.currentTime))).toBe(6);
  await page.getByRole("button", { name: "Pause recording", exact: true }).click();
  await expect(page.getByRole("status")).toHaveText("Paused");
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.paused)).toBeTruthy();
  // A paused story that reaches its end, as browsers report when it's seeked there, doesn't start the next one.
  await page.locator("audio").evaluate(audio => audio.dispatchEvent(new Event("ended")));
  await expect(page.getByRole("status")).toHaveText("Paused");
  await expect(page.getByRole("heading", { name: recordings[0].title, exact: true })).toBeVisible();
  expect(await page.locator("audio").evaluate(audio => audio.paused && audio.currentSrc.includes("segments/a/audio"))).toBe(true);
  await play(page);
  // A finished story continues with the next one on the same audio element, and the address follows it.
  await page.locator("audio").evaluate(audio => { (window as Window & { firstPublicAudio?: HTMLAudioElement }).firstPublicAudio = audio; audio.pause(); audio.dispatchEvent(new Event("ended")); });
  await expect(page.getByRole("heading", { name: recordings[1].title, exact: true })).toBeVisible();
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/b/audio?key=frozen-b");
  expect(await page.locator("audio").evaluate(audio => audio === (window as Window & { firstPublicAudio?: HTMLAudioElement }).firstPublicAudio)).toBe(true);
  await expect(page).toHaveURL(new RegExp(`/listen/${station.id}/b$`));
  await expect(page.getByText("Frozen fictional transcript b.", { exact: true })).toBeVisible();
  // Choosing a story from the list plays it at once.
  await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
  await expect(page.getByRole("heading", { name: recordings[0].title, exact: true })).toBeVisible();
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/a/audio?key=frozen-a");
  await expect(page).toHaveURL(new RegExp(`/listen/${station.id}/a$`));
  // The last story ends the station's run.
  await page.getByRole("button", { name: `Play ${recordings[1].title}`, exact: true }).click(); await expect(page.getByRole("status")).toHaveText("Now playing");
  // A real ending pauses first; wait for that pause before the end arrives.
  await page.locator("audio").evaluate(audio => new Promise<void>(resolve => { audio.addEventListener("pause", () => resolve(), { once: true }); audio.pause(); }));
  await page.locator("audio").evaluate(audio => audio.dispatchEvent(new Event("ended")));
  await expect(page.getByRole("status")).toHaveText("Recording finished");
  await expect(page.getByRole("button", { name: "Replay recording", exact: true })).toBeVisible();
  expect(state.requests.filter(request => request.path.endsWith("/audio")).every(request => /segments\/(a|b)\/audio\?key=frozen-(a|b)/.test(request.url))).toBeTruthy();
  publicOnly(state);
});

test("the Listen page plays a station from its card and continues on that station", async ({ page }) => {
  const state = await fixture(page);
  await page.goto("/listen");
  const card = page.locator(".listen-card").filter({ hasText: station.name });
  await expect(card.getByRole("link", { name: station.name })).toHaveAttribute("href", `/listen/${station.id}`);
  await card.getByRole("button", { name: `Play ${station.name}`, exact: true }).click();
  await expect(card.getByRole("status")).toContainText(recordings[0].title);
  await expect(card).toHaveAttribute("data-playing", "true");
  await page.locator("audio").evaluate(audio => { audio.pause(); audio.dispatchEvent(new Event("ended")); });
  await expect(card.getByRole("status")).toContainText(recordings[1].title);
  await card.getByRole("button", { name: `Pause ${station.name}`, exact: true }).click();
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.paused)).toBeTruthy();
  await noDocumentScroll(page); publicOnly(state);
});

test("a recording that failed to load plays when reloaded", async ({ page }) => {
  const state = await fixture(page, { audioFailure: true });
  await page.goto(`/listen/${station.id}`);
  await page.getByRole("button", { name: "Play recording", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("This recording couldn’t play.");
  state.control.audioFailure = false;
  await page.getByRole("button", { name: "Reload recording", exact: true }).click();
  await expect(page.getByRole("status")).toHaveText("Now playing");
  await expect(page.getByRole("alert")).toHaveCount(0); publicOnly(state);
});

test("the Listen page keeps healthy stations when one can't be read, and shows more on request", async ({ page }) => {
  const state = await fixture(page, { extraStations: 12 });
  await page.goto("/listen");
  // The first page asks for twelve stations; the withdrawn one is left out instead of hiding the rest.
  await expect(page.locator(".listen-card")).toHaveCount(11);
  await expect(page.getByRole("heading", { name: brokenStation.name })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Extra fixture station 11" })).toHaveCount(0);
  const reads = () => state.requests.filter(request => /^\/v1\/public\/stations\/[^/]+$/.test(request.path)).length;
  expect(reads()).toBe(12);
  await page.getByRole("button", { name: "Show more stations", exact: true }).click();
  await expect(page.locator(".listen-card")).toHaveCount(13);
  await expect(page.getByRole("button", { name: "Show more stations", exact: true })).toHaveCount(0);
  // Only the stations not read yet are read.
  expect(reads()).toBe(14);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

test("the signed-in header fits a small phone", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 700 });
  const state = await fixture(page, { signedIn: true });
  await page.goto("/listen");
  const action = page.getByRole("banner").getByRole("link", { name: "Your station", exact: true });
  await expect(action).toBeVisible();
  expect(await page.locator(".public-header").evaluate(header => header.scrollWidth <= header.clientWidth)).toBe(true);
  expect((await action.boundingBox())!.x + (await action.boundingBox())!.width).toBeLessThanOrEqual(320 - 16); publicOnly(state);
});

test("an exact older public permalink keeps its frozen transcript beyond the browse window", async ({ page }) => {
  const state = await fixture(page);
  await page.goto(`/listen/${station.id}/older`);
  await expect(page.getByRole("heading", { name: recordings[2].title, exact: true })).toBeVisible();
  await expect(page.getByText("Frozen fictional transcript older.", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: /Frozen fictional source older/ })).toHaveAttribute("href", "https://fixture.example/public-older");
  await expect(page.getByText("This is a demo recording.", { exact: false })).toBeVisible(); publicOnly(state);
});

test("unavailable public catalog can be retried without automatic reads", async ({ page }) => {
  const catalogReads = await watchPublicReads(page, "/v1/public/stations");
  await page.clock.install();
  const state = await fixture(page, { failure: true });
  await page.goto("/listen");
  await expect(page.getByRole("alert")).toContainText("couldn’t load the recordings");
  // Nothing retries on its own; development's StrictMode may read twice on mount, so count from here.
  const catalogBefore = await catalogReads();
  await page.clock.fastForward(30_000); expect(await catalogReads()).toBe(catalogBefore);
  state.control.failure = false; await page.getByRole("button", { name: "Try again", exact: true }).click();
  await expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible(); publicOnly(state);
});

test("unavailable public station recordings can be retried without automatic reads", async ({ page }) => {
  const detailReads = await watchPublicReads(page, `/v1/public/stations/${station.id}`);
  const retried = await fixture(page, { detailFailure: true });
  await page.clock.install();
  await page.goto("/");
  await expect(page.getByRole("alert")).toContainText("couldn’t load the recordings");
  const detailBefore = await detailReads();
  await page.clock.fastForward(30_000); expect(await detailReads()).toBe(detailBefore);
  retried.control.detailFailure = false; await page.getByRole("button", { name: "Try again", exact: true }).click();
  await expect(page.getByRole("button", { name: "Start listening", exact: true })).toBeEnabled(); publicOnly(retried);
});

test("empty public listening makes no content claims", async ({ page }) => {
  const empty = await fixture(page, { empty: true });
  await page.goto("/"); await expect(page.getByText("A good story is on its way. Check back soon.", { exact: true })).toBeVisible();
  // With nothing to deal, the crate ends after the listener text instead of leaving a blank stretch.
  expect(await page.evaluate(() => document.querySelector<HTMLElement>(".crate")!.offsetHeight / document.querySelector<HTMLElement>(".public-scroll")!.clientHeight)).toBeLessThan(2);
  await expect(page.getByRole("button", { name: "Start listening", exact: true })).toHaveCount(0);
  expect(empty.requests.some(request => request.path.endsWith("/audio"))).toBeFalsy(); publicOnly(empty);
});

test("display ads start only with actual public playback and signed-in Studio stays ad-free", async ({ page }) => {
  const state = await fixture(page, { configuredAds: true });
  await page.goto(`/listen/${station.id}`); await expect(page.getByRole("button", { name: "Play recording", exact: true })).toBeVisible();
  expect(state.sdk()).toBe(0); await play(page); await expect.poll(state.sdk).toBe(1);
  await page.getByRole("button", { name: "Pause recording", exact: true }).click(); await expect(page.getByRole("complementary", { name: "Advertisement", exact: true })).toBeHidden(); publicOnly(state);
  const studio = await page.context().newPage(); const signed = await fixture(studio, { signedIn: true, configuredAds: true });
  await studio.goto(`/listen/${station.id}`); await play(studio); expect(signed.sdk()).toBe(0); await expect(studio.getByRole("complementary", { name: "Advertisement", exact: true })).toHaveCount(0);
  // Losing account authority unmounts guest transport before a late media event.
  await studio.locator("audio").evaluate(audio => { (window as Window & { oldPublicAudio?: HTMLAudioElement }).oldPublicAudio = audio; });
  signed.control.signedIn = false;
  await studio.evaluate(() => window.dispatchEvent(new StorageEvent("storage", { key: "finalfm.auth-notice", newValue: "fixture-other-account" })));
  await expect(studio.getByLabel("Email", { exact: true })).toBeVisible();
  expect(await studio.evaluate(() => { const old = (window as Window & { oldPublicAudio?: HTMLAudioElement }).oldPublicAudio!; old.dispatchEvent(new Event("playing")); return old.paused && !old.getAttribute("src"); })).toBeTruthy();
  await expect(studio.locator("audio")).toHaveCount(0); publicOnly(signed);
});

const audioAd = (page: Page) => page.evaluate(() => (window as Probe).fictionalAds);
async function startLanding(page: Page, google = true) {
  await page.goto("/"); if (google) await expect(page.locator("[data-rill-audio-ad]")).toBeAttached();
  await page.getByRole("button", { name: "Start listening", exact: true }).click();
  await expect(page.locator(".crate-now")).toContainText("Now playing");
}
const finishStory = (page: Page) => page.locator("audio").evaluate(audio => { audio.pause(); audio.dispatchEvent(new Event("ended")); });

test("a due landing break plays one Google audio ad between stories, with display only while something is audible", async ({ page, context }) => {
  await googleFixture(context); const state = await fixture(page, { configuredAds: true, audioAds: { basis: "completed_segments", interval: 1 } });
  await page.goto("/"); await expect(page.locator("[data-rill-audio-ad]")).toBeAttached();
  // Preloading the SDK requests nothing; display waits for actual playback.
  expect((await audioAd(page)).requests).toEqual([]); expect(state.sdk()).toBe(0);
  await page.getByRole("button", { name: "Start listening", exact: true }).click();
  await expect.poll(async () => (await audioAd(page)).initialized).toBe(1); await expect.poll(state.sdk).toBe(1);
  const banner = page.getByRole("complementary", { name: "Advertisement", exact: true });
  await expect(banner).toBeVisible();
  await page.getByRole("button", { name: "Pause", exact: true }).click(); await expect(banner).toBeHidden();
  await page.getByRole("button", { name: "Resume", exact: true }).click(); await expect(banner).toBeVisible();
  await finishStory(page);
  await expect(page.locator(".crate-now")).toContainText("Advertisement"); await expect(page.locator(".crate-now strong")).toHaveText("A word from our sponsor");
  await expect(page.getByRole("button", { name: "Skip ad", exact: true })).toBeVisible(); await expect(banner).toBeVisible();
  const tags = (await audioAd(page)).requests; expect(tags).toHaveLength(1);
  // The tag names only the site, never the story or station.
  expect(new URL(tags[0]).searchParams.get("url")).toBe(new URL(page.url()).origin + "/");
  expect(await page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/a/audio");
  await page.evaluate(() => (window as Probe).fictionalAds.manager!.emit("resume"));
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title); await expect(page.locator(".crate-now")).toContainText("Now playing");
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentSrc)).toContain("segments/b/audio?key=frozen-b");
  expect((await audioAd(page)).requests).toHaveLength(1); publicOnly(state);
});

test("pausing a landing ad break ends it, Resume plays the next story, and no fill falls straight through", async ({ page, context }) => {
  await googleFixture(context); const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 } });
  await startLanding(page); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("A word from our sponsor");
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(page.locator(".crate-now")).toContainText("Paused"); await expect.poll(async () => (await audioAd(page)).destroyed).toBe(1);
  await page.getByRole("button", { name: "Resume", exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title); await expect(page.locator(".crate-now")).toContainText("Now playing");
  // A canceled break is not a heard ad, so the next boundary is still due; without fill, the next story starts at once.
  const other = await page.context().newPage(); await other.addInitScript(() => { (window as Probe).fictionalAds.outcome = "no_fill"; });
  const fallthrough = await fixture(other, { audioAds: { basis: "completed_segments", interval: 1 } });
  await startLanding(other); await finishStory(other);
  await expect(other.locator(".crate-now strong")).toHaveText(recordings[1].title); await expect(other.locator(".crate-now")).toContainText("Now playing");
  expect((await audioAd(other)).requests).toHaveLength(1); publicOnly(state); publicOnly(fallthrough);
});

test("a listening-time cadence counts only audible landing playback", async ({ page, context }) => {
  await googleFixture(context); const state = await fixture(page, { audioAds: { basis: "audible_time", interval: 6000 } });
  await page.goto("/"); await expect(page.locator("[data-rill-audio-ad]")).toBeAttached();
  await page.getByRole("button", { name: "Start listening", exact: true }).click();
  // Jumping to the end is not listening: the break is not due yet.
  await expect(page.locator(".crate-now")).toContainText("Now playing");
  await page.locator("audio").evaluate(audio => { audio.currentTime = 29; }); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title); expect((await audioAd(page)).requests).toEqual([]);
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentTime), { timeout: 15_000 }).toBeGreaterThan(6.5);
  await page.getByRole("button", { name: "Play Fictional public story a", exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[0].title); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("A word from our sponsor"); expect((await audioAd(page)).requests).toHaveLength(1);
  publicOnly(state);
});

test("scrolling the landing gathers the crate into a stack, then deals it into the feature tiles", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  const state = await fixture(page);
  await page.route(`**/v1/public/stations/${station.id}`, route => route.fulfill({ json: { station, segments: ["a", "b", "c", "d", "e"].map(id => ({ ...recordings[0], id, title: `Fictional public story ${id}` })) } }));
  await page.goto("/");
  const crate = page.locator(".crate"), scroll = (progress: number) => page.evaluate(progress => {
    const element = document.querySelector<HTMLElement>(".crate")!, scroller = document.querySelector<HTMLElement>(".public-scroll")!;
    scroller.style.scrollBehavior = "auto"; scroller.scrollTop = element.offsetTop + progress * (element.offsetHeight - scroller.clientHeight);
  }, progress);
  await expect(page.locator(".crate-card-face")).toHaveCount(5);
  await expect(crate).toHaveAttribute("data-arrangement", "0");
  // Every story uses the disc, including cards with saved alternative styles.
  await expect.poll(() => page.locator(".crate-card .style-preview").evaluateAll(stages => stages.map(stage => (stage as HTMLElement).dataset.style))).toEqual(Array(5).fill("disc"));
  await expect(page.locator(".crate-card").nth(2).getByRole("button")).toHaveAccessibleName("Play Fictional public story a");
  expect(await page.locator(".crate-card").nth(2).evaluate(card => (card as HTMLElement).inert)).toBe(false);
  await scroll(.35); await expect(crate).toHaveAttribute("data-arrangement", "1");
  // The stack illustrates; its story cards and the faded hero leave the keyboard order.
  expect(await page.locator(".crate-card").evaluateAll(cards => cards.every(card => (card as HTMLElement).inert))).toBe(true);
  await expect.poll(() => page.locator('[data-panel="busy"]').evaluate(panel => getComputedStyle(panel).opacity)).toBe("1");
  expect(await page.locator('[data-panel="hero"]').evaluate(panel => (panel as HTMLElement).inert)).toBe(true);
  // Once the tiles are shown, their text is readable even before the cards land and hand over to their pictures.
  await scroll(.75);
  await expect.poll(() => page.locator('[data-panel="features"]').evaluate(panel => getComputedStyle(panel).opacity)).toBe("1");
  expect(await page.locator('[data-panel="features"]').evaluate(panel => ({ inert: (panel as HTMLElement).inert, held: panel.hasAttribute("data-held") }))).toEqual({ inert: false, held: true });
  // The front three cards land in the tiles and hand over to the tiles' own pictures.
  await scroll(1); await expect(crate).toHaveAttribute("data-arrangement", "2");
  // Landed, the handover runs on a timer, so it finishes even if scrolling stops.
  await expect(crate).toHaveAttribute("data-landed", "");
  await expect.poll(() => page.locator(".crate-card-lift").first().evaluate(lift => getComputedStyle(lift).opacity)).toBe("0");
  await expect.poll(() => page.locator('[data-panel="features"]').evaluate(panel => getComputedStyle(panel).opacity)).toBe("1");
  await expect.poll(() => page.locator(".crate-card").evaluateAll(cards => cards.every(card => card.style.opacity === "0" || getComputedStyle(card.querySelector(".crate-card-lift")!).opacity === "0"))).toBe(true);
  expect(await page.locator('[data-panel="busy"]').evaluate(panel => (panel as HTMLElement).inert)).toBe(true);
  await noDocumentScroll(page); publicOnly(state);
});

for (const layout of [{ name: "desktop", width: 1440, height: 1000 }, { name: "phone", width: 390, height: 844 }]) test(`the landing speaks to listeners and ends with a card that plays on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page);
  // Each story opens by naming the hosts, which the read-along must leave out.
  const named = { host_id: "jules", speaker: "Jules", text: "Thanks, Mara. Here is the fictional news." };
  await page.route(`**/v1/public/stations/${station.id}`, route => route.fulfill({ json: { station, segments: ["a", "b", "c", "d", "e"].map(id => ({ ...recordings[0], id, title: `Fictional public story ${id}`, transcript: [named, ...recordings[0].transcript] })) } }));
  await page.goto("/"); await expect(page.locator(".crate-card-face")).toHaveCount(5);
  // The creator pitch has its own page.
  await expect(page.locator("main")).not.toContainText(/Start your own station|For creators with a point of view|Request access/);
  await expect(page.locator("main")).not.toContainText(/Mara|Jules|AI-hosted conversation|Up next|Queue/);
  await expect(page.locator(".public-header").getByRole("link", { name: "Create", exact: true })).toHaveAttribute("href", "/create");
  const features = page.locator(".features");
  await features.scrollIntoViewIfNeeded();
  // The tiles speak to who Rill is for; none explains playback.
  for (const title of ["Living under a rock?", "Rather listen than read?", "Too busy to keep up?"]) await expect(features.getByRole("heading", { name: title, exact: true })).toHaveCount(1);
  await expect(page.locator("main")).not.toContainText(/Press play once|a few minutes per story/);
  await expect(features.locator(".read-along")).toContainText("Frozen fictional transcript a.");
  await expect(page.getByRole("heading", { name: "How it works", exact: true })).toBeVisible();
  // It's the same news in a new form, not a site about AI.
  await expect(page.locator("main")).not.toContainText(/age of AI|built on the same technology/i);
  await page.evaluate(() => { const scroller = document.querySelector<HTMLElement>(".public-scroll")!; scroller.style.scrollBehavior = "auto"; scroller.scrollTop = scroller.scrollHeight; });
  const closing = page.locator(".closing");
  await expect(closing.getByRole("heading", { name: "Your next story is ready.", exact: true })).toBeInViewport();
  await expect(closing.getByRole("link", { name: "Browse stations", exact: true })).toHaveAttribute("href", "/listen");
  await closing.getByRole("button", { name: "Play the latest story", exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional public story a");
  await expect(closing.getByRole("button", { name: "Pause listening", exact: true })).toBeVisible();
  await noDocumentScroll(page); publicOnly(state);
});

for (const layout of [{ name: "desktop-dark", width: 1440, height: 1000, theme: "dark" }, { name: "desktop-light", width: 1440, height: 1000, theme: "light" }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" }, { name: "mobile-light", width: 390, height: 844, theme: "light" }]) test(`public pages fit ${layout.name} with internal scrolling`, async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(theme => {
    localStorage.setItem("finalfm.theme", theme);
    const addMeta = () => {
      if (document.head && !document.querySelector('meta[name="rill-public-contact"]')) {
        const meta = document.createElement("meta");
        meta.name = "rill-public-contact";
        meta.content = "contact@example.invalid";
        document.head.appendChild(meta);
      }
    };
    if (document.head) addMeta();
    else document.addEventListener("DOMContentLoaded", addMeta, { once: true });
  }, layout.theme);
  const state = await fixture(page); const captures = process.env.PUBLIC_REVIEW_DIR; if (captures) await mkdir(captures, { recursive: true });
  await page.goto("/"); await expect(page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Start listening", exact: true })).toBeInViewport();
  expect(await contrast(page.getByRole("button", { name: "Start listening", exact: true }))).toBeGreaterThanOrEqual(4.5); await noDocumentScroll(page);
  if (captures) await page.screenshot({ path: join(captures, `public-landing-${layout.name}.png`), animations: "disabled" });
  // Reduced motion holds the crate still and shows the features in their finished state.
  await page.getByRole("heading", { name: "How it works", exact: true }).scrollIntoViewIfNeeded();
  await expect(page.getByText("You listen", { exact: true })).toBeVisible();
  await expect(page.locator(".settle")).toHaveAttribute("data-done", ""); await noDocumentScroll(page);
  if (captures) await page.screenshot({ path: join(captures, `public-details-${layout.name}.png`), animations: "disabled" });
  // The closing card's actions stay legible on the accent surface.
  const closing = page.locator(".closing");
  await closing.scrollIntoViewIfNeeded(); await expect(closing.getByRole("heading", { name: "Your next story is ready.", exact: true })).toBeInViewport();
  expect(await contrast(closing.getByRole("button", { name: "Play the latest story", exact: true }))).toBeGreaterThanOrEqual(4.5);
  expect(await contrast(closing.locator(".closing-card"))).toBeGreaterThanOrEqual(4.5);
  await noDocumentScroll(page);
  if (captures) await page.screenshot({ path: join(captures, `public-join-${layout.name}.png`), animations: "disabled" });
  await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
  await page.getByRole("link", { name: "Transcript and sources", exact: true }).click(); await expect(page.getByText("Frozen fictional transcript a.", { exact: true })).toBeVisible(); await noDocumentScroll(page);
  if (captures) await page.screenshot({ path: join(captures, `public-listening-${layout.name}.png`), animations: "disabled" });
  await page.getByRole("link", { name: "Privacy", exact: true }).click(); await expect(page.getByRole("heading", { name: "Privacy at Rill", exact: true })).toBeVisible(); await expect(page.getByRole("link", { name: "contact@example.invalid", exact: true })).toHaveAttribute("href", "mailto:contact@example.invalid"); await expect(page.getByRole("link", { name: /Opt out of personalized ads in Google Ads settings/ })).toHaveAttribute("href", "https://www.google.com/settings/ads"); await noDocumentScroll(page); publicOnly(state);
});

test("the playing card follows its recording's measured voice and keeps the sample rhythm without one", async ({ page }) => {
  const state = await fixture(page);
  state.control.unmeasured.add("b");
  const maps = () => state.requests.filter(request => request.path.endsWith("/voice-map")).map(request => request.url.replace(/^.*\/segments\//, ""));
  await page.goto("/");
  await expect(page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true })).toBeVisible();
  // Cards that are not playing never ask for a recording's voice. The one idle request is the feature ring's, which
  // shows the newest story's real voice; the first play reuses that map rather than asking again.
  await expect(page.locator(".voice-ring")).toBeAttached();
  await expect.poll(maps).toEqual(["a/voice-map?key=frozen-a"]);
  await expect(page.locator('.style-preview[data-voice="measured"]')).toHaveCount(0);
  await page.getByRole("button", { name: "Start listening", exact: true }).click();
  await expect(page.locator(".crate-now")).toContainText("Now playing");
  await expect(page.locator('.crate-card[data-playing] .style-preview[data-voice="measured"]')).toHaveCount(1);
  await expect(page.locator('.style-preview[data-voice="measured"]')).toHaveCount(1);
  expect(maps()).toEqual(["a/voice-map?key=frozen-a"]);
  // The stage's speaker follows the map at the audio's own position, including the silent gap.
  const stage = page.locator('.style-preview[data-voice="measured"] .player-stage'), audio = page.locator("audio");
  for (const [seconds, speaking] of [[4, "0"], [15, "none"], [24, "1"]] as const) {
    // Keep the native recording inside this turn while the browser samples it,
    // and finish seeking before checking its measured speaker.
    await audio.evaluate((element: HTMLAudioElement, at) => new Promise<void>(resolve => {
      element.playbackRate = .25;
      element.addEventListener("seeked", () => resolve(), { once: true });
      element.currentTime = at;
    }), seconds);
    await expect(page.locator(".crate-now")).toContainText("Now playing");
    await expect(stage).toHaveAttribute("data-speaking", speaking);
    for (let check = 0; check < 4; check++) { await page.waitForTimeout(120); expect(await stage.getAttribute("data-speaking")).toBe(speaking); }
  }
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(page.locator('.style-preview[data-voice="measured"]')).toHaveCount(0);
  // A recording without a voice map plays with the sample rhythm.
  await page.getByRole("button", { name: `Play ${recordings[1].title}`, exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect(page.locator(".crate-now")).toContainText("Now playing");
  await expect.poll(maps).toEqual(["a/voice-map?key=frozen-a", "b/voice-map?key=frozen-b"]);
  await expect(page.locator(".crate-card[data-playing]")).toHaveCount(1);
  await expect(page.locator('.style-preview[data-voice="measured"]')).toHaveCount(0);
  // Returning to a measured recording reuses its map.
  await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
  await expect(page.locator('.crate-card[data-playing] .style-preview[data-voice="measured"]')).toHaveCount(1);
  expect(maps()).toHaveLength(2);
  publicOnly(state);
});

const sponsorFixture: SponsorSpotPolicyEntry = { id: "fictional-sponsor-a", sponsor: "Fictional Orchard", audio_url: "/v1/sponsor-spots/fictional-sponsor-a/audio?key=fictional-read-a", duration_seconds: 30, daily_cap: 3 };
type SponsorDispatchProbe = RecordingSourcesProbe & {
  sponsorDispatch: boolean; sponsorStarts: { source: string; synchronous: boolean }[];
  mediaHandlers: Partial<Record<MediaSessionAction, MediaSessionActionHandler>>;
  pauseAfterStoryEnd: boolean; pausedInsideEnded: boolean; priorPlay?: MediaSessionActionHandler;
};
async function sponsorPlaybackProbe(page: Page) {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await installRecordingSources(page);
  await page.addInitScript(() => {
    localStorage.setItem("finalfm.lighter-visuals", "on");
    const probe = window as SponsorDispatchProbe;
    probe.sponsorDispatch = false; probe.sponsorStarts = [];
    probe.mediaHandlers = {}; probe.pauseAfterStoryEnd = false; probe.pausedInsideEnded = false;
    const setAction = navigator.mediaSession.setActionHandler.bind(navigator.mediaSession);
    navigator.mediaSession.setActionHandler = (action, handler) => { probe.mediaHandlers[action] = handler ?? undefined; setAction(action, handler); };
    const dispatch = EventTarget.prototype.dispatchEvent, play = HTMLMediaElement.prototype.play;
    EventTarget.prototype.dispatchEvent = function(event) {
      if (!(this instanceof HTMLMediaElement) || event.type !== "ended") return dispatch.call(this, event);
      probe.sponsorDispatch = true;
      const priorPause = probe.mediaHandlers.pause, priorPlay = probe.mediaHandlers.play;
      try {
        const result = dispatch.call(this, event);
        if (probe.pauseAfterStoryEnd && probe.recordingSource(this.src).includes("/sponsor-spots/")) {
          probe.pauseAfterStoryEnd = false; probe.priorPlay = priorPlay;
          priorPause?.({ action: "pause" }); probe.pausedInsideEnded = this.paused;
        }
        return result;
      } finally { probe.sponsorDispatch = false; }
    };
    HTMLMediaElement.prototype.play = function() {
      probe.sponsorStarts.push({ source: probe.recordingSource(this.src), synchronous: probe.sponsorDispatch });
      return play.call(this);
    };
  });
}
async function waitSponsorBuffer(page: Page) {
  await expect.poll(() => page.evaluate(() => Object.values((window as RecordingSourcesProbe).recordingSources).some(value => value.includes("/sponsor-spots/")))).toBe(true);
}

test("a hidden guest landing starts a buffered sponsor and its successor inside their ended dispatches", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture] });
  await startLanding(page, false); await waitSponsorBuffer(page);
  expect(state.sponsorPlays).toHaveLength(0);
  await page.evaluate(() => { Object.defineProperty(document, "hidden", { configurable: true, value: true }); });
  await finishStory(page);
  expect(await page.locator(".crate-now > span").first().evaluate(node => Array.from(node.childNodes).filter(child => child.nodeType === Node.TEXT_NODE).map(child => child.textContent).join(""))).toBe("Advertisement");
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  await expect(page.getByRole("progressbar", { name: "Advertisement progress" })).toBeVisible();
  if (process.env.AD_REVIEW_DIR) {
    await mkdir(process.env.AD_REVIEW_DIR, { recursive: true });
    for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) {
      await page.setViewportSize(viewport);
      await page.screenshot({ path: join(process.env.AD_REVIEW_DIR, `sponsor-guest-${viewport.name}.png`), animations: "disabled" });
    }
  }
  expect(await page.evaluate(() => (window as SponsorDispatchProbe).sponsorStarts.at(-1))).toEqual({ source: expect.stringContaining("/sponsor-spots/fictional-sponsor-a/audio"), synchronous: true });
  await expect.poll(() => state.sponsorPlays.length).toBe(1); expect(state.sponsorPlays[0].heard_ms).toBe(0);
  expect(await page.evaluate(() => ({ title: navigator.mediaSession.metadata?.title, artist: navigator.mediaSession.metadata?.artist, album: navigator.mediaSession.metadata?.album }))).toEqual({ title: "Advertisement", artist: "Fictional Orchard", album: "Rill" });
  await expect(page.getByRole("button", { name: "Skip ad", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true })).toBeDisabled();
  await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  expect(await page.evaluate(() => (window as SponsorDispatchProbe).sponsorStarts.at(-1))).toEqual({ source: expect.stringContaining("/segments/b/audio"), synchronous: true });
  await expect.poll(() => state.sponsorPlays.length).toBe(2);
  expect(state.sponsorPlays[1]).toMatchObject({ play_id: state.sponsorPlays[0].play_id, completed: true });
  expect(await page.evaluate(() => navigator.mediaSession.metadata?.title)).toBe(recordings[1].title);
  expect(state.requests.filter(request => request.method === "POST").every(request => ["/v1/public/plays", "/v1/public/sponsor-plays", "/v1/public/client-errors"].includes(request.path))).toBe(true);
  expect(state.editorialPlays.every(play => ["a", "b"].includes(play.segment_id))).toBe(true);
  publicOnly(state);
});

test("pausing a guest sponsor retains its position and resumes that occurrence without enabling story jumps", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture] });
  await startLanding(page, false); await waitSponsorBuffer(page);
  await page.evaluate(() => { (window as SponsorDispatchProbe).pauseAfterStoryEnd = true; });
  await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  expect(await page.evaluate(() => (window as SponsorDispatchProbe).pausedInsideEnded)).toBe(true);
  // The handlers installed for the preceding story must use live refs before
  // a background React render can install the sponsor's controls.
  await page.evaluate(() => (window as SponsorDispatchProbe).priorPlay?.({ action: "play" }));
  await expect.poll(() => page.locator("audio").evaluate(audio => audio.currentTime)).toBeGreaterThan(.1);
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  const paused = await page.locator("audio").evaluate(audio => ({ src: audio.src, time: audio.currentTime, paused: audio.paused }));
  expect(paused.paused).toBe(true);
  expect(await page.locator(".crate-now > span").first().evaluate(node => Array.from(node.childNodes).filter(child => child.nodeType === Node.TEXT_NODE).map(child => child.textContent).join(""))).toBe("Advertisement");
  await expect(page.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Resume", exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  expect(await page.locator("audio").evaluate(audio => ({ src: audio.src, time: audio.currentTime }))).toMatchObject({ src: paused.src, time: expect.any(Number) });
  expect(await page.locator("audio").evaluate(audio => audio.currentTime)).toBeGreaterThanOrEqual(paused.time);
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect.poll(() => state.sponsorPlays.length).toBe(2); publicOnly(state);
});

for (const pause of ["button", "native"] as const) test(`a paused guest sponsor media error after ${pause} Pause stays paused and retains its successor until Play`, async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture] });
  await startLanding(page, false); await waitSponsorBuffer(page); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  if (pause === "button") await page.getByRole("button", { name: "Pause", exact: true }).click();
  else {
    await page.locator("audio").evaluate(audio => audio.pause());
    await expect(page.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
  }
  const starts = await page.evaluate(() => (window as SponsorDispatchProbe).sponsorStarts.length);
  await page.locator("audio").evaluate(audio => audio.dispatchEvent(new Event("error")));
  await expect(page.getByRole("progressbar", { name: "Advertisement progress" })).toHaveCount(0);
  await expect(page.locator(".crate-now")).toContainText("Paused");
  await expect(page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true })).toBeEnabled();
  expect(await page.evaluate(() => ({ starts: (window as SponsorDispatchProbe).sponsorStarts.length, paused: document.querySelector("audio")!.paused }))).toEqual({ starts, paused: true });
  await expect.poll(() => state.sponsorPlays.length).toBe(2);
  expect(state.sponsorPlays[1]).toMatchObject({ play_id: state.sponsorPlays[0].play_id, completed: false });
  await page.evaluate(() => (window as SponsorDispatchProbe).mediaHandlers.play?.({ action: "play" }));
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect(page.locator(".crate-now")).toContainText("Now playing");
  expect(await page.evaluate(() => (window as SponsorDispatchProbe).sponsorStarts.at(-1)?.source)).toContain("/segments/b/audio");
  await expect.poll(() => state.editorialPlays.filter(play => play.end?.reason === "completed").map(play => play.segment_id)).toEqual(["a"]);
  publicOnly(state);
});

test("system Stop abandons a guest sponsor and late ended cannot continue its story", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture] });
  await startLanding(page, false); await waitSponsorBuffer(page); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  await page.evaluate(() => {
    (window as SponsorDispatchProbe).mediaHandlers.stop?.({ action: "stop" });
    for (const type of ["ended", "pause", "playing", "waiting"]) document.querySelector("audio")!.dispatchEvent(new Event(type));
  });
  await expect(page.locator(".crate-now")).toContainText("Finished");
  expect(await page.locator("audio").evaluate(audio => ({ paused: audio.paused, source: audio.getAttribute("src") }))).toEqual({ paused: true, source: null });
  await expect.poll(() => page.evaluate(() => ({ metadata: navigator.mediaSession.metadata, state: navigator.mediaSession.playbackState }))).toEqual({ metadata: null, state: "none" });
  await expect.poll(() => state.sponsorPlays.length).toBe(2);
  expect(state.sponsorPlays[1]).toMatchObject({ play_id: state.sponsorPlays[0].play_id, completed: false });
  publicOnly(state);
});

for (const outcome of ["no_fill", "error", "timeout", "completed"] as const) test(`guest Google ${outcome} after locking continues without starting an asynchronous sponsor`, async ({ page, context }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await googleFixture(context, ["error", "completed"].includes(outcome) ? "fill" : "delay");
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture], googleAudio: true });
  await startLanding(page); await waitSponsorBuffer(page); await finishStory(page);
  await expect.poll(() => page.evaluate(() => (window as Probe).fictionalAds.requests.length)).toBe(1);
  await expect(page.locator(".crate-now")).toContainText("Advertisement");
  await page.evaluate(outcome => {
    Object.defineProperty(document, "hidden", { configurable: true, value: true });
    document.dispatchEvent(new Event("visibilitychange"));
    const ads = (window as Probe).fictionalAds;
    if (outcome === "no_fill") ads.emitError!(303);
    else if (outcome === "error") ads.manager!.emit("error");
    else if (outcome === "completed") ads.manager!.emit("resume");
  }, outcome);
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect.poll(() => page.locator("audio").evaluate(audio => !audio.paused)).toBe(true);
  expect(await page.evaluate(() => (window as SponsorDispatchProbe).sponsorStarts.filter(call => call.source.includes("/sponsor-spots/")))).toEqual([]);
  expect(state.sponsorPlays).toEqual([]);
  // Return to a story with a successor. Failed/unfilled Google kept the previous
  // completed story, while successful Google reset it; neither counts ad time.
  if (outcome !== "completed") {
    await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
    await finishStory(page);
    await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  }
  publicOnly(state);
});

for (const failure of ["no_fill", "error", "timeout"] as const) test(`guest Google ${failure} falls back to its buffered sponsor`, async ({ page, context }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await googleFixture(context, failure); await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 1 }, sponsorSpots: [sponsorFixture], googleAudio: true });
  await startLanding(page); await waitSponsorBuffer(page); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  expect((await audioAd(page)).requests).toHaveLength(1);
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title); publicOnly(state);
});

test("a failed guest sponsor immediately starts the held story and retains the due cadence", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 2 }, sponsorSpots: [sponsorFixture] });
  await startLanding(page, false); await waitSponsorBuffer(page);
  // The first natural completion is below the schedule's two-story threshold.
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[0].title);
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  await page.locator("audio").evaluate(audio => audio.dispatchEvent(new Event("error")));
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click();
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[0].title);
  await waitSponsorBuffer(page); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard");
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await expect.poll(() => state.sponsorPlays.some(play => play.completed)).toBe(true); publicOnly(state);
});

test("guest sponsor rotation respects the local daily cap and a completed spot resets the cadence", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await sponsorPlaybackProbe(page);
  const second = { ...sponsorFixture, id: "fictional-sponsor-b", sponsor: "Fictional Bakery", daily_cap: 1, audio_url: "/v1/sponsor-spots/fictional-sponsor-b/audio?key=fictional-read-b" };
  const state = await fixture(page, { audioAds: { basis: "completed_segments", interval: 2 }, sponsorSpots: [{ ...sponsorFixture, daily_cap: 1 }, second] });
  await startLanding(page, false); await waitSponsorBuffer(page);
  const replayA = async () => { await page.getByRole("button", { name: `Play ${recordings[0].title}`, exact: true }).click(); await expect(page.locator(".crate-now strong")).toHaveText(recordings[0].title); };
  await finishStory(page); await replayA(); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText("Fictional Orchard"); await finishStory(page);
  await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await replayA(); await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title);
  await replayA(); await expect.poll(() => page.evaluate(() => Object.values((window as RecordingSourcesProbe).recordingSources).some(value => value.includes("/sponsor-spots/fictional-sponsor-b/audio")))).toBe(true);
  await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText("Fictional Bakery"); await finishStory(page);
  for (let i = 0; i < 2; i++) { await replayA(); await finishStory(page); await expect(page.locator(".crate-now strong")).toHaveText(recordings[1].title); }
  await expect.poll(() => state.sponsorPlays.filter(play => play.completed).length).toBe(2); publicOnly(state);
});

test("sponsor selection rotates by daily count, recency and id, resetting counts on a local day change with storage fallback", async ({ page }) => {
  test.setTimeout(PUBLIC_LAYOUT_TIMEOUT);
  await fixture(page); await page.goto("/");
  const result = await page.evaluate(async spot => {
    const modulePath = "/src/lib/sponsor-spots.ts";
    const { chooseSponsorSpot, readSponsorHistory, SponsorBuffer, sponsorDay } = await import(/* @vite-ignore */ modulePath);
    const spots = [{ ...spot, id: "b", daily_cap: 2 }, { ...spot, id: "a", daily_cap: 2 }];
    const today = sponsorDay(), history = { day: today, counts: { a: 1, b: 0 }, last: { a: 1, b: 20 } };
    const byCount = chooseSponsorSpot(spots, history, today).id;
    history.counts.b = 1;
    const byRecency = chooseSponsorSpot(spots, history, today).id;
    history.last.a = 20;
    const byID = chooseSponsorSpot(spots, history, today).id;
    history.counts.a = history.counts.b = 2;
    const capped = chooseSponsorSpot(spots, history, today);
    const nextDay = chooseSponsorSpot(spots, history, "2099-01-01").id;
    localStorage.setItem("rill.sponsorSpotPlays", JSON.stringify({ day: "2000-01-01", counts: { a: 2 }, last: { a: 10 } }));
    const reset = readSponsorHistory();
    const buffer = new SponsorBuffer(true); buffer.played(spots[0]);
    const saved = JSON.parse(localStorage.getItem("rill.sponsorSpotPlays")!);
    const get = Object.getOwnPropertyDescriptor(Storage.prototype, "getItem")!, set = Object.getOwnPropertyDescriptor(Storage.prototype, "setItem")!;
    Object.defineProperty(Storage.prototype, "getItem", { configurable: true, value: () => { throw new Error("Storage blocked"); } });
    Object.defineProperty(Storage.prototype, "setItem", { configurable: true, value: () => { throw new Error("Storage blocked"); } });
    buffer.played(spots[0]); const fallbackCount = readSponsorHistory().counts.b;
    Object.defineProperty(Storage.prototype, "getItem", get);
    // Reads can succeed while writes fail, leaving an older persisted count.
    const readableFallbackCount = readSponsorHistory().counts.b;
    buffer.played(spots[0]); const readableWriteFailureCount = readSponsorHistory().counts.b;
    Object.defineProperty(Storage.prototype, "setItem", set);
    buffer.dispose();
    return { byCount, byRecency, byID, capped, nextDay, resetCounts: reset.counts.a ?? 0, savedCount: saved.counts.b, fallbackCount, readableFallbackCount, readableWriteFailureCount };
  }, sponsorFixture);
  expect(result).toEqual({ byCount: "b", byRecency: "a", byID: "a", capped: null, nextDay: "a", resetCounts: 0, savedCount: 1, fallbackCount: 2, readableFallbackCount: 2, readableWriteFailureCount: 3 });
});
