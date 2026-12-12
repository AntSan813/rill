import { expectErrorMessage } from "./helpers/error-message";
import { expect, test, type Page, type Route } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { activeTopics, healthView, itemsRate, sourceHost, sourceInitials, sourceKindLabel, stationsUsing, usageCopy } from "../src/lib/sources";
import { dayLabel, timeOfDay } from "../src/lib/format";
import type { Channel, SourceActivity, SourceCardState, SourceConfig, StationOptions } from "../src/lib/models";
import { addRSS, fixture, noProduction, source, stamp, topic } from "./fixtures/creator";

// Dialog journeys and screenshot review need headroom on the shared VM.
const SOURCE_CARD_JOURNEY_TIMEOUT_MS = 120_000;
// Cold development modules and the session gate may be slow on this shared VM.
const SOURCE_CARD_STARTUP_TIMEOUT_MS = 60_000;
// Six captures span several cold navigations; allow them time on the shared VM.
const SOURCE_CARD_CAPTURE_TIMEOUT_MS = 240_000;
// A short observation catches accidental error retry loops without waiting for the minute poll.
const ACTIVITY_ERROR_OBSERVATION_MS = 5_000;
// Advance just past the specified minute poll without a real minute-long wait.
const ACTIVITY_POLL_TICK_MS = 60_001;
test.setTimeout(SOURCE_CARD_JOURNEY_TIMEOUT_MS);

const sourceName = "My fictional RSS feed";
const card = (page: Page, name: string) => page.getByRole("article", { name, exact: true });
const activity = (health: SourceActivity["health"], extra: Partial<SourceActivity> = {}): SourceActivity => ({ source_id: "fixture", health, items_7d: 0, recent: [], ...extra });
const ownedSource: SourceConfig = { ...source, id: "owned", name: "Private fixture feed", scope: "owned", owned: true, can_edit: true };
const now = Date.parse("2026-10-22T12:00:00Z"), lastSuccess = "2026-10-22T11:48:00Z";

async function sourcesReady(page: Page) {
  await expect(page.getByRole("region", { name: "Your sources", exact: true })).toBeVisible({ timeout: SOURCE_CARD_STARTUP_TIMEOUT_MS });
  await expect(page.getByRole("status").filter({ hasText: /^Loading source status…$/ })).toHaveCount(0, { timeout: SOURCE_CARD_STARTUP_TIMEOUT_MS });
}

async function visitSources(page: Page, path = "/sources") {
  await page.goto(path); await sourcesReady(page);
}

test("source helpers share kind labels and retain future kinds", () => {
  expect(sourceKindLabel("rss", "badge")).toBe("RSS");
  expect(sourceKindLabel("rss", "noun")).toBe("RSS feed");
  expect(sourceKindLabel("website", "badge")).toBe("Website");
  expect(sourceKindLabel("website", "noun")).toBe("Website");
  expect(sourceKindLabel("future-connector", "badge")).toBe("future-connector");
});

test("source helpers keep initials and site hosts small and readable", () => {
  expect(sourceInitials("Hacker News")).toBe("HN");
  expect(sourceInitials("  My research blog  ")).toBe("MR");
  expect(sourceInitials("TypeScript")).toBe("T");
  expect(sourceInitials("42 daily")).toBe("4D");
  expect(sourceInitials("!!! École 2 news")).toBe("É2");
  expect(Array.from(sourceInitials("ß cat"))).toHaveLength(2);
  expect(sourceInitials("?!")).toBe("");
  expect(sourceHost("https://www.example.com/news/feed.xml")).toBe("example.com");
  expect(sourceHost("not a URL")).toBe("");
});

test("source volume copy uses the saved rate and distinguishes quiet from new", () => {
  expect(itemsRate(activity({ state: "healthy" }))).toBe("No items in the last 30 days");
  expect(itemsRate(activity({ state: "healthy" }, { items_7d: 3 }))).toBe("3 in the past week");
  expect(itemsRate(activity({ state: "healthy" }, { items_7d: 7 }))).toBe("About 1 a day");
  expect(itemsRate(activity({ state: "healthy" }, { items_7d: 84 }))).toBe("About 12 a day");
  expect(itemsRate(activity({ state: "healthy" }, { latest_at: stamp }))).toBe("None in the past week");
  for (const state of ["needs_topic", "waiting"] as const) expect(itemsRate(activity({ state }))).toBe("No items yet");
});

