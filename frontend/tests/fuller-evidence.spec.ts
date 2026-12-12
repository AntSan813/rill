import { expect, test } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixture, noProduction, openSources, openStudio, stamp } from "./fixtures/creator";

for (const mobile of [false, true]) test(`article capture uses one switch with editable hosts on ${mobile ? "mobile" : "desktop"}`, async ({ page }) => {
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 950 });
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, theme: mobile ? "dark" : "light" }); await page.goto("/"); await openSources(page);
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Edit Private fixture feed 1", exact: true });
  await expect(editor.getByRole("switch", { name: "Use full articles", exact: true })).not.toBeChecked();
  await expect(editor.getByLabel("Permission basis", { exact: true })).toHaveCount(0);
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("owned.fixture.example");
  await editor.getByLabel("Permission basis", { exact: true }).fill("Fictional fixture: the publisher permits these local test captures.");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await expect(editor.getByRole("button", { name: "Preview", exact: true })).toBeEnabled();
  if (process.env.CAPTURE_CREATOR_GENERATION) { const folder = join(process.cwd(), "..", "docs", "mockups", "creator-generation"); await mkdir(folder, { recursive: true }); await editor.getByRole("button", { name: "Save source", exact: true }).scrollIntoViewIfNeeded(); await page.screenshot({ path: join(folder, `source-evidence-${mobile ? "mobile-dark" : "desktop-light"}.png`), fullPage: true, animations: "disabled" }); }
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ version: 1, fuller_evidence: { enabled: true, allowed_hosts: ["owned.fixture.example"], permission_note: "Fictional fixture: the publisher permits these local test captures." } });
  expect(state.generationRequests).toEqual([]); noProduction(state);
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
});

test("preserved article text and RSS fallback remain truthful safe readbacks", async ({ page }) => {
  const state = await fixture(page, { seedPublications: 1 });
  state.publications[0].segment.sources = [
    { ...state.oldSource, fuller_evidence: { status: "acquired", acquired_at: stamp, extractor: "html-main-v1", text: "Exact saved article text. <script>window.captureRan = true</script>\nThis is fictional evidence, not a verified claim.", content_sha256: "a".repeat(64), text_sha256: "b".repeat(64), truncated: true } },
    { ...state.oldSource, id: "evidence-fallback", title: "Fictional fallback report", fuller_evidence: { status: "not_permitted", checked_at: stamp, failure_code: "host_not_permitted" } },
    { ...state.oldSource, id: "in-feed-evidence", title: "Fictional full feed report", fuller_evidence: { status: "in_feed", acquired_at: stamp, extractor: "feed-text-v1", text: "Full fictional feed content stays separate from the short summary." } },
  ];
  await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Read publication Fictional programme one", exact: true }).click();
  const view = page.getByRole("dialog", { name: "Published segment", exact: true });
  await view.getByText("Captured article text · Bounded excerpt", { exact: true }).click();
  await expect(view.getByText("Exact saved article text.", { exact: false })).toBeVisible();
  await expect(view.getByText("RSS fallback · Article capture was not permitted.", { exact: true })).toBeVisible();
  await view.getByText("Full article from feed", { exact: true }).click();
  await expect(view.getByText("Full fictional feed content stays separate from the short summary.", { exact: true })).toBeVisible();
  await expect(view.locator(".fuller-evidence-readback script, .fuller-evidence-readback img")).toHaveCount(0);
  expect(await page.evaluate(() => (window as typeof window & { captureRan?: boolean }).captureRan)).toBeUndefined();
  expect(state.requests.some(value => /admin\/reports|sources\/.+\/fetch/.test(value.path))).toBe(false); noProduction(state);
});

test("API credentials default to publishing and generation requires an explicit opt-in", async ({ page }) => {
  const state = await fixture(page); await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  const panel = page.getByRole("dialog", { name: "Station pipeline", exact: true });
  await expect(panel.getByRole("checkbox", { name: "Allow segment generation", exact: false })).not.toBeChecked();
  await panel.getByLabel("Credential name", { exact: true }).fill("Publishing fixture"); await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  await expect(panel.getByRole("region", { name: "New API credential", exact: true })).toBeVisible();
  expect(state.tokens[0].allow_generation).toBe(false);
  await panel.getByRole("button", { name: "Hide credential", exact: true }).click();
  await panel.getByLabel("Credential name", { exact: true }).fill("Generation fixture"); await panel.getByRole("checkbox", { name: "Allow segment generation", exact: false }).check();
  await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  await expect(panel.getByText("Generation allowed", { exact: false })).toBeVisible(); expect(state.tokens[0].allow_generation).toBe(true);
  const issues = state.requests.filter(value => value.path.endsWith("/creator-tokens") && value.method === "POST");
  expect(issues.map(value => (value.body as { allow_generation: boolean }).allow_generation)).toEqual([false, true]); expect(state.generationRequests).toEqual([]); noProduction(state);
});

for (const mobile of [false, true]) test(`article AMP variant is explicit and keeps normal as default on ${mobile ? "mobile" : "desktop"}`, async ({ page }) => {
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 950 });
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  await page.goto("/"); await openSources(page);
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Edit Private fixture feed 1", exact: true });
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  const variant = editor.getByLabel("Article variant", { exact: true });
  await expect(variant).toHaveText("Normal article");
  await expect(variant).toHaveAccessibleDescription(/Citations keep the normal article URL/);
  await variant.click(); await page.getByRole("option", { name: "AMP", exact: true }).click();
  await expect(variant).toHaveText("AMP");
  if (process.env.FEED_FIX_SCREENSHOTS) await page.screenshot({ path: join(process.env.FEED_FIX_SCREENSHOTS, `variant-${mobile ? "mobile" : "desktop"}.png`) });
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ fuller_evidence: { article_variant: "amp" } });
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  await expect(variant).toHaveText("AMP");
  await variant.click(); await page.getByRole("option", { name: "Normal article", exact: true }).click();
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[1].fuller_evidence).not.toHaveProperty("article_variant");
  expect(state.generationRequests).toEqual([]); noProduction(state);
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});
