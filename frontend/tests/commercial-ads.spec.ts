import { test, expect, type Page, type BrowserContext } from "@playwright/test";
import { join } from "node:path";
import { mkdir } from "node:fs/promises";
import { systemFixture, openSystemApp, playSystemStory, finishSystemStory, fictionalSponsor, type SystemProbe } from "./fixtures/system-settings";
import { openAccountPage, openAdmin } from "./fixtures/navigation";
import { googleFixture, placement, type Probe } from "./fixtures/google-ads";
import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";
import { FiniteFixture } from "./fixtures/finite-listening";

async function ready(page: Page) { await expect(page.locator("[data-rill-audio-ad]")).toBeAttached(); }
const ad = (page: Page) => page.getByRole("region", { name: "Audio advertisement", exact: true });

type SponsorProbe = SystemProbe & RecordingSourcesProbe & {
  ending: string;
  finishCueInsideSpot: boolean;
  sponsorTransports: { heard: number; keepalive: boolean }[];
  sponsorCalls: { source: string; ending: string; rate: number; element: HTMLMediaElement }[];
  systemHandlers: Partial<Record<MediaSessionAction, MediaSessionActionHandler>>;
};
async function sponsorProbe(context: BrowserContext) {
  await installRecordingSources(context);
  await context.addInitScript(() => {
    const probe = window as SponsorProbe;
    probe.ending = ""; probe.finishCueInsideSpot = false; probe.sponsorCalls = []; probe.systemHandlers = {}; probe.sponsorTransports = [];
    const fetch = window.fetch;
    window.fetch = (input, init) => {
      if (String(input).includes("/sponsor-plays")) probe.sponsorTransports.push({ heard: JSON.parse(String(init?.body)).heard_ms, keepalive: init?.keepalive === true });
      return fetch(input, init);
    };
    const nativePlay = HTMLMediaElement.prototype.play;
    HTMLMediaElement.prototype.play = function() {
      probe.sponsorCalls.push({ source: probe.recordingSource(this.src), ending: probe.ending, rate: this.playbackRate, element: this });
      const playing = nativePlay.call(this);
      // Complete the local cue in the same native event stack when testing the
      // complete held-story handoff, so its play must also remain synchronous.
      if (probe.finishCueInsideSpot && probe.ending === "spot-ended" && probe.recordingSource(this.src).startsWith("blob:")) this.dispatchEvent(new Event("ended"));
      return playing;
    };
    const setAction = navigator.mediaSession.setActionHandler.bind(navigator.mediaSession);
    navigator.mediaSession.setActionHandler = (action, handler) => { probe.systemHandlers[action] = handler ?? undefined; setAction(action, handler); };
  });
}
async function buffered(page: Page, source = "/sponsor-spots/spot-a/audio") {
  await expect.poll(() => page.evaluate(source => Object.values((window as SponsorProbe).recordingSources).some(value => value.includes(source)), source)).toBe(true);
}
async function ended(page: Page, name: string, event = "ended") {
  await page.evaluate(({ name, event }) => {
    const probe = window as SponsorProbe;
    probe.ending = name;
    probe.systemAudio!.dispatchEvent(new Event(event));
    probe.ending = "";
  }, { name, event });
}
async function playingStory(page: Page, name: string) {
  await expect(page.locator(".current-story h2")).toHaveText(`Fictional story ${name.toUpperCase()}`);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await buffered(page, `/segments/${String.fromCharCode(name.charCodeAt(0) + 1)}/audio`);
}

