import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixture, noProduction, openStudio, openSeedDraft, publishSeed, contentSeed } from "./fixtures/creator";

const pipeline = (page: Page) => page.getByRole("dialog", { name: "Station pipeline", exact: true });
const gate = () => { let release!: () => void; const promise = new Promise<void>(resolve => { release = resolve; }); return { promise, release }; };
async function openPipeline(page: Page) { await openStudio(page); await page.getByRole("button", { name: "Pipeline", exact: true }).click(); await expect(pipeline(page).getByRole("heading", { name: "Running order", exact: true })).toBeVisible(); }
async function addProgramme(page: Page, title: string) { await pipeline(page).getByRole("button", { name: `Add ${title} to running order`, exact: true }).click(); }

test("pipeline reads are lazy and running order retries preserve the exact request", async ({ page }) => {
  const state = await fixture(page, { seedPublications: 2, lostProgramResponse: true });
  await page.goto("/"); await openStudio(page);
  expect(state.requests.filter(value => /creator-tokens|programming|story-documents/.test(value.path))).toEqual([]);
  await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).getByRole("alert")).toContainText("The result was not received");
  const first = state.programRequests[0];
  expect(first).toMatchObject({ expected_revision: 0, action: "enqueue", publication_id: "seed-publication-0" });
  expect(first.request_id).toBeTruthy();
  await expect(pipeline(page).getByRole("button", { name: "Add Fictional programme two to running order", exact: true })).toBeDisabled();
  await pipeline(page).getByRole("button", { name: "Retry change", exact: true }).click();
  await expect(pipeline(page).getByRole("status").filter({ hasText: "Running order saved." })).toContainText("Running order saved.");
  expect(state.programRequests).toEqual([first, first]);
  expect(state.programming.revision).toBe(1);
  await addProgramme(page, "Fictional programme two");
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(2);
  await pipeline(page).getByRole("button", { name: "Move Fictional programme two up", exact: true }).click();
  await expect(pipeline(page).locator(".creator-running-order li strong")).toHaveText(["Fictional programme two", "Fictional programme one"]);
  await pipeline(page).getByRole("button", { name: "Remove Fictional programme one from running order", exact: true }).click();
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(1);
  expect(state.publications).toHaveLength(2);
  expect(state.publications[0].publication.withdrawn_at).toBeUndefined();
  await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(2);
  expect(state.programRequests.map(value => value.action)).toEqual(["enqueue", "enqueue", "enqueue", "reorder", "remove", "enqueue"]);
  noProduction(state);
});

test("a running order conflict requires readback before a new revisioned change", async ({ page }) => {
  const state = await fixture(page, { seedPublications: 1, programConflict: true });
  await page.goto("/"); await openPipeline(page); await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).getByRole("alert")).toContainText("changed in another window");
  await expect(pipeline(page).getByRole("button", { name: "Add Fictional programme one to running order", exact: true })).toBeDisabled();
  await pipeline(page).getByRole("button", { name: "Reload running order", exact: true }).click();
  await expect(pipeline(page).getByRole("button", { name: "Add Fictional programme one to running order", exact: true })).toBeEnabled();
  await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(1);
  expect(state.programRequests.map(value => value.expected_revision)).toEqual([0, 1]);
  expect(state.programRequests[1].request_id).not.toBe(state.programRequests[0].request_id);
  noProduction(state);
});

test("lost programming response can be reconciled read-only after a grant expires", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { seedPublications: 1, lostProgramResponse: true, plan: "studio" };
  const state = await fixture(page, config); await page.goto("/"); await openPipeline(page); await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).getByRole("button", { name: "Retry change", exact: true })).toBeEnabled();
  config.plan = "free"; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(pipeline(page).getByRole("button", { name: "Retry change", exact: true })).toBeDisabled();
  await pipeline(page).getByRole("button", { name: "Reload running order", exact: true }).click();
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(1);
  await expect(pipeline(page).getByRole("button", { name: "Dismiss retry", exact: true })).toBeEnabled();
  await pipeline(page).getByRole("button", { name: "Dismiss retry", exact: true }).click();
  await expect(pipeline(page).getByRole("button", { name: "Retry change", exact: true })).toHaveCount(0);
  expect(state.programRequests).toHaveLength(1);
  noProduction(state);
});

