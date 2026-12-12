import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { maxWorkflowGenerations, workflowRejected, workflowRetryable, workflowStatusClosed, workflowStatuses, workflowWaiting } from "../src/lib/workflows";
import { coverPalettes, coverSeed, storyCover } from "../src/lib/story-cover";
import { olderStoryLabel, preparationSteps, upNextLabel, upNextState, waitingStory } from "../src/lib/up-next";

test("Up next states use readiness and safe saved preparation facts", () => {
  const states = [[false, false], [true, false], [true, true]].map(([script_ready, audio_ready]) => upNextLabel[upNextState({ script_ready, audio_ready }, true)]);
  expect(states).toEqual(["Being written", "Being recorded", "Ready"]);
  // With device voices a saved script can already play; an unwritten story still cannot.
  expect(upNextState({ script_ready: true, audio_ready: false }, false)).toBe("ready");
  expect(upNextState({ script_ready: false, audio_ready: false }, false)).toBe("writing");
  const preparation = { id: "saved-preparation", state: "rejected", stage: "review_revision", message: "The saved script did not pass review." };
  expect(upNextState({ script_ready: false, audio_ready: false, preparation }, true)).toBe("unavailable");
  expect(upNextState({ script_ready: true, audio_ready: true, preparation }, true)).toBe("ready");
  expect(upNextState({ script_ready: false, audio_ready: false, preparation: { ...preparation, state: "running", stage: "review" } }, true)).toBe("reviewing");
  expect(upNextLabel.reviewing).toBe("Checking facts");
  expect(preparationSteps({ script_ready: false, audio_ready: false, preparation }, true)).toEqual([]);
});

test("only editorial rejection makes an unready story unavailable", () => {
  const story = { script_ready: true, audio_ready: false };
  const preparation = { id: "saved-preparation", state: "waiting", stage: "recording", code: "provider_busy", message: "Waiting for the recording provider." };
  expect(upNextState({ ...story, preparation }, true)).toBe("waiting");
  expect(upNextState({ ...story, preparation: { ...preparation, state: "failed" } }, true)).toBe("recording");
  expect(upNextState({ ...story, preparation: { ...preparation, state: "expired" } }, true)).toBe("recording");
  expect(upNextState({ ...story, preparation: { ...preparation, state: "failed", code: "editorial_review_rejected" } }, true)).toBe("unavailable");
  expect(preparationSteps({ ...story, preparation }, true)).toEqual([{ label: "Writing", state: "done" }, { label: "Checking facts", state: "done" }, { label: "Recording", state: "now" }]);
});

test("workflow outcomes preserve the shared server contract and retained failures", () => {
  const domain = readFileSync(new URL("../../internal/domain/workflows.go", import.meta.url), "utf8");
  expect([...domain.matchAll(/WorkflowStatus\w+\s+= "(\w+)"/g)].map(match => match[1])).toEqual([...workflowStatuses]);
  expect(domain).toContain(`const MaxWorkflowGenerations = ${maxWorkflowGenerations}`);
  for (const code of ["provider_busy", "station_budget_exhausted", "selection_changed", "workflow_interrupted", "preparation_interrupted", "workflow_deadline_exceeded", "configuration_changed"]) {
    expect(workflowRejected("failed", code), code).toBe(false);
    expect(workflowRetryable("failed", code), code).toBe(true);
  }
  for (const code of ["editorial_review_rejected", "review_rejected", "dialogue_invalid"]) {
    expect(workflowRejected("failed", code), code).toBe(true);
    expect(workflowRetryable("failed", code), code).toBe(false);
  }
  expect(workflowRejected("rejected")).toBe(true);
  expect(workflowRetryable("rejected")).toBe(false);
  expect(workflowRetryable("expired")).toBe(true);
  expect(workflowStatusClosed("expired")).toBe(true);
  expect(workflowWaiting("waiting")).toBe(true);
  expect(workflowStatusClosed("waiting")).toBe(false);
  expect(workflowRetryable("ready")).toBe(false);
  expect(workflowRetryable("done")).toBe(false);
});

