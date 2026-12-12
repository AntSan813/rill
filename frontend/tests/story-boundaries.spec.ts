import { expect, test, type Page } from "@playwright/test";
import { finishStageStory, installStageClock, type StageProbe } from "./fixtures/listen-stage";
import { installRecordingSources } from "./fixtures/recording-sources";
import { startBoundaryStation, storyBoundaryFixture } from "./fixtures/story-boundaries";

type BoundaryProbe = StageProbe & {
  permitted: HTMLAudioElement | null;
  enforceElementPolicy: boolean;
  hostFailure: "none" | "reject" | "stall";
  attempts: { audio: HTMLAudioElement; src: string; blocked: boolean; rate: number; volume: number }[];
  starts: { audio: HTMLAudioElement; src: string; rate: number; volume: number }[];
  waits: string[];
  observeWaits: boolean;
  mediaEvents: { audio: HTMLAudioElement; src: string; event: string; duration: number }[];
};

async function observeBoundaries(page: Page) {
  await installRecordingSources(page);
  await page.addInitScript(() => {
    const probe = window as BoundaryProbe;
    probe.stageAudio ||= [];
    probe.permitted = null; probe.enforceElementPolicy = false; probe.hostFailure = "none";
    probe.attempts = []; probe.starts = []; probe.waits = []; probe.observeWaits = false;
    probe.mediaEvents = [];
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) {
        super(src);
        if (!probe.stageAudio.includes(this)) probe.stageAudio.push(this);
        for (const event of ["playing", "ended"]) this.addEventListener(event, () => probe.mediaEvents.push({ audio: this, src: probe.recordingSource(this.src), event, duration: this.duration }));
      }
      override play() {
        const blocked = probe.enforceElementPolicy && this !== probe.permitted;
        probe.attempts.push({ audio: this, src: probe.recordingSource(this.src), blocked, rate: this.playbackRate, volume: this.volume });
        if (blocked || probe.hostFailure === "reject" && probe.recordingSource(this.src).includes("/transitions/")) return Promise.reject(new DOMException("Fixture per-element autoplay policy", "NotAllowedError"));
        if (probe.hostFailure === "stall" && probe.recordingSource(this.src).includes("/transitions/")) { queueMicrotask(() => this.dispatchEvent(new Event("stalled"))); return Promise.resolve(); }
        probe.starts.push({ audio: this, src: probe.recordingSource(this.src), rate: this.playbackRate, volume: this.volume });
        return super.play();
      }
    };
    document.addEventListener("DOMContentLoaded", () => {
      new MutationObserver(() => {
        if (probe.observeWaits) document.querySelectorAll(".station-wait").forEach(element => probe.waits.push(element.getAttribute("data-wait")!));
      }).observe(document.body, { childList: true, subtree: true, characterData: true });
    }, { once: true });
  });
}

async function successorBuffered(page: Page, host = false) {
  await expect.poll(() => page.evaluate(host => (window as StageProbe).stageAudio.some(audio => ((window as StageProbe).recordingSource(audio.src)).includes(host ? "/transitions/a/b/" : "/segments/b/audio") && audio.readyState >= 3), host)).toBe(true);
}

async function watchBoundary(page: Page, enforce = false) {
  await page.evaluate(enforce => {
    const probe = window as BoundaryProbe;
    probe.permitted = probe.stageAudio.find(audio => ((window as StageProbe).recordingSource(audio.src)).includes("/segments/a/audio") && !audio.paused)!;
    if (!probe.permitted) throw new Error("The initial recording must play as the positive control");
    probe.enforceElementPolicy = enforce; probe.starts = []; probe.attempts = []; probe.observeWaits = true;
  }, enforce);
}

async function transitionStarted(page: Page, kind: "cue" | "host") {
  await expect.poll(() => page.evaluate(kind => (window as BoundaryProbe).starts.some(value => kind === "cue" ? value.src.startsWith("blob:") : value.src.includes("/transitions/")), kind)).toBe(true);
}

for (const transition of ["cue", "host"] as const) test(`${transition} and buffered successor reuse the playing element under a per-element autoplay restriction`, async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { transition });
  await startBoundaryStation(page); await successorBuffered(page); if (transition === "host") await successorBuffered(page, true);
  await watchBoundary(page, true); await finishStageStory(page, "a");
  await transitionStarted(page, transition);
  expect(await page.evaluate(() => (window as BoundaryProbe).attempts.filter(value => value.blocked))).toEqual([]);
  await page.clock.runFor(transition === "cue" ? 1200 : 3600);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => {
    const probe = window as BoundaryProbe;
    return probe.starts.every(value => value.audio === probe.permitted);
  })).toBe(true);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