test("station usage follows only owned stations and respects all-source selection", () => {
  const station = { id: "one", name: "Morning AI", owned: true, source_ids: [ownedSource.id] } as Channel;
  const all = { ...station, id: "two", name: "Dev Daily", source_ids: null };
  const other = { ...station, id: "three", name: "Someone else's station", owned: false };
  const absent = { ...station, id: "four", name: "Unrelated", source_ids: ["other"] };
  expect(stationsUsing(ownedSource, [station, all, other, absent])).toEqual(["Morning AI", "Dev Daily"]);
  expect(stationsUsing({ ...ownedSource, enabled: false }, [station, all, other])).toEqual(["Morning AI"]);
  expect(usageCopy([])).toBe("Not used by a station yet");
  expect(usageCopy(["Morning AI"])).toBe("Used by Morning AI");
  expect(usageCopy(["Morning AI", "Dev Daily"])).toBe("Used by Morning AI and Dev Daily");
  expect(usageCopy(["Morning AI", "Dev Daily", "Research", "Late edition"])).toBe("Used by Morning AI, Dev Daily and 2 more");
});

test("topic chips include only enabled topic connections", () => {
  const options = { sources: [ownedSource], topics: [topic, { ...topic, id: "disabled", name: "Disabled", enabled: false }, { ...topic, id: "unconnected", name: "Not connected" }], connections: [
    { source_id: ownedSource.id, topic_id: topic.id, version: 1, enabled: true, interval_minutes: 15 },
    { source_id: ownedSource.id, topic_id: "disabled", version: 1, enabled: true, interval_minutes: 15 },
    { source_id: ownedSource.id, topic_id: "unconnected", version: 1, enabled: false, interval_minutes: 15 },
    { source_id: "another", topic_id: "unconnected", version: 1, enabled: true, interval_minutes: 15 },
  ] } as StationOptions;
  expect(activeTopics(ownedSource, options)).toEqual(["AI"]);
});

const healthCases: { state: SourceCardState; label: string; variant: string; owned: string; catalog: string; action?: "topics" | "resume" }[] = [
  { state: "healthy", label: "Healthy", variant: "healthy", owned: "Checked 12 min ago", catalog: "Checked 12 min ago" },
  { state: "failing", label: "Failing", variant: "destructive", owned: "The feed address was not found. Last worked 12 min ago.", catalog: "Rill can't read it right now. Last worked 12 min ago." },
  { state: "waiting", label: "New", variant: "secondary", owned: "Waiting for a check with the new settings.", catalog: "Waiting for a check with the new settings." },
  { state: "checking", label: "Checking", variant: "secondary", owned: "Checking now.", catalog: "Checking now." },
  { state: "needs_topic", label: "Needs a topic", variant: "secondary", owned: "Choose a topic so Rill starts checking it.", catalog: "Not connected to a topic yet.", action: "topics" },
  { state: "paused", label: "Paused", variant: "outline", owned: "Rill doesn't check it while it's paused.", catalog: "Paused by Rill.", action: "resume" },
];
for (const entry of healthCases) for (const scope of ["owned", "catalog"] as const) test(`${scope} ${entry.state} health has plain copy`, () => {
  const view = healthView({ state: entry.state, last_success: lastSuccess, failure: "http_404" }, scope, now);
  expect(view).toMatchObject({ label: entry.label, variant: entry.variant, detail: entry[scope] });
  if (scope === "owned" && entry.action) expect(view.action).toBe(entry.action);
  expect(JSON.stringify(view)).not.toContain("http_404");
});

test("new and never-working sources explain the missing check", () => {
  expect(healthView({ state: "waiting" }, "owned", now).detail).toBe("Waiting for its first check.");
  expect(healthView({ state: "failing", failure: "raw_private_diagnostic" }, "owned", now).detail).toContain("It hasn't worked yet.");
  expect(JSON.stringify(healthView({ state: "failing", failure: "raw_private_diagnostic" }, "owned", now))).not.toContain("raw_private_diagnostic");
});