test("frozen story references render safely without fetching the mutable library", async ({ page }) => {
  const state = await fixture(page, { seedPublications: 1, storyDocuments: true });
  const remote: string[] = []; page.on("request", request => { if (request.url().includes("remote-image.fixture")) remote.push(request.url()); });
  await page.goto("/"); await openStudio(page);
  await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
  const view = page.getByRole("dialog", { name: "Published segment", exact: true });
  await view.getByRole("link", { name: "Fictional reference story", exact: true }).first().click();
  await expect(view.getByRole("heading", { name: "Frozen background", exact: true })).toBeVisible();
  await expect(view.locator(".story-markdown strong")).toHaveText("Frozen explanation");
  await expect(view.getByText("Later reference story wording", { exact: true })).toHaveCount(0);
  await expect(view.getByRole("link", { name: "Public evidence", exact: true })).toHaveAttribute("href", "https://fixture.example/reading");
  await expect(view.getByRole("link", { name: "Unsafe link", exact: true })).toHaveCount(0);
  await expect(view.locator(".story-markdown img, .story-markdown script")).toHaveCount(0);
  expect(await page.evaluate(() => (window as typeof window & { untrustedStoryRan?: boolean }).untrustedStoryRan)).toBeUndefined();
  expect(remote).toEqual([]);
  expect(state.requests.filter(value => value.path.includes("/story-documents"))).toEqual([]);
  noProduction(state);
});

test("selected and copied reference revisions survive draft save and immutable publication", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true, storyDocuments: true });
  await page.goto("/"); await openSeedDraft(page);
  expect(state.requests.filter(value => value.path.includes("/story-documents"))).toEqual([]);
  await page.getByRole("button", { name: "Choose stories", exact: true }).click();
  await expect(page.locator(".creator-selected-stories strong")).toHaveText("Fictional reference story");
  await expect(page.getByRole("checkbox", { name: "Fictional reference story · revision 1", exact: true }).first()).toBeChecked();
  await expect(page.getByRole("checkbox", { name: "Copied fictional explanation · copied revision 4", exact: true }).last()).toBeChecked();
  await page.getByLabel("Segment title", { exact: true }).fill("Fictional title edit");
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Private draft saved");
  expect(state.saves[0].content.story_references).toEqual([{ document_id: "story-document-a", revision: 1 }]);
  expect(state.saves[0]).not.toHaveProperty("copied_story_references");
  expect(state.saves[0].content.turns[1].source_ids).toEqual(["copied-story-document"]);
  await publishSeed(page);
  expect(state.publications[0].publication.story_references?.map(value => [value.id, value.revision])).toEqual([["story-document-a", 1], ["copied-story-document", 4]]);
  await page.locator(".publication-read .frozen-story summary").first().click();
  await expect(page.getByRole("heading", { name: "Frozen background", exact: true })).toBeVisible();
  noProduction(state);
});

test("a delayed older reference revision preserves text edited during the read", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { seedDraft: true, storyDocuments: true };
  const state = await fixture(page, config); state.drafts[0].content.story_references = []; state.drafts[0].content.turns[0].source_ids = [];
  await page.goto("/"); await openSeedDraft(page); await page.getByRole("button", { name: "Choose stories", exact: true }).click();
  await page.getByLabel("Revision of Later reference story wording", { exact: true }).fill("1");
  const delayed = gate(); config.revisionGate = delayed.promise;
  try {
    await page.getByRole("button", { name: "Reference Later reference story wording story", exact: true }).click();
    await expect.poll(() => state.requests.filter(value => value.path.endsWith("story-document-a/revisions/1")).length).toBe(1);
    await page.getByLabel("Text for turn 1", { exact: true }).fill("A newer transcript edit made while the saved revision was loading.");
    await page.getByLabel("Segment title", { exact: true }).fill("A newer title edit");
    delayed.release();
    await expect(page.locator(".creator-selected-stories strong")).toHaveText("Fictional reference story");
    await expect(page.getByLabel("Text for turn 1", { exact: true })).toHaveValue("A newer transcript edit made while the saved revision was loading.");
    await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("A newer title edit");
    await page.getByRole("button", { name: "Save private draft", exact: true }).click();
    await expect(page.getByRole("status")).toContainText("Private draft saved");
    expect(state.saves[0].content.story_references).toEqual([{ document_id: "story-document-a", revision: 1 }]);
    expect(state.saves[0].content.turns[0].text).toBe("A newer transcript edit made while the saved revision was loading.");
  } finally { delayed.release(); }
  noProduction(state);
});

