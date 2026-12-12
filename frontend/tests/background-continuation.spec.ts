import { expect, test, type Page } from "@playwright/test";
import { fixtureAccess } from "./fixtures/access";
import { FiniteFixture } from "./fixtures/finite-listening";
import { installStageClock, type StageProbe } from "./fixtures/listen-stage";
import { storyBoundaryFixture } from "./fixtures/story-boundaries";

// Scheduler starvation is an application-level regression model. These tests
// cannot establish whether a physical iPhone dispatches its native ended event.
type Play = { segment_id: string; control: string; end?: { reason: string; position_ms: number } };
type ContinuationProbe = StageProbe & {
  main: HTMLAudioElement;
  mediaActions: Record<string, MediaSessionActionHandler>;
  suppressTimeupdate: boolean;
  releaseWork: () => void;
  heldFetches: number;
  sourceEvents: string[];
  releaseNativePlay: () => void;
  previewSpeech: SpeechSynthesisUtterance[];
  previewPaused: boolean;
};

async function fixture(page: Page, options: { start?: boolean; deviceSpeech?: boolean; replacement?: boolean } = {}) {
  await installStageClock(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(() => {
    localStorage.setItem("finalfm.lighter-visuals", "on");
    const probe = window as ContinuationProbe;
    probe.mediaActions = {};
    navigator.mediaSession.setActionHandler = (action, handler) => {
      if (handler) probe.mediaActions[action] = handler;
      else delete probe.mediaActions[action];
    };
    const dispatch = EventTarget.prototype.dispatchEvent;
    EventTarget.prototype.dispatchEvent = function(event) {
      if (event.type === "timeupdate" && this === probe.main && probe.suppressTimeupdate) return true;
      return dispatch.call(this, event);
    };
  });
  const state = await storyBoundaryFixture(page, { deviceSpeech: options.deviceSpeech, ...(options.deviceSpeech ? { ready: [] } : {}) });
  if (options.replacement) state.candidateOverrides.b = { preparation_needed: true };
  const plays: Play[] = [];
  await page.route("**/v1/auth/session", route => route.fulfill({ json: {
    mode: "invited", authenticated: true,
    principal: { account_id: "qa-account", listener_id: "qa-listener", role: "listener", handle: "Fixture" },
    expires_at: "2027-01-01T00:00:00Z", access: fixtureAccess("studio"),
  } }));
  await page.route("**/plays", route => {
    plays.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: "recorded" } });
  });
  if (options.start === false) {
    await page.goto("/");
    await page.locator(".current-story h2").waitFor();
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
    await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  } else {
    await page.goto("/");
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story A");
    const play = page.getByRole("button", { name: /^(Play|Play preview|Start listening)$/ }).first();
    await expect(play).toBeEnabled();
    await expect(play).toBeVisible();
    // Native commands use the live controls and do not need animation frames
    // from this deliberately frozen scheduler.
    await page.evaluate(() => (window as ContinuationProbe).mediaActions.play({ action: "play" }));
    await page.clock.runFor(20);
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await page.evaluate(() => {
      const probe = window as ContinuationProbe;
      probe.main = probe.previewSpeech ? probe.stageAudio[0] : probe.stageAudio.find(audio => probe.recordingSource(audio.src).includes("/segments/a/audio") && !audio.paused)!;
      if (!probe.main) throw new Error("The initial recording must actually play");
    });
  }
  return { state, plays };
}

async function buffered(page: Page, id = "b") {
  await expect.poll(() => page.evaluate(id => {
    const probe = window as ContinuationProbe;
    return probe.stageAudio.some(audio => probe.recordingSource(audio.src).includes(`/segments/${id}/audio`) && audio.readyState >= 3);
  }, id)).toBe(true);
}

async function hide(page: Page) {
  await page.evaluate(() => {
    Object.defineProperty(document, "hidden", { configurable: true, value: true });
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
    document.dispatchEvent(new Event("visibilitychange"));
  });
}