async function stateFixture(page: Page, theme: "light" | "dark" = "light") {
  const state = await fixture(page, { sourceUI: true, sourceRows: healthCases.length, theme });
  const checkedAt = new Date(Date.now() - 12 * 60_000).toISOString();
  const newestAt = new Date(Date.now() - 2 * 3_600_000).toISOString();
  const quietAt = new Date(Date.now() - 8 * 86_400_000).toISOString();
  healthCases.forEach((entry, index) => {
    const row = state.sourceRows[index + 1];
    row.name = `${index + 1} ${entry.label} fixture`;
    row.enabled = entry.state !== "paused";
    if (entry.state === "healthy") row.fuller_evidence = { enabled: true, allowed_hosts: ["owned.fixture.example"], permission_note: "Fictional permission for the local fixture." };
    state.activity[row.id] = {
      health: { state: entry.state, ...(entry.state === "waiting" || entry.state === "needs_topic" ? {} : { last_success: entry.state === "failing" ? quietAt : checkedAt }), ...(entry.state === "failing" ? { failure: "http_404" } : {}) },
      items_7d: entry.state === "healthy" ? 84 : entry.state === "checking" ? 3 : 0,
      ...(entry.state === "healthy" || entry.state === "failing" ? { latest_at: entry.state === "failing" ? quietAt : newestAt, recent: [{ title: `Stored fictional article from ${row.name}`, url: `https://stored.fixture.example/article-${index}`, published_at: entry.state === "failing" ? quietAt : newestAt }] } : {}),
    };
    if (entry.state !== "needs_topic") state.sourceConnections.push({ source_id: row.id, topic_id: topic.id, version: 1, enabled: true, interval_minutes: 15 });
  });
  // The catalog deliberately carries an address to catch accidental disclosure by cards.
  state.sourceRows[0].url = "https://catalog-private.fixture.example/feed.xml";
  state.activity[source.id] = { health: { state: "healthy", last_success: checkedAt }, items_7d: 84, latest_at: newestAt, recent: [{ title: "Stored catalog article", url: "https://stored.fixture.example/catalog-article", published_at: newestAt }] };
  state.sourceConnections.push({ source_id: source.id, topic_id: topic.id, version: 1, enabled: true, interval_minutes: 15 });
  for (const [suffix, name, cardState] of [["new", "Bayline Post", "waiting"], ["paused", "Harbor Ledger", "paused"]] as const) {
    const row: SourceConfig = { ...source, id: `catalog-${suffix}`, name, kind: suffix === "paused" ? "website" : "rss", url: `https://catalog-private.fixture.example/${suffix}`, categories: ["Research"], enabled: cardState !== "paused", scope: "catalog", owned: false, can_edit: false };
    state.sourceRows.push(row); state.activity[row.id] = { health: { state: cardState }, items_7d: 0, recent: [] };
  }
  return state;
}

