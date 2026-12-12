import { expectErrorMessage } from "./helpers/error-message";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { fixture, clone, stamp, storySeed, noProduction } from "./fixtures/creator";
import { FiniteFixture } from "./fixtures/finite-listening";
import { OnboardingFixture } from "./fixtures/onboarding";
import { openSection } from "./fixtures/navigation";
import type { QueueFixture, QueueWindow } from "./fixtures/arrival-queue-app";
import type { Entry } from "../src/lib/api";

test.setTimeout(60_000);

const layouts = [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
];
type Move = { row: string; target: string; animation: Animation; frames: Keyframe[]; duration: number; easing: string };
type MotionWindow = Window & { feedbackMoves: Move[] };

async function probe(page: Page) {
  const time = new Date();
  await page.clock.install({ time });
  await page.addInitScript(() => {
    const target = window as MotionWindow;
    target.feedbackMoves = [];
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) {
      const animation = animate.call(this, frames, options);
      animation.pause(); animation.currentTime = 0;
      target.feedbackMoves.push({ row: this.closest<HTMLElement>("[data-arrival-id]")?.dataset.arrivalId || "", target: this.tagName, animation, frames: frames as Keyframe[], duration: typeof options === "object" ? Number(options.duration) : Number(options), easing: typeof options === "object" ? options.easing || "" : "" });
      return animation;
    };
    const play = Animation.prototype.play;
    Animation.prototype.play = function () { play.call(this); this.pause(); };
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async () => {} } });
  });
}
async function holdClock(page: Page) {
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000));
}
async function moves(page: Page, id: string) {
  return page.evaluate(id => (window as MotionWindow).feedbackMoves.filter(move => move.animation.id === id).map(({ row, target, frames, duration, easing, animation }) => ({ row, target, frames, duration, easing, state: animation.playState })), id);
}
async function finish(page: Page, id: string) {
  await page.evaluate(id => (window as MotionWindow).feedbackMoves.filter(move => move.animation.id === id && move.animation.playState !== "idle").forEach(move => move.animation.finish()), id);
}
async function fixedDocument(page: Page) {
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
}
async function seek(page: Page, id: string, time: number) {
  await page.evaluate(({ id, time }) => (window as MotionWindow).feedbackMoves.filter(move => move.animation.id === id && move.animation.playState !== "idle").forEach(move => { move.animation.currentTime = time; }), { id, time });
}
async function capture(page: Page, name: string) {
  await fixedDocument(page);
  if (!process.env.RILL_M7A_CAPTURE_DIR) return;
  await mkdir(process.env.RILL_M7A_CAPTURE_DIR, { recursive: true });
  await page.screenshot({ path: join(process.env.RILL_M7A_CAPTURE_DIR, `${name}.png`) });
}
async function frames(page: Page, id: string, name: string) {
  if (!process.env.RILL_M7A_CAPTURE_DIR) return;
  const directory = join(process.env.RILL_M7A_CAPTURE_DIR, name);
  await mkdir(directory, { recursive: true });
  for (let step = 0; step <= 12; step++) {
    if (step) await page.clock.runFor(60);
    await page.evaluate(({ id, time }) => {
      (window as MotionWindow).feedbackMoves.filter(move => move.animation.id === id).forEach(move => { move.animation.currentTime = Math.min(time, move.duration); });
    }, { id, time: step * 60 });
    await capture(page, `${name}/frame-${String(step).padStart(2, "0")}`);
  }
}