async function observeSources(page: Page) {
  await page.evaluate(() => {
    const probe = window as ContinuationProbe, audio = probe.main;
    probe.sourceEvents = [];
    const descriptor = Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype, "src")!;
    Object.defineProperty(audio, "src", {
      configurable: true,
      get: () => descriptor.get!.call(audio),
      set: value => { probe.sourceEvents.push(`src:${probe.recordingSource(value)}`); descriptor.set!.call(audio, value); },
    });
    const remove = audio.removeAttribute.bind(audio);
    audio.removeAttribute = name => { if (name === "src") probe.sourceEvents.push("unload"); remove(name); };
    const load = audio.load.bind(audio);
    audio.load = () => { probe.sourceEvents.push("load"); load(); };
    const fetch = window.fetch, timeout = window.setTimeout;
    window.fetch = (input, init) => { probe.sourceEvents.push("fetch"); return fetch(input, init); };
    window.setTimeout = ((callback: TimerHandler, delay?: number, ...args: unknown[]) => {
      probe.sourceEvents.push("timer");
      return timeout(callback, delay, ...args);
    }) as typeof window.setTimeout;
  });
}

async function endNow(page: Page) {
  return page.evaluate(() => {
    const probe = window as ContinuationProbe, audio = probe.main;
    const offset = probe.sourceEvents.length;
    audio.currentTime = audio.duration;
    audio.dispatchEvent(new Event("ended"));
    // Reading here happens in the native event's task, before any promise jobs.
    return { src: audio.src, source: probe.recordingSource(audio.src), paused: audio.paused,
      events: [...probe.sourceEvents], handoff: probe.sourceEvents.slice(offset) };
  });
}

test("hidden automatic continuation starts the cue and successor while new fetches and timers are withheld", async ({ page }) => {
  await fixture(page); await buffered(page); await hide(page); await observeSources(page);
  await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    const fetch = window.fetch, timeout = window.setTimeout;
    const pending: (() => void)[] = [];
    probe.heldFetches = 0;
    window.fetch = (input, init) => {
      probe.sourceEvents.push("fetch");
      probe.heldFetches++;
      return new Promise<Response>((resolve, reject) => pending.push(() => { void fetch(input, init).then(resolve, reject); }));
    };
    window.setTimeout = ((callback: TimerHandler, delay?: number, ...args: unknown[]) => {
      probe.sourceEvents.push("timer");
      pending.push(() => { timeout(callback, delay, ...args); });
      return -pending.length;
    }) as typeof window.setTimeout;
    probe.releaseWork = () => { window.fetch = fetch; window.setTimeout = timeout; pending.forEach(release => release()); };
  });
  try {
    const cue = await endNow(page);
    expect(cue.src).toMatch(/^blob:/);
    expect(cue.source).toBe(cue.src); // The local cue has no server recording identity.
    expect(cue.paused).toBe(false);
    expect(cue.events[0]).toMatch(/^src:/);
    const next = await endNow(page);
    expect(next.source).toContain("/segments/b/audio");
    expect(next.paused).toBe(false);
    expect(next.handoff[0]).toMatch(/^src:/);
    expect(next.events.filter(event => event === "unload")).toEqual([]);
    expect(next.events.filter(event => event.startsWith("src:")).length).toBe(2);
  } finally { await page.evaluate(() => (window as ContinuationProbe).releaseWork()); }
});

test("each native ended assigns the next source synchronously without unloading the persistent element", async ({ page }) => {
  await fixture(page); await buffered(page); await observeSources(page);
  const cue = await endNow(page);
  expect(cue.src).toMatch(/^blob:/);
  expect(cue.source).toBe(cue.src);
  expect(cue.events[0]).toMatch(/^src:/);
  const next = await endNow(page);
  expect(next.source).toContain("/segments/b/audio");
  expect(next.paused).toBe(false);
  expect(next.handoff[0]).toMatch(/^src:/);
  expect(next.events.filter(event => event === "unload")).toEqual([]);
  expect(next.events.filter(event => event.startsWith("src:")).length).toBe(2);
});

test("a foreground selection change replaces the held successor before the boundary", async ({ page }) => {
  const { state } = await fixture(page); await buffered(page);
  state.ids = ["a", "c", "b"]; state.ready.add("c");
  state.candidateOverrides.c = { breaking: true };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await buffered(page, "c"); await observeSources(page);
  const cue = await endNow(page);
  expect(cue.src).toMatch(/^blob:/);
  const next = await endNow(page);
  expect(next.source).toContain("/segments/c/audio");
  expect(next.paused).toBe(false);
});