test("discarding local draft edits cancels a pending reference selection", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { seedDraft: true, storyDocuments: true };
  const state = await fixture(page, config); state.drafts[0].content.story_references = []; state.drafts[0].content.turns[0].source_ids = [];
  await page.goto("/"); await openSeedDraft(page); await page.getByRole("button", { name: "Choose stories", exact: true }).click();
  await page.getByLabel("Revision of Later reference story wording", { exact: true }).fill("1");
  const delayed = gate(); config.revisionGate = delayed.promise;
  try {
    await page.getByRole("button", { name: "Reference Later reference story wording story", exact: true }).click();
    await expect.poll(() => state.requests.filter(value => value.path.endsWith("story-document-a/revisions/1")).length).toBe(1);
    await page.getByLabel("Segment title", { exact: true }).fill("Discard this local title");
    await page.getByRole("button", { name: "Cancel", exact: true }).click();
    delayed.release();
    await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue(contentSeed().title);
    await expect(page.locator(".creator-selected-stories strong")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Choose stories", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Save private draft", exact: true })).toBeDisabled();
  } finally { delayed.release(); }
  noProduction(state);
});

test("running order changes preserve active playback and Studio reads saved story citations", async ({ page }) => {
  await page.addInitScript(() => { const browser = window as typeof window & { creatorAudio?: HTMLAudioElement }; const NativeAudio = Audio; window.Audio = class extends NativeAudio { constructor() { super(); browser.creatorAudio = this; } }; });
  const state = await fixture(page, { seedPublications: 1, storyDocuments: true });
  await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
  const view = page.getByRole("dialog", { name: "Published segment", exact: true }); await view.getByRole("button", { name: "Play segment", exact: true }).click();
  await expect.poll(() => page.evaluate(() => !(window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio?.paused)).toBe(true);
  await expect.poll(() => page.evaluate(() => (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio?.currentTime || 0)).toBeGreaterThan(.1);
  const before = await page.evaluate(() => { const audio = (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio!; return { src: audio.src, time: audio.currentTime }; });
  await page.keyboard.press("Escape"); await expect(view).toHaveCount(0);
  const requests = [...state.audio]; await openStudio(page);
  await page.getByRole("button", { name: "Pipeline", exact: true }).click(); await addProgramme(page, "Fictional programme one");
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(1);
  await pipeline(page).getByRole("button", { name: "Remove Fictional programme one from running order", exact: true }).click();
  await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(0);
  const after = await page.evaluate(() => { const audio = (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio!; return { src: audio.src, time: audio.currentTime, paused: audio.paused }; });
  expect(after.src).toBe(before.src); expect(after.time).toBeGreaterThanOrEqual(before.time); expect(after.paused).toBe(false); expect(state.audio).toEqual(requests); expect(state.completed).toEqual([]);
  await pipeline(page).getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Open transcript and sources", exact: true }).click();
  const sources = page.locator(".source-dialog"); await sources.getByRole("tab", { name: "Transcript", exact: true }).click();
  await sources.getByRole("link", { name: "Fictional reference story", exact: true }).first().click();
  await expect(sources.getByRole("tab", { name: "Author notes", exact: true })).toHaveAttribute("data-state", "active");
  await expect(sources.getByRole("heading", { name: "Frozen background", exact: true })).toBeVisible();
  expect(state.requests.filter(value => value.path.includes("/story-documents"))).toEqual([]);
  expect(state.audio).toEqual(requests); expect(state.production).toEqual([]); expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

for (const layout of [{ name: "desktop-light", width: 1440, height: 1000, theme: "light" as const }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" as const }]) {
  test(`pipeline and saved references fit ${layout.name}`, async ({ page }) => {
    await page.setViewportSize(layout); const state = await fixture(page, { seedPublications: 3, storyDocuments: true, theme: layout.theme });
    await page.goto("/"); await openPipeline(page); await addProgramme(page, "Fictional programme one"); await expect(pipeline(page).locator(".creator-running-order li")).toHaveCount(1);
    const capture = async (name: string) => { await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight)).toBe(true); if (process.env.FINALFM_CREATOR_PIPELINE_CAPTURE_DIR) { await mkdir(process.env.FINALFM_CREATOR_PIPELINE_CAPTURE_DIR, { recursive: true }); await page.screenshot({ path: join(process.env.FINALFM_CREATOR_PIPELINE_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" }); } };
    await pipeline(page).locator(".creator-dialog-body").evaluate(element => { element.scrollTop = 0; });
    await capture("pipeline");
    if (layout.name === "mobile-dark") { await pipeline(page).getByRole("button", { name: "Remove Fictional programme one from running order", exact: true }).scrollIntoViewIfNeeded(); await capture("running-order"); }
    await pipeline(page).getByRole("button", { name: "Close", exact: true }).click();
    await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
    await page.getByRole("dialog", { name: "Published segment", exact: true }).locator(".frozen-story summary").click();
    await page.getByRole("heading", { name: "Frozen background", exact: true }).scrollIntoViewIfNeeded();
    await capture("reference"); noProduction(state);
  });
}