test("unknown or missing stages fall back to script/audio readiness and ready means all steps are done", () => {
  const steps = (script_ready: boolean, audio_ready: boolean, recordings = true) => preparationSteps({ script_ready, audio_ready }, recordings).map(step => `${step.label}:${step.state}`);
  expect(steps(false, false)).toEqual(["Writing:now", "Checking facts:later", "Recording:later"]);
  expect(steps(true, false)).toEqual(["Writing:done", "Checking facts:done", "Recording:now"]);
  expect(steps(true, true)).toEqual(["Writing:done", "Checking facts:done", "Recording:done"]);
  expect(steps(false, false, false)).toEqual(["Writing:now", "Checking facts:later"]);
  expect(steps(true, false, false)).toEqual(["Writing:done", "Checking facts:done"]);
  for (const script_ready of [false, true]) {
    const preparation = { id: "unknown-stage", state: "running", stage: "future_stage", message: "Preparing." };
    expect(preparationSteps({ script_ready, audio_ready: false, preparation }, true).map(step => `${step.label}:${step.state}`)).toEqual(steps(script_ready, false));
  }
});

for (const [stage, current] of [["draft", "Writing"], ["cut", "Writing"], ["review", "Checking facts"], ["revision", "Checking facts"], ["review_revision", "Checking facts"], ["recording", "Recording"]] as const) {
  for (const recordingsRequired of [true, false]) test(`preparation stage ${stage} marks real progress with ${recordingsRequired ? "recorded" : "device"} speech`, () => {
    const preparation = { id: "saved-stage", state: "running", stage, message: "Preparing." };
    // Stage facts win even before a publishable script is available.
    const steps = preparationSteps({ script_ready: false, audio_ready: false, preparation }, recordingsRequired);
    const labels = recordingsRequired ? ["Writing", "Checking facts", "Recording"] : ["Writing", "Checking facts"];
    const active = current === "Recording" && !recordingsRequired ? "Checking facts" : current;
    expect(steps.map(step => step.label)).toEqual(labels);
    expect(steps.filter(step => step.state === "now").map(step => step.label)).toEqual([active]);
    expect(steps.filter(step => step.state === "done").map(step => step.label)).toEqual(labels.slice(0, labels.indexOf(active)));
    expect(steps.filter(step => step.state === "later").map(step => step.label)).toEqual(labels.slice(labels.indexOf(active) + 1));
    if (recordingsRequired) expect(preparationSteps({ script_ready: true, audio_ready: false, preparation }, true)).toEqual(steps);
    expect(preparationSteps({ script_ready: true, audio_ready: true, preparation }, recordingsRequired).every(step => step.state === "done")).toBe(true);
  });
}

test("older labels use the exact eligibility clock, the 48-hour boundary and the listener's weekday locale", () => {
  const now = Date.parse("2026-10-25T12:00:00Z");
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-24T06:00:00Z" }, now, "en-US")).toBe("From earlier");
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-23T12:00:01Z" }, now, "en-US")).toBe("From earlier");
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-23T12:00:00Z" }, now, "en-US")).toBe("From Friday");
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-22T12:00:00Z" }, now, "en-US")).toBe("From Thursday");
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-22T12:00:00Z" }, now, "de-DE")).toBe("From Donnerstag");
  expect(olderStoryLabel({ first_eligible_at: "2026-10-22T12:00:00Z" }, now)).toBeNull();
  expect(olderStoryLabel({ older: false, first_eligible_at: "2026-10-22T12:00:00Z" }, now)).toBeNull();
  expect(olderStoryLabel({ older: true, first_eligible_at: "invalid" }, now)).toBeNull();
  expect(olderStoryLabel({ older: true }, now)).toBeNull();
});

test("a prepared next story counts as recorded only with a recording and no preparation error", () => {
  const segment = { title: "Fictional next story", story_id: "story-next" };
  expect(waitingStory({ segment, audioReady: true }).readiness).toEqual({ script_ready: true, audio_ready: true });
  expect(waitingStory({ segment, audioReady: true, preparationError: { code: "recording_delayed" } }).readiness.audio_ready).toBe(false);
  const first_eligible_at = "2026-10-24T06:00:00Z";
  expect(waitingStory({ segment, older: true, coverage: { first_eligible_at } })).toMatchObject({ older: true, first_eligible_at });
  expect(waitingStory({ segment, older: true, item: { coverage: { first_eligible_at } } })).toMatchObject({ older: true, first_eligible_at });
  expect(waitingStory({ title: "Fictional candidate", story_id: "story-c", script_ready: false, audio_ready: false })).toEqual({ title: "Fictional candidate", storyID: "story-c", readiness: { script_ready: false, audio_ready: false } });
});