for (const refusal of ["forbidden", "ineligible"] as const) test(`a successor starts before exact validation returns, then ${refusal} stops it without completion`, async ({ page }) => {
  const { state } = await fixture(page); await buffered(page);
  let validationRequested = false, release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/listeners/*/stations/ai-tech/segments/b/coverage*", async route => {
    validationRequested = true;
    await gate;
    if (refusal === "forbidden") return route.fulfill({ status: 403, json: { error: "forbidden", message: "This publication is no longer available." } });
    const association = new FiniteFixture("2026-10-13T12:00:00Z").coverage("ai-tech", {
      id: "b", story_id: "boundary-b", title: "Boundary story B", mode: "new", story_version: 1,
    });
    return route.fulfill({ json: { ...association, continuation_eligible: false } });
  });
  try {
    await observeSources(page);
    const cue = await endNow(page);
    expect(cue.src).toMatch(/^blob:/);
    const next = await endNow(page);
    expect(next.source).toContain("/segments/b/audio");
    expect(next.paused).toBe(false);
    await expect.poll(() => validationRequested).toBe(true);
    expect(await page.evaluate(() => (window as ContinuationProbe).main.paused)).toBe(false);
    release();
    await expect.poll(() => page.evaluate(() => (window as ContinuationProbe).main.getAttribute("src"))).toBeNull();
    expect(state.completions.map(value => value.segment_id)).not.toContain("b");
    // A stale ended callback cannot turn the rejected occurrence into heard coverage.
    await page.evaluate(() => (window as ContinuationProbe).main.dispatchEvent(new Event("ended")));
    await page.clock.runFor(1000);
    expect(state.completions.map(value => value.segment_id)).not.toContain("b");
    expect(await page.evaluate(() => (window as ContinuationProbe).main.paused)).toBe(true);
  } finally { release(); }
});

test("repeated MediaSession pause commands cannot resume a native-paused recording before React commits", async ({ page }) => {
  await fixture(page);
  const result = await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.pause();
    probe.mediaActions.pause({ action: "pause" });
    const first = probe.main.paused;
    probe.mediaActions.pause({ action: "pause" });
    return { paused: [first, probe.main.paused], src: probe.main.src };
  });
  expect(result.paused).toEqual([true, true]);
  expect(result.src).toContain("/segments/a/audio");
});

test("repeated MediaSession play commands keep a resumed recording playing before React commits", async ({ page }) => {
  const { plays } = await fixture(page);
  await page.evaluate(() => (window as ContinuationProbe).main.pause());
  await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  const paused = await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.mediaActions.play({ action: "play" });
    const first = probe.main.paused;
    probe.mediaActions.play({ action: "play" });
    return [first, probe.main.paused];
  });
  expect(paused).toEqual([false, false]);
  await page.clock.runFor(1);
  await expect.poll(async () => {
    await page.clock.runFor(1); // Drain transport queued after earlier receipts settle.
    return plays.filter(play => !play.end).length;
  }).toBe(2);
  expect(plays.filter(play => !play.end)[1].control).toBe("lock_screen");
});

test("native pause telemetry samples the real media position despite withheld timeupdate events", async ({ page }) => {
  const { plays } = await fixture(page);
  const position = await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.currentTime = 0;
    probe.suppressTimeupdate = true;
    probe.main.currentTime = 40.492;
    probe.main.pause();
    return probe.main.currentTime;
  });
  await page.clock.runFor(1);
  await expect.poll(() => plays.some(play => play.end?.reason === "paused")).toBe(true);
  expect(position).toBeCloseTo(40.492, 3);
  expect(plays.find(play => play.end?.reason === "paused")!.end!.position_ms).toBe(40_492);
});

test("native ended telemetry samples the real media position despite withheld timeupdate events", async ({ page }) => {
  const { plays } = await fixture(page); await buffered(page); await observeSources(page);
  await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.currentTime = 0;
    probe.suppressTimeupdate = true;
  });
  await endNow(page);
  await page.clock.runFor(1);
  await expect.poll(() => plays.some(play => play.segment_id === "a" && play.end?.reason === "completed")).toBe(true);
  expect(plays.find(play => play.segment_id === "a" && play.end?.reason === "completed")!.end!.position_ms).toBe(60_000);
});

test("MediaSession play reserves one resume while the native playing event is delayed", async ({ page }) => {
  const { plays } = await fixture(page);
  await page.evaluate(() => (window as ContinuationProbe).main.pause());
  await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  const attempts = await page.evaluate(() => {
    const probe = window as ContinuationProbe, audio = probe.main, play = audio.play.bind(audio);
    let attempts = 0;
    audio.play = () => {
      attempts++;
      // Neither the native play promise nor playing event has settled when
      // the second system command arrives in this same JavaScript task.
      return new Promise<void>((resolve, reject) => { probe.releaseNativePlay = () => { void play().then(resolve, reject); }; });
    };
    probe.mediaActions.play({ action: "play" });
    probe.mediaActions.play({ action: "play" });
    return attempts;
  });
  expect(attempts).toBe(1);
  await page.evaluate(() => (window as ContinuationProbe).releaseNativePlay());
  await page.clock.runFor(1);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect.poll(async () => {
    await page.clock.runFor(1);
    return plays.filter(play => !play.end).length;
  }).toBe(2);
  expect(plays.filter(play => !play.end)[1].control).toBe("lock_screen");
});

test("Pause during a pending MediaSession resume retains the recording and its position", async ({ page }) => {
  await fixture(page);
  await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.currentTime = 40;
    probe.mediaActions.pause({ action: "pause" });
  });
  await expect(page.getByRole("button", { name: "Play", exact: true }).first()).toBeVisible();
  const retained = await page.evaluate(() => {
    const probe = window as ContinuationProbe, audio = probe.main, play = audio.play.bind(audio);
    // Pause cancels the pending intent without discarding retained media.
    audio.play = () => new Promise<void>(() => {});
    probe.mediaActions.play({ action: "play" });
    probe.mediaActions.pause({ action: "pause" });
    audio.play = play;
    return { src: probe.recordingSource(audio.src), position: audio.currentTime, paused: audio.paused };
  });
  expect(retained).toEqual({ src: expect.stringContaining("/segments/a/audio"), position: 40, paused: true });
  await page.evaluate(() => (window as ContinuationProbe).mediaActions.play({ action: "play" }));
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as ContinuationProbe).main.currentTime)).toBe(40);
});

test("a stalled preview cue is stopped and detached before device speech continues and Pause stops all output", async ({ page }) => {
  await page.addInitScript(() => {
    const probe = window as ContinuationProbe;
    probe.previewSpeech = []; probe.previewPaused = false;
    Object.defineProperty(window, "speechSynthesis", { value: {
      getVoices: () => [],
      speak: (utterance: SpeechSynthesisUtterance) => {
        probe.previewSpeech.push(utterance);
        queueMicrotask(() => utterance.onstart?.(new Event("start") as SpeechSynthesisEvent));
      },
      pause: () => { probe.previewPaused = true; }, resume: () => { probe.previewPaused = false; },
      cancel: () => { probe.previewPaused = true; }, get paused() { return probe.previewPaused; },
    } });
  });
  await fixture(page, { deviceSpeech: true });
  await page.evaluate(() => {
    const utterance = (window as ContinuationProbe).previewSpeech.at(-1)!;
    utterance.onend?.(new Event("end") as SpeechSynthesisEvent);
  });
  await expect.poll(() => page.evaluate(() => {
    const probe = window as ContinuationProbe;
    const audio = probe.stageAudio.find(audio => audio.src.startsWith("blob:") && !probe.recordingSources[audio.src] && !audio.paused);
    if (audio) probe.main = audio;
    return !!audio;
  })).toBe(true);
  const failedCue = await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.dispatchEvent(new Event("stalled"));
    return { paused: probe.main.paused, source: probe.main.getAttribute("src"), speech: probe.previewSpeech.length };
  });
  expect.soft(failedCue).toEqual({ paused: true, source: null, speech: 2 });
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page.evaluate(() => (window as ContinuationProbe).mediaActions.pause({ action: "pause" }));
  expect(await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    return { mediaPaused: probe.main.paused, speechPaused: probe.previewPaused };
  })).toEqual({ mediaPaused: true, speechPaused: true });
});

test("a confirmed cached successor admits its required script replacement only after playback starts", async ({ page }) => {
  const { state } = await fixture(page, { replacement: true }); await buffered(page);
  expect(state.prepares).toEqual([]);
  const admissions: { ahead: boolean; playing: boolean; active?: string }[] = [];
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", async route => {
    const body = route.request().postDataJSON();
    admissions.push({ ahead: body.ahead, active: body.selection.active_publication_id, playing: await page.evaluate(() => {
      const probe = window as ContinuationProbe;
      return probe.recordingSource(probe.main.src).includes("/segments/b/audio") && !probe.main.paused;
    }) });
    await route.fallback();
  });
  await observeSources(page);
  expect((await endNow(page)).src).toMatch(/^blob:/);
  const next = await endNow(page);
  expect(next.source).toContain("/segments/b/audio"); expect(next.paused).toBe(false);
  expect(next.handoff[0]).toMatch(/^src:/);
  await expect.poll(() => admissions.length).toBe(1);
  await expect.poll(() => state.completions.map(value => value.segment_id)).toEqual(["a"]);
  expect(admissions).toEqual([{ ahead: false, playing: true, active: state.completions[0].publication_id }]);
});

async function pausedReplacementBackoff(page: Page, pendingNativePlay = false) {
  const { state } = await fixture(page, { replacement: true }); await buffered(page);
  let attempts = 0, available = false;
  await page.route("**/v1/listeners/*/stations/ai-tech/prepare", route => {
    attempts++;
    return available ? route.fallback() : route.fulfill({ status: 503, json: { error: "draining", message: "Fixture service is restarting before admission." } });
  });
  if (pendingNativePlay) await page.evaluate(() => {
    const probe = window as ContinuationProbe, audio = probe.main, play = audio.play.bind(audio);
    audio.play = () => probe.recordingSource(audio.src).includes("/segments/b/audio") ? new Promise<void>(() => {}) : play();
    probe.releaseNativePlay = () => { audio.play = play; };
  });
  await observeSources(page); await endNow(page);
  const response = page.waitForResponse(value => value.url().endsWith("/prepare"));
  expect((await endNow(page)).source).toContain("/segments/b/audio");
  expect((await response).status()).toBe(503);
  await (await response).finished(); await page.clock.runFor(1);
  expect(attempts).toBe(1);
  expect(state.prepares).toEqual([]);
  await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.main.currentTime = 40;
    probe.mediaActions.pause({ action: "pause" });
  });
  expect(await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    return { source: probe.recordingSource(probe.main.src), position: probe.main.currentTime, paused: probe.main.paused };
  })).toEqual({ source: expect.stringContaining("/segments/b/audio"), position: 40, paused: true });
  return { state, attempts: () => attempts, recover: () => { available = true; } };
}

for (const resumeBeforeRetry of [true, false]) test(`replacement admission survives Pause during backoff with Play ${resumeBeforeRetry ? "before retry" : "after admission"}`, async ({ page }) => {
  const { state, attempts, recover } = await pausedReplacementBackoff(page);
  recover();
  if (resumeBeforeRetry) {
    await page.evaluate(() => (window as ContinuationProbe).mediaActions.play({ action: "play" }));
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => (window as ContinuationProbe).main.currentTime)).toBe(40);
  }
  await page.clock.fastForward(3000);
  await expect.poll(() => state.prepares).toEqual(["b"]);
  expect(attempts()).toBe(2);
  if (!resumeBeforeRetry) {
    // Completing admission belongs to this story and cannot resume its audio.
    expect(await page.evaluate(() => {
      const probe = window as ContinuationProbe;
      return { source: probe.recordingSource(probe.main.src), position: probe.main.currentTime, paused: probe.main.paused };
    })).toEqual({ source: expect.stringContaining("/segments/b/audio"), position: 40, paused: true });
    await page.evaluate(() => (window as ContinuationProbe).mediaActions.play({ action: "play" }));
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    expect(await page.evaluate(() => (window as ContinuationProbe).main.currentTime)).toBe(40);
  }
  await page.clock.fastForward(10_000);
  expect(attempts()).toBe(2);
  expect(state.prepares).toEqual(["b"]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

test("Pause during pending native successor startup preserves its recording and replacement admission", async ({ page }) => {
  const { state, attempts, recover } = await pausedReplacementBackoff(page, true);
  recover();
  await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    probe.releaseNativePlay();
    probe.mediaActions.play({ action: "play" });
  });
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as ContinuationProbe).main.currentTime)).toBe(40);
  await page.clock.fastForward(3000);
  await expect.poll(() => state.prepares).toEqual(["b"]);
  expect(attempts()).toBe(2);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
});

for (const action of ["stop", "nexttrack"] as const) test(`${action === "stop" ? "Stop" : "replacing the paused story"} cancels its pending replacement admission`, async ({ page }) => {
  const { state, attempts, recover } = await pausedReplacementBackoff(page);
  state.ids.push("c"); state.ready.add("c");
  await page.evaluate(action => (window as ContinuationProbe).mediaActions[action]({ action }), action);
  if (action === "nexttrack") {
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story C");
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  } else {
    expect(await page.evaluate(() => (window as ContinuationProbe).main.getAttribute("src"))).toBeNull();
  }
  recover();
  await page.clock.fastForward(10_000);
  expect(attempts()).toBe(1);
  expect(state.prepares).toEqual([]);
  expect(state.completions.map(value => value.segment_id)).toEqual(["a"]);
  expect(await page.evaluate(() => {
    const probe = window as ContinuationProbe;
    return { source: probe.recordingSource(probe.main.src), paused: probe.main.paused };
  })).toEqual({ source: action === "stop" ? "" : expect.stringContaining("/segments/c/audio"), paused: action === "stop" });
});

test("preparation depth zero still holds a cached successor without requesting production", async ({ page }) => {
  await page.addInitScript(() => {
    const fetch = window.fetch;
    window.fetch = (input, init) => {
      const path = new URL(input instanceof Request ? input.url : String(input), location.href).pathname;
      const response = fetch(input, init);
      if (!path.endsWith("/selection")) return response;
      return response.then(async result => {
        const value = await result.json();
        return new Response(JSON.stringify({ ...value, preparation_depth: 0 }), { status: result.status, headers: result.headers });
      });
    };
  });
  const { state } = await fixture(page); await buffered(page); await observeSources(page);
  const cue = await endNow(page);
  expect(cue.src).toMatch(/^blob:/);
  expect(cue.handoff[0]).toMatch(/^src:/);
  const next = await endNow(page);
  expect(next.source).toContain("/segments/b/audio");
  expect(next.paused).toBe(false);
  expect(next.handoff[0]).toMatch(/^src:/);
  expect(state.prepares).toEqual([]);
  expect(state.audioPrepares).toEqual([]);
});

test("MediaSession Play then Pause cancels initial station startup and a later Play can start it", async ({ page }) => {
  await fixture(page, { start: false });
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  // Bootstrap has finished. Only the explicit station-start story read waits.
  await page.route("**/v1/stories*", async route => { await gate; await route.fallback(); });
  try {
    const startup = await page.evaluate(() => {
      const probe = window as ContinuationProbe, fetch = window.fetch;
      let reads = 0;
      window.fetch = (input, init) => {
        const path = new URL(input instanceof Request ? input.url : String(input), location.href).pathname;
        if (path === "/v1/stories") reads++;
        return fetch(input, init);
      };
      probe.mediaActions.play({ action: "play" });
      // A second command before React commits joins the same station start.
      probe.mediaActions.play({ action: "play" });
      probe.mediaActions.pause({ action: "pause" });
      window.fetch = fetch;
      return { reads, playing: probe.stageAudio.some(audio => !audio.paused) };
    });
    expect(startup.reads).toBe(1);
    expect(startup.playing).toBe(false);
    release();
    await page.clock.runFor(20);
    await expect(page.getByRole("button", { name: "Cancel audio preparation", exact: true })).toHaveCount(0);
    await expect(page.locator(".player-stage")).toHaveAttribute("data-preparing", "false");
    await expect(page.getByRole("button", { name: /^(Play|Start listening)$/ }).first()).toBeEnabled();
    expect(await page.evaluate(() => (window as ContinuationProbe).stageAudio.some(audio => !audio.paused))).toBe(false);

    await page.evaluate(() => (window as ContinuationProbe).mediaActions.play({ action: "play" }));
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect.poll(() => page.evaluate(() => {
      const probe = window as ContinuationProbe;
      return probe.stageAudio.some(audio => probe.recordingSource(audio.src).includes("/segments/a/audio") && !audio.paused);
    })).toBe(true);
  } finally { release(); }
});