for (const transport of ["selection", "recording"] as const) test(`a ready boundary keeps the story and stage through ${transport} loading without a preparation flash`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page);
  let release = () => {}; const gate = new Promise<void>(resolve => { release = resolve; });
  if (transport === "recording") state.audioGate = gate;
  await startBoundaryStation(page); if (transport === "selection") await successorBuffered(page);
  await watchBoundary(page);
  if (transport === "selection") state.readGate = gate;
  try {
    await finishStageStory(page, "a");
    await expect.poll(() => state.completions.length).toBe(1);
    expect(await page.evaluate(() => (window as BoundaryProbe).waits)).toEqual([]);
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
    // A confirmed selection now starts its cue immediately, despite the held
    // read. An unconfirmed recording retains the existing paused stage.
    await expect(page.locator(".player-stage")).toHaveAttribute("data-state", transport === "selection" ? "playing" : "paused");
    if (transport === "selection") await transitionStarted(page, "cue");
    await page.screenshot({ path: testInfo.outputPath(`ready-${transport}-phone.png`) });
  } finally { state.readGate = state.audioGate = undefined; release(); }
  await transitionStarted(page, "cue");
  await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as BoundaryProbe).waits)).toEqual([]);
});

for (const readiness of ["recording", "writing"] as const) test(`a genuine ${readiness} wait appears promptly and continues with a cue when ready`, async ({ page }, testInfo) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { ready: ["a"] });
  let release = () => {}; state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  if (readiness === "writing") state.writing.add("b");
  try {
    await startBoundaryStation(page); await expect.poll(() => state.prepares).toContain("b"); await watchBoundary(page);
    await finishStageStory(page, "a");
    const wait = page.locator('.station-wait[data-wait="preparing"]');
    await expect(wait.getByRole("heading", { name: "Boundary story B", exact: true })).toBeVisible();
    await expect(wait.locator('.wait-steps [aria-current="step"]')).toHaveText(readiness === "writing" ? "Writing" : "Recording");
    await expect(wait.getByText("Usually about a minute", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => (window as BoundaryProbe).attempts)).toEqual([]);
    await page.screenshot({ path: testInfo.outputPath(`waiting-${readiness}-desktop.png`) });
  } finally { release(); }
  await transitionStarted(page, "cue"); await page.clock.runFor(1200);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

test("an unbuffered host line falls back immediately without late autoplay", async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { transition: "host" });
  let release = () => {}; state.hostGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await startBoundaryStation(page); await successorBuffered(page); await watchBoundary(page, true);
    await finishStageStory(page, "a"); await transitionStarted(page, "cue");
    await page.clock.runFor(1200); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  } finally { release(); }
  await page.clock.runFor(1000);
  expect(await page.evaluate(() => (window as BoundaryProbe).starts.filter(value => value.src.includes("/transitions/")))).toEqual([]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

test("an initially empty station starts its first arrival without a cue, then cues an arrival after completed listening", async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { ids: [] });
  await page.goto("/"); await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click();
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  state.ids = ["a"]; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as BoundaryProbe).attempts.filter(value => value.src.startsWith("blob:") || value.src.includes("/transitions/")))).toEqual([]);
  await finishStageStory(page, "a");
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  state.ids = ["a", "b"]; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await transitionStarted(page, "cue"); await page.clock.runFor(1200);
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

for (const ready of [true, false]) test(`a manual Up next jump to a ${ready ? "Ready" : "Being recorded"} story has no automatic transition`, async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { ready: ready ? ["a", "b"] : ["a"] });
  let release = () => {}; if (!ready) state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await startBoundaryStation(page); await watchBoundary(page);
    await page.getByRole("button", { name: "Play story: Boundary story B", exact: true }).click();
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => (window as BoundaryProbe).attempts.filter(value => value.src.startsWith("blob:") || value.src.includes("/transitions/")))).toEqual([]);
    expect(state.completions).toEqual([]);
  } finally { release(); }
});