test("owned and catalog cards render all health states without private diagnostics", async ({ page }) => {
  const state = await stateFixture(page);
  state.owner.source_ids = null;
  await visitSources(page);
  await expect(page.getByRole("heading", { name: "Your sources", level: 2 })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Shared catalog", level: 2 })).toBeVisible();
  for (const entry of healthCases) {
    const row = state.sourceRows.find(source => source.name.endsWith(`${entry.label} fixture`))!;
    const article = card(page, row.name);
    await expect(article.getByText(entry.label, { exact: true })).toBeVisible();
    const detail = entry.state === "waiting" ? "Waiting for its first check." : entry.owned;
    if (entry.state === "healthy") await expect(article).toContainText("Checked");
    else if (entry.state === "failing") await expect(article).toContainText("The feed address was not found. Last worked");
    else await expect(article).toContainText(detail);
    await expect(article).toContainText(entry.state === "healthy" ? "Full article" : "Summaries only");
    await expect(article.getByRole("button", { name: `Preview ${row.name}`, exact: true })).toBeVisible();
  }
  await expect(card(page, "1 Healthy fixture")).toContainText("About 12 a day");
  await expect(card(page, "1 Healthy fixture").locator(".catalog-tags")).toContainText("AI");
  await expect(card(page, "1 Healthy fixture")).toContainText("Used by Fixture Creator Desk");
  await expect(card(page, "6 Paused fixture")).toHaveClass(/catalog-paused/);
  await expect(card(page, "6 Paused fixture")).toContainText("Not used by a station yet");
  await expect(card(page, source.name)).toContainText("Healthy");
  await expect(card(page, source.name).getByRole("button")).toHaveCount(1);
  await expect(page.locator("body")).not.toContainText("http_404");
  await expect(page.locator("body")).not.toContainText("catalog-private.fixture.example");
  noProduction(state);
});

test("adding a source continues into focused topic selection in the same dialog", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await visitSources(page); await addRSS(page);
  const dialog = page.getByRole("dialog", { name: `Choose topics for ${sourceName}`, exact: true });
  await expect(page.getByRole("dialog")).toHaveCount(1);
  await expect(dialog).toContainText("Saved. Rill checks a source only for the topics you connect it to.");
  await expect(dialog.getByRole("checkbox", { name: "AI", exact: true })).toBeFocused();
  await dialog.getByRole("checkbox", { name: "AI", exact: true }).check();
  await dialog.getByRole("button", { name: "Save connections", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(card(page, sourceName).getByText("New", { exact: true })).toBeVisible();
  await expect(card(page, sourceName).locator(".catalog-tags")).toContainText("AI");
  expect(state.sourceSaves).toHaveLength(1);
  expect(state.sourceSaves[0]).toMatchObject({ id: "", version: 0, name: sourceName, url: "https://owned.fixture.example/rss.xml", kind: "rss", access: "public", enabled: true });
  expect(state.sourceSaves[0]).not.toHaveProperty("owner_id");
  expect(state.connectionSaves).toHaveLength(1);
  expect(state.connectionSaves[0].body).toMatchObject({ version: 0, interval_minutes: 15, enabled: true });
  noProduction(state);
});

test("abandoning topic selection leaves a saved source with a choose-topics action", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await visitSources(page); await addRSS(page); await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const article = card(page, sourceName);
  await expect(article.getByText("Needs a topic", { exact: true })).toBeVisible();
  await article.getByRole("button", { name: `Choose topics for ${sourceName}`, exact: true }).click();
  await expect(page.getByRole("dialog", { name: `Topics for ${sourceName}`, exact: true })).toBeVisible();
  expect(state.sourceSaves).toHaveLength(1); expect(state.connectionSaves).toEqual([]); noProduction(state);
});

test("pause and resume keep cards in place and send the current source version", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 2 });
  await visitSources(page);
  const headings = page.getByRole("region", { name: "Your sources", exact: true }).getByRole("heading", { level: 3 });
  await expect(headings).toHaveText(["Private fixture feed 1", "Private fixture feed 2"]);
  const names = await headings.allTextContents();
  const article = card(page, "Private fixture feed 1");
  await article.getByRole("button", { name: "Pause Private fixture feed 1", exact: true }).click();
  await expect(article).toHaveClass(/catalog-paused/); await expect(article.getByText("Paused", { exact: true })).toBeVisible();
  await expect(page.locator(".owned-sources > [role=status]")).toContainText("Private fixture feed 1 paused.");
  await article.getByRole("button", { name: "Resume Private fixture feed 1", exact: true }).click();
  await expect(article).not.toHaveClass(/catalog-paused/);
  await expect(page.locator(".owned-sources > [role=status]")).toContainText("Private fixture feed 1 resumed.");
  expect(state.sourceSaves.map(body => ({ enabled: body.enabled, version: body.version }))).toEqual([{ enabled: false, version: 1 }, { enabled: true, version: 2 }]);
  expect(await page.getByRole("region", { name: "Your sources", exact: true }).getByRole("heading", { level: 3 }).allTextContents()).toEqual(names);
  noProduction(state);
});

