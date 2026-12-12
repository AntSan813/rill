import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { PLAYER_STYLE_IDS, type Segment } from "../src/lib/models";
import { sampleStory } from "../src/lib/player-style-sample";
import { resolvePlayerStyle } from "../src/lib/player-styles";
import { linesRenderer } from "../src/lib/renderers/lines";
import { scriptTrack } from "../src/lib/script-track";
import { stageSpeakerAt, stageStory, traceBinCount, traceBins, voiceAt } from "../src/lib/stage-story";
import { listeningStatus } from "../src/lib/listen-stage";
import type { Player } from "../src/hooks/use-player";
import { STORY_HUES, storyHue, storyHueStyle } from "../src/lib/story-hues";
import { coverPalettes } from "../src/lib/story-cover";
import { enablePlayerStyles } from "./fixtures/player-styles";

test("every saved, missing and unknown player style resolves to Disc ring", () => {
  for (const listener of ["station", ...PLAYER_STYLE_IDS, null, undefined, "hologram", "track", "scope", "wire", "atlas"]) {
    for (const station of [...PLAYER_STYLE_IDS, null, undefined, "hologram"]) {
      expect(resolvePlayerStyle(listener as never, station as never)).toBe("disc");
    }
  }
});

test("retained player styles resolve listener overrides and station defaults when enabled in a fixture", async ({ page }) => {
  await enablePlayerStyles(page);
  await page.route("**/player-style-fixture", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Retained player styles fixture</title>" }));
  await page.goto("/player-style-fixture");
  const result = await page.evaluate(async () => {
    const { PLAYER_STYLES_ENABLED, resolvePlayerStyle } = await import("/src/lib/player-styles.ts");
    return {
      enabled: PLAYER_STYLES_ENABLED,
      overrides: ["cover", "neon", "disc", "lines"].map(style => resolvePlayerStyle(style, "neon")),
      followed: resolvePlayerStyle("station", "lines"),
      unknownListener: resolvePlayerStyle("hologram", "cover"),
      unknownStation: resolvePlayerStyle("station", "hologram"),
      missing: resolvePlayerStyle(null, null),
    };
  });
  expect(result).toEqual({ enabled: true, overrides: PLAYER_STYLE_IDS, followed: "lines", unknownListener: "cover", unknownStation: "disc", missing: "disc" });
});

test("the idle listen stage has no status copy; active and paused states keep their status", () => {
  const status = (phase: string, extra = {}) => listeningStatus({ phase, ...extra } as Player);
  expect(status("idle")).toBe("");
  expect(status("playing", { audible: true })).toBe("Now playing");
  expect(status("playing", { audible: false })).toBe("Loading audio");
  expect(status("paused")).toBe("Paused");
  expect(status("waiting", { waitState: "caught_up" })).toBe("Caught up");
});

test("story hues are stable across sessions and cover all eight hues in a sample of story ids", () => {
  expect(storyHue("story-a")).toBe("teal");
  expect(storyHue("story-a")).toBe(storyHue("story-a"));
  expect(storyHueStyle("story-a")).toEqual(storyHueStyle("story-a"));
  expect(storyHueStyle(null)).toBeUndefined();
  const hues = Array.from({ length: 8 }, (_, index) => storyHue(`story-${index}`));
  expect(new Set(hues)).toEqual(new Set(STORY_HUES));
  expect(storyHue("story-9")).toBe("teal");
  expect(storyHue("story-10")).toBe("teal");
});

const channels = (hex: string) => [1, 3, 5].map(index => parseInt(hex.slice(index, index + 2), 16) / 255);
const mix = (a: number[], b: number[], amount: number) => a.map((value, index) => value * amount + b[index] * (1 - amount));
const luminance = (rgb: number[]) => rgb.map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4).reduce((sum, value, index) => sum + value * [.2126, .7152, .0722][index], 0);
const contrast = (a: number[], b: number[]) => { const [lo, hi] = [luminance(a), luminance(b)].sort((x, y) => x - y); return (hi + .05) / (lo + .05); };

for (const theme of ["dark", "light"] as const) test(`all story contrast tokens exist in ${theme} and both speaker shades meet AA`, async () => {
  const css = readFileSync(new URL("../src/index.css", import.meta.url), "utf8");
  const block = css.match(theme === "dark" ? /:root, \.dark \{([\s\S]*?)\n\}/ : /\.light \{([\s\S]*?)\n\}/)![1];
  const token = (name: string) => {
    const value = block.match(new RegExp(`--${name}:\\s*(#[0-9a-f]{6})`, "i"))?.[1];
    expect(value, `${theme} defines --${name}`).toBeTruthy();
    return channels(value!);
  };
  const backgrounds = ["background", "card", "surface-raised"].map(token);
  const washes = coverPalettes.map(palette => mix(channels(palette[1]), token("background"), theme === "dark" ? .4 : .14));
  const results = STORY_HUES.map(hue => ({ hue, shades: ["first", "second"].map(slot => {
    const color = token(`story-${hue}-${slot}`);
    const speakerSurface = mix(color, token("card"), .16);
    const minimum = Math.min(...[...backgrounds, ...washes, speakerSurface].map(background => contrast(color, background)));
    expect(minimum, `${hue} ${slot} in ${theme}`).toBeGreaterThanOrEqual(4.5);
    return { slot, minimum };
  }) }));
  await test.info().attach(`${theme}-story-contrast`, { body: JSON.stringify(results, null, 2), contentType: "application/json" });
});