async function arrivals(page: Page, theme: "dark" | "light" = "light") {
  const state = await fixture(page, { theme });
  const segments = ["a", "b", "c", "d"].map(id => ({ ...clone(state.oldSegment), id: `motion-${id}`, story_id: `motion-story-${id}`, title: `Fictional story ${id.toUpperCase()}` }));
  const pool = { segments: segments.slice(0, 2) };
  const finite = new FiniteFixture(stamp);
  await page.route("**/v1/listeners/*/stations/*/selection", route => {
    const station = new URL(route.request().url()).pathname.split("/")[5];
    return route.fulfill({ json: finite.selection("listener-a", station, pool.segments.map(value => finite.candidate(station, value)), route.request().postDataJSON()) });
  });
  await page.route("**/v1/segments/motion-*", route => route.fulfill({ json: segments.find(value => new URL(route.request().url()).pathname.endsWith(value.id)) }));
  await page.route("**/v1/stories?*", route => route.fulfill({ json: pool.segments.map(value => ({ ...storySeed(value.story_id, value.title, "reported"), latest_segment_id: value.id })) }));
  return { state, segments, pool, finite };
}
async function poll(page: Page) {
  await expect(page.locator(".busy-status")).toHaveCount(0);
  // Each hook ignores focus while its previous cycle is still running. Wait
  // for fresh requests so an initial response cannot stand in for this wave.
  await expect(async () => {
    const paths = [
      (path: string) => path.endsWith("/selection"),
      (path: string) => path === "/v1/stories",
      (path: string) => path === "/v1/news/status",
      (path: string) => /^\/v1\/channels\/[^/]+\/show$/.test(path),
      (path: string) => path.startsWith("/v1/segments/motion-"),
    ];
    const requests = paths.map(matches => page.waitForRequest(request => matches(new URL(request.url()).pathname), { timeout: 1000 }));
    const [wave] = await Promise.all([Promise.all(requests), page.evaluate(() => window.dispatchEvent(new Event("focus")))]);
    await Promise.all(wave.map(async request => {
      const response = await request.response();
      expect(response).not.toBeNull();
      await response!.finished();
    }));
    await page.clock.runFor(32);
  }).toPass({ timeout: 7000 });
}
async function lineup(page: Page) {
  await page.goto("/"); await expect(page.locator(".queue-list > li")).toHaveCount(2, { timeout: 20_000 });
  await expect(page.getByRole("heading", { name: "Fictional story A", exact: true })).toBeVisible();
  await expect(page.locator(".busy-status")).toHaveCount(0);
  await holdClock(page);
}

test("lineup arrivals animate once; initial rows, reordering and reentry stay still", async ({ page }) => {
  await probe(page); const { state, segments, pool, finite } = await arrivals(page); await lineup(page);
  expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments.reverse(); await poll(page); await expect(page.locator(".queue-list strong").nth(1)).toHaveText("Fictional story B");
  expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments = [segments[2], ...pool.segments]; await poll(page); await expect(page.locator(".queue-list > li")).toHaveCount(3);
  const arrived = await moves(page, "story-arrival");
  expect(arrived).toHaveLength(1); expect(arrived[0].row).toBe(finite.coverage("public-news", segments[2]).coverage_id);
  expect(arrived[0]).toMatchObject({ duration: 420, easing: "cubic-bezier(.2, .65, .3, 1)" });
  expect(arrived[0].frames[0]).toMatchObject({ transform: "translateY(10px)", opacity: .35 });
  expect(arrived[0].frames[0].boxShadow).toContain("--story-arrival-glow");
  const arrivalRow = page.locator(`[data-arrival-id="${arrived[0].row}"]`);
  await seek(page, "story-arrival", 0);
  expect(await arrivalRow.evaluate(element => getComputedStyle(element).boxShadow)).not.toBe("none");
  await finish(page, "story-arrival");
  expect(await arrivalRow.evaluate(element => getComputedStyle(element).boxShadow)).toBe("none");
  pool.segments.reverse(); await poll(page);
  await expect(page.locator(".queue-list strong").first()).toHaveText("Fictional story A");
  pool.segments = segments.slice(0, 2); await poll(page); await expect(page.locator(".queue-list > li")).toHaveCount(2);
  pool.segments = segments.slice(0, 3); await poll(page); await expect(page.locator(".queue-list > li")).toHaveCount(3);
  expect(await moves(page, "story-arrival")).toHaveLength(1);
  await page.clock.resume(); await openSection(page, "Stories"); await expect(page.getByRole("heading", { name: "Stories", exact: true })).toBeVisible(); await openSection(page, "Listen"); await expect(page.locator(".queue-list > li")).toHaveCount(3);
  expect(await moves(page, "story-arrival")).toHaveLength(1);
  expect(state.errors).toEqual([]);
});

