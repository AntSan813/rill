import { expect, test, type Page } from "@playwright/test";
import { createServer } from "node:http";
import { finishStageStory, installStageClock } from "./fixtures/listen-stage";
import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";
import { fixtureWave, startBoundaryStation, storyBoundaryFixture } from "./fixtures/story-boundaries";

type PreparedProbe = RecordingSourcesProbe & {
  recordings: HTMLAudioElement[];
  active: HTMLAudioElement | null;
  events: { audio: HTMLAudioElement; source: string; actual: string; event: string; duration: number }[];
  releases: { url: string; users: number }[];
  waits: string[];
  observeWaits: boolean;
};

async function probeRecordings(page: Page, isolateBuffers = false) {
  await installRecordingSources(page);
  await page.addInitScript(isolateBuffers => {
    const probe = window as PreparedProbe;
    probe.recordings = []; probe.active = null; probe.events = []; probe.releases = []; probe.waits = []; probe.observeWaits = false;
    const src = Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype, "src")!;
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      private bufferID = probe.recordings.length;
      constructor() {
        super(); probe.recordings.push(this);
        for (const event of ["playing", "ended"]) this.addEventListener(event, () => probe.events.push({
          audio: this, source: probe.recordingSource(this.src), actual: this.src, event, duration: this.duration,
        }));
      }
      override get src() { return src.get!.call(this) as string; }
      override set src(value: string) {
        // Chromium can share media buffers across elements. Separate server
        // addresses emulate WebKit's per-element buffers, without mocking play,
        // media events or object-URL playback. Recording bytes are identical.
        if (isolateBuffers && /\/v1\/.*\/audio(?:\?|$)/.test(value) && !value.startsWith("blob:")) {
          const url = new URL(value, location.href); url.searchParams.set("fixture_buffer", String(this.bufferID)); value = url.href;
        }
        src.set!.call(this, value);
      }
    };
    const revoke = URL.revokeObjectURL;
    URL.revokeObjectURL = function(url) {
      probe.releases.push({ url, users: probe.recordings.filter(audio => audio.getAttribute("src") === url).length });
      revoke.call(this, url);
    };
    document.addEventListener("DOMContentLoaded", () => {
      new MutationObserver(() => {
        if (probe.observeWaits) document.querySelectorAll(".station-wait").forEach(element => probe.waits.push(element.getAttribute("data-wait")!));
      }).observe(document.body, { childList: true, subtree: true, characterData: true });
    }, { once: true });
  }, isolateBuffers);
}

async function buffered(page: Page, host = false) {
  await expect.poll(() => page.evaluate(host => {
    const probe = window as PreparedProbe;
    return probe.recordings.some(audio => probe.recordingSource(audio.src).includes(host ? "/transitions/a/b/" : "/segments/b/audio") && audio.readyState >= 3);
  }, host)).toBe(true);
}

test("a confirmed successor streams at the boundary while its prepared body is still downloading", async ({ page }) => {
  await probeRecordings(page, true);
  const state = await storyBoundaryFixture(page, { seconds: 30 });
  const bytes = fixtureWave(30);
  let bodyStarted = false, bodyCanceled = false;
  // Send headers and some real WAV bytes, leaving the response unfinished.
  // Playback must not depend on releasing the rest of this download.
  const server = createServer((_request, response) => {
    response.writeHead(200, {
      "Content-Type": "audio/wav", "Content-Length": bytes.length,
      "Cache-Control": "no-store", "Access-Control-Allow-Origin": new URL(page.url()).origin,
      "Access-Control-Allow-Credentials": "true",
    });
    response.write(bytes.subarray(0, 16044)); bodyStarted = true;
    response.on("close", () => { bodyCanceled = true; });
  });
  await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("Fixture server did not bind a port");
  const gets: { url: string; headers: Record<string, string> }[] = [];
  let confirmations = 0;
  await page.route("**/v1/segments/b/audio**", route => {
    if (route.request().method() === "HEAD") {
      confirmations++;
      return route.fulfill({ status: 200, headers: { "Content-Location": "/v1/segments/b/audio?key=confirmed-recording" } });
    }
    if (route.request().method() !== "GET") return route.fallback();
    gets.push({ url: route.request().url(), headers: route.request().headers() });
    if (gets.length === 1) return route.continue({ url: `http://127.0.0.1:${address.port}/v1/segments/b/audio` });
    return route.fallback();
  });
  try {
    await startBoundaryStation(page);
    await expect.poll(() => bodyStarted).toBe(true);
    expect(gets).toHaveLength(1); expect(bodyCanceled).toBe(false);
    await page.evaluate(() => {
      const probe = window as PreparedProbe;
      const active = probe.recordings.find(audio => audio.src.includes("/segments/a/audio") && !audio.paused)!;
      if (!active) throw new Error("Unprepared A must stream on the persistent element");
      probe.active = active; probe.events = []; active.currentTime = 29.9;
    });
    await expect.poll(() => page.evaluate(() => (window as PreparedProbe).events.some(value => value.source.includes("/segments/b/audio") && value.event === "playing")), { timeout: 5000 }).toBe(true);
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(gets).toHaveLength(2);
    expect(confirmations).toBe(1);
    expect(gets.map(value => new URL(value.url).searchParams.get("key"))).toEqual(["confirmed-recording", "confirmed-recording"]);
    expect(state.audioPrepares).toEqual([]);
    expect(gets[0].headers["x-finalfm-listener"]).toBeTruthy();
    expect(gets[0].headers.range).toBeUndefined();
    await expect.poll(() => bodyCanceled).toBe(true);
    expect(await page.evaluate(() => {
      const probe = window as PreparedProbe;
      return probe.events.filter(value => value.source.includes("/segments/b/audio") && value.event === "playing").map(value => ({ sameElement: value.audio === probe.active, local: value.actual.startsWith("blob:") }));
    })).toEqual([{ sameElement: true, local: false }]);
    expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  } finally {
    server.closeAllConnections();
    await new Promise<void>((resolve, reject) => server.close(error => error ? reject(error) : resolve()));
  }
});