for (const mutation of ["pause", "address change"] as const) test(`${mutation} clears source health and rejects activity from before the save`, async ({ page }) => {
  await page.clock.install();
  const previous = activity({ state: "healthy", last_success: stamp }, {
    source_id: "owned-source-1", items_7d: 7,
    recent: [{ title: "Stored article from the previous settings", url: "https://stored.fixture.example/old-article", published_at: stamp }],
  });
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, activity: { [previous.source_id]: previous } });
  await visitSources(page);
  // Inspect the card while the accepted edit still has its modal open.
  const article = page.locator(".owned-sources .source-card");
  await expect(article).toHaveCount(1);
  await expect(article.getByText("Healthy", { exact: true })).toBeVisible();
  await expect(article).toContainText(previous.recent[0].title);

  const pending: Route[] = [];
  let optionsReload: Route | undefined;
  await page.route("**/v1/sources/activity", route => { pending.push(route); });
  await page.route("**/v1/sources/options", route => { optionsReload = route; });
  await page.clock.fastForward(ACTIVITY_POLL_TICK_MS);
  await expect.poll(() => pending.length).toBe(1);

  if (mutation === "pause") await article.getByRole("button", { name: "Pause Private fixture feed 1", exact: true }).click();
  else {
    await article.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
    const editor = page.getByRole("dialog", { name: "Edit Private fixture feed 1", exact: true });
    await editor.getByLabel("Source address", { exact: true }).fill("https://replacement.fixture.example/feed.xml");
    await editor.getByRole("button", { name: "Save source", exact: true }).click();
  }
  await expect.poll(() => !!optionsReload).toBe(true);
  await expect(article.getByText("Healthy", { exact: true })).toHaveCount(0);
  await expect(article.locator(".source-card-volume")).toHaveCount(0);
  await expect(article).not.toContainText(previous.recent[0].title);

  await optionsReload!.fallback();
  if (mutation === "pause") await expect(article.getByRole("button", { name: "Resume Private fixture feed 1", exact: true })).toBeEnabled();
  else await expect(article).toContainText("replacement.fixture.example");
  await expect.poll(() => pending.length).toBe(2);
  const fresh = activity({ state: mutation === "pause" ? "paused" : "waiting" }, { source_id: previous.source_id });
  await pending[1].fulfill({ json: { sources: [fresh] } });
  const label = mutation === "pause" ? "Paused" : "New";
  await expect(article.getByText(label, { exact: true })).toBeVisible();

  // Deliver the old poll last, after the replacement activity is already visible.
  await pending[0].fulfill({ json: { sources: [previous] } });
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  await expect(article.getByText(label, { exact: true })).toBeVisible();
  await expect(article.getByText("Healthy", { exact: true })).toHaveCount(0);
  await expect(article).not.toContainText(previous.recent[0].title);
  expect(state.sourceSaves).toHaveLength(1); noProduction(state);
});

test("the active-source limit describes both add and resume controls", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 11 });
  state.sourceRows.find(row => row.id === "owned-source-11")!.enabled = false;
  await visitSources(page);
  const line = page.getByText("All 10 active-source slots are in use; pause a source to add another.", { exact: true });
  await expect(line).toBeVisible();
  const add = page.getByRole("button", { name: "Add source", exact: true }), resume = page.getByRole("button", { name: "Resume Private fixture feed 11", exact: true });
  await expect(add).toBeDisabled(); await expect(resume).toBeDisabled();
  const limitID = await line.getAttribute("id"); expect(limitID).toBeTruthy();
  await expect(add).toHaveAttribute("aria-describedby", limitID!); await expect(resume).toHaveAttribute("aria-describedby", limitID!);
  noProduction(state);
});

for (const failure of [
  { status: 400, code: "source_limit", serverMessage: "The active source limit was reached in another window.", copy: "The active source limit was reached in another window." },
  { status: 409, code: "settings_changed", serverMessage: "Internal conflict diagnostic.", copy: "This source changed elsewhere. Reload the page and try again." },
]) test(`card pause explains ${failure.code} without losing the card`, async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await page.route("**/v1/sources/owned-source-1", route => route.fulfill({ status: failure.status, json: { error: failure.code, message: failure.serverMessage } }));
  await visitSources(page);
  await card(page, "Private fixture feed 1").getByRole("button", { name: "Pause Private fixture feed 1", exact: true }).click();
  await expectErrorMessage(page.getByRole("alert"), failure.copy);
  await expect(card(page, "Private fixture feed 1")).toBeVisible(); noProduction(state);
});

test("card preview uses stored items and returns keyboard focus without live fetching", async ({ page }) => {
  const recent = [0, 1, 2, 3, 4].map(index => ({ title: `Stored fictional article ${index + 1}`, url: `https://stored.fixture.example/article-${index + 1}`, published_at: new Date(now - index * 3_600_000).toISOString() }));
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, activity: { "owned-source-1": { recent, latest_at: recent[0].published_at } } });
  await visitSources(page);
  const trigger = card(page, "Private fixture feed 1").getByRole("button", { name: "Preview Private fixture feed 1", exact: true });
  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "Recent from Private fixture feed 1", exact: true });
  await expect(dialog).toContainText("The newest items Rill has read from this source in the last 30 days.");
  await expect(dialog.getByRole("listitem")).toHaveCount(recent.length);
  for (const item of recent) {
    const link = dialog.getByRole("link", { name: item.title, exact: true });
    await expect(link).toHaveAttribute("href", item.url); await expect(link).toHaveAttribute("target", "_blank"); await expect(link).toHaveAttribute("rel", /noreferrer/);
    await expect(link.locator("xpath=../..")).toContainText(dayLabel(item.published_at)); await expect(link.locator("xpath=../..")).toContainText(timeOfDay(item.published_at));
  }
  await page.keyboard.press("Escape"); await expect(dialog).toHaveCount(0); await expect(trigger).toBeFocused();
  expect(state.requests.filter(request => ["/v1/sources/preview", "/v1/admin/feed-preview"].includes(request.path))).toEqual([]); noProduction(state);
});

