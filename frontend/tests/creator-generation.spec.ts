import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { cookie, fixture, noProduction, openStudio, origin } from "./fixtures/creator";
import { openSection, openStation } from "./fixtures/navigation";

const dialog = (page: Page) => page.getByRole("dialog", { name: "Generate segment", exact: true });
const gate = () => { let release!: () => void; const promise = new Promise<void>(resolve => { release = resolve; }); return { promise, release }; };
async function openGeneration(page: Page) { await openStudio(page); await page.getByRole("button", { name: "Generate segment", exact: true }).click(); await expect(dialog(page).getByRole("button", { name: "Write a story", exact: true })).toBeVisible(); }
async function chooseSeed(page: Page) { await dialog(page).getByRole("button", { name: "Choose Later reference story wording for generation", exact: true }).click(); }
async function writeStory(page: Page) {
  await dialog(page).getByRole("button", { name: "Write a story", exact: true }).click();
  await page.getByLabel("Story title", { exact: true }).fill("Fictional studio story");
  await page.getByLabel("Story text", { exact: true }).fill("## A useful explanation\n\nThis fictional story supplies the background for a private draft.\n\n- What changed\n- What remains uncertain");
}

test("story authoring is provider-free and generation opens one private reviewed draft", async ({ page }) => {
  const state = await fixture(page, { original: true }); await page.goto("/"); await openStudio(page);
  expect(state.requests.filter(value => /story-documents|draft-generations/.test(value.path))).toEqual([]);
  await page.getByRole("button", { name: "Generate segment", exact: true }).click(); await writeStory(page);
  await page.getByRole("button", { name: "Preview story", exact: true }).click();
  await expect(page.getByRole("heading", { name: "A useful explanation", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Save story", exact: true }).click();
  await expect(dialog(page).getByRole("heading", { name: "Fictional studio story", exact: true })).toBeVisible();
  expect(state.documentWrites).toHaveLength(1); expect(state.documents[0]).toMatchObject({ revision: 1, content: { audience: "private" } });
  expect(state.generationRequests).toEqual([]); noProduction(state);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Fictional studio story");
  await expect(page.getByLabel("Story context", { exact: true })).toHaveValue("");
  expect(state.drafts[0].content.references).toEqual([]);
  expect(state.generationRequests).toHaveLength(1);
  expect(state.generationRequests[0]).toMatchObject({ document_id: state.documents[0].id, document_revision: 1, settings_version: 1 });
  expect(state.drafts[0].content.story_references).toEqual([{ document_id: state.documents[0].id, revision: 1 }]);
  await expect(page.getByText("Model reviewed", { exact: true })).toBeVisible();
  await expect(page.getByText("Story evidence: Creator supplied · Unverified", { exact: true })).toBeVisible();
  expect(state.publishes).toEqual([]); noProduction(state);
  state.documents[0].revision = 2; state.documents[0].content.markdown = "A later mutable story edit.";
  await page.getByLabel("Text for turn 1", { exact: true }).fill("A deliberate creator edit to the generated fixture draft.");
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect(page.getByText("Creator authored · Unreviewed", { exact: true })).toBeVisible();
  expect(state.saves[0].content.story_references?.[0].revision).toBe(1);
  expect(state.owner.visibility).toBe("community");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText("Private ·");
  await page.getByRole("button", { name: "Publish transcript", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Published as a saved transcript");
  expect(state.publications[0].publication.audience).toBe("private");
  expect(state.publications[0].publication.review).toBe("creator-authored-unreviewed");
  expect(state.publications[0].publication.story_references?.[0].markdown).toContain("A useful explanation");
  await page.locator(".publication-read .frozen-story summary").first().click();
  await expect(page.getByRole("heading", { name: "A useful explanation", exact: true })).toBeVisible();
  noProduction(state);
});

test("widening a generated segment requires an explicitly community story revision", async ({ page }) => {
  const state = await fixture(page, { storyDocuments: true }); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText("Private ·");
  await page.getByRole("combobox", { name: "Publication audience", exact: true }).click(); await page.getByRole("option", { name: /^Community ·/ }).click();
  await page.getByRole("button", { name: "Publish transcript", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Community publication requires community story references");
  expect(state.publications).toHaveLength(0);
  await page.getByRole("button", { name: "Keep private", exact: true }).click();
  await page.getByRole("button", { name: "Private drafts", exact: true }).click();
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await chooseSeed(page); await dialog(page).getByRole("button", { name: "Edit story", exact: true }).click();
  await page.getByRole("combobox", { name: "Story audience", exact: true }).click();
  await page.getByRole("option", { name: /^Community ·/ }).click();
  await page.getByRole("button", { name: "Save story", exact: true }).click();
  expect(state.documents[0]).toMatchObject({ revision: 3, content: { audience: "community" } });
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText("Private ·");
  await page.getByRole("combobox", { name: "Publication audience", exact: true }).click(); await page.getByRole("option", { name: /^Community ·/ }).click();
  await page.getByRole("button", { name: "Publish transcript", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Published as a saved transcript");
  expect(state.publications[0].publication.audience).toBe("community");
  expect(state.publications[0].publication.story_references?.[0].revision).toBe(3);
  await page.getByRole("button", { name: "Back to Studio", exact: true }).click();
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await dialog(page).getByRole("button", { name: "Open draft", exact: true }).first().click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText("Community ·");
  expect(state.generationRequests).toHaveLength(2); noProduction(state);
});

for (const audience of ["private", "community"] as const) test(`editing a published ${audience} transcript retains its audience`, async ({ page }) => {
  const state = await fixture(page, { seedPublications: 1 }); state.publications[0].publication.audience = audience;
  await page.goto("/"); await openStudio(page);
  await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
  await page.getByRole("button", { name: "Edit as private draft", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Fictional programme one");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText(audience === "community" ? "Community ·" : "Private ·");
  noProduction(state);
});

test("a lost story-save response retries its exact operation without creating a duplicate", async ({ page }) => {
  const state = await fixture(page, { lostDocumentResponse: true }); await page.goto("/"); await openGeneration(page); await writeStory(page);
  await page.getByRole("button", { name: "Save story", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("save response was not received");
  await expect(page.getByLabel("Story text", { exact: true })).toBeDisabled();
  const first = state.documentWrites[0];
  await page.getByRole("button", { name: "Retry same save", exact: true }).click();
  await expect(dialog(page).getByRole("heading", { name: "Fictional studio story", exact: true })).toBeVisible();
  expect(state.documentWrites).toEqual([first, first]); expect(state.documents).toHaveLength(1); expect(state.documents[0].revision).toBe(1);
  noProduction(state);
});

test("story revision conflicts and close preserve unsaved local text until deliberate replacement", async ({ page }) => {
  const state = await fixture(page, { storyDocuments: true, documentConflict: true }); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Edit story", exact: true }).click();
  await page.getByLabel("Story text", { exact: true }).fill("A local story edit to preserve.");
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Discard local story edits?", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Keep editing", exact: true }).click();
  await expect(page.getByLabel("Story text", { exact: true })).toHaveValue("A local story edit to preserve.");
  await page.getByRole("button", { name: "Save story", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("changed in another window");
  await expect(page.getByLabel("Story text", { exact: true })).toHaveValue("A local story edit to preserve.");
  expect(state.documentWrites[0]).toMatchObject({ revision: 2 });
  await page.getByRole("button", { name: "Reload saved story", exact: true }).click();
  await expect(page.getByLabel("Story text", { exact: true })).toHaveValue("A local story edit to preserve.");
  await page.getByRole("button", { name: "Replace with saved story", exact: true }).click();
  await expect(dialog(page).getByRole("heading", { name: "A newer saved story", exact: true })).toBeVisible();
  expect(state.documents[0].revision).toBe(3); noProduction(state);
});

test("a lost generation response retries the same request and creates only one draft", async ({ page }) => {
  const state = await fixture(page, { storyDocuments: true, lostGenerationResponse: true }); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("alert")).toContainText("response was not received");
  const first = state.generationRequests[0];
  await expect(dialog(page).getByRole("button", { name: "Choose another", exact: true })).toBeDisabled();
  await dialog(page).getByRole("button", { name: "Retry same request", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  expect(state.generationRequests).toEqual([first, first]); expect(state.generationJobs).toHaveLength(1); expect(state.drafts).toHaveLength(1);
  noProduction(state);
});

test("closing stops progress checks and reopening joins the retained generation", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { storyDocuments: true, generationState: "running" };
  const state = await fixture(page, config); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("status").filter({ hasText: "Generating a private draft" })).toContainText("Generating a private draft");
  await dialog(page).getByRole("button", { name: "Close generation", exact: true }).click();
  await expect(dialog(page)).toHaveCount(0);
  const checks = () => state.requests.filter(value => value.path.endsWith("draft-generations/generation-1")).length;
  const before = checks(); await page.waitForTimeout(2300); expect(checks()).toBe(before);
  config.generationState = "succeeded";
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  expect(state.generationRequests).toHaveLength(1); expect(state.drafts).toHaveLength(1); noProduction(state);
  await page.getByLabel("Segment title", { exact: true }).fill("A later saved creator title");
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Private draft saved");
  await page.getByRole("button", { name: "Private drafts", exact: true }).click();
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await dialog(page).getByRole("button", { name: "Open draft", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("A later saved creator title");
  expect(state.generationJobs[0].draft?.content.title).toBe("Later reference story wording");
  expect(state.generationRequests).toHaveLength(1); noProduction(state);
});

test("blocked generation and failed review require a deliberate new request", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { storyDocuments: true, generationBlock: { code: "production_stopped", message: "New generation is stopped. Saved work remains available.", status: 409 } };
  const state = await fixture(page, config); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("alert")).toContainText("generation is stopped"); expect(state.drafts).toHaveLength(0);
  const blockedRequest = state.generationRequests[0]; config.generationBlock = undefined; config.generationState = "failed";
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("alert")).toContainText("did not pass model review");
  expect(state.generationRequests[1].request_id).not.toBe(blockedRequest.request_id); expect(state.drafts).toHaveLength(0);
  config.generationState = "succeeded";
  await dialog(page).getByRole("button", { name: "Generate again", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  expect(state.generationRequests[2].request_id).not.toBe(state.generationRequests[1].request_id); expect(state.drafts).toHaveLength(1); noProduction(state);
});

test("generation settings conflicts reload the cast before a new request", async ({ page }) => {
  const state = await fixture(page, { storyDocuments: true }); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  state.owner.settings_version = 2;
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("alert")).toContainText("Station settings changed");
  await expect(dialog(page).getByRole("button", { name: "Generate segment", exact: true })).toBeDisabled();
  await dialog(page).getByRole("button", { name: "Reload station settings", exact: true }).click();
  await expect(dialog(page).getByRole("button", { name: "Generate segment", exact: true })).toBeEnabled();
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  expect(state.generationRequests.map(value => value.settings_version)).toEqual([1, 2]); expect(state.generationJobs).toHaveLength(1); noProduction(state);
});

test("grant loss disables generation even for an administrator and retains an uncertain retry", async ({ page }) => {
  const config: Parameters<typeof fixture>[1] = { role: "admin", plan: "studio", storyDocuments: true, lostGenerationResponse: true };
  const state = await fixture(page, config); await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("button", { name: "Retry same request", exact: true })).toBeEnabled();
  config.plan = "free"; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(dialog(page).getByRole("button", { name: "Retry same request", exact: true })).toBeDisabled();
  await dialog(page).getByRole("button", { name: "Reload stories & generations", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  expect(state.generationRequests).toHaveLength(1); noProduction(state);
});

test("account changes fence late generation responses", async ({ page }) => {
  const delayed = gate(); const state = await fixture(page, { storyDocuments: true, generationGate: delayed.promise });
  await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  try {
    await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
    await expect.poll(() => state.generationRequests.length).toBe(1);
    await page.context().addCookies([{ name: cookie, value: "b", url: origin, httpOnly: true, sameSite: "Lax" }]);
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(page.getByRole("button", { name: "Account: OtherListener", exact: true })).toBeVisible();
    delayed.release(); await page.waitForTimeout(150);
    await expect(page.getByLabel("Segment title", { exact: true })).toHaveCount(0);
    await expect(dialog(page)).toHaveCount(0); noProduction(state);
  } finally { delayed.release(); }
});

test("changing stations fences a late result without another generation or autoplay", async ({ page }) => {
  const delayed = gate(); const state = await fixture(page, { storyDocuments: true, generationGate: delayed.promise });
  await page.goto("/"); await openGeneration(page); await chooseSeed(page);
  try {
    await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
    await expect.poll(() => state.generationRequests.length).toBe(1);
    await dialog(page).getByRole("button", { name: "Close", exact: true }).click();
    await openSection(page, "Stations");
    await openStation(page, "Fixture News");
    await expect(page.getByRole("heading", { name: "Fixture News", exact: true })).toBeVisible();
    delayed.release(); await page.waitForTimeout(150);
    await expect(page.getByLabel("Segment title", { exact: true })).toHaveCount(0);
    expect(state.generationRequests).toHaveLength(1); noProduction(state);
  } finally { delayed.release(); }
});

test("generating a private draft preserves active playback and produces no extra recording", async ({ page }) => {
  await page.addInitScript(() => { const browser = window as typeof window & { creatorAudio?: HTMLAudioElement }; const NativeAudio = Audio; window.Audio = class extends NativeAudio { constructor() { super(); browser.creatorAudio = this; } }; });
  const state = await fixture(page, { seedPublications: 1, storyDocuments: true }); await page.goto("/"); await openStudio(page);
  await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
  await page.getByRole("dialog", { name: "Published segment", exact: true }).getByRole("button", { name: "Play segment", exact: true }).click();
  await expect.poll(() => page.evaluate(() => (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio?.currentTime || 0)).toBeGreaterThan(.1);
  const before = await page.evaluate(() => { const audio = (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio!; return { src: audio.src, time: audio.currentTime }; });
  // Playback keeps the read view open for reading along; close it before working elsewhere.
  await page.keyboard.press("Escape"); await expect(page.getByRole("dialog", { name: "Published segment", exact: true })).toHaveCount(0);
  const recordings = [...state.audio]; await openGeneration(page); await chooseSeed(page);
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Later reference story wording");
  const after = await page.evaluate(() => { const audio = (window as typeof window & { creatorAudio?: HTMLAudioElement }).creatorAudio!; return { src: audio.src, time: audio.currentTime, paused: audio.paused }; });
  expect(after.src).toBe(before.src); expect(after.time).toBeGreaterThanOrEqual(before.time); expect(after.paused).toBe(false);
  expect(state.audio).toEqual(recordings); expect(state.completed).toEqual([]); expect(state.publishes).toEqual([]); expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

for (const mobile of [false, true]) test(`story generation fits ${mobile ? "mobile dark" : "desktop light"} without document overflow`, async ({ page }) => {
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 950 });
  const config: Parameters<typeof fixture>[1] = { theme: mobile ? "dark" : "light", generationState: "running" };
  const state = await fixture(page, config); await page.goto("/"); await openGeneration(page); await writeStory(page);
  const capture = async (name: string) => { if (process.env.CAPTURE_CREATOR_GENERATION) { const folder = join(process.cwd(), "..", "docs", "mockups", "creator-generation"); await mkdir(folder, { recursive: true }); await page.screenshot({ path: join(folder, `${name}-${mobile ? "mobile-dark" : "desktop-light"}.png`), fullPage: true, animations: "disabled" }); } };
  await capture("story-editor");
  if (mobile) { await page.getByRole("button", { name: "Save story", exact: true }).scrollIntoViewIfNeeded(); await capture("story-editor-controls"); }
  await page.getByRole("button", { name: "Save story", exact: true }).click();
  await dialog(page).getByRole("button", { name: "Generate segment", exact: true }).click();
  await expect(dialog(page).getByRole("status").filter({ hasText: "Generating a private draft" })).toContainText("Generating a private draft"); await capture("generation");
  config.generationState = "succeeded";
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Fictional studio story"); await capture("generated-draft");
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
  noProduction(state);
});
