import { expect, test, type Page } from "@playwright/test";

type PlaybackProbe = Window & {
  playback: { play: () => Promise<void>; pause: () => void; seek: (seconds: number) => void; cancel: () => void };
  media: EventTarget & { src: string; currentTime: number; duration: number; playbackRate: number; defaultPlaybackRate: number; error: { code: number } | null; loads: number; plays: number; pauses: number };
  buffering: number;
  failures: string[];
  blocked: number;
  currentPlayback: boolean;
  reports: { kind: string; code?: string }[];
};

async function setup(page: Page, source = "https://radio.test/v1/segments/exact/audio?key=pinned") {
  const time = new Date("2026-10-19T12:00:00Z");
  await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await page.route("**/recording-contract", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Recording recovery fixture</title>" }));
  await page.goto("/recording-contract");
  await page.evaluate(async source => {
    const { recordingPlayback } = await import("/src/lib/recording-playback.ts");
    const probe = window as PlaybackProbe;
    class Media extends EventTarget {
      src = source; currentTime = 17.25; duration = 60; playbackRate = 1; defaultPlaybackRate = 1; error: { code: number } | null = null;
      loads = 0; plays = 0; pauses = 0;
      load() { this.loads++; this.error = null; this.currentTime = 0; this.playbackRate = this.defaultPlaybackRate; this.dispatchEvent(new Event("loadedmetadata")); }
      play() { this.plays++; this.dispatchEvent(new Event("playing")); return Promise.resolve(); }
      pause() { this.pauses++; }
    }
    probe.media = new Media(); probe.buffering = 0; probe.failures = []; probe.blocked = 0; probe.currentPlayback = true; probe.reports = [];
    probe.playback = recordingPlayback(probe.media as unknown as HTMLAudioElement, {
      current: () => probe.currentPlayback,
      buffering: () => { probe.buffering++; },
      blocked: () => { probe.blocked++; },
      failed: error => { probe.failures.push((error as Error).message); },
      report: (kind, _error, code) => probe.reports.push({ kind, code }),
    });
    await probe.playback.play();
  }, source);
}

async function error(page: Page, code = 2) {
  await page.evaluate(code => {
    const probe = window as PlaybackProbe;
    probe.media.error = { code }; probe.media.dispatchEvent(new Event("error"));
  }, code);
}

async function state(page: Page) {
  return page.evaluate(() => {
    const probe = window as PlaybackProbe;
    return { source: probe.media.src, position: probe.media.currentTime, loads: probe.media.loads, plays: probe.media.plays, buffering: probe.buffering, failures: probe.failures };
  });
}

test("server recording network recovery reloads the same identity and restores the listening position", async ({ page }) => {
  await setup(page);
  await error(page); await error(page); // Duplicate media errors share one retry.
  await page.evaluate(() => (window as PlaybackProbe).media.dispatchEvent(new Event("loadedmetadata"))); // A queued event from the interrupted load cannot consume the saved position.
  await page.clock.runFor(2999);
  expect(await state(page)).toMatchObject({ loads: 0, buffering: 1, failures: [] });
  await page.clock.runFor(2);
  expect(await state(page)).toEqual({ source: "https://radio.test/v1/segments/exact/audio?key=pinned", position: 17.25, loads: 1, plays: 2, buffering: 1, failures: [] });
});

test("server recording recovery stops after three retries", async ({ page }) => {
  await setup(page);
  for (const delay of [3000, 6000, 12000]) { await error(page); await page.clock.runFor(delay + 1); }
  await error(page); await page.clock.runFor(60_000);
  expect(await state(page)).toMatchObject({ position: 17.25, loads: 3, plays: 4, buffering: 3, failures: ["This recording could not be played. Please try again."] });
  expect(await page.evaluate(() => (window as PlaybackProbe).reports)).toEqual([
    ...Array.from({ length: 4 }, () => ({ kind: "media_error", code: "2" })),
    { kind: "recording_retry_exhausted", code: "network" },
  ]);
});

test("recording retries preserve the latest speed chosen during backoff on every reload", async ({ page }) => {
  await setup(page);
  await page.evaluate(() => { (window as PlaybackProbe).media.playbackRate = 1.5; });
  await error(page);
  await page.evaluate(() => { (window as PlaybackProbe).media.playbackRate = .75; });
  for (const delay of [3000, 6000, 12000]) {
    await page.clock.runFor(delay + 1);
    expect(await page.evaluate(() => (window as PlaybackProbe).media.playbackRate)).toBe(.75);
    expect(await state(page)).toMatchObject({ position: 17.25, failures: [] });
    if (delay < 12000) await error(page);
  }
  expect(await state(page)).toMatchObject({ loads: 3, plays: 4 });
});

for (const position of [4, 30]) {
  test(`a seek to ${position} seconds during backoff survives a retry that fails before metadata`, async ({ page }) => {
    await setup(page); await error(page);
    await page.evaluate(position => {
      const probe = window as PlaybackProbe;
      probe.media.currentTime = position; probe.playback.seek(position);
      const media = probe.media as PlaybackProbe["media"] & { load: () => void };
      media.load = () => {
        media.loads++; media.currentTime = 0;
        if (media.loads === 1) { media.error = { code: 2 }; media.dispatchEvent(new Event("error")); }
        else { media.error = null; media.dispatchEvent(new Event("loadedmetadata")); }
      };
    }, position);
    await page.clock.runFor(3001); await page.clock.runFor(6001);
    expect(await state(page)).toMatchObject({ position, loads: 2, plays: 3, failures: [] });
  });
}

for (const action of ["pause", "cancel", "replace"] as const) {
  test(`${action} fences pending recording recovery`, async ({ page }) => {
    await setup(page); await error(page);
    await page.evaluate(action => {
      const probe = window as PlaybackProbe;
      if (action === "replace") probe.currentPlayback = false;
      else probe.playback[action]();
    }, action);
    await page.clock.runFor(60_000);
    expect(await state(page)).toMatchObject({ loads: 0, plays: 1, failures: [] });
  });
}

test("a rejected native play promise joins its media-network retry instead of failing playback", async ({ page }) => {
  await setup(page);
  await page.evaluate(async () => {
    const probe = window as PlaybackProbe;
    const media = probe.media as PlaybackProbe["media"] & { play: () => Promise<void> };
    const play = media.play.bind(media);
    let rejected = false;
    media.play = () => {
      if (rejected) return play();
      rejected = true; media.error = { code: 2 }; media.dispatchEvent(new Event("error"));
      return Promise.reject(new DOMException("The request was interrupted", "NotSupportedError"));
    };
    await probe.playback.play();
  });
  expect(await state(page)).toMatchObject({ loads: 0, buffering: 1, failures: [] });
  await page.clock.runFor(3001);
  expect(await state(page)).toMatchObject({ loads: 1, plays: 2, position: 17.25, failures: [] });
});

for (const [source, code] of [["blob:http://radio.test/exact-bytes", 2], ["https://radio.test/missing", 4], ["https://radio.test/undecodable", 3]] as const) {
  test(`recording source ${source} with media error ${code} preserves the existing error behavior`, async ({ page }) => {
    await setup(page, source); await error(page, code); await page.clock.runFor(60_000);
    expect(await state(page)).toMatchObject({ loads: 0, plays: 1, buffering: 0, failures: ["This recording could not be played. Please try again."] });
  });
}