test("empty stored previews explain the owner-only live check", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await visitSources(page); await card(page, "Private fixture feed 1").getByRole("button", { name: "Preview Private fixture feed 1", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("Nothing read in the last 30 days. Use Edit, then Preview, to check the address now.");
  await page.keyboard.press("Escape"); await card(page, source.name).getByRole("button", { name: `Preview ${source.name}`, exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("Nothing read in the last 30 days.");
  await expect(page.getByRole("dialog")).not.toContainText("Use Edit"); noProduction(state);
});

test("an older server keeps card names and actions with one quiet status line", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, activity: "fail" });
  await visitSources(page);
  await expect(card(page, "Private fixture feed 1").getByRole("button", { name: "Pause Private fixture feed 1", exact: true })).toBeVisible();
  await expect(card(page, source.name).getByRole("button", { name: `Preview ${source.name}`, exact: true })).toBeVisible();
  const quiet = page.getByRole("status").filter({ hasText: "Source status isn't available right now." });
  await expect(quiet).toHaveCount(1, { timeout: SOURCE_CARD_STARTUP_TIMEOUT_MS }); await expect(quiet).toBeVisible();
  await expect(card(page, "Private fixture feed 1")).not.toContainText("About");
  await page.waitForTimeout(ACTIVITY_ERROR_OBSERVATION_MS);
  expect(state.activityRequests).toBeGreaterThan(0); expect(state.activityRequests).toBeLessThanOrEqual(2); noProduction(state);
});

test("activity polling updates an existing card after its first successful check", async ({ page }) => {
  await page.clock.install();
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, activity: { "owned-source-1": { health: { state: "waiting" } } } });
  await visitSources(page);
  const article = card(page, "Private fixture feed 1"); await expect(article.getByText("New", { exact: true })).toBeVisible();
  state.activity["owned-source-1"] = { health: { state: "healthy", last_success: new Date().toISOString() }, items_7d: 7 };
  await page.clock.fastForward(ACTIVITY_POLL_TICK_MS);
  await expect(article.getByText("Healthy", { exact: true })).toBeVisible(); expect(state.activityRequests).toBe(2); noProduction(state);
});

test("activity polling skips background tabs until the next visible tick", async ({ page }) => {
  await page.clock.install();
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await visitSources(page); await expect(card(page, "Private fixture feed 1").getByText("Healthy", { exact: true })).toBeVisible();
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: true }));
  await page.clock.fastForward(ACTIVITY_POLL_TICK_MS); expect(state.activityRequests).toBe(1);
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: false }));
  await page.clock.fastForward(ACTIVITY_POLL_TICK_MS);
  await expect.poll(() => state.activityRequests).toBe(2); noProduction(state);
});

test("Studio uses the same cards and selects a new source in its station checklist", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await visitSources(page, "/stations/creator-desk/studio/sources");
  await expect(card(page, "Private fixture feed 1")).toHaveClass(/source-card/);
  await expect(card(page, "Private fixture feed 1")).not.toContainText("Used by");
  await addRSS(page);
  const topics = page.getByRole("dialog", { name: `Choose topics for ${sourceName}`, exact: true });
  await topics.getByRole("checkbox", { name: "AI", exact: true }).check(); await topics.getByRole("button", { name: "Save connections", exact: true }).click();
  await expect(topics).toHaveCount(0);
  await expect(page.locator(".station-source-group").getByRole("checkbox", { name: sourceName, exact: false })).toBeChecked();
  await page.getByRole("button", { name: "Save topics & sources", exact: true }).click();
  await expect.poll(() => state.scopes.length).toBe(1);
  expect(state.scopes[0].source_ids).toEqual([source.id, "owned-source-2"]); expect(state.sourceSaves).toHaveLength(1); noProduction(state);
});