test("a cover is a pure function of the story's identity", () => {
  expect(storyCover("story-a")).toEqual(storyCover("story-a"));
  expect(coverSeed("story-a")).toBe(coverSeed("story-a"));
  // Pinned (FNV-1a, checked independently) so a refactor cannot silently give every story a new cover.
  expect(coverSeed("story-a")).toBe(3705720644);
  expect(storyCover("story-a").mid).toBe("#B07A1E");
  const covers = Array.from({ length: 40 }, (_, index) => storyCover(`story-${index}`));
  expect(new Set(covers.map(cover => cover.lines.join())).size).toBe(40);
  expect(new Set(covers.map(cover => cover.mid))).toEqual(new Set(coverPalettes.map(palette => palette[1])));
  for (const cover of covers) {
    expect(cover.lines).toHaveLength(7);
    expect(cover.glow.x).toBeGreaterThanOrEqual(30); expect(cover.glow.x).toBeLessThanOrEqual(70);
    for (const line of cover.lines) for (const value of line.match(/-?[\d.]+/g)!.map(Number)) { expect(value).toBeGreaterThanOrEqual(0); expect(value).toBeLessThanOrEqual(100); }
  }
});

const parse = (value: string) => {
  const numbers = value.match(/[\d.]+/g)!.map(Number);
  return value.startsWith("color(") ? numbers.slice(0, 3).map(channel => channel * 255) : numbers.slice(0, 3);
};
const luminance = (rgb: number[]) => {
  const [r, g, b] = rgb.map(channel => { const value = channel / 255; return value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4; });
  return .2126 * r + .7152 * g + .0722 * b;
};
const contrast = (a: number[], b: number[]) => { const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x); return (high + .05) / (low + .05); };

for (const theme of ["dark", "light"] as const) test(`the cover tint keeps every Listen text role at AA in ${theme}`, async ({ page }) => {
  await page.route("**/__listen_tint__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html class="${theme}"><body><div class="listening-layout"><div class="listening-wash" id="layout" style="outline-color: var(--artwork-wash)"></div>${["foreground", "muted-foreground", "primary", "host-first", "host-second", "destructive", "healthy"].map(role => `<i data-role="${role}" style="color: var(--${role})"></i>`).join("")}</div><script type="module">import "/src/index.css"; import "/src/studio.css"; window.tintReady = true;</script></body></html>` }));
  await page.goto("/__listen_tint__");
  await expect.poll(() => page.evaluate(() => getComputedStyle(document.getElementById("layout")!).getPropertyValue("--artwork-tint-strength").trim())).not.toBe("");
  const results = await page.evaluate(tints => tints.map(tint => {
    const layout = document.getElementById("layout")!;
    layout.style.setProperty("--artwork-tint", tint);
    // The registered property eases between tints; read the settled value.
    layout.style.transition = "none";
    const wash = getComputedStyle(layout).outlineColor;
    const roles = [...document.querySelectorAll<HTMLElement>("[data-role]")].map(element => ({ role: element.dataset.role!, color: getComputedStyle(element).color }));
    return { tint, wash, roles };
  }), coverPalettes.map(palette => palette[1]));
  for (const { tint, wash, roles } of results) for (const { role, color } of roles) {
    expect(contrast(parse(color), parse(wash)), `${role} over the ${tint} wash in ${theme}`).toBeGreaterThanOrEqual(4.5);
  }
});

test("the cover tint eases between stories only when motion is allowed", async ({ page }) => {
  await page.route("**/__listen_tint__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html class="dark"><body><div class="listening-layout"><div class="listening-wash" id="layout"></div></div><script type="module">import "/src/index.css"; import "/src/studio.css";</script></body></html>` }));
  const transition = () => page.evaluate(() => { const style = getComputedStyle(document.getElementById("layout")!); return { property: style.transitionProperty, duration: style.transitionDuration }; });
  await page.goto("/__listen_tint__");
  await expect.poll(async () => (await transition()).property).toContain("--artwork-tint");
  expect((await transition()).duration).not.toBe("0s");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await expect.poll(async () => (await transition()).duration).toBe("0s");
});
