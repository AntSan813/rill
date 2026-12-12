import { expect, test } from "@playwright/test";
import { captionWordAt, captionWords } from "../src/lib/caption-timing";

const span = { host_id: "mara", start: 0, end: 4 };
const map = { frame_ms: 500, levels: [80, 80, 0, 0, 80, 80, 80, 80], turns: [span] };

test("caption words advance during voiced frames in proportion to word length", () => {
  const words = captionWords("a bbb cc", span, map);
  expect(words.map(word => [word.start, word.end])).toEqual([[0, .5], [.5, 3], [3, 4]]);
  expect([0, .6, 3.1].map(seconds => captionWordAt(words, seconds))).toEqual([0, 1, 2]);
});

test("caption words hold through silence, including levels below the speech threshold", () => {
  const words = captionWords("aa bb cc", span, { ...map, levels: [80, 80, 0, 5, 80, 80, 80, 80] });
  expect([.99, 1, 1.5, 1.99, 2].map(seconds => captionWordAt(words, seconds))).toEqual([0, 0, 0, 0, 1]);
});

test("caption timing clips voiced frames to the turn and ends with it", () => {
  const partial = { ...span, start: .25, end: 3.75 };
  const words = captionWords("aaa bbb ccc", partial, map);
  expect(words[0].start).toBe(.25);
  expect(words[1].start).toBeCloseTo(2 + 1 / 12);
  expect(words.at(-1)!.end).toBe(3.75);
  expect(captionWordAt(words, 3.75)).toBe(2);
});

test("a silent measured turn never invents speech progress", () => {
  const words = captionWords("a bb ccc", span, { ...map, levels: Array(8).fill(0) });
  expect(captionWordAt(words, 3.99)).toBe(-1);
  expect(captionWordAt(words, 4)).toBe(2);
});

test("without a recording map, words estimate the elapsed share of the turn", () => {
  const words = captionWords("a bbb cc", span);
  expect(words[1].start).toBeCloseTo(4 / 6);
  expect(words[2].start).toBeCloseTo(16 / 6);
  expect(words.at(-1)!.end).toBe(4);
  expect(captionWords("   ", span)).toEqual([]);
});

test("real browser word boundaries override estimated progress and preserve text offsets", () => {
  const words = captionWords("  First,\n longer words.", span);
  expect(words.map(word => word.char)).toEqual([2, 10, 17]);
  expect(captionWordAt(words, 3.9, 2)).toBe(0);
  expect(captionWordAt(words, 0, 10)).toBe(1);
  expect(captionWordAt(words, 0, 17)).toBe(2);
});