for (const target of ["successor", "host"] as const) for (const failure of ["503", "delay"] as const) {
  test(`prepared ${target} uses its fetched bytes when a second request would ${failure}`, async ({ page }) => {
    await probeRecordings(page, true);
    const state = await storyBoundaryFixture(page, { transition: target === "host" ? "host" : "cue", seconds: 30 });
    const path = target === "host" ? "/v1/channels/ai-tech/transitions/a/b/0/audio" : "/v1/segments/b/audio";
    const gets: { headers: Record<string, string> }[] = [];
    let release = () => {}; const delayed = new Promise<void>(resolve => { release = resolve; });
    await page.route("**/v1/**/audio**", async route => {
      if (new URL(route.request().url()).pathname !== path || route.request().method() !== "GET") return route.fallback();
      gets.push({ headers: route.request().headers() });
      if (gets.length > 1) {
        if (failure === "503") return route.fulfill({ status: 503, body: "Synthetic second-read failure" });
        await delayed;
      }
      return route.fallback();
    });
    try {
      await startBoundaryStation(page); await buffered(page); if (target === "host") await buffered(page, true);
      expect(gets).toHaveLength(1);
      await page.evaluate(() => {
        const probe = window as PreparedProbe;
        const active = probe.recordings.find(audio => audio.src.includes("/segments/a/audio") && !audio.paused)!;
        if (!active) throw new Error("Unprepared A must stream on the persistent element");
        probe.active = active; probe.events = []; active.currentTime = 29.9;
      });
      if (target === "host") await expect.poll(() => page.evaluate(() => (window as PreparedProbe).events.some(value => value.source.includes("/transitions/a/b/0/audio") && value.event === "ended"))).toBe(true);
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
      await expect.poll(() => page.evaluate(() => (window as PreparedProbe).events.some(value => value.source.includes("/segments/b/audio") && value.event === "playing"))).toBe(true);
      expect(gets).toHaveLength(1);
      expect(gets[0].headers["x-finalfm-listener"]).toBeTruthy();
      expect(gets[0].headers.range).toBeUndefined(); // Full fetch, not a media range preload.
      const events = await page.evaluate(() => {
        const probe = window as PreparedProbe;
        return probe.events.map(value => ({ source: value.source, actual: value.actual, event: value.event, duration: value.duration, sameElement: value.audio === probe.active }));
      });
      const played = events.filter(value => value.event === "playing");
      expect(played.every(value => value.sameElement)).toBe(true);
      expect(played.find(value => value.source.includes("/segments/b/audio"))!.actual).toMatch(/^blob:/);
      if (target === "host") {
        const line = events.filter(value => value.source.includes("/transitions/"));
        expect(line.map(value => value.event)).toEqual(["playing", "ended"]);
        expect(line[1].duration).toBeCloseTo(1, 2);
        expect(line[0].actual).toMatch(/^blob:/);
        expect(played.filter(value => value.actual.startsWith("blob:") && value.source.startsWith("blob:"))).toEqual([]);
      }
      expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
      await page.getByRole("button", { name: "Pause", exact: true }).first().click();
      const paused = await page.evaluate(() => {
        const probe = window as PreparedProbe, url = probe.active!.src;
        return { url, paused: probe.active!.paused, releases: probe.releases.filter(value => value.url === url).length };
      });
      expect(paused.url).toMatch(/^blob:/); expect(paused.paused).toBe(true); expect(paused.releases).toBe(0);
      await page.getByRole("button", { name: "Play", exact: true }).first().click();
      await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
      expect(gets).toHaveLength(1);
      await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
      const ownership = await page.evaluate(() => {
        const probe = window as PreparedProbe, urls = Object.keys(probe.recordingSources);
        return { urls: urls.length, releases: urls.map(url => probe.releases.filter(value => value.url === url).length), users: probe.releases.map(value => value.users) };
      });
      expect(ownership.urls).toBe(target === "host" ? 2 : 1);
      expect(ownership.releases).toEqual(Array(ownership.urls).fill(1));
      expect(ownership.users.every(value => value === 0)).toBe(true);
    } finally { release(); }
  });
}