test("late preparation during a sponsor retains B's buffer and starts B inside the spot's ended dispatch", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "c", "b", "d"], cached: ["a", "b", "d"] });
  f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  const coverageC = new FiniteFixture("2026-10-05T12:00:00Z").coverage("ai-tech", f.segments.get("c")!).coverage_id;
  let release!: () => void, pending = false;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await context.route("**/stations/ai-tech/prepare", async route => {
    if (route.request().postDataJSON().expected_coverage_id === coverageC) { pending = true; await gate; }
    await route.fallback();
  });
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await expect.poll(() => pending).toBe(true);
  await ended(page, "story-ended"); await expect(ad(page)).toBeVisible();
  // A separate display poll observes C ready while its original preparation
  // result is still pending. The late accept must see the newer selection.
  f.ready.add("c");
  const selectedC = page.waitForResponse(async response => response.url().endsWith("/selection") && (await response.json()).selected?.segment_id === "c");
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await selectedC;
  // Rendering the refreshed selection proves that C's preparation/read callback
  // has completed before the sponsor hands the already confirmed B back.
  await expect(page.getByRole("complementary", { name: "Up next", exact: true })).toContainText("Fictional story C");
  const refreshedC = page.waitForResponse(async response => response.url().endsWith("/selection") && (await response.json()).selected?.segment_id === "c");
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: true }));
  release(); await refreshedC;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => { (window as SponsorProbe).finishCueInsideSpot = true; resolve(null); })));
  await ended(page, "spot-ended");
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorCalls.some(call => call.ending === "spot-ended" && call.source.includes("/segments/b/audio")))).toBe(true);
  await playingStory(page, "b");
  // Selection refresh resumes after B starts; C can win the following boundary.
  await buffered(page, "/segments/c/audio");
  await ended(page, "b-ended"); await expect(ad(page)).toBeVisible(); await ended(page, "spot-ended");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story C");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

for (const outcome of ["no_fill", "error", "timeout", "completed"] as const) test(`Google ${outcome} after locking never starts an asynchronous sponsor fallback`, async ({ page, context }) => {
  await sponsorProbe(context); await googleFixture(context, ["error", "completed"].includes(outcome) ? "fill" : "delay");
  const f = await systemFixture(context, { ids: ["a", "b", "c", "d"], cached: ["a", "b", "c", "d"] });
  f.enableAds(2); f.sponsorSpots.push(fictionalSponsor()); f.advertising.google = { ...placement, display_enabled: false };
  await openSystemApp(page); await ready(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await playingStory(page, "b"); await ended(page, "b");
  await expect.poll(() => page.evaluate(() => (window as Probe).fictionalAds.requests.length)).toBe(1);
  await expect(ad(page)).toBeVisible();
  await page.evaluate(outcome => {
    Object.defineProperty(document, "hidden", { configurable: true, value: true });
    document.dispatchEvent(new Event("visibilitychange"));
    const ads = (window as Probe).fictionalAds;
    if (outcome === "no_fill") ads.emitError!(303);
    else if (outcome === "error") ads.manager!.emit("error");
    else if (outcome === "completed") ads.manager!.emit("resume");
  }, outcome);
  await playingStory(page, "c"); await expect(ad(page)).toHaveCount(0);
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorCalls.filter(call => call.source.includes("/sponsor-spots/")))).toEqual([]);
  expect(f.sponsorPlays).toEqual([]);
  await ended(page, "c");
  if (outcome === "completed") { await expect(page.locator(".current-story h2")).toHaveText("Fictional story D"); await expect(ad(page)).toHaveCount(0); }
  else { await expect(ad(page)).toContainText("Fictional sponsor"); await ended(page, "spot-ended"); }
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("sign-out delivers the departing account's final heard sponsor receipt before logout", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] });
  f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page);
  const time = new Date(); await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.readyState >= 3 && !(window as SponsorProbe).systemAudio!.paused)).toBe(true);
  await page.evaluate(() => (window as SponsorProbe).systemAudio!.dispatchEvent(new Event("playing")));
  await expect.poll(() => f.sponsorPlays.length).toBe(1);
  await page.clock.fastForward(5000);
  await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click();
  await page.getByRole("menuitem", { name: "Sign out", exact: true }).click();
  await expect.poll(() => f.sponsorPlays.length).toBe(2);
  expect(f.sponsorPlays[1]).toMatchObject({ play_id: f.sponsorPlays[0].play_id, heard_ms: 5000, completed: false });
  await expect.poll(() => f.requests.some(value => value.path === "/v1/auth/logout")).toBe(true);
  const finalIndex = f.requests.findIndex(value => value.path.endsWith("/sponsor-plays") && (value.body as { heard_ms: number }).heard_ms > 0);
  expect(finalIndex).toBeLessThan(f.requests.findIndex(value => value.path === "/v1/auth/logout"));
  expect(f.requests[finalIndex].account).toBe("a");
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorTransports.at(-1))).toEqual({ heard: 5000, keepalive: true });
});

