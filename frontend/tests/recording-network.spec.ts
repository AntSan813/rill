import { expect, test, type Page } from "@playwright/test";
import { startBoundaryStation, storyBoundaryFixture } from "./fixtures/story-boundaries";

type NetworkProbe = Window & { recordings: HTMLAudioElement[]; retrySource: string; reloads: number; active: HTMLAudioElement };

async function watchRecordings(page: Page) {
  await page.emulateMedia({ reducedMotion: "reduce" });
  const time = new Date("2026-10-19T12:00:00Z");
  await page.clock.install({ time });
  await page.addInitScript(() => {
    const probe = window as NetworkProbe; probe.recordings = [];
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) { super(src); probe.recordings.push(this); }
    };
  });
}

async function interruptRecording(page: Page) {
  await page.evaluate(() => {
    const probe = window as NetworkProbe;
    const audio = probe.recordings.find(audio => audio.src.includes("/segments/a/audio") && !audio.paused)!;
    if (!audio || audio.src.startsWith("blob:")) throw new Error("Expected active server recording");
    probe.active = audio; probe.retrySource = audio.src; probe.reloads = 0;
    const load = audio.load.bind(audio);
    audio.load = () => { probe.reloads++; Object.defineProperty(audio, "error", { configurable: true, value: null }); load(); };
    audio.currentTime = 17.25;
    // Keep native playback, loads and seeks. Inject only MEDIA_ERR_NETWORK,
    // the browser event raised for interrupted transport.
    Object.defineProperty(audio, "error", { configurable: true, value: { code: 2 } });
    audio.dispatchEvent(new Event("error"));
  });
}

test("an interrupted server recording resumes the same story and occurrence from its current position", async ({ page }) => {
  await watchRecordings(page);
  const fixture = await storyBoundaryFixture(page); fixture.preferences.player_style = "disc";
  await startBoundaryStation(page); await interruptRecording(page);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
  await page.clock.fastForward(3001);
  await expect.poll(() => page.evaluate(() => {
    const probe = window as NetworkProbe;
    return { reloads: probe.reloads, source: probe.active.src === probe.retrySource, playing: !probe.active.paused, resumed: probe.active.currentTime >= 17.25 };
  })).toEqual({ reloads: 1, source: true, playing: true, resumed: true });
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
  expect(fixture.completions).toEqual([]); expect(fixture.audioPrepares).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

test("an interrupted recording retains the selected playback speed through native reload", async ({ page }) => {
  await watchRecordings(page);
  const fixture = await storyBoundaryFixture(page); fixture.preferences.player_style = "disc"; fixture.preferences.playback_rate = 1.5;
  await startBoundaryStation(page);
  await expect(page.getByRole("button", { name: "Playback speed 1.5x", exact: true })).toBeVisible();
  await interruptRecording(page);
  await page.clock.fastForward(3001);
  await expect.poll(() => page.evaluate(() => {
    const probe = window as NetworkProbe;
    return { reloads: probe.reloads, source: probe.active.src === probe.retrySource, playing: !probe.active.paused, resumed: probe.active.currentTime >= 17.25, speed: probe.active.playbackRate };
  })).toEqual({ reloads: 1, source: true, playing: true, resumed: true, speed: 1.5 });
  await expect(page.getByRole("button", { name: "Playback speed 1.5x", exact: true })).toBeVisible();
  expect(fixture.completions).toEqual([]); expect(fixture.audioPrepares).toEqual([]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
});

for (const action of ["Pause", "Stop listening"]) {
  test(`${action} prevents a pending network recovery from restarting audio`, async ({ page }) => {
    await watchRecordings(page); const fixture = await storyBoundaryFixture(page); fixture.preferences.player_style = "disc";
    await startBoundaryStation(page); await interruptRecording(page);
    await page.getByRole("button", { name: action, exact: true }).first().click();
    await page.clock.fastForward(12_001);
    expect(await page.evaluate(() => (window as NetworkProbe).reloads)).toBe(action === "Pause" ? 0 : 1); // Stop detaches the old URL with load().
    expect(await page.evaluate(() => (window as NetworkProbe).active.paused)).toBe(true);
    await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  });
}
