import { expectErrorMessage } from "./helpers/error-message";
import { expect, test, type Page } from "@playwright/test";
import { fixture, topic, source } from "./fixtures/creator";
import { OnboardingFixture } from "./fixtures/onboarding";
import { openSection, openStation, openStudio } from "./fixtures/navigation";

const layouts = [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
];
const personality = "Warm, clear and perceptive. Make the story easy to follow, explain what the reporting supports, and invite the other host into the conversation. Sound like a well-informed friend, with concise observations and room for uncertainty.";
const delivery = "Warm, grounded and conversational. Use varied phrasing and natural pauses; sound like an inviting radio anchor with room for questions.";
const catalog = [{ id: "Sulafat", name: "Sulafat", description: "Warm" }, { id: "Puck", name: "Puck", description: "Upbeat" }];

function controlStyles(elements: Element[]) {
  return elements.map(element => {
    const style = getComputedStyle(element);
    return { background: style.backgroundColor, border: style.borderColor, font: style.fontSize, radius: style.borderRadius };
  });
}

async function fixedDocument(page: Page) {
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
}
async function capture(page: Page, name: string, layout: string) {
  if (name === "rss-editor") await expect(page.getByRole("dialog").getByLabel("Source name", { exact: true })).toBeVisible();
  await fixedDocument(page);
  if (process.env.W3_CAPTURE_DIR) {
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({ path: `${process.env.W3_CAPTURE_DIR}/${process.env.W3_CAPTURE_PHASE || "after"}-${name}-${layout}.png`, animations: "disabled" });
  }
}

for (const voices of [catalog, []]) test(`host voice is ${voices.length ? "a catalog dropdown" : "a disabled saved dropdown"}`, async ({ page }) => {
  const state = await fixture(page);
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices, auditions_available: false } }));
  const saves: unknown[] = [];
  await page.route("**/v1/channels/creator-desk/hosts", route => {
    const body = route.request().postDataJSON(); saves.push(body);
    Object.assign(state.owner, { hosts: body.hosts, settings_version: body.settings_version + 1 });
    return route.fulfill({ json: state.owner });
  });
  await page.goto("/stations/creator-desk/studio/hosts");
  await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  const voice = page.getByRole("combobox", { name: "Mara voice", exact: true });
  await expect(voice).toContainText("Sulafat");
  await expect(page.getByRole("textbox", { name: "Mara voice", exact: true })).toHaveCount(0);
  if (voices.length) {
    await expect(voice).toBeEnabled(); await voice.click();
    await page.getByRole("option", { name: "Puck · Upbeat", exact: true }).click();
  } else {
    await expect(voice).toBeDisabled();
    await expect(page.getByText("Voice choices are unavailable right now; your saved voice is kept.", { exact: true })).toHaveCount(2);
    await expect(page.getByRole("combobox", { name: "Jules voice", exact: true })).toBeDisabled();
  }
  await page.getByLabel("Mara name", { exact: true }).fill("Mara edited");
  await page.getByRole("button", { name: "Save hosts", exact: true }).click();
  await expect.poll(() => saves.length).toBe(1);
  expect(saves[0]).toMatchObject({ settings_version: 1, hosts: [{ id: "mara", voice: voices.length ? "Puck" : "Sulafat", name: "Mara edited" }, { id: "jules", voice: "Puck" }] });
  expect(state.production).toEqual([]); expect(state.audio).toEqual([]); expect(state.errors).toEqual([]);
});