test("sign-out bounds an unresponsive sponsor receipt and never delivers it as the next account", async ({ page, context }) => {
  // Directly inspects /src/lib/session.ts and /src/lib/sponsor-spots.ts module state.
  if (process.env.FINALFM_E2E_BUILT === "1") await page.setExtraHTTPHeaders({ "X-Rill-Dev-Fixture": "1" });
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] });
  f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  let receiptStarted = false, release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await context.route("**/v1/listeners/*/sponsor-plays", async route => {
    if (route.request().postDataJSON().heard_ms > 0) { receiptStarted = true; await gate; await route.abort(); }
    else await route.fallback();
  });
  await openSystemApp(page);
  const time = new Date(); await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.readyState >= 3 && !(window as SponsorProbe).systemAudio!.paused)).toBe(true);
  await page.evaluate(() => (window as SponsorProbe).systemAudio!.dispatchEvent(new Event("playing")));
  await page.clock.fastForward(5000);
  const generation = await page.evaluate(async () => {
    const path = "/src/lib/session.ts";
    return (await import(/* @vite-ignore */ path)).authSnapshot().generation as number;
  });
  await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click();
  await page.getByRole("menuitem", { name: "Sign out", exact: true }).click();
  await expect.poll(() => receiptStarted).toBe(true);
  await page.clock.fastForward(999);
  expect(f.requests.some(value => value.path === "/v1/auth/logout")).toBe(false);
  await page.clock.fastForward(1);
  await expect.poll(() => f.requests.some(value => value.path === "/v1/auth/logout")).toBe(true);
  await expect.poll(() => page.evaluate(async () => {
    const path = "/src/lib/session.ts";
    const snapshot = (await import(/* @vite-ignore */ path)).authSnapshot();
    return snapshot.status === "ready" && snapshot.session?.authenticated === false;
  })).toBe(true);
  await page.evaluate(async generation => {
    const sessionPath = "/src/lib/session.ts", sponsorPath = "/src/lib/sponsor-spots.ts";
    await (await import(/* @vite-ignore */ sessionPath)).exchangeCode("fictional-local-code");
    // A late departing-account report still goes through the authority fence.
    await (await import(/* @vite-ignore */ sponsorPath)).reportSponsorPlay("listener-a", { play_id: "late-old-account", spot_id: "spot-a", audio_key: "fixture-spot-a", heard_ms: 5000, completed: false }, true, false, generation);
  }, generation);
  release();
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorTransports)).toEqual([{ heard: 0, keepalive: false }, { heard: 5000, keepalive: true }]);
  expect(f.requests.filter(value => value.account === "b" && value.path.endsWith("/sponsor-plays"))).toEqual([]);
});

