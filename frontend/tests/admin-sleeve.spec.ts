import { expect, test, type Page } from "@playwright/test";
import { fictionalSponsor, systemFixture } from "./fixtures/system-settings";
import { routePipeline } from "./fixtures/admin-pipeline";
import type { AdvertisingSettings, GoogleAdConfig } from "../src/lib/advertising-api";

// Fictional placements: no Google script loads on admin pages and no request leaves the fixture.
const tag = "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast";
const google = (audio: boolean, slot = "1234567890"): GoogleAdConfig => ({ audio_enabled: audio, display_enabled: !!slot, audio_tag_url: tag, display_client: "ca-pub-0000000000000000", display_slot: slot });
const schedule = (enabled: boolean, house: string | null, placements?: GoogleAdConfig): Partial<AdvertisingSettings> => ({
  basis: "audible_time", enabled, house_creative_id: house, google: placements,
  tiers: { free: { ad_free: false, interval: 1_200_000 }, creator: { ad_free: false, interval: 2_100_000 }, studio: { ad_free: true, interval: null } },
});
const status = (page: Page) => page.getByRole("region", { name: "Advertising status", exact: true });
const row = (page: Page, name: string) => status(page).locator("div[data-state]").filter({ hasText: name });
async function openAdvertising(page: Page) {
  await page.goto("/admin/advertising");
  // Allow the lazy administrator module to mount before exercising its controls.
  await expect(page.getByRole("radiogroup", { name: "Count by", exact: true })).toBeVisible({ timeout: 30_000 });
}

test("the advertising status card answers from saved values, not unsaved edits", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await systemFixture(context);
  await openAdvertising(page);
  await expect(row(page, "Audio breaks")).toHaveAttribute("data-state", "off");
  await expect(row(page, "Audio breaks")).toContainText("Set a break schedule, then turn on Audio breaks.");
  await expect(row(page, "Display banner")).toContainText("Add a publisher ID and a display slot ID to turn it on.");
  await expect(status(page)).toContainText("Google approval and fill are confirmed in Google, not here.");
  await expect(page.getByRole("switch", { name: "Audio breaks", exact: true })).toBeDisabled();
  await expect(page.getByText("Needs a break schedule", { exact: true })).toBeVisible();
  await expect(page.getByRole("switch", { name: "Display banner while a station plays", exact: true })).toBeDisabled();

  // Unsaved edits mark the header and leave the status alone until saved; Discard restores them.
  await page.getByRole("radio", { name: "Stories heard", exact: true }).click();
  await page.getByLabel("Free ad interval", { exact: true }).fill("2"); await page.getByLabel("Creator ad interval", { exact: true }).fill("3");
  await expect(page.getByText("Unsaved changes", { exact: true })).toBeVisible();
  await expect(row(page, "Audio breaks")).toContainText("Set a break schedule");
  await page.getByRole("button", { name: "Discard", exact: true }).click();
  await expect(page.getByRole("radio", { name: "Stories heard", exact: true })).not.toBeChecked();
  await expect(page.getByText("Unsaved changes", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled();

  Object.assign(fixture.advertising, schedule(false, null, google(true, "")));
  await openAdvertising(page);
  await expect(row(page, "Audio breaks")).toHaveAttribute("data-state", "off");
  await expect(row(page, "Audio breaks")).toContainText("Turned off. Turn on Audio breaks to start them.");
  await expect(row(page, "Display banner")).toContainText("Add a display slot ID to turn it on.");
  await expect(page.getByText("Needs a display slot ID", { exact: true })).toBeVisible();

  Object.assign(fixture.advertising, schedule(true, null, { ...google(false), display_enabled: false }));
  await openAdvertising(page);
  await expect(row(page, "Audio breaks")).toContainText("On, but no sponsor spot is active, so breaks are skipped");
  await expect(row(page, "Display banner")).toContainText("Turned off. Turn on Display banner to show it.");

  Object.assign(fixture.advertising, schedule(true, null, google(true)));
  await openAdvertising(page);
  await expect(row(page, "Audio breaks")).toHaveAttribute("data-state", "on");
  await expect(row(page, "Audio breaks")).toContainText("On, but no sponsor spot is active, so breaks are skipped");
  fixture.sponsorSpots.push(fictionalSponsor()); await openAdvertising(page); await expect(row(page, "Audio breaks")).toContainText("1 active sponsor spot. Studio never hears ads.");
  await expect(row(page, "Display banner")).toHaveAttribute("data-state", "on");
  expect(fixture.adSaves).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("Google audio remains an optional foreground source and settings saves retire the legacy house choice", async ({ page, context }) => {
  const fixture = await systemFixture(context); Object.assign(fixture.advertising, schedule(true, "finalfm-house-card-v1", google(true)));
  await openAdvertising(page);
  const audio = page.getByRole("switch", { name: "Google audio", exact: true }); await expect(audio).toBeChecked();
  await expect(page.getByText("Breaks play a sponsor spot. With Google audio on, Google is tried first while the screen is on.", { exact: true })).toBeVisible();
  await audio.click(); await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "Advertising settings saved" })).toBeVisible();
  expect(fixture.adSaves[0]).toMatchObject({ house_creative_id: null, google: { ...google(true), audio_enabled: false }, enabled: true });
  await openAdvertising(page); await expect(audio).not.toBeChecked();
  await audio.click(); await page.getByRole("button", { name: "Save changes", exact: true }).click(); await expect.poll(() => fixture.adSaves.length).toBe(2);
  expect(fixture.adSaves[1]).toMatchObject({ house_creative_id: null, google: google(true) });
  await page.getByLabel("Audio ad tag", { exact: true }).fill(""); await expect(audio).toBeDisabled(); await expect(audio).not.toBeChecked();
  await expect(page.getByText("Needs an audio ad tag.", { exact: true })).toBeVisible(); await page.getByRole("button", { name: "Discard", exact: true }).click(); await expect(audio).toBeChecked();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

async function openPipeline(page: Page) {
  const writes: string[] = [], flows: string[] = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (path === "/v1/admin/pipeline/flow") flows.push(path);
    if (path.startsWith("/v1/") && !["GET", "HEAD"].includes(request.method()) && !/\/(selection|sessions)\b/.test(path)) writes.push(`${request.method()} ${path}`);
  });
  await page.goto("/admin/pipeline");
  await expect(page.getByRole("heading", { name: "Pipeline", exact: true })).toBeVisible();
  return { writes, flows };
}