for (const action of ["Pause", "Stop"] as const) test(`${action} during a cue fences automatic continuation; an explicit resume has no repeated cue`, async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page);
  await startBoundaryStation(page); await successorBuffered(page); await watchBoundary(page);
  await finishStageStory(page, "a"); await transitionStarted(page, "cue");
  await page.getByRole("button", { name: action === "Pause" ? "Cancel audio preparation" : "Stop listening", exact: true }).first().click();
  await page.clock.runFor(2000);
  expect(await page.evaluate(() => (window as BoundaryProbe).starts.filter(value => value.src.includes("/segments/b/audio")))).toEqual([]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  if (action === "Pause") {
    await page.getByRole("button", { name: "Play", exact: true }).first().click();
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => (window as BoundaryProbe).starts.filter(value => value.src.startsWith("blob:")).length)).toBe(1);
  }
});

test("choosing the paused station resumes its successor without playing gesture-unlock silence", async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page);
  await startBoundaryStation(page); await successorBuffered(page); await watchBoundary(page);
  await finishStageStory(page, "a"); await transitionStarted(page, "cue");
  await page.getByRole("button", { name: "Cancel audio preparation", exact: true }).first().click();
  await page.getByRole("button", { name: "Station: Boundary fixture station. Switch station", exact: true }).click();
  await page.getByRole("menuitem", { name: "Boundary fixture station", exact: true }).click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as BoundaryProbe).starts.filter(value => value.src.includes("/segments/b/audio")).length)).toBe(1);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

for (const transition of ["cue", "host"] as const) test(`${transition} uses listener volume, cues keep their speed, and transition time never enters listening or completions`, async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { transition });
  await startBoundaryStation(page); await successorBuffered(page); if (transition === "host") await successorBuffered(page, true);
  await page.clock.runFor(1000); await watchBoundary(page);
  await finishStageStory(page, "a"); await transitionStarted(page, transition);
  const listened = state.heartbeats.at(-1)!.listened_ms;
  await page.getByRole("button", { name: "Playback speed 1x", exact: true }).click();
  const activeRate = await page.evaluate(() => { const probe = window as BoundaryProbe; return probe.starts.at(-1)!.audio.playbackRate; });
  expect(activeRate).toBe(transition === "cue" ? 1 : 1.25);
  expect(await page.evaluate(() => (window as BoundaryProbe).starts.at(-1)!.audio.volume)).toBe(.8);
  await page.clock.runFor(transition === "cue" ? 200 : 1000);
  expect(state.heartbeats.at(-1)!.listened_ms).toBe(listened);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  await page.clock.runFor(4000); await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
});

for (const transition of ["cue", "host"] as const) test(`native media plays ${transition} to ended before the successor on the same element`, async ({ page }) => {
  await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { transition, seconds: 30 });
  await startBoundaryStation(page); await successorBuffered(page); if (transition === "host") await successorBuffered(page, true);
  await watchBoundary(page, true);
  await page.evaluate(() => { const probe = window as BoundaryProbe; probe.permitted!.currentTime = 29.9; });
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  const events = await page.evaluate(transition => {
    const probe = window as BoundaryProbe, match = (src: string) => transition === "cue" ? src.startsWith("blob:") : src.includes("/transitions/");
    const starts = probe.mediaEvents.filter(value => value.event === "playing" && match(value.src));
    const ends = probe.mediaEvents.filter(value => value.event === "ended" && match(value.src));
    return { starts: starts.length, ends: ends.length, duration: ends[0]?.duration, sameElement: [...starts, ...ends, ...probe.mediaEvents.filter(value => value.src.includes("/segments/b/audio"))].every(value => value.audio === probe.permitted), order: probe.mediaEvents.filter(value => value.event === "ended" && match(value.src) || value.event === "playing" && value.src.includes("/segments/b/audio")).map(value => value.event) };
  }, transition);
  expect(events.starts).toBe(1); expect(events.ends).toBe(1);
  expect(events.duration).toBeCloseTo(1, 2);
  expect(events.sameElement).toBe(true); expect(events.order).toEqual(["ended", "playing"]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
});

for (const failure of ["reject", "stall"] as const) test(`a buffered host ${failure} plays the local fallback on the same element`, async ({ page }) => {
  await installStageClock(page); await observeBoundaries(page);
  const state = await storyBoundaryFixture(page, { transition: "host" });
  await startBoundaryStation(page); await successorBuffered(page, true); await watchBoundary(page, true);
  await page.evaluate(failure => { (window as BoundaryProbe).hostFailure = failure; }, failure);
  await finishStageStory(page, "a"); await transitionStarted(page, "cue");
  await page.clock.runFor(1200);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as BoundaryProbe).attempts.filter(value => value.blocked))).toEqual([]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});