test("completed ahead writing holds the finished stage while selection readiness is stale", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await installStageClock(page); await probeRecordings(page);
  const state = await storyBoundaryFixture(page, { ready: ["a"] }); state.writing.add("b");
  let prepared = () => {}; state.prepareGate = new Promise<void>(resolve => { prepared = resolve; });
  await startBoundaryStation(page); await expect.poll(() => state.prepares).toContain("b");
  let release = () => {}; state.readGate = new Promise<void>(resolve => { release = resolve; });
  // Confirm and warm the selected prepared result without waiting for another
  // selection response. A hung freshness read must not hold ready bytes.
  prepared(); await buffered(page);
  try {
    await page.evaluate(() => { (window as PreparedProbe).observeWaits = true; });
    await finishStageStory(page, "a"); await expect.poll(() => state.completions.length).toBe(1);
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
    await expect(page.locator(".player-stage")).toHaveAttribute("data-state", "playing");
    expect(await page.evaluate(() => (window as PreparedProbe).events.some(value => value.event === "playing" && value.source.startsWith("blob:")))).toBe(true);
    expect(await page.evaluate(() => (window as PreparedProbe).waits)).toEqual([]);
  } finally { state.readGate = undefined; release(); }
  await expect.poll(() => page.evaluate(() => (window as PreparedProbe).events.some(value => value.event === "playing" && value.source.startsWith("blob:")))).toBe(true);
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as PreparedProbe).waits)).toEqual([]);
});

test("prepared bytes start from the confirmed snapshot and stop on a withdrawn successor's validation", async ({ page }) => {
  await installStageClock(page); await probeRecordings(page);
  const state = await storyBoundaryFixture(page);
  await startBoundaryStation(page); await buffered(page);
  state.ids = ["a"];
  await finishStageStory(page, "a");
  await page.clock.runFor(1200);
  await expect.poll(() => page.evaluate(() => (window as PreparedProbe).recordings.every(audio => audio.paused && !audio.getAttribute("src")))).toBe(true);
  expect(await page.evaluate(() => (window as PreparedProbe).events.filter(value => value.event === "playing" && value.source.includes("/segments/b/audio")))).toHaveLength(1);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  expect(await page.evaluate(() => {
    const probe = window as PreparedProbe, urls = Object.keys(probe.recordingSources);
    return urls.map(url => probe.releases.filter(value => value.url === url).length);
  })).toEqual([1]);
});

test("prepared readiness does not hide a replacement publication's genuine recording wait", async ({ page }) => {
  await installStageClock(page); await probeRecordings(page);
  const state = await storyBoundaryFixture(page);
  await startBoundaryStation(page); await buffered(page);
  state.candidateOverrides.b = { publication_id: "replacement-publication", audio_ready: false };
  state.ready.delete("b");
  let release = () => {}; state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(page.getByRole("button", { name: "Play story: Boundary story B", exact: true })).toContainText("Being recorded");
    await finishStageStory(page, "a");
    const wait = page.locator('.station-wait[data-wait="preparing"]');
    await expect(wait.getByRole("heading", { name: "Boundary story B", exact: true })).toBeVisible();
    await expect(wait.locator('.wait-steps [aria-current="step"]')).toHaveText("Recording");
    expect(await page.evaluate(() => (window as PreparedProbe).events.filter(value => value.event === "playing" && value.source.includes("/segments/b/audio")))).toEqual([]);
    await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  } finally { release(); }
});

test("a temporary recording byte fetch failure retries while retaining the active story", async ({ page }) => {
  await installStageClock(page); await probeRecordings(page);
  const state = await storyBoundaryFixture(page);
  let gets = 0;
  await page.route("**/v1/segments/b/audio**", route => {
    if (route.request().method() !== "GET") return route.fallback();
    if (++gets === 1) return route.abort("failed");
    return route.fallback();
  });
  await startBoundaryStation(page); await expect.poll(() => gets).toBe(1);
  await page.clock.runFor(3100); await buffered(page);
  expect(gets).toBe(2);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await finishStageStory(page, "a");
  await expect.poll(() => page.evaluate(() => (window as PreparedProbe).events.some(value => value.event === "playing" && value.source.startsWith("blob:")))).toBe(true);
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(gets).toBe(2); expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});