test("an arrival waits for the current-story marker slide, and a station change stays still", async ({ page }) => {
  test.setTimeout(60_000);
  await probe(page);
  const state = await fixture(page);
  const entries: Entry[] = ["a", "b", "c"].map(id => ({ segment: { ...state.oldSegment, id, story_id: `story-${id}`, title: `Fictional story ${id.toUpperCase()}` } }));
  const queue: QueueFixture = { entries: entries.slice(0, 2), activeIndex: 0, stationID: "fixture-station" };
  await page.route("**/__arrival_queue__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module">const refresh=(await import('/@react-refresh')).default;refresh.injectIntoGlobalHook(window);window.$RefreshReg$=()=>{};window.$RefreshSig$=()=>type=>type;window.__vite_plugin_react_preamble_installed__=true;window.arrivalQueue=${JSON.stringify({ ...queue, entries: [], arrivalsLoaded: false })};await import('/tests/fixtures/arrival-queue-app.tsx');</script></body></html>` }));
  await page.clock.resume();
  await page.goto("/__arrival_queue__"); await expect(page.locator(".queue-empty")).toBeVisible({ timeout: 20_000 });
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000));
  await page.evaluate(queue => (window as QueueWindow).setArrivalQueue(queue), queue); await expect(page.locator(".queue-list > li")).toHaveCount(2);
  expect(await moves(page, "story-arrival")).toEqual([]);
  await page.evaluate(queue => (window as QueueWindow).setArrivalQueue(queue), { ...queue, entries, activeIndex: 1 });
  await expect(page.locator(".queue-list > li")).toHaveCount(3);
  expect(await moves(page, "current-story-marker")).toHaveLength(1); expect(await moves(page, "story-arrival")).toEqual([]);
  await finish(page, "current-story-marker"); await expect.poll(async () => (await moves(page, "story-arrival")).length).toBe(1);
  expect((await moves(page, "story-arrival"))[0].row).toBe("story-c");
  await page.evaluate(queue => (window as QueueWindow).setArrivalQueue(queue), { ...queue, entries: [entries[2], entries[0], entries[1]], activeIndex: 2 });
  expect(await moves(page, "story-arrival")).toHaveLength(1); expect(await moves(page, "current-story-marker")).toHaveLength(1);
  await finish(page, "story-arrival");
  const switched = entries.slice(0, 2).map(entry => ({ segment: { ...entry.segment, id: `another-${entry.segment.id}`, story_id: `another-${entry.segment.story_id}` } }));
  await page.evaluate(queue => (window as QueueWindow).setArrivalQueue(queue), { ...queue, entries: switched, activeIndex: 0, stationID: "another-station" });
  await expect(page.locator(".queue-list > li")).toHaveCount(2);
  expect(await moves(page, "story-arrival")).toHaveLength(1); expect(await moves(page, "current-story-marker")).toHaveLength(1);
  expect(state.errors).toEqual([]);
});

test("the first arrival after a healthy empty lineup animates", async ({ page }) => {
  await probe(page); const { pool, segments, state } = await arrivals(page); pool.segments = [];
  const selected = page.waitForResponse(response => response.url().endsWith("/selection"));
  await page.goto("/"); await selected; await expect(page.locator(".show-queue")).toBeVisible(); await holdClock(page);
  await expect(page.locator(".queue-list > li")).toHaveCount(0); expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments = [segments[2]]; await poll(page); await expect(page.locator(".queue-list > li")).toHaveCount(1);
  expect(await moves(page, "story-arrival")).toHaveLength(1); noProduction(state);
});

test("an empty library's automatic first population stays still until Show new stories reveals another row", async ({ page }) => {
  await probe(page); const { pool, segments, state } = await arrivals(page); pool.segments = [];
  await page.goto("/stories"); await expect(page.getByRole("heading", { name: "Your stories are on the way.", exact: true })).toBeVisible();
  await expect(page.locator(".busy-status")).toHaveCount(0);
  expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments = [segments[2]]; await poll(page); await expect(page.locator(".library-story")).toHaveCount(1);
  expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments = [segments[3], ...pool.segments]; await poll(page); await page.getByRole("button", { name: "Show new stories", exact: true }).click();
  await expect(page.locator(".library-story")).toHaveCount(2); expect((await moves(page, "story-arrival")).map(move => move.row)).toEqual([segments[3].story_id]); noProduction(state);
});

test("Show new stories animates only the rows it reveals, with no filter or initial-page motion", async ({ page }) => {
  await probe(page); const { state, segments, pool } = await arrivals(page); await page.goto("/stories");
  await expect(page.locator(".library-story")).toHaveCount(2); expect(await moves(page, "story-arrival")).toEqual([]);
  pool.segments = [segments[2], ...pool.segments]; await poll(page);
  await page.getByRole("button", { name: "Show new stories", exact: true }).click(); await expect(page.locator(".library-story")).toHaveCount(3);
  expect((await moves(page, "story-arrival")).map(move => move.row)).toEqual([segments[2].story_id]);
  await finish(page, "story-arrival"); await page.getByRole("textbox", { name: "Search the story library", exact: true }).fill("story A");
  await expect(page.locator(".library-story")).toHaveCount(1); await page.getByRole("textbox", { name: "Search the story library", exact: true }).fill("");
  await expect(page.locator(".library-story")).toHaveCount(3); expect(await moves(page, "story-arrival")).toHaveLength(1);
  await page.getByRole("textbox", { name: "Search the story library", exact: true }).fill("story A");
  pool.segments = [segments[3], ...pool.segments]; await poll(page); await page.getByRole("button", { name: "Show new stories", exact: true }).click();
  await page.getByRole("textbox", { name: "Search the story library", exact: true }).fill(""); await expect(page.locator(".library-story")).toHaveCount(4);
  expect(await moves(page, "story-arrival")).toHaveLength(1); noProduction(state);
});

for (const name of ["station", "publication"]) test(`copy ${name} draws a decorative check again on each success and preserves its label`, async ({ page }) => {
  await probe(page); const state = await fixture(page, { seedPublications: 1 });
  await page.goto(name === "station" ? "/stations/creator-desk" : "/stations/creator-desk?publication=seed-publication-0");
  const button = page.getByRole("button", { name: `Copy ${name} link`, exact: true });
  await expect(button).toHaveText("Copy link", { timeout: 20_000 }); await holdClock(page); await button.click(); await expect(button).toHaveText("Link copied");
  await expect(button.locator(".success-check")).toHaveAttribute("aria-hidden", "true");
  expect(await moves(page, "success-check")).toHaveLength(1); expect((await moves(page, "success-check"))[0]).toMatchObject({ duration: 240, frames: [{ strokeDashoffset: 1 }, { strokeDashoffset: 0 }] });
  await page.clock.runFor(660); await expect(button.locator(".success-check")).toHaveCount(0); await expect(button).toHaveText("Link copied");
  await button.click(); await expect(button.locator(".success-check")).toBeVisible(); expect(await moves(page, "success-check")).toHaveLength(2); noProduction(state);
});

test("a failed copy keeps its selectable fallback and shows no success", async ({ page }) => {
  await probe(page); const state = await fixture(page);
  await page.addInitScript(() => { Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined }); });
  await page.goto("/stations/creator-desk"); await page.getByRole("button", { name: "Copy station link", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Link to this station", exact: true })).toBeVisible();
  expect(await moves(page, "success-check")).toEqual([]); await expect(page.locator(".success-check")).toHaveCount(0); noProduction(state);
});

async function stationSave(page: Page, fail = false, theme: "dark" | "light" = "light", gate?: Promise<void>) {
  const state = await fixture(page, { theme });
  await page.route("**/v1/channels/creator-desk", async route => {
    if (route.request().method() !== "PATCH") return route.fallback();
    await gate;
    return route.fulfill(fail ? { status: 503, json: { error: "unavailable", message: "The station could not be saved. Try again." } } : { json: { ...state.owner, ...route.request().postDataJSON(), settings_version: state.owner.settings_version! + 1 } });
  });
  await page.clock.resume(); await page.goto("/stations/creator-desk/studio/details");
  await expect(page.getByRole("textbox", { name: "Station name", exact: true })).toBeVisible({ timeout: 20_000 });
  await page.getByRole("textbox", { name: "Station name", exact: true }).fill("Fictional saved station");
  await holdClock(page);
  return state;
}

test("a save draws the shared check only after acceptance and keeps existing status text", async ({ page }) => {
  let accept = () => {};
  const gate = new Promise<void>(resolve => { accept = resolve; });
  await probe(page); const state = await stationSave(page, false, "light", gate);
  const button = page.getByRole("button", { name: "Save station", exact: true }), status = page.locator(".station-overview-form [role=status]");
  await expect(status).toHaveText("Unsaved changes"); await expect(button.locator(".success-check")).toHaveCount(0);
  await button.click(); await expect(status).toHaveText("Saving station…"); await expect(button.locator(".success-check")).toHaveCount(0);
  accept(); await expect(button.locator(".success-check")).toHaveAttribute("aria-hidden", "true"); await expect(status).toHaveText("Saving station…");
  expect(await moves(page, "success-check")).toHaveLength(1); await page.clock.runFor(660);
  await expect(status).toHaveText("All changes saved."); await expect(button.locator(".success-check")).toHaveCount(0); noProduction(state);
});

for (const form of ["hosts", "rules", "sources", "connections", "RSS", "draft", "story"] as const) test(`${form} save uses the shared success check before the editor updates or closes`, async ({ page }) => {
  await probe(page);
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, seedDraft: true, storyDocuments: true });
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices: [], auditions_available: false } }));
  await page.route("**/v1/channels/creator-desk/hosts", route => route.fulfill({ json: { ...state.owner, hosts: route.request().postDataJSON().hosts, settings_version: 2 } }));
  // Let time flow while Studio loads (React retries a suspended lazy chunk on a timer); holdClock pauses it before the save.
  await page.clock.resume(); await page.goto(`/stations/creator-desk/studio/${form === "hosts" ? "hosts" : form === "rules" ? "rules" : ["sources", "connections", "RSS"].includes(form) ? "sources" : "drafts"}`);
  let button;
  if (form === "hosts") {
    await page.getByRole("button", { name: "Edit hosts", exact: true }).click(); await page.getByLabel("Mara name", { exact: true }).fill("Mara edited");
    button = page.getByRole("button", { name: "Save hosts", exact: true });
  } else if (form === "rules") {
    await page.getByRole("button", { name: "Edit curation", exact: true }).click();
    await expect(page.getByLabel("Story length limit (minutes)", { exact: true })).toHaveCount(0);
    await expect(page.getByLabel("Long-form limit (minutes)", { exact: true })).toHaveCount(0);
    await page.getByLabel("Story age window (hours)", { exact: true }).fill("72");
    button = page.getByRole("button", { name: "Save preferences", exact: true });
  } else if (form === "sources") {
    button = page.getByRole("button", { name: "Save topics & sources", exact: true });
  } else if (form === "connections") {
    await page.getByRole("button", { name: "Topics for Private fixture feed 1", exact: true }).click();
    await page.getByRole("dialog").getByRole("checkbox", { name: "AI", exact: true }).check();
    button = page.getByRole("button", { name: "Save connections", exact: true });
  } else if (form === "RSS") {
    await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click(); await page.getByLabel("Source name", { exact: true }).fill("Edited fictional feed");
    button = page.getByRole("button", { name: "Save source", exact: true });
  } else if (form === "draft") {
    await page.getByRole("button", { name: /^Open draft / }).click(); await page.getByLabel("Segment title", { exact: true }).fill("Edited fictional draft");
    button = page.getByRole("button", { name: "Save private draft", exact: true });
  } else {
    await page.getByRole("button", { name: "Generate segment", exact: true }).click(); await page.getByRole("button", { name: "Write a story", exact: true }).click();
    await page.getByLabel("Story title", { exact: true }).fill("Fictional authored story"); await page.getByLabel("Story text", { exact: true }).fill("Fictional source material for a local fixture.");
    button = page.getByRole("button", { name: "Save story", exact: true });
  }
  await expect(button).toBeVisible({ timeout: 20_000 });
  await expect(button.locator(".success-check")).toHaveCount(0); await holdClock(page);
  await button.click(); await expect(button.locator(".success-check")).toHaveAttribute("aria-hidden", "true"); expect(await moves(page, "success-check")).toHaveLength(1);
  if (form === "sources") await expect(page.getByRole("button", { name: "Add source", exact: true })).toBeDisabled();
  await page.clock.runFor(660); await expect(page.locator(".success-check")).toHaveCount(0);
  if (form === "hosts" || form === "rules") {
    await expect(page.locator(".voice-saved")).toHaveText(form === "hosts" ? "Hosts saved for future stories." : "Preferences saved. They apply to upcoming conversations.");
    await page.getByRole("button", { name: form === "hosts" ? "Edit hosts" : "Edit curation", exact: true }).click();
    await expect(button.locator(".success-check")).toHaveCount(0); expect(await moves(page, "success-check")).toHaveLength(1);
    if (form === "rules") {
      await expect(page.getByLabel("Story age window (hours)", { exact: true })).toHaveValue("72");
      expect(state.scopes).toHaveLength(1);
      expect(state.scopes[0]).toMatchObject({ curation: { max_age_hours: 72, max_segment_seconds: 60 } });
      expect(state.scopes[0].curation).not.toHaveProperty("long_form_seconds");
    }
  } else if (form === "RSS" || form === "connections") { await expect(page.getByRole("dialog")).toHaveCount(0); if (form === "connections") await expect(page.locator(".owned-sources > .voice-saved")).toContainText("connections saved."); }
  else if (form === "story") await expect(page.locator(".creator-story-editor")).toHaveCount(0);
  else await expect(page.locator(form === "draft" ? ".creator-draft-editor .form-save-state" : ".station-scope-form .form-save-state")).toHaveText(form === "draft" ? "Private draft saved." : "All changes saved.");
  noProduction(state);
});

test("a failed save never shows a check", async ({ page }) => {
  await probe(page); const state = await stationSave(page, true);
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expectErrorMessage(page.getByRole("alert"), "The station could not be saved. Try again.");
  await expect(page.locator(".station-overview-form [role=status]")).toHaveText("Unsaved changes");
  expect(await moves(page, "success-check")).toEqual([]); noProduction(state);
});

async function firstStationSetup(page: Page, theme: "dark" | "light" = "light") {
  const state = new OnboardingFixture(); await state.attach(page.context(), "a", theme); await page.goto("/");
  await openSection(page, "Stations"); await page.getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Your first station", exact: true })).toBeVisible();
  await expect.poll(() => state.account().creation.status).toBe("in_progress");
  await page.getByLabel("Station name", { exact: true }).fill("Fictional saved setup");
  await expect(page.getByRole("button", { name: "Save & close", exact: true })).toBeEnabled();
  await holdClock(page); return state;
}

for (const layout of layouts) test(`Save & close confirms accepted setup choices ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "no-preference" }); await probe(page);
  const state = await firstStationSetup(page, layout.theme);
  let accept = () => {}; state.changeGate = new Promise<void>(resolve => { accept = resolve; });
  const button = page.getByRole("button", { name: "Save & close", exact: true }), status = page.locator(".station-create-form [role=status]");
  await button.click(); await expect(status).toHaveText("Saving setup…"); await expect(button.locator(".success-check")).toHaveCount(0);
  accept(); await expect(button.locator(".success-check")).toHaveAttribute("aria-hidden", "true");
  expect(state.account().creation.choices.name).toBe("Fictional saved setup"); expect(state.account().creation.status).toBe("dismissed");
  await expect(button).toBeDisabled(); await expect(status).toHaveCount(0);
  expect(await moves(page, "success-check")).toHaveLength(1);
  await page.evaluate(() => document.fonts.ready); await button.scrollIntoViewIfNeeded(); await seek(page, "success-check", 240); await capture(page, `save-close-${layout.name}`);
  await page.clock.runFor(660); await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.prepare).toEqual([]); expect(state.errors).toEqual([]);
});

