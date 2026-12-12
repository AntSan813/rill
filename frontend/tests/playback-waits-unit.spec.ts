import { expect, test } from "@playwright/test";
import { PlaybackWaitClock, ListeningWaitBuffer, maxListeningWaits, maxListeningWaitMS } from "../src/lib/playback-waits";
import type { EditorialObservation } from "../src/lib/editorial-observation";
import type { ListeningWait } from "../src/lib/listener-api";

const observation = (phase: string, segment = "first", extra: Partial<EditorialObservation> = {}): EditorialObservation => ({
  phase, audible: phase === "playing", transition: false, station: true,
  entry: { segment: { id: segment } } as EditorialObservation["entry"], ...extra,
});
const play = (at: number) => ({ kind: "play" as const, at });
const boundary = (at: number) => ({ kind: "boundary" as const, at });

test("wait clock retains the press before asynchronous station reads and ends at first story audio", () => {
  const clock = new PlaybackWaitClock();
  expect(clock.observe(observation("preparing", "", { entry: null }), 3000, play(1000))).toBeNull();
  expect(clock.observe(observation("preparing"), 5000)).toBeNull();
  expect(clock.observe(observation("playing"), 6000)).toEqual({ kind: "start", ms: 5000, segment_id: "first" });
  expect(clock.observe(observation("playing"), 7000)).toBeNull();
});

test("pause before first audio excludes paused time and resume does not replace the original wait", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("preparing"), 0, play(0));
  clock.observe(observation("paused"), 1000);
  clock.observe(observation("paused"), 9000);
  clock.observe(observation("paused"), 10000, play(10000));
  clock.observe(observation("paused"), 11000);
  expect(clock.observe(observation("playing"), 12000)).toEqual({ kind: "start", ms: 3000, segment_id: "first" });
});

test("between waits start at story end or skip and ignore repeated boundary polls", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("preparing"), 0, play(0));
  clock.observe(observation("playing"), 1000);
  clock.observe(observation("preparing"), 4000, boundary(4000));
  clock.observe(observation("waiting"), 6000);
  clock.observe(observation("preparing"), 7000, boundary(7000));
  expect(clock.observe(observation("playing", "second"), 9000)).toEqual({ kind: "between", ms: 5000, segment_id: "second" });
});

test("a skipped story that never became audible leaves the first-audio wait for its successor", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("preparing"), 0, play(0));
  clock.observe(observation("preparing"), 2000, boundary(2000));
  expect(clock.observe(observation("playing", "second"), 3000)).toEqual({ kind: "start", ms: 3000, segment_id: "second" });
});

test("a transition or ident resets the gap so it starts when the sound ends", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("playing"), 0);
  clock.observe(observation("preparing"), 1000, boundary(1000));
  clock.observe(observation("preparing", "second", { transition: true }), 3000);
  clock.observe(observation("playing", "second", { transition: true }), 5000);
  clock.observe(observation("preparing", "second"), 6000);
  expect(clock.observe(observation("playing", "second"), 6500)).toEqual({ kind: "between", ms: 500, segment_id: "second" });
});

test("between wait excludes pauses and house/network ads", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("playing"), 0);
  clock.observe(observation("preparing"), 1000, boundary(1000));
  clock.observe(observation("paused"), 2000);
  clock.observe(observation("paused"), 12000, play(12000));
  clock.observe(observation("preparing", "second", { adBreak: {} }), 13000);
  clock.observe(observation("preparing", "second"), 15000);
  expect(clock.observe(observation("playing", "second"), 16000)).toEqual({ kind: "between", ms: 1000, segment_id: "second" });
});

test("mid-story buffering, seeking and device speech turn gaps never create between waits", () => {
  const clock = new PlaybackWaitClock();
  clock.observe(observation("playing"), 0);
  clock.observe(observation("playing", "first", { audible: false }), 1000);
  expect(clock.observe(observation("playing"), 7000)).toBeNull();
  expect(clock.observe(observation("playing"), 8000)).toBeNull();
});

test("Stop, replacement and playback errors discard unfinished waits; resume starts a new session wait", () => {
  for (const phase of ["idle", "error"]) {
    const clock = new PlaybackWaitClock();
    clock.observe(observation("preparing"), 0, play(0));
    clock.observe(observation(phase), 1000);
    expect(clock.observe(observation("playing"), 2000)).toBeNull();
    clock.observe(observation("paused"), 3000);
    clock.observe(observation("paused"), 10000, play(10000));
    expect(clock.observe(observation("playing"), 10500)).toEqual({ kind: "start", ms: 500, segment_id: "first" });
  }
});

test("wait buffer retains exact first observations on failures, requires segment membership and omits receipts", () => {
  const waits = new ListeningWaitBuffer();
  const wait: ListeningWait = { kind: "between", ms: 2500, segment_id: "second" };
  waits.add(wait); waits.add({ ...wait, ms: 9000 });
  expect(waits.pending(["first"])).toEqual([]);
  const failed = waits.pending(["first", "second"]);
  expect(failed).toEqual([wait]);
  expect(waits.pending(["second"])).toEqual(failed);
  waits.acknowledge(failed);
  expect(waits.pending(["first", "second"])).toEqual([]);
});

test("wait buffer caps retained events at the heartbeat bound and keeps start/between identities separate", () => {
  const waits = new ListeningWaitBuffer();
  waits.add({ kind: "start", ms: 0, segment_id: "same" });
  waits.add({ kind: "between", ms: maxListeningWaitMS, segment_id: "same" });
  for (let i = 0; i < maxListeningWaits + 10; i++) waits.add({ kind: "between", ms: i, segment_id: `segment-${i}` });
  expect(waits.size).toBe(maxListeningWaits);
  expect(waits.pending(["same", ...Array.from({ length: maxListeningWaits + 10 }, (_, i) => `segment-${i}`)])).toHaveLength(maxListeningWaits);
});

test("invalid waits and invalid clocks are dropped without poisoning a heartbeat", () => {
  const waits = new ListeningWaitBuffer();
  for (const ms of [-1, .5, NaN, Infinity, maxListeningWaitMS + 1]) waits.add({ kind: "start", ms, segment_id: "first" });
  waits.add({ kind: "start", ms: 1, segment_id: "" });
  waits.add({ kind: "invalid", ms: 1, segment_id: "first" } as unknown as ListeningWait);
  expect(waits.pending(["first", ""])).toEqual([]);
  for (const now of [NaN, Infinity, maxListeningWaitMS + 1]) {
    const clock = new PlaybackWaitClock();
    clock.observe(observation("preparing"), 0, play(0));
    expect(clock.observe(observation("playing"), now)).toBeNull();
  }
});