test("Pipeline lists what needs attention with where to fix it, and the last 24 hours", async ({ page, context }) => {
  const fixture = await systemFixture(context);
  await routePipeline(page, "problems");
  const { writes, flows } = await openPipeline(page);
  await expect(page.locator(".pipeline-health")).toContainText("Needs attention:");
  await expect(page.locator(".pipeline-health")).toContainText("1 source is failing and 1 conversation didn’t finish.");
  const attention = page.getByRole("region", { name: "Needs you", exact: true });
  await expect(attention.getByRole("listitem")).toHaveCount(2);
  await expect(attention).toContainText("Bayline Post is failing");
  await expect(attention).toContainText("the feed address was not found.");
  await expect(attention).toContainText("The conversation for “Harbor bridge inspection finds worn cables” didn’t finish.");

  const flow = page.getByRole("list", { name: "Last 24 hours", exact: true });
  await expect(flow.getByRole("listitem")).toHaveText(["Checked 3 of 4 sources", "Found 22 new or updated articles", "Updated 4 stories", "Wrote 2 conversations", "1 conversation didn’t finish"]);
  expect(flows.length).toBeGreaterThan(0);

  await attention.getByRole("button", { name: "Edit source", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("heading", { name: "Bayline Post source", exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Close", exact: true }).click(); await expect(dialog).toHaveCount(0);

  await attention.getByRole("button", { name: "Open story", exact: true }).click();
  await expect(dialog.getByRole("heading", { name: "Harbor bridge inspection finds worn cables", exact: true })).toBeVisible();
  for (const step of ["Found in 2 articles", "Updated once", "No conversation written yet", "Not in a recent station queue"]) await expect(dialog.getByRole("heading", { name: step, exact: true })).toBeVisible();
  await expect(dialog).toContainText("No conversation written yet");
  await dialog.getByRole("button", { name: "Close", exact: true }).click();

  // The activity log stays collapsed with its filter until opened.
  const log = page.getByRole("log");
  await expect(log).toBeHidden();
  await page.getByText("Activity log", { exact: true }).click();
  await page.getByRole("combobox", { name: "Filter pipeline activity", exact: true }).selectOption("errors");
  await expect(log.getByRole("button")).toHaveCount(1); await expect(log).toContainText("Bayline Post: the feed address was not found.");
  expect(writes).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("a healthy Pipeline says nothing needs attention and traces a story to its shows", async ({ page, context }) => {
  const fixture = await systemFixture(context);
  await routePipeline(page, "healthy");
  const { writes } = await openPipeline(page);
  await expect(page.locator(".pipeline-health")).toContainText("Working: 3 conversations written in the last 24 hours");
  const attention = page.getByRole("region", { name: "Needs you", exact: true });
  await expect(attention).toContainText("Nothing needs attention.");
  await expect(page.getByRole("list", { name: "Last 24 hours", exact: true }).getByRole("listitem").first()).toHaveText("Checked 4 of 4 sources");

  const trace = page.getByRole("region", { name: "How a story was made", exact: true });
  await trace.getByRole("textbox", { name: "Find a story in admin", exact: true }).fill("tidal");
  await expect(trace.getByRole("button")).toHaveCount(1);
  await trace.getByRole("button", { name: /Tidal power pilot doubles its output/ }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.locator(".trace-step").filter({ hasText: "Added to the station queue" })).toContainText("Queued for The AI Signal");
  await expect(dialog.locator(".trace-step").filter({ hasText: "1 conversation written" }).locator(".trace-step-head")).toContainText("1 conversation written");
  await trace.page().keyboard.press("Escape");
  await trace.getByRole("textbox", { name: "Find a story in admin", exact: true }).fill("no such story");
  await expect(trace).toContainText("No story matches that search.");
  expect(writes).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});