test("keyboard order stays within each card before moving to the next", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 2 });
  await visitSources(page);
  const first = card(page, "Private fixture feed 1"), second = card(page, "Private fixture feed 2");
  await first.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).focus();
  for (const [article, name] of [[first, "Preview Private fixture feed 1"], [first, "Topics for Private fixture feed 1"], [first, "Pause Private fixture feed 1"], [second, "Edit Private fixture feed 2 source"]] as const) {
    await page.keyboard.press("Tab"); await expect(article.getByRole("button", { name, exact: true })).toBeFocused();
  }
  await page.keyboard.press("Enter"); await expect(page.getByRole("dialog", { name: "Edit Private fixture feed 2", exact: true })).toBeVisible();
  await page.keyboard.press("Escape"); await expect(second.getByRole("button", { name: "Edit Private fixture feed 2 source", exact: true })).toBeFocused(); noProduction(state);
});

const layouts = [
  { name: "desktop-light", width: 1440, height: 950, theme: "light" },
  { name: "desktop-dark", width: 1440, height: 950, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
] as const;

async function capture(page: Page, name: string, layout: typeof layouts[number]) {
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  const dialog = page.getByRole("dialog");
  if (await dialog.count()) expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
  if (process.env.FINALFM_SOURCE_GRID_CAPTURE_DIR) {
    await mkdir(process.env.FINALFM_SOURCE_GRID_CAPTURE_DIR, { recursive: true });
    await page.screenshot({ path: join(process.env.FINALFM_SOURCE_GRID_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" });
  }
}

for (const layout of layouts) test(`source grid, dialogs and Studio fit ${layout.name}`, async ({ page }) => {
  test.setTimeout(SOURCE_CARD_CAPTURE_TIMEOUT_MS);
  await page.setViewportSize(layout);
  const state = await stateFixture(page, layout.theme);
  await visitSources(page);
  await expect(card(page, "1 Healthy fixture").getByText("Healthy", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Add source", exact: true })).toHaveCount(1);
  for (const name of ["Your sources", "Shared catalog"]) {
    const columns = await page.getByRole("region", { name, exact: true }).locator(".station-grid").evaluate(element => getComputedStyle(element).gridTemplateColumns.split(/\s+/).length);
    expect(columns).toBe(layout.width > 700 ? 3 : 1);
  }
  await capture(page, "sources-grid", layout);
  const last = card(page, "Harbor Ledger"); await last.scrollIntoViewIfNeeded();
  const box = await last.boundingBox(), player = await page.getByRole("contentinfo", { name: "Persistent player", exact: true }).boundingBox();
  expect(box).not.toBeNull(); expect(player).not.toBeNull(); expect(box!.y + box!.height).toBeLessThanOrEqual(player!.y);
  await capture(page, "sources-grid-end", layout);
  await card(page, "1 Healthy fixture").getByRole("button", { name: "Preview 1 Healthy fixture", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Recent from 1 Healthy fixture", exact: true })).toBeVisible();
  await capture(page, "sources-preview", layout); await page.keyboard.press("Escape");
  const removedIDs = new Set(state.sourceRows.splice(1, healthCases.length).map(source => source.id));
  state.sourceConnections.splice(0, state.sourceConnections.length, ...state.sourceConnections.filter(connection => !removedIDs.has(connection.source_id)));
  for (const id of removedIDs) delete state.activity[id];
  await page.reload(); await sourcesReady(page); await expect(page.getByText("No sources of your own yet", { exact: true })).toBeVisible();
  await capture(page, "sources-empty", layout);
  await addRSS(page);
  await expect(page.getByRole("dialog").getByRole("checkbox", { name: "AI", exact: true })).not.toBeChecked();
  await capture(page, "sources-add-topics", layout); await page.keyboard.press("Escape");
  await expect(card(page, sourceName).getByText("Needs a topic", { exact: true })).toBeVisible();
  await visitSources(page, "/stations/creator-desk/studio/sources");
  await expect(card(page, sourceName)).toBeVisible(); await card(page, sourceName).scrollIntoViewIfNeeded();
  await capture(page, "studio-source-cards", layout); noProduction(state);
});