test("host fields share control styling and long text grows when the editor narrows", async ({ page }) => {
  const errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  const state = await fixture(page, { sourceUI: true });
  state.owner.hosts = state.owner.hosts.map(host => ({ ...host, personality, delivery }));
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices: catalog, auditions_available: false } }));
  await page.setViewportSize({ width: 1440, height: 900 }); await page.goto("/stations/creator-desk/studio/hosts");
  await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  const field = page.getByLabel("Mara personality", { exact: true });
  await expect.poll(() => field.evaluate(element => element.scrollHeight <= element.clientHeight + 1)).toBe(true);
  const wideHeight = await field.evaluate(element => element.clientHeight);
  const controls = await page.locator(".voice-editor-host").first().locator('[data-slot="input"], [data-slot="textarea"], [data-slot="select-trigger"]').evaluateAll(controlStyles);
  expect(controls).toHaveLength(5); expect(new Set(controls.map(value => JSON.stringify(value))).size).toBe(1);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => field.evaluate(element => element.scrollHeight <= element.clientHeight + 1)).toBe(true);
  await expect.poll(() => field.evaluate(element => element.clientHeight)).toBeGreaterThan(wideHeight);
  await field.fill(personality.repeat(6));
  await expect.poll(() => field.evaluate(element => element.scrollHeight > element.clientHeight)).toBe(true);
  expect(await field.evaluate(element => element.getBoundingClientRect().height)).toBeLessThanOrEqual(320);
  expect(await field.evaluate(element => getComputedStyle(element).overflowY)).toBe("auto");
  await page.getByRole("button", { name: "Save hosts", exact: true }).scrollIntoViewIfNeeded();
  await fixedDocument(page);
  expect(errors).toEqual([]);
  await openStudio(page, "Selection rules"); await page.getByRole("button", { name: "Edit curation", exact: true }).click();
  const styles = await page.locator(".curation-editor .station-editor-grid").locator('[data-slot="input"], [data-slot="select-trigger"]').evaluateAll(controlStyles);
  expect(styles).toHaveLength(3); expect(styles).toEqual(Array(3).fill(controls[0]));
  await page.getByRole("checkbox", { name: "Research", exact: true }).check();
  await expect(page.getByRole("heading", { name: "Eligible topics 2 selected", exact: true })).toBeVisible();
  const spacing = await page.locator(".topic-choices .form-choice").first().evaluate(element => {
    const input = element.querySelector("input")!.getBoundingClientRect(), text = element.querySelector("span")!.getBoundingClientRect();
    return { gap: text.left - input.right, centers: Math.abs(input.top + input.height / 2 - text.top - text.height / 2) };
  });
  expect(spacing.gap).toBeGreaterThanOrEqual(9); expect(spacing.centers).toBeLessThan(2);
  expect(state.production).toEqual([]); expect(state.audio).toEqual([]);
});

