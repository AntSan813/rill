import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import type { LocalTransitionSound } from "../src/lib/models";
import { finishStageStory, installStageClock, type StageProbe } from "./fixtures/listen-stage";
import { openAccountPage, openSection, openStation, openStudio } from "./fixtures/navigation";
import { startBoundaryStation, storyBoundaryFixture } from "./fixtures/story-boundaries";

type SoundProbe = StageProbe & { soundStarts: { src: string; duration: number; volume: number; rate: number }[]; rejectHost: boolean };
const seconds = { chime: 1, ident: 1.1, classic: .46 };

async function observeSounds(page: Page) {
  await installStageClock(page);
  await page.addInitScript(() => {
    const probe = window as SoundProbe; probe.soundStarts = []; probe.rejectHost = false;
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      override play() {
        const src = probe.recordingSource(this.src);
        probe.soundStarts.push({ src, duration: this.duration, volume: this.volume, rate: this.playbackRate });
        if (probe.rejectHost && src.includes("/transitions/")) return Promise.reject(new Error("Fictional host media failure"));
        return super.play();
      }
    };
  });
}

async function buffered(page: Page, host = false) {
  await expect.poll(() => page.evaluate(host => (window as StageProbe).stageAudio.some(audio => (window as StageProbe).recordingSource(audio.src).includes(host ? "/transitions/a/b/" : "/segments/b/audio") && audio.readyState >= 3), host)).toBe(true);
}

async function cue(page: Page, expected: LocalTransitionSound) {
  await expect.poll(() => page.evaluate(() => (window as SoundProbe).soundStarts.filter(value => value.src.startsWith("blob:")).length)).toBe(1);
  await expect.poll(() => page.evaluate(() => { const probe = window as SoundProbe; return probe.cueDurations[probe.soundStarts.find(value => value.src.startsWith("blob:"))!.src]; })).toBe(seconds[expected]);
}

for (const value of [
  { listener: "station", station: "ident", expected: "ident" },
  { listener: "cue", station: "classic", expected: "classic" },
  { listener: "station", station: undefined, expected: "chime" },
  { listener: "chime", station: "classic", expected: "chime" },
  { listener: "ident", station: "chime", expected: "ident" },
  { listener: "classic", station: "ident", expected: "classic" },
] as const) test(`boundary resolves listener ${value.listener}, station ${value.station || "unset"} to ${value.expected}`, async ({ page }) => {
  await observeSounds(page);
  const state = await storyBoundaryFixture(page, { transition: value.listener, stationSound: value.station });
  await startBoundaryStation(page); await buffered(page);
  await page.clock.runFor(1000);
  expect(state.requests.filter(value => value.path.includes("/transitions/"))).toEqual([]);
  await finishStageStory(page, "a"); await cue(page, value.expected);
  const listened = state.heartbeats.at(-1)!.listened_ms;
  await page.clock.runFor(seconds[value.expected] * 1000 - 100);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
  expect(state.heartbeats.at(-1)!.listened_ms).toBe(listened);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  await page.clock.runFor(200);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
});