test("screen-off sponsor and successor cue start in their ended dispatch on the same element", async ({ page, context }) => {
  await sponsorProbe(context);
  await googleFixture(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] });
  f.enableAds(); f.sponsorSpots.push(fictionalSponsor()); f.advertising.google = { ...placement, display_enabled: false };
  await openSystemApp(page); await ready(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await expect(ad(page)).toHaveCount(0);
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: true }));
  await ended(page, "story-ended");
  await expect(ad(page).locator(".section-kicker")).toHaveText("Advertisement");
  await expect(ad(page).getByRole("heading", { level: 2 })).toHaveText("Fictional sponsor");
  expect(await page.evaluate(() => (window as Probe).fictionalAds.requests)).toEqual([]);
  await expect(page.getByRole("complementary", { name: "Up next", exact: true })).toContainText("Advertisement · Fictional sponsor");
  expect(await page.evaluate(() => {
    const probe = window as SponsorProbe, call = probe.sponsorCalls.find(value => value.source.includes("/sponsor-spots/"));
    return { ending: call?.ending, sameElement: call?.element === probe.systemAudio, title: navigator.mediaSession.metadata?.title, artist: navigator.mediaSession.metadata?.artist };
  })).toEqual({ ending: "story-ended", sameElement: true, title: "Advertisement", artist: "Fictional sponsor" });
  await ended(page, "spot-ended");
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorCalls.some(call => call.ending === "spot-ended" && call.source.startsWith("blob:")))).toBe(true);
  // The station's cue is also on the same element; its ended starts the held story synchronously.
  await ended(page, "cue-ended");
  await playingStory(page, "b");
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorCalls.some(call => call.ending === "cue-ended" && call.source.includes("/segments/b/audio")))).toBe(true);
  expect(await page.evaluate(() => navigator.mediaSession.metadata?.title)).toBe("Fictional story B");
  await expect.poll(() => f.sponsorPlays.some(play => play.completed)).toBe(true);
  expect(f.completed.map(value => value.segment_id)).toEqual(["a"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("sponsor Pause/Play preserves position, blocks Next and seek, uses 1x and excludes editorial telemetry", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await page.getByRole("button", { name: "Playback speed 1x", exact: true }).first().click();
  await ended(page, "story"); await expect(ad(page)).toBeVisible();
  // The ad stage replaces editorial transport controls. Live system commands
  // below also exercise the hook's fences, independent of hidden controls.
  await expect(page.getByRole("button", { name: "Next story", exact: true })).toHaveCount(0);
  await expect(page.getByRole("slider", { name: "Playback position", exact: true })).toHaveCount(0);
  await expect(ad(page).getByRole("button", { name: "Skip ad", exact: true })).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio?.paused)).toBe(false);
  await page.evaluate(() => { const p = window as SponsorProbe; p.systemAudio!.currentTime = 4; p.systemAudio!.dispatchEvent(new Event("timeupdate")); });
  await ad(page).getByRole("button", { name: "Pause listening", exact: true }).click();
  const position = await page.evaluate(() => (window as SponsorProbe).systemAudio!.currentTime);
  await expect(ad(page).getByRole("progressbar")).toHaveAttribute("value", String(position));
  await page.evaluate(() => {
    const p = window as SponsorProbe;
    p.systemHandlers.nexttrack?.({ action: "nexttrack" }); p.systemHandlers.seekto?.({ action: "seekto", seekTime: 10 });
  });
  expect(await page.evaluate(() => (window as SponsorProbe).systemAudio!.currentTime)).toBe(position);
  expect(f.completed.map(value => value.segment_id)).toEqual(["a"]);
  expect(f.requests.filter(value => value.path.endsWith("/plays")).every(value => !(JSON.stringify(value.body).includes("sponsor")))).toBe(true);
  await ad(page).getByRole("button", { name: "Play advertisement", exact: true }).click();
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.paused)).toBe(false);
  expect(await page.evaluate(() => (window as SponsorProbe).systemAudio!.currentTime)).toBeGreaterThanOrEqual(position);
  expect(await page.evaluate(() => (window as SponsorProbe).systemAudio!.playbackRate)).toBe(1);
  await ended(page, "spot"); await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.playbackRate)).toBe(1.25);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("a paused sponsor media error stays paused and retains its successor until Play", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await ad(page).getByRole("button", { name: "Pause listening", exact: true }).click();
  const calls = await page.evaluate(() => (window as SponsorProbe).sponsorCalls.length);
  await ended(page, "paused-sponsor-error", "error");
  await expect(ad(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Resume listening", exact: true })).toBeVisible();
  expect(await page.evaluate(() => ({ calls: (window as SponsorProbe).sponsorCalls.length, paused: (window as SponsorProbe).systemAudio!.paused }))).toEqual({ calls, paused: true });
  await expect.poll(() => f.sponsorPlays.length).toBe(2);
  expect(f.sponsorPlays[1]).toMatchObject({ play_id: f.sponsorPlays[0].play_id, completed: false });
  expect(f.completed.map(value => value.segment_id)).toEqual(["a"]);
  await page.evaluate(() => (window as SponsorProbe).systemHandlers.play?.({ action: "play" }));
  await playingStory(page, "b");
  expect(await page.evaluate(() => (window as SponsorProbe).sponsorCalls.filter(call => call.source.includes("/sponsor-spots/")).length)).toBe(1);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

for (const event of ["ended", "error"]) test(`sponsor ${event} resumes and ${event === "ended" ? "resets" : "retains"} schedule progress`, async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c", "d"], cached: ["a", "b", "c", "d"] }); f.enableAds(2); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await playingStory(page, "b"); await expect(ad(page)).toHaveCount(0);
  await ended(page, "b"); await expect(ad(page)).toBeVisible();
  await ended(page, "sponsor", event); await playingStory(page, "c"); await buffered(page);
  await ended(page, "c");
  if (event === "ended") { await expect(page.locator(".current-story h2")).toHaveText("Fictional story D"); await expect(ad(page)).toHaveCount(0); }
  else await expect(ad(page)).toBeVisible();
  await expect.poll(() => f.sponsorPlays.some(value => value.completed === (event === "ended"))).toBe(true);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("rotation chooses the least played sponsor and respects persisted daily caps", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c", "d"], cached: ["a", "b", "c", "d"] }); f.enableAds();
  f.sponsorSpots.push({ ...fictionalSponsor("spot-a", "Sponsor Alpha"), daily_cap: 1 }, { ...fictionalSponsor("spot-b", "Sponsor Beta"), daily_cap: 1 });
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toContainText("Sponsor Alpha"); await ended(page, "spot-a"); await playingStory(page, "b"); await buffered(page, "/sponsor-spots/spot-b/audio");
  await ended(page, "b"); await expect(ad(page)).toContainText("Sponsor Beta"); await ended(page, "spot-b"); await playingStory(page, "c");
  await ended(page, "c"); await expect(page.locator(".current-story h2")).toHaveText("Fictional story D"); await expect(ad(page)).toHaveCount(0);
  expect(await page.evaluate(() => JSON.parse(localStorage.getItem("rill.sponsorSpotPlays")!).counts)).toEqual({ "spot-a": 1, "spot-b": 1 });
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

for (const availability of ["absent", "unready", "manual"] as const) test(`${availability} sponsor boundary bypasses the break`, async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds();
  if (availability !== "absent") f.sponsorSpots.push(fictionalSponsor());
  if (availability === "unready") await context.route("**/v1/sponsor-spots/*/audio?*", route => route.fulfill({ status: 404 }));
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a");
  if (availability === "manual") { await buffered(page); await page.getByRole("button", { name: "Next story", exact: true }).first().click(); }
  else await ended(page, "a");
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B"); await expect(ad(page)).toHaveCount(0); expect(f.sponsorPlays).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("Google is tried first while visible and no-fill falls back to the buffered sponsor", async ({ page, context }) => {
  await sponsorProbe(context); await googleFixture(context, "no_fill");
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.advertising.google = { ...placement, display_enabled: false }; f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await ready(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toContainText("Fictional sponsor");
  expect(await page.evaluate(() => (window as Probe).fictionalAds.requests.length)).toBe(1);
  await ended(page, "spot"); await playingStory(page, "b");
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("sponsor time never adds to measured editorial listening or story play receipts", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page);
  const time = new Date(); await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await page.clock.fastForward(2000); await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await page.clock.fastForward(60_000);
  await expect.poll(() => f.heartbeats.at(-1)?.listened_ms).toBe(2000);
  expect(Math.max(...f.heartbeats.map(value => value.listened_ms))).toBe(2000);
  expect(f.completed.map(value => value.segment_id)).toEqual(["a"]);
  expect(f.requests.filter(value => value.path.endsWith("/plays")).every(value => !JSON.stringify(value.body).includes("sponsor"))).toBe(true);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("leaving the listening route abandons the sponsor and cannot restart its successor", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await openAccountPage(page, "Your listening"); await expect(page).toHaveURL(/\/you$/);
  await expect(page.getByRole("region", { name: "Your listening", exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.paused)).toBe(true);
  await ended(page, "late-spot-ended");
  expect(await page.evaluate(() => (window as SponsorProbe).systemAudio!.paused)).toBe(true);
  await expect.poll(() => f.sponsorPlays.length).toBe(2);
  expect(f.sponsorPlays[1]).toMatchObject({ play_id: f.sponsorPlays[0].play_id, completed: false });
  expect(f.completed.map(value => value.segment_id)).toEqual(["a"]);
});

test("standalone library playback with sponsor inventory stops at its recording", async ({ page, context }) => {
  await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b"], cached: ["a", "b"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page);
  await page.getByRole("button", { name: "Search stories", exact: true }).click();
  await page.getByRole("textbox", { name: "Search the story library" }).fill("story A");
  await page.locator(".library-story").getByRole("button", { name: "Listen", exact: true }).click();
  await page.getByRole("link", { name: "Listen", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await finishSystemStory(page); await expect(ad(page)).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => (window as SponsorProbe).systemAudio!.paused)).toBe(true);
  expect(f.sponsorPlays).toEqual([]);
});

for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) test(`${viewport.name} sponsor controls and progress fit inside the listening view`, async ({ page, context }) => {
  await page.setViewportSize(viewport); await sponsorProbe(context);
  const f = await systemFixture(context, { ids: ["a", "b", "c"], cached: ["a", "b", "c"] }); f.enableAds(); f.sponsorSpots.push(fictionalSponsor());
  await openSystemApp(page); await playSystemStory(page); await playingStory(page, "a"); await buffered(page);
  await ended(page, "a"); await expect(ad(page)).toBeVisible();
  await expect(ad(page).locator(".section-kicker")).toHaveText("Advertisement");
  await expect(ad(page).getByRole("heading", { level: 2 })).toHaveText("Fictional sponsor");
  await expect(ad(page).getByRole("progressbar", { name: "Advertisement progress", exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  const target = process.env.AD_REVIEW_DIR;
  if (target) { await mkdir(target, { recursive: true }); await page.screenshot({ path: join(target, `sponsor-${viewport.name}.png`) }); }
  await ad(page).getByRole("button", { name: "Stop listening", exact: true }).click();
});

test("Google audio runs at a due ready boundary, keeps editorial accounting separate and reselects arrivals", async ({page,context}) => {
 const google = await googleFixture(context);const fixture=await systemFixture(context,{ids:["a","b","c"],cached:["a","b","c","d"]});fixture.enableAds();fixture.advertising.google={...placement};
 await openSystemApp(page);await ready(page);expect(google.scripts()).toBe(1);expect(await page.evaluate(()=>(window as Probe).fictionalAds.requests)).toEqual([]);
 // A paused fake clock makes editorial time exact: only the 2 s advanced while story A plays may be reported, however slow the machine is.
 const start=new Date("2026-10-11T12:00:00Z");await page.clock.install({time:start});await page.clock.pauseAt(new Date(start.getTime()+10_000));
 await playSystemStory(page);await expect.poll(()=>page.evaluate(()=>(window as Probe).fictionalAds.initialized)).toBe(1);
 await expect.poll(()=>page.evaluate(()=>(window as Probe).fictionalAds.display)).toBe(1);
 await page.clock.fastForward(2_000);
 await finishSystemStory(page);await expect(ad(page)).toBeVisible();await expect.poll(()=>fixture.completed.length).toBe(1);
 expect(fixture.completed[0].segment_id).toBe("a");
 // The ad window outlasts several heartbeat intervals. Its cumulative snapshot must still be exactly story A's time, never A plus the break.
 fixture.state.ids=["d","b","c"];await page.clock.fastForward(60_000);await expect.poll(()=>fixture.heartbeats.at(-1)?.listened_ms).toBe(2_000);expect(Math.max(...fixture.heartbeats.map(h=>h.listened_ms))).toBe(2_000);expect(fixture.completed.length).toBe(1);
 await page.evaluate(()=>(window as Probe).fictionalAds.manager!.emit("resume"));await expect(page.locator(".current-story h2")).toHaveText("Fictional story D");
 const tags=await page.evaluate(()=>(window as Probe).fictionalAds.requests);expect(tags).toHaveLength(1);expect(tags[0]).not.toContain("story-");expect(new URL(tags[0]).searchParams.get("url")).toBe(new URL(page.url()).origin+"/");await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();
 expect(fixture.errors).toEqual([]);
});
for(const outcome of ["no_fill","error","timeout"]) test(`Google ${outcome} falls through once without marking ad completion`,async({page,context})=>{
 await googleFixture(context,outcome);const f=await systemFixture(context,{ids:["a","b"],cached:["a","b"]});f.enableAds();f.advertising.google={...placement,display_enabled:false};await openSystemApp(page);await ready(page);await playSystemStory(page);await expect.poll(()=>page.evaluate(()=>(window as Probe).fictionalAds.initialized)).toBe(1);await finishSystemStory(page);await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");expect(await page.evaluate(()=>(window as Probe).fictionalAds.requests.length)).toBe(1);expect(f.completed.map(v=>v.segment_id)).toEqual(["a"]);await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();
});
test("multiple ad STARTED events retain the first 90-second deadline and continue editorial playback",async({page,context})=>{
 await googleFixture(context);const f=await systemFixture(context,{ids:["a","b"],cached:["a","b"]});f.enableAds();f.advertising.google={...placement,display_enabled:false};await openSystemApp(page);await ready(page);
 const time=new Date("2026-10-11T12:00:00Z");await page.clock.install({time});await page.clock.pauseAt(new Date(time.getTime()+10_000));await playSystemStory(page);await finishSystemStory(page);await expect(ad(page)).toBeVisible();
 await page.clock.fastForward(60_000);await page.evaluate(()=>(window as Probe).fictionalAds.manager!.emit("started"));await page.clock.fastForward(29_999);await expect(ad(page)).toBeVisible();await page.clock.fastForward(1);await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
 expect(f.completed.map(v=>v.segment_id)).toEqual(["a"]);expect(await page.evaluate(()=>(window as Probe).fictionalAds.requests.length)).toBe(1);await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();
});
test("Pause/Stop destroy an ad and stale SDK callbacks cannot restart editorial playback",async({page,context})=>{
 await googleFixture(context,"delay");const f=await systemFixture(context,{ids:["a","b"],cached:["a","b"]});f.enableAds();f.advertising.google={...placement,display_enabled:false};await openSystemApp(page);await ready(page);await playSystemStory(page);await finishSystemStory(page);await expect(ad(page)).toBeVisible();await ad(page).getByRole("button",{name:"Pause listening",exact:true}).click();await page.evaluate(()=>(window as Probe).fictionalAds.emitLoaded!());await page.waitForTimeout(300);await expect(page.getByRole("heading",{name:"Listening paused.",exact:true})).toBeVisible();expect(f.completed).toHaveLength(1);await page.getByRole("button",{name:"Stop listening",exact:true}).first().click();await page.evaluate(()=>(window as Probe).fictionalAds.emitLoaded!());await page.waitForTimeout(300);expect(await page.evaluate(()=>(window as SystemProbe).systemAudio?.paused)).toBe(true);
});
for(const tier of ["studio","free"] as const)test(`${tier} unconfigured or ad-free listening loads no SDK`,async({page,context})=>{
 const google=await googleFixture(context);const f=await systemFixture(context,{tier,ids:["a","b"],cached:["a","b"]});if(tier==="studio"){f.enableAds();f.advertising.google={...placement};}await openSystemApp(page);await playSystemStory(page);await finishSystemStory(page);await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");expect(google.scripts()).toBe(0);expect(await page.evaluate(()=>(window as Probe).fictionalAds.display)).toBe(0);
});

test("approved placement identifiers can be saved without loading a network SDK",async({page,context})=>{
 const google=await googleFixture(context);const f=await systemFixture(context);await openSystemApp(page);await openAdmin(page,"Advertising");
 await page.getByLabel("Audio ad tag",{exact:true}).fill(placement.audio_tag_url);await page.getByLabel("AdSense publisher ID",{exact:true}).fill(placement.display_client);await page.getByLabel("Display slot ID",{exact:true}).fill(placement.display_slot);
 const display=page.getByRole("switch",{name:"Display banner while a station plays",exact:true});await display.click();await expect(display).toBeChecked();await page.getByRole("button",{name:"Save changes",exact:true}).click();await expect(page.getByRole("status").filter({hasText:"Advertising settings saved"})).toBeVisible();expect(f.adSaves[0].google).toEqual({...placement,audio_enabled:false});expect(google.scripts()).toBe(0);expect(await page.evaluate(()=>(window as Probe).fictionalAds.display)).toBe(0);
});
for(const viewport of [{name:"desktop",width:1440,height:1000},{name:"mobile",width:390,height:844}])test(`${viewport.name} network placement and editor use internal scrolling`,async({page,context})=>{
 const target=process.env.AD_REVIEW_DIR;if(target)await mkdir(target,{recursive:true});
 await page.setViewportSize(viewport);await googleFixture(context);const f=await systemFixture(context,{ids:["a","b"],cached:["a","b"]});f.enableAds();f.advertising.google={...placement};await openSystemApp(page);await ready(page);await playSystemStory(page);await expect.poll(()=>page.evaluate(()=>(window as Probe).fictionalAds.display)).toBe(1);await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth && document.documentElement.scrollHeight<=innerHeight)).toBe(true);
 if(target)await page.screenshot({path:join(target,`ads-${viewport.name}-playing.png`)});await finishSystemStory(page);await expect(ad(page)).toBeVisible();if(target)await page.screenshot({path:join(target,`ads-${viewport.name}-break.png`)});await ad(page).getByRole("button",{name:"Stop listening",exact:true}).click();
 await openSystemApp(page);await openAdmin(page,"Advertising");await expect(page.getByRole("region",{name:"Advertising settings",exact:true})).toBeVisible();await page.getByLabel("Audio ad tag",{exact:true}).scrollIntoViewIfNeeded();await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth && document.documentElement.scrollHeight<=innerHeight)).toBe(true);if(target)await page.screenshot({path:join(target,`ads-${viewport.name}-setup.png`),animations:"disabled"});expect(f.errors).toEqual([]);
});

test("first Start from station discovery initializes audio without an ad request while browsing",async({page,context})=>{
 const google=await googleFixture(context);const f=await systemFixture(context,{ids:["a","b"],cached:["a","b"]});f.enableAds();f.advertising.google={...placement};
 await page.goto("/stations/ai-tech");await ready(page);expect(google.scripts()).toBe(1);expect(await page.evaluate(()=>(window as Probe).fictionalAds.requests)).toEqual([]);expect(await page.evaluate(()=>(window as Probe).fictionalAds.display)).toBe(0);
 await page.getByRole("button",{name:"Listen now",exact:true}).click();await expect.poll(()=>page.evaluate(()=>(window as Probe).fictionalAds.initialized)).toBe(1);await expect.poll(()=>page.evaluate(()=>(window as SystemProbe).systemAudio?.paused===false)).toBe(true);
 await page.getByRole("link",{name:"Listen",exact:true}).first().click();await finishSystemStory(page);await expect(ad(page)).toBeVisible();expect(await page.evaluate(()=>(window as Probe).fictionalAds.requests.length)).toBe(1);await ad(page).getByRole("button",{name:"Stop listening",exact:true}).click();
});