test("station choices use counted headings and Cancel restores unsaved form values", async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await page.goto("/stations/creator-desk/studio/details");
  const details = page.locator(".station-overview-form");
  await details.getByLabel("Station name", { exact: true }).fill("Unsaved station");
  await details.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(details.getByLabel("Station name", { exact: true })).toHaveValue(state.owner.name);
  await expect(details.getByRole("button", { name: "Save station", exact: true })).toBeDisabled();
  await openStudio(page, "Sources");
  const sources = page.locator(".station-scope-form");
  await expect(page.getByText("Your collected news stays private; published stories share saved source text with their audience.", { exact: true })).toBeVisible();
  await expect(sources.locator("legend")).toHaveCount(0);
  await sources.getByRole("checkbox", { name: /^Research / }).check();
  await expect(sources.getByRole("heading", { name: "Topics 2 selected", exact: true })).toBeVisible();
  const alignment = await sources.locator(".form-choice").first().evaluate(element => {
    const input = element.querySelector("input")!.getBoundingClientRect(), text = element.querySelector("strong")!.getBoundingClientRect();
    return { gap: text.left - input.right, centers: Math.abs(input.top + input.height / 2 - text.top - text.height / 2) };
  });
  expect(alignment.gap).toBeGreaterThanOrEqual(9); expect(alignment.centers).toBeLessThan(2);
  await sources.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(sources.getByRole("checkbox", { name: /^Research / })).not.toBeChecked();
  await expect(sources.getByRole("heading", { name: "Topics 1 selected", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Topics for Private fixture feed 1", exact: true }).click();
  const connections = page.getByRole("dialog", { name: "Topics for Private fixture feed 1", exact: true });
  await connections.getByRole("checkbox", { name: "Research", exact: true }).check();
  await connections.getByLabel("Private fixture feed 1 Research interval (minutes)", { exact: true }).fill("30");
  await connections.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(connections.getByRole("checkbox", { name: "Research", exact: true })).not.toBeChecked();
  await expect(connections.getByLabel("Private fixture feed 1 Research interval (minutes)", { exact: true })).toHaveCount(0);
  await connections.getByRole("checkbox", { name: "Research", exact: true }).check();
  await expect(connections.getByLabel("Private fixture feed 1 Research interval (minutes)", { exact: true })).toHaveValue("15");
  await connections.getByRole("button", { name: "Cancel", exact: true }).click();
  expect(state.connectionSaves).toEqual([]);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  await expect(page.getByRole("dialog").getByLabel("Source name", { exact: true })).toBeVisible();
  await page.getByRole("dialog").getByLabel("Source name", { exact: true }).fill("Unsaved feed");
  await page.getByRole("dialog").getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0); expect(state.sourceSaves).toEqual([]);
  await openSection(page, "Stations"); await page.getByRole("button", { name: "Create station", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0); expect(state.created).toEqual([]);
  expect(state.scopes).toEqual([]); expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

test("a failed station save keeps the error beside reachable actions on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const state = await fixture(page);
  state.owner.description = "A long fictional station description. ".repeat(12);
  await page.route("**/v1/channels/creator-desk", route => route.request().method() === "PATCH" ? route.fulfill({ status: 503, json: { error: "save_failed", message: "Station could not be saved. Try again." } }) : route.fallback());
  await page.goto("/stations/creator-desk/studio/details");
  await page.getByLabel("Station name", { exact: true }).fill("Kept local station");
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  const error = page.getByRole("alert"); await expectErrorMessage(error, "Station could not be saved. Try again.");
  const bounds = await error.boundingBox(), actions = await page.getByRole("button", { name: "Save station", exact: true }).boundingBox();
  expect(bounds!.y).toBeGreaterThan(64); expect(bounds!.y + bounds!.height).toBeLessThan(actions!.y);
  expect(actions!.y + actions!.height).toBeLessThan(780);
  await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("Kept local station");
  await fixedDocument(page); expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("draft dropdowns preserve saved choices and Cancel restores local edits", async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page, { seedDraft: true });
  await page.goto("/stations/creator-desk/studio/drafts"); await page.getByRole("button", { name: /^Open draft / }).click();
  const host = page.getByRole("combobox", { name: "Host for turn 1", exact: true });
  const kind = page.getByRole("combobox", { name: "Kind for turn 1", exact: true });
  await expect(host).toHaveAttribute("data-slot", "select-trigger"); await expect(kind).toHaveAttribute("data-slot", "select-trigger");
  await host.click(); await page.getByRole("option", { name: "Jules", exact: true }).click();
  await kind.click(); await page.getByRole("option", { name: "Question", exact: true }).click();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(host).toHaveText("Mara"); await expect(kind).toHaveText("Commentary");
  await kind.click(); await page.getByRole("option", { name: "Question", exact: true }).click();
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect.poll(() => state.saves.length).toBe(1);
  expect(state.saves[0].content.turns[0]).toMatchObject({ host_id: "mara", kind: "question" });
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  const audience = page.getByRole("combobox", { name: "Publication audience", exact: true });
  const change = page.getByRole("combobox", { name: "Type of change", exact: true });
  await expect(audience).toHaveAttribute("data-slot", "select-trigger"); await expect(change).toHaveAttribute("data-slot", "select-trigger");
  await audience.click(); await page.getByRole("option", { name: /^Private ·/ }).click();
  await change.click(); await page.getByRole("option", { name: "Distinct authored treatment", exact: true }).click();
  await expect(audience).toContainText("Private ·"); await expect(change).toHaveText("Distinct authored treatment");
  await page.getByRole("button", { name: "Keep private", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.publishes).toEqual([]); expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

for (const width of [1280, 1920]) test(`owned draft and host fields keep their measure at ${width}`, async ({ page }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width, height: 900 }); await page.emulateMedia({ reducedMotion: "reduce" });
  const state = await fixture(page, { seedDraft: true, theme: "dark" });
  await page.goto("/stations/creator-desk/studio/drafts"); await page.getByRole("button", { name: /^Open draft / }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toBeVisible();
  const sizes = await page.locator(".creator-draft-editor .form-field").evaluateAll(elements => elements.map(element => element.getBoundingClientRect().width));
  expect(sizes.every(size => size > 100 && size <= 576)).toBe(true);
  await capture(page, "draft", `${width}-dark`);
  await openStudio(page, "Hosts & voices"); await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  const columns = await page.locator(".voice-editor-host").evaluateAll(elements => elements.map(element => element.getBoundingClientRect().left));
  expect(columns[1] - columns[0]).toBeGreaterThan(300);
  await expect(page.getByRole("combobox", { name: "Mara voice", exact: true })).toBeDisabled();
  await page.getByRole("combobox", { name: "Mara voice", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "hosts-unavailable", `${width}-dark`);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

for (const layout of layouts) test(`station forms ${layout.name} keep every editor reachable`, async ({ page, context }) => {
  test.setTimeout(120_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize(layout);
  const state = await fixture(page, { seedDraft: true, sourceUI: true, sourceRows: 1, theme: layout.theme });
  state.owner.hosts = state.owner.hosts.map(host => ({ ...host, personality, delivery }));
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices: catalog, auditions_available: false } }));
  const topics = [topic, ...["Business", "Infrastructure", "Models", "Policy", "Products", "Research", "Technology"].map(name => ({ ...topic, id: `topic-${name.toLowerCase()}`, name, description: "" }))];
  state.owner.topic_ids = topics.map(value => value.id); state.owner.labels = topics.map(value => value.name);
  await page.route("**/v1/topics", route => route.fulfill({ json: topics }));
  await page.route("**/v1/channels/creator-desk/options", route => route.fulfill({ json: { topics, sources: [source, ...state.sourceRows.filter(value => value.owned)], connections: state.sourceConnections, can_catalog_edit: false, can_create_sources: true } }));
  await page.goto("/"); await openSection(page, "Stations");
  await openStation(page, "Fixture Creator Desk");
  await openStudio(page, "Hosts & voices"); await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  await capture(page, "hosts", layout.name);
  await page.getByLabel("Mara delivery", { exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "hosts-fields", layout.name);
  await page.getByLabel("Jules delivery", { exact: true }).scrollIntoViewIfNeeded();
  await page.locator(".station-detail").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await page.getByRole("button", { name: "Save hosts", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "hosts-actions", layout.name);
  await openStudio(page, "Sources"); await expect(page.getByRole("button", { name: "Save topics & sources", exact: true })).toBeVisible(); await capture(page, "sources", layout.name);
  await page.locator(".station-scope-form").getByRole("checkbox", { name: "Technology", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "sources-end", layout.name);
  await page.locator(".station-scope-form .form-choice").last().scrollIntoViewIfNeeded();
  await capture(page, "sources-choices-end", layout.name);
  await page.getByRole("button", { name: "Topics for Private fixture feed 1", exact: true }).click();
  await page.getByRole("dialog").locator(".owned-connections .form-choice").last().scrollIntoViewIfNeeded();
  await capture(page, "source-connections", layout.name);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  await capture(page, "rss-editor", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await openStudio(page, "Selection rules"); await page.getByRole("button", { name: "Edit curation", exact: true }).click();
  await capture(page, "rules", layout.name);
  await page.locator(".curation-editor .form-field").last().scrollIntoViewIfNeeded();
  await page.locator(".station-detail").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await page.getByRole("button", { name: "Save preferences", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "rules-actions", layout.name);
  await openStudio(page, "Details"); await expect(page.getByLabel("Station name", { exact: true })).toBeVisible(); await capture(page, "details", layout.name);
  await page.locator(".station-detail").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await capture(page, "details-end", layout.name);
  await openStudio(page, "Audience"); await expect(page.getByTestId("owner-listeners")).toBeVisible();
  await capture(page, "audience", layout.name);
  await openStudio(page, "Drafts"); await page.getByRole("button", { name: /^Open draft / }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toBeVisible();
  await capture(page, "draft", layout.name);
  await page.getByLabel("Text for turn 1", { exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "draft-turns", layout.name);
  await page.getByRole("button", { name: "Add host turn", exact: true }).scrollIntoViewIfNeeded();
  await page.locator(".station-detail").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await page.getByRole("button", { name: "Review & publish", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "draft-actions", layout.name);
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  await capture(page, "publication-review", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await openSection(page, "Stations"); await page.getByRole("button", { name: "Create station", exact: true }).click();
  await capture(page, "create", layout.name);
  await page.getByRole("radio", { name: /^Use news sources/ }).check();
  await capture(page, "create-sources", layout.name);
  await page.getByRole("dialog").getByRole("checkbox", { name: /^Research / }).scrollIntoViewIfNeeded();
  await page.locator(".station-create-form").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await capture(page, "create-sources-end", layout.name);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);

  await page.unrouteAll();
  const guided = new OnboardingFixture(); await guided.attach(context);
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
  await page.goto("/stations"); await page.locator(".station-directory-header").getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByLabel("Station purpose", { exact: true })).toBeVisible();
  await capture(page, "setup-purpose", layout.name);
  await page.getByLabel("Station name", { exact: true }).fill("Fictional research desk");
  await page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true }).click();
  await capture(page, "setup-sources", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true }).click();
  await capture(page, "setup-hosts", layout.name);
  expect(guided.prepare).toEqual([]); expect(guided.errors).toEqual([]);
});

for (const layout of layouts) test(`nested draft forms ${layout.name} keep their actions reachable`, async ({ page }) => {
  test.setTimeout(90_000);
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  const state = await fixture(page, { seedDraft: true, storyDocuments: true, theme: layout.theme });
  state.drafts[0].content.story_references = [];
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await page.getByRole("button", { name: "Write a story", exact: true }).click();
  await page.getByLabel("Story title", { exact: true }).fill("A fictional story for the hosts");
  await page.getByLabel("Story text", { exact: true }).fill(personality.repeat(3));
  await capture(page, "story-editor", layout.name);
  await page.getByRole("button", { name: "Save story", exact: true }).scrollIntoViewIfNeeded();
  await page.locator(".creator-generation-dialog .creator-dialog-body").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await capture(page, "story-actions", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Discard local edits", exact: true }).click();
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await page.getByRole("button", { name: "Choose Later reference story wording for generation", exact: true }).click();
  await capture(page, "generation-ready", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  await expect(page.getByLabel("Credential name", { exact: true })).toBeVisible();
  await page.getByLabel("Credential name", { exact: true }).fill("Fictional publishing tool");
  await capture(page, "pipeline-credential", layout.name);
  await page.getByRole("button", { name: "Create credential", exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "pipeline-actions", layout.name);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: /^Open draft / }).click();
  await page.getByRole("button", { name: "Choose stories", exact: true }).click();
  await expect(page.getByLabel("Revision of Later reference story wording", { exact: true })).toBeVisible();
  await page.getByLabel("Revision of Later reference story wording", { exact: true }).scrollIntoViewIfNeeded();
  await capture(page, "draft-story-reference", layout.name);
  expect(state.documentWrites).toEqual([]); expect(state.generationRequests).toEqual([]);
  expect(state.requests.filter(value => value.path.endsWith("/creator-tokens") && value.method === "POST")).toEqual([]);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

test("story writing uses shared controls and keeps canceled text private", async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page);
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button", { name: "Generate segment", exact: true }).click();
  await page.getByRole("button", { name: "Write a story", exact: true }).click();
  await expect(page.getByLabel("Story text", { exact: true })).toHaveAttribute("data-slot", "textarea");
  await page.getByRole("button", { name: "Preview story", exact: true }).focus();
  const controls = page.locator(".creator-story-editor").locator('[data-slot="input"], [data-slot="textarea"], [data-slot="select-trigger"]');
  await expect(controls).toHaveCount(3);
  await expect.poll(async () => new Set((await controls.evaluateAll(controlStyles)).map(value => JSON.stringify(value))).size).toBe(1);
  await page.getByLabel("Story text", { exact: true }).fill("Private local text.");
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Discard local story edits?", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Keep editing", exact: true }).click();
  await expect(page.getByLabel("Story text", { exact: true })).toHaveValue("Private local text.");
  expect(state.documentWrites).toEqual([]); expect(state.generationRequests).toEqual([]); expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("credential fields share the form footer and Cancel closes without issuing", async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page);
  await page.goto("/stations/creator-desk/studio/drafts"); await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  await page.getByLabel("Credential name", { exact: true }).fill("Unsaved publishing tool");
  const form = page.locator(".creator-token-form");
  await expect(form.getByRole("combobox", { name: "Credential expiry", exact: true })).toHaveAttribute("data-slot", "select-trigger");
  await expect(form.locator(".station-editor-footer")).toBeVisible();
  await form.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.requests.filter(value => value.path.endsWith("/creator-tokens") && value.method === "POST")).toEqual([]);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("referenced story versions use the same field spacing", async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page, { seedDraft: true, storyDocuments: true }); state.drafts[0].content.story_references = [];
  await page.goto("/stations/creator-desk/studio/drafts"); await page.getByRole("button", { name: /^Open draft / }).click();
  await page.getByRole("button", { name: "Choose stories", exact: true }).click();
  const field = page.getByLabel("Revision of Later reference story wording", { exact: true });
  await expect(field).toBeVisible();
  expect(await field.evaluate(element => getComputedStyle(element).marginTop)).toBe("8px");
  await expect(field).toHaveValue("2");
  expect(state.documentWrites).toEqual([]); expect(state.saves).toEqual([]); expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("the final topic in a phone creation form stays reachable above its actions", async ({ page }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width: 390, height: 844 });
  const state = await fixture(page, { sourceUI: true });
  const topics = [topic, ...["Business", "Infrastructure", "Models", "Policy", "Products", "Research", "Technology"].map(name => ({ ...topic, id: `topic-${name.toLowerCase()}`, name, description: "" }))];
  await page.route("**/v1/channels/*/options", route => route.fulfill({ json: { topics, sources: [source], connections: [], can_catalog_edit: false, can_create_sources: true } }));
  await page.goto("/stations"); await page.locator(".station-directory-header").getByRole("button", { name: "Create station", exact: true }).click();
  await page.getByRole("dialog").getByRole("radio", { name: /^Use news sources/ }).check();
  expect(await page.locator(".station-create-form .station-choice-list").first().evaluate(element => element.scrollHeight <= element.clientHeight)).toBe(true);
  await page.locator(".station-create-form").evaluate(element => { element.scrollTop = element.scrollHeight; });
  const choice = page.getByRole("dialog").getByRole("checkbox", { name: "Technology", exact: true });
  await choice.uncheck(); await choice.check();
  const bounds = await choice.boundingBox(), footer = await page.locator(".station-create-form .station-editor-footer").boundingBox();
  expect(bounds!.y + bounds!.height).toBeLessThan(footer!.y);
  await fixedDocument(page); expect(state.created).toEqual([]); expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});