for (const failure of ["unbuffered", "failed"] as const) test(`host ${failure} uses the station's local sound fallback`, async ({ page }) => {
  await observeSounds(page);
  const state = await storyBoundaryFixture(page, { transition: "host", stationSound: "ident" });
  let release = () => {};
  if (failure === "unbuffered") state.hostGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await startBoundaryStation(page); await buffered(page);
    if (failure === "failed") { await buffered(page, true); await page.evaluate(() => { (window as SoundProbe).rejectHost = true; }); }
    await finishStageStory(page, "a"); await cue(page, "ident");
    await page.clock.runFor(1200);
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  } finally { release(); }
  // Check for late host playback without drawing every frame of the settled story.
  await page.clock.fastForward(4000);
  const hosts = await page.evaluate(() => (window as SoundProbe).soundStarts.filter(value => value.src.includes("/transitions/")));
  expect(hosts.length).toBe(failure === "failed" ? 1 : 0);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

test("following a host station prepares the existing shared segue and falls back to Bright chime", async ({ page }) => {
  await observeSounds(page);
  const state = await storyBoundaryFixture(page, { transition: "station", stationSound: "host" });
  await startBoundaryStation(page); await buffered(page, true);
  expect(state.requests.some(value => value.path.includes("/transitions/a/b/"))).toBe(true);
  await page.evaluate(() => { (window as SoundProbe).rejectHost = true; });
  await finishStageStory(page, "a"); await cue(page, "chime");
  await page.clock.runFor(1100);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
});

test("Preferences saves sound overrides and previews only explicit sounds on a keyboard click at current volume", async ({ page }) => {
  await observeSounds(page);
  const state = await storyBoundaryFixture(page, { owner: true });
  state.preferences.volume = .35; state.preferences.player_style = "station";
  await page.goto("/"); await openAccountPage(page, "Preferences");
  const picker = page.getByRole("group", { name: "Between stories", exact: true });
  await expect(picker.getByRole("radio", { name: /^Each station's default/ })).toBeChecked();
  await expect(picker.locator('[data-sound="station"] button')).toHaveCount(0);
  await expect(page.locator(".style-preference-preview")).toHaveCount(0);
  expect(await page.evaluate(() => (window as SoundProbe).soundStarts)).toEqual([]);
  for (const [id, name] of [["chime", "Bright chime"], ["ident", "Station ident"], ["classic", "Classic chime"]] as const) {
    const before = await page.evaluate(() => (window as SoundProbe).soundStarts.length);
    const button = picker.getByRole("button", { name: `Preview: ${name}`, exact: true });
    await button.focus(); await page.keyboard.press("Enter");
    await expect.poll(() => page.evaluate(() => (window as SoundProbe).soundStarts.length)).toBe(before + 1);
    expect(await page.evaluate(() => (window as SoundProbe).soundStarts.at(-1)!.volume)).toBe(.35);
    await expect.poll(() => page.evaluate(() => { const probe = window as SoundProbe; return probe.cueDurations[probe.soundStarts.at(-1)!.src]; })).toBe(seconds[id]);
    await page.clock.runFor(seconds[id] * 1000 + 40);
    await expect(button).toBeVisible();
  }
  const starts = await page.evaluate(() => (window as SoundProbe).soundStarts.length);
  await picker.getByRole("button", { name: "Preview: Host segue", exact: true }).click();
  await expect(picker.getByRole("status")).toContainText("The hosts speak a short line between stories.");
  expect(await page.evaluate(() => (window as SoundProbe).soundStarts.length)).toBe(starts);
  expect(state.preferencePatches).toEqual([]);
  expect(state.requests.filter(value => value.path.includes("/transitions/") || value.path.endsWith("/prepare"))).toEqual([]);
  await picker.getByRole("radio", { name: /^Station ident/ }).check();
  await expect.poll(() => state.preferencePatches).toEqual([{ transition_style: "ident" }]);
  await page.reload();
  await expect(picker.getByRole("radio", { name: /^Station ident/ })).toBeChecked();
  let release = () => {}; state.preferenceGate = new Promise<void>(resolve => { release = resolve; });
  const followed = picker.getByRole("radio", { name: /^Each station's default/ });
  try {
    await followed.check();
    await expect.poll(() => state.preferencePatches.at(-1)).toEqual({ transition_style: "station" });
    await expect(followed).toBeChecked(); await expect(followed).toBeDisabled();
  } finally { release(); }
  await expect(followed).toBeEnabled();
  expect(state.preferences).toMatchObject({ playback_rate: 1, volume: .35, player_style: "station", transition_style: "station" });
});

test("Studio sound saves use the settings version, preserve playback, and survive navigation", async ({ page }) => {
  await observeSounds(page);
  const state = await storyBoundaryFixture(page, { owner: true });
  await startBoundaryStation(page); await buffered(page);
  const starts = await page.evaluate(() => (window as SoundProbe).soundStarts.filter(value => value.src.includes("/segments/a/audio")).length);
  await openSection(page, "Stations"); await openStation(page, "Boundary fixture station"); await openStudio(page, "Between stories");
  const picker = page.getByRole("group", { name: "Default transition sound", exact: true });
  await expect(picker.getByRole("radio", { name: /^Bright chime/ })).toBeChecked();
  await expect(page.getByRole("button", { name: "Save sound", exact: true })).toBeDisabled();
  await picker.getByRole("radio", { name: /^Station ident/ }).check();
  await page.getByRole("button", { name: "Save sound", exact: true }).click();
  await expect.poll(() => state.stationPatches).toEqual([{ settings_version: 1, transition_sound: "ident" }]);
  // The form's feedback uses a short timer before the shell adopts the save.
  await page.clock.runFor(1000);
  await expect(page.getByRole("status").filter({ hasText: "All changes saved." })).toBeVisible();
  await expect(picker.getByRole("radio", { name: /^Station ident/ })).toBeChecked();
  expect(state.completions).toEqual([]);
  expect(await page.evaluate(() => (window as SoundProbe).soundStarts.filter(value => value.src.includes("/segments/a/audio")).length)).toBe(starts);
  await expect(page.getByRole("button", { name: "Pause", exact: true }).first()).toBeVisible();
  expect(state.requests.filter(value => value.path.includes("/transitions/"))).toEqual([]);
  await openSection(page, "Listen");
  await openSection(page, "Stations"); await openStation(page, "Boundary fixture station"); await openStudio(page, "Between stories");
  await expect(picker.getByRole("radio", { name: /^Station ident/ })).toBeChecked();
  await page.clock.resume();
  await page.reload();
  await expect(picker.getByRole("radio", { name: /^Station ident/ })).toBeChecked();
});

test("Studio conflicting sound save requires a reload before the new version can save", async ({ page }) => {
  const state = await storyBoundaryFixture(page, { owner: true, conflictOnce: true });
  await page.goto("/stations/ai-tech/studio/sound");
  await page.getByRole("radio", { name: /^Classic chime/ }).check();
  await page.getByRole("button", { name: "Save sound", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Station settings changed in another window");
  await expect(page.getByRole("button", { name: "Save sound", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Reload station", exact: true }).click();
  await expect(page.getByRole("radio", { name: /^Bright chime/ })).toBeChecked();
  await page.getByRole("radio", { name: /^Classic chime/ }).check();
  await page.getByRole("button", { name: "Save sound", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "All changes saved." })).toBeVisible();
  expect(state.stationPatches).toEqual([{ settings_version: 1, transition_sound: "classic" }, { settings_version: 2, transition_sound: "classic" }]);
});

for (const width of [1440, 390]) for (const appearance of ["light", "dark"] as const) test(`transition pickers ${width}px ${appearance} stay inside the app and have accessible previews`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: width === 390 ? 844 : 1000 });
  await page.emulateMedia({ colorScheme: appearance, reducedMotion: "reduce" });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), appearance);
  const state = await storyBoundaryFixture(page, { owner: true }); state.preferences.player_style = "station";
  const directory = process.env.RILL_TRANSITION_CAPTURE_DIR || testInfo.outputPath("captures");
  await mkdir(directory, { recursive: true });
  await page.goto("/stations/ai-tech/studio/sound");
  const studio = page.getByRole("group", { name: "Default transition sound" });
  await expect(studio).toBeVisible();
  await expect(page.locator("html")).toHaveClass(new RegExp(`\\b${appearance}\\b`));
  if (width === 390) await alignPicker(studio);
  await expect(studio.getByRole("button", { name: "Preview: Host segue", exact: true })).toBeInViewport();
  await page.screenshot({ path: join(directory, `studio-${width}-${appearance}.png`) });
  await page.goto("/"); await openAccountPage(page, "Preferences");
  const preferences = page.getByRole("group", { name: "Between stories", exact: true });
  await expect(preferences).toBeVisible();
  if (width === 390) await alignPicker(preferences);
  await expect(preferences.getByRole("button", { name: "Preview: Host segue", exact: true })).toBeInViewport();
  await page.screenshot({ path: join(directory, `preferences-${width}-${appearance}.png`) });
  await expect(page.locator('.transition-sound-option[data-sound="station"] button')).toHaveCount(0);
  await expect(page.locator(".style-preference-preview")).toHaveCount(0);
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, y: scrollY }))).toEqual({ width, height: width === 390 ? 844 : 1000, y: 0 });
  expect(state.requests.filter(value => value.path.includes("/transitions/") || value.path.endsWith("/prepare"))).toEqual([]);
});

async function alignPicker(picker: import("@playwright/test").Locator) {
  await picker.evaluate(element => {
    let parent = element.parentElement;
    while (parent && !(getComputedStyle(parent).overflowY === "auto" && parent.scrollHeight > parent.clientHeight)) parent = parent.parentElement;
    if (!parent) throw new Error("The picker must remain in an internally scrolling view.");
    parent.scrollTop += element.getBoundingClientRect().top - parent.getBoundingClientRect().top - 20;
  });
}