test("Save & close confirms accepted setup choices without drawing in reduced motion", async ({ page }) => {
  await probe(page); await page.emulateMedia({ reducedMotion: "reduce" }); const state = await firstStationSetup(page);
  const button = page.getByRole("button", { name: "Save & close", exact: true }); await button.click();
  await expect(button.locator(".success-check")).toBeVisible(); expect(await moves(page, "success-check")).toEqual([]);
  expect(await page.evaluate(() => document.getAnimations().length)).toBe(0);
  await page.clock.runFor(660); await expect(page.getByRole("dialog")).toHaveCount(0); expect(state.errors).toEqual([]);
});

test("a failed Save & close retains setup choices and never shows a check", async ({ page }) => {
  await probe(page); const state = await firstStationSetup(page);
  await page.route("**/onboarding/creation", route => route.request().method() === "GET" ? route.fallback() : route.fulfill({ status: 503, json: { error: "unavailable", message: "Your setup could not be saved. Try again." } }));
  await page.getByRole("button", { name: "Save & close", exact: true }).click();
  await expectErrorMessage(page.getByRole("alert"), "Your setup could not be saved. Try again.");
  await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("Fictional saved setup");
  await expect(page.getByRole("button", { name: "Save & close", exact: true })).toBeEnabled();
  expect(await moves(page, "success-check")).toEqual([]); expect(state.account().creation.status).toBe("in_progress"); expect(state.errors).toEqual([]);
});

