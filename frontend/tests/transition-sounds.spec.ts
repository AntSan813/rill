import { expect, test } from "@playwright/test";
import { TRANSITION_SOUND_IDS, type LocalTransitionSound } from "../src/lib/models";
import { storyTransitionDuration, storyTransitionWave } from "../src/lib/story-transition";
import { localTransitionSound, normalizeTransitionStyle, resolveTransitionSound, transitionSounds } from "../src/lib/transition-sounds";
import reference from "./fixtures/transition-waves.json" with { type: "json" };

const localSounds = TRANSITION_SOUND_IDS.filter((sound): sound is LocalTransitionSound => sound !== "host");
const durations = { chime: 1, ident: 1.1, classic: .46 };

for (const sound of localSounds) for (let rotation = 0; rotation < 6; rotation++) test(`${sound} rotation ${rotation} matches the audition synthesis, duration and audible level`, () => {
  const wave = storyTransitionWave(rotation, sound), view = new DataView(wave);
  expect(view.getUint32(24, true)).toBe(24000);
  expect(view.getUint16(22, true)).toBe(1);
  expect(view.getUint16(34, true)).toBe(16);
  expect(view.getUint32(40, true)).toBe(wave.byteLength - 44);
  const samples = Array.from({ length: (wave.byteLength - 44) / 2 }, (_, i) => view.getInt16(44 + i * 2, true) / 32768);
  expect(samples.length / 24000).toBe(durations[sound]);
  expect(storyTransitionDuration(sound)).toBe(durations[sound]);
  const windows: number[] = [];
  for (let i = 0; i < samples.length - 1200; i += 1200) {
    const rms = Math.sqrt(samples.slice(i, i + 1200).reduce((sum, value) => sum + value ** 2, 0) / 1200);
    if (rms > 10 ** (-50 / 20)) windows.push(rms);
  }
  const db = 20 * Math.log10(Math.sqrt(windows.reduce((sum, rms) => sum + rms ** 2, 0) / windows.length));
  expect(db).toBeCloseTo(-21.5, 1);
  expect(Math.max(...samples.map(Math.abs))).toBeLessThan(.98);
  // Independent PCM samples evaluated by the owner's Python synth/match.
  const expected = reference[sound][rotation];
  expected.indices.forEach((index, i) => expect(Math.abs(view.getInt16(44 + index * 2, true) - expected.pcm[i])).toBeLessThanOrEqual(1));
  expect(new Uint8Array(storyTransitionWave(rotation + 6, sound))).toEqual(new Uint8Array(wave));
  expect(new Uint8Array(storyTransitionWave(rotation + 1, sound))).not.toEqual(new Uint8Array(wave));
});

test("the shared transition catalog keeps the chosen names and Bright chime default", () => {
  expect(TRANSITION_SOUND_IDS).toEqual(["chime", "ident", "classic", "host"]);
  expect(TRANSITION_SOUND_IDS.map(id => transitionSounds[id].name)).toEqual(["Bright chime", "Station ident", "Classic chime", "Host segue"]);
  expect((storyTransitionWave(0).byteLength - 44) / (24000 * 2)).toBe(1);
  expect(new Uint8Array(storyTransitionWave(0))).toEqual(new Uint8Array(storyTransitionWave(0, "chime")));
});

for (const sound of TRANSITION_SOUND_IDS) {
  test(`${sound} listener choice overrides the station`, () => {
    expect(normalizeTransitionStyle(sound)).toBe(sound);
    expect(resolveTransitionSound(sound, "ident")).toBe(sound);
  });
  test(`${sound} station default applies to following and legacy listeners`, () => {
    for (const listener of ["station", "cue", null, undefined]) expect(resolveTransitionSound(listener, sound)).toBe(sound);
    expect(localTransitionSound(sound)).toBe(sound === "host" ? "chime" : sound);
  });
}

test("missing defaults resolve to Bright chime and legacy cue reads follow station", () => {
  expect(normalizeTransitionStyle("cue")).toBe("station");
  expect(normalizeTransitionStyle(undefined)).toBe("station");
  for (const station of [null, undefined, "unknown"]) {
    expect(resolveTransitionSound("station", station)).toBe("chime");
    expect(localTransitionSound(station)).toBe("chime");
  }
});

for (const sound of localSounds) test(`${sound} playback deadline covers the sound at normal cue speed`, async ({ page }) => {
  await page.route("**/transition-unit", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Transition unit fixture</title>" }));
  await page.goto("/transition-unit");
  const value = await page.evaluate(async sound => {
    const { playStoryTransition } = await import("/src/lib/story-transition.ts");
    let deadline = 0;
    const timeout = window.setTimeout;
    window.setTimeout = ((_callback: TimerHandler, milliseconds?: number) => { deadline = milliseconds || 0; return 1; }) as typeof window.setTimeout;
    const audio = { currentTime: 0, src: "", volume: 0, playbackRate: 1, onended: null, onerror: null, onstalled: null, pause() {}, load() {}, removeAttribute() {}, play() { return Promise.resolve(); } } as unknown as HTMLAudioElement;
    try {
      const pending = playStoryTransition(audio, 0, .35, sound);
      pending.setRate(2);
      const result = { deadline, rate: audio.playbackRate, volume: audio.volume, duration: pending.position().duration };
      pending.cancel();
      return result;
    } finally { window.setTimeout = timeout; }
  }, sound);
  expect(value).toEqual({ deadline: durations[sound] * 1000 + 740, rate: 1, volume: .35, duration: durations[sound] });
});