test("Lines draws at every stage width, including one with no room between its labels and edge", () => {
  // A 78-pixel stage leaves no span for the line; drawing must still finish.
  const globals = globalThis as { window?: unknown; Path2D?: unknown };
  globals.window ??= { devicePixelRatio: 1 };
  globals.Path2D ??= class { moveTo() {} lineTo() {} };
  const context = new Proxy({}, { get: (target: Record<string, unknown>, name: string) => name in target ? target[name] : () => {} });
  const color = [200, 100, 150] as const;
  const palette = { first: color, second: color, text: color, muted: color, line: color, alert: color, light: false, font: "sans-serif" };
  for (const width of [40, 77, 78, 79, 300]) {
    const canvas = { clientWidth: width, clientHeight: 120, width: 0, height: 0, getContext: () => context } as unknown as HTMLCanvasElement;
    const scene = { phase: "playing", levels: [.6, 0], speaking: 0, story: sampleStory, position: 60, time: 3, dt: 1 / 30, still: false, lite: false, palette, hosts: ["", ""] } as const;
    expect(linesRenderer(canvas)!.render(scene as never)).toBe(true);
  }
});

const segment = { id: "stage-story", estimated_seconds: 30, turns: [
  { host_id: "mara", text: "One. Two words here.", kind: "fact", source_ids: ["source-0", "source-1", "missing"] },
  { host_id: "jules", text: "A question?", kind: "question", source_ids: ["source-2"] },
] } as unknown as Segment;

test("a measured story carries its turns and loudness", () => {
  const story = stageStory(segment, ["mara", "jules"], { frame_ms: 500, levels: [0, 50, 100, 100, 40, 80], turns: [{ host_id: "mara", start: 0, end: 1.5 }, { host_id: "jules", start: 1.5, end: 3 }] }, 99);
  expect(story.duration).toBe(3);
  expect(stageSpeakerAt(story, 1)).toBe(0);
  expect(stageSpeakerAt(story, 2)).toBe(1);
  expect(voiceAt(story, 0, .75)).toBeCloseTo(.75);
  expect(voiceAt(story, 1, .75)).toBe(0);
  expect(voiceAt(story, 1, 2)).toBeCloseTo(.4);
  const bins = traceBins(story, 6);
  expect(bins.map(bin => bin.slot)).toEqual([0, 0, 0, 1, 1, 1]);
  expect(traceBins(story, 6)).toBe(bins);
});

test("an unmeasured story estimates its turns and still gives the speaker a voice", () => {
  const story = stageStory(segment, ["mara", "jules"], null, 0);
  expect(story.levels).toBeNull();
  expect(story.duration).toBe(30);
  expect(story.turns[0].start).toBe(0);
  expect(story.turns.at(-1)!.end).toBe(30);
  const speaking = Array.from({ length: 20 }, (_, index) => voiceAt(story, 0, index / 10));
  expect(Math.max(...speaking)).toBeGreaterThan(.2);
  expect(voiceAt(story, 1, 1)).toBe(0);
  // One bar per half second, with a ceiling for long stories.
  expect(traceBinCount(story)).toBe(60);
  expect(traceBinCount({ ...story, duration: 600 })).toBe(360);
});

test("a script track marks edits and host changes against the published turns", () => {
  const published = segment.turns;
  const draft = [{ ...published[0] }, { ...published[1], host_id: "mara" }, { host_id: "jules", text: "An added turn with five words.", kind: "commentary" as const, source_ids: [] }];
  const track = scriptTrack(draft, ["mara", "jules"], { published, current: 1 });
  expect(track.turns.map(turn => [turn.number, turn.slot, turn.edited, turn.moved, turn.current])).toEqual([[1, 0, false, false, false], [2, 0, true, true, true], [3, 1, true, false, false]]);
  expect(track.changed).toBe(2);
  // Durations are estimates at 150 words a minute, at least a second per turn.
  expect(track.seconds).toBeCloseTo(4 / 2.5 + 1 + 6 / 2.5);
  expect(track.shares).toEqual([50, 50]);
  const shortened = scriptTrack([published[0]], ["mara", "jules"], { published });
  expect(shortened.changed).toBe(1);
});