test("reduced motion keeps arrivals still and shows success checks without drawing", async ({ page }) => {
  await probe(page); await page.emulateMedia({ reducedMotion: "reduce" });
  const { segments, pool } = await arrivals(page); await lineup(page);
  pool.segments = [segments[2], ...pool.segments]; await poll(page); await expect(page.locator(".queue-list > li")).toHaveCount(3);
  expect(await moves(page, "story-arrival")).toEqual([]);
  await page.clock.resume(); await page.goto("/stations/creator-desk"); const copy = page.getByRole("button", { name: "Copy station link", exact: true });
  await expect(copy).toBeVisible({ timeout: 20_000 }); await holdClock(page); await copy.click(); await expect(copy.locator(".success-check")).toBeVisible(); expect(await moves(page, "success-check")).toEqual([]);
  await page.clock.runFor(660); await stationSave(page); const save = page.getByRole("button", { name: "Save station", exact: true });
  await save.click(); await expect(save.locator(".success-check")).toBeVisible();
  expect(await moves(page, "success-check")).toEqual([]); expect(await page.evaluate(() => document.getAnimations().length)).toBe(0);
});

test("arrival and check timings follow the existing CSS tokens", async ({ page }) => {
  await probe(page); const { pool, segments } = await arrivals(page); await lineup(page);
  await page.evaluate(() => { document.documentElement.style.setProperty("--motion-gentle", ".63s"); document.documentElement.style.setProperty("--motion-standard", "310ms"); document.documentElement.style.setProperty("--motion-ease-out", "cubic-bezier(.1, .7, .2, 1)"); });
  pool.segments.push(segments[2]); await poll(page); await expect.poll(async () => (await moves(page, "story-arrival")).length).toBe(1);
  expect((await moves(page, "story-arrival"))[0]).toMatchObject({ duration: 630, easing: "cubic-bezier(.1, .7, .2, 1)" });
  await page.clock.resume(); await page.goto("/stations/creator-desk"); await expect(page.getByRole("button", { name: "Copy station link", exact: true })).toBeVisible({ timeout: 20_000 }); await holdClock(page); await page.evaluate(() => document.documentElement.style.setProperty("--motion-standard", "310ms"));
  await page.getByRole("button", { name: "Copy station link", exact: true }).click();
  await expect.poll(async () => (await moves(page, "success-check")).length).toBe(1); expect((await moves(page, "success-check"))[0].duration).toBe(310);
});

for (const layout of layouts) test(`motion screens and deterministic frames ${layout.name}`, async ({ page }) => {
  test.setTimeout(90_000);
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "no-preference" }); await probe(page);
  const { pool, segments } = await arrivals(page, layout.theme); await lineup(page); await page.evaluate(() => document.fonts.ready);
  pool.segments = [segments[2], ...pool.segments]; await poll(page); await expect.poll(async () => (await moves(page, "story-arrival")).length).toBe(1);
  await page.locator(".show-queue").scrollIntoViewIfNeeded(); await seek(page, "story-arrival", 210); await capture(page, `arrival-${layout.name}`);
  if (layout.width === 1440) await frames(page, "story-arrival", `arrival-${layout.theme}-frames`);
  await page.clock.resume(); await openSection(page, "Stories"); await expect(page.locator(".library-story")).toHaveCount(3); await holdClock(page);
  pool.segments = [segments[3], ...pool.segments]; await poll(page); await page.getByRole("button", { name: "Show new stories", exact: true }).click();
  await expect(page.locator(".library-story")).toHaveCount(4); await seek(page, "story-arrival", 210); await capture(page, `stories-arrival-${layout.name}`);
  await page.clock.resume(); await page.goto("/stations/creator-desk"); const copy = page.getByRole("button", { name: "Copy station link", exact: true });
  await expect(copy).toBeVisible({ timeout: 20_000 }); await holdClock(page); await copy.click(); await expect(copy.locator(".success-check")).toBeVisible(); await seek(page, "success-check", 240); await capture(page, `copy-${layout.name}`);
  if (layout.width === 1440) await frames(page, "success-check", `copy-${layout.theme}-frames`);
  await stationSave(page, false, layout.theme); await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expect(page.locator(".station-overview-form .success-check")).toBeVisible();
  await page.locator(".station-overview-form .station-editor-footer").scrollIntoViewIfNeeded(); await seek(page, "success-check", 240); await capture(page, `save-${layout.name}`);
  const sourceState = await fixture(page, { theme: layout.theme, sourceUI: true, sourceRows: 1 });
  await page.clock.resume(); await page.goto("/stations/creator-desk/studio/sources");
  const scopeSave = page.getByRole("button", { name: "Save topics & sources", exact: true });
  await expect(scopeSave).toBeVisible({ timeout: 20_000 }); await holdClock(page); await scopeSave.click();
  await expect(scopeSave.locator(".success-check")).toBeVisible();
  await expect(page.getByRole("button", { name: "Add source", exact: true })).toBeDisabled();
  await scopeSave.scrollIntoViewIfNeeded(); await seek(page, "success-check", 240); await capture(page, `sources-save-${layout.name}`); noProduction(sourceState);
});
