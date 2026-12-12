import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { aiOperationsFixture } from "./fixtures/ai-operations";

const operations = (page: Page) => page.getByRole("region", { name: "Operations", exact: true });
const trigger = (page: Page, label: string) => page.getByRole("combobox", { name: `${label} model`, exact: true });
const row = (page: Page, role: string) => operations(page).locator(`[data-role="${role}"]`);
const editor = (page: Page, label = "Writer") => page.getByRole("textbox", { name: `${label} additional instructions`, exact: true });
const prompt = (page: Page) => page.getByRole("dialog", { name: "Writer instructions", exact: true });
const providers = (page: Page) => page.getByRole("region", { name: "Providers", exact: true });
async function closePrompt(page: Page) { await prompt(page).getByRole("button", { name: "Close", exact: true }).click(); await expect(prompt(page)).toHaveCount(0); }
async function capture(page: Page, name: string) {
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  const destination = process.env.FINALFM_AI_UX_CAPTURE_DIR;
  if (destination) { await mkdir(destination, { recursive: true }); await page.screenshot({ path: join(destination, `${name}.png`), animations: "disabled" }); }
}

async function withinViewport(page: Page, element: Locator, abovePlayer = true) {
  await expect(element).toBeVisible();
  await expect.poll(async () => element.evaluate((node, limitToPlayer) => {
    const box = node.getBoundingClientRect();
    const player = document.querySelector(".persistent-player")?.getBoundingClientRect();
    const nav = document.querySelector(".mobile-nav")?.getBoundingClientRect();
    const bottom = Math.min(innerHeight, ...[player, nav].filter(rect => rect && rect.height > 0).map(rect => rect!.top));
    return { fits: box.left >= 7 && box.right <= innerWidth - 7 && box.top >= 7 && box.bottom <= (limitToPlayer ? bottom - 7 : innerHeight - 7), box: { left: box.left, right: box.right, top: box.top, bottom: box.bottom }, limit: bottom, availableHeight: getComputedStyle(node).getPropertyValue("--radix-popover-content-available-height"), side: node.getAttribute("data-side") };
  }, abovePlayer)).toMatchObject({ fits: true });
}

const viewports = [
  { name: "desktop-light", width: 1440, height: 1000, theme: "light" as const },
  { name: "desktop-dark", width: 1440, height: 1000, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
];

test("compact operations expose the default, resolved models, clear buttons and customization badges", async ({ page, context }) => {
  const data = await aiOperationsFixture(context);
  data.models.settings.roles!.writer!.additional_instructions = "Use a concrete example.";
  data.models.settings.roles!.writer!.retries = { max_attempts: 4 };
  await page.goto("/admin/ai");
  await expect(trigger(page, "Default text")).toBeVisible();
  expect(await trigger(page, "Default text").evaluate(node => !node.closest("details"))).toBe(true);
  await expect(trigger(page, "Writer")).toHaveText("Same as default · Gemini · Fixture writer");
  await expect(row(page, "writer").getByRole("button", { name: "Writer instructions", exact: true })).toContainText("Customized");
  await expect(row(page, "writer").getByRole("button", { name: "Writer retries", exact: true })).toContainText("Customized");
  await expect(row(page, "writer")).toContainText("Spent this week $1.25");
  await expect(row(page, "writer").locator(".system-ai-meta")).toContainText("$0.1 in · $0.2 out / 1M tokens");
  await expect(row(page, "writer").locator(".system-ai-meta > span")).toHaveCSS("white-space", "nowrap");
  await expect(row(page, "writer")).not.toContainText("unknown cost");
  await row(page, "writer").getByRole("button", { name: "Writer retries", exact: true }).click();
  await expect(page.getByLabel("Writer maximum attempts", { exact: true })).toBeVisible();
  const fields = await row(page, "writer").locator(".system-ai-retry-fields").boundingBox(); expect(fields!.width).toBeGreaterThan(350);
  expect((await page.getByLabel("Writer maximum attempts", { exact: true }).boundingBox())!.y).toBe((await page.getByLabel("Writer request timeout", { exact: true }).boundingBox())!.y);
});

test("prompt drafts survive close, show exact template joins, reset with confirmation, restore, discard and save through the existing path", async ({ page, context }) => {
  const data = await aiOperationsFixture(context);
  data.models.settings.roles!.writer!.additional_instructions = "Use clear examples.";
  data.models.settings.revision = 4;
  data.models.instruction_history = { writer: [{ revision: 2, at: "2026-10-14T10:20:00Z", actor_id: "other-admin", actor_label: "Nightjar", additional_instructions: "Lead with evidence." }, { revision: 3, at: "2026-10-15T08:00:00Z", actor_id: "local-admin", actor_label: "Local administrator", additional_instructions: "" }] };
  await page.goto("/admin/ai"); await page.getByLabel("Writer instructions", { exact: true }).click();
  await expect(prompt(page).getByRole("heading", { name: "Always applied", exact: true })).toBeVisible();
  await expect(editor(page)).toHaveAttribute("maxlength", "2000");
  const core = prompt(page).getByRole("region", { name: "Writer core instructions", exact: true });
  expect(await core.locator("p").count()).toBeGreaterThan(0); await expect(core.locator("li")).toHaveCount(3); await expect(core.locator("pre")).toHaveCount(0);
  await editor(page).fill("Explain the strongest concrete detail first.\nKeep uncertainty audible.");
  await expect(prompt(page)).toContainText("70 / 2,000 characters");
  const initialHeight = (await editor(page).boundingBox())!.height;
  await editor(page).fill(Array.from({ length: 20 }, (_, i) => `Line ${i + 1}: keep a useful detail.`).join("\n"));
  expect((await editor(page).boundingBox())!.height).toBeGreaterThan(initialHeight + 100);
  await editor(page).fill("  Keep this exact draft.\nSecond line.  ");
  await prompt(page).getByRole("button", { name: "Full prompt as sent", exact: true }).click();
  const definition = data.models.roles!.find(role => role.id === "writer")!;
  await expect.poll(() => prompt(page).getByLabel("Writer full prompt", { exact: true }).textContent()).toBe(definition.instruction_variants![0].core_instructions + definition.additional_instructions_prefix + "  Keep this exact draft.\nSecond line.  " + definition.additional_instructions_suffix);
  await expect(prompt(page)).toContainText("Station guidance and explanation limits are added for each job");
  expect(await prompt(page).getByLabel("Writer full prompt", { exact: true }).evaluate(node => node.isContentEditable)).toBe(false);
  await closePrompt(page); await expect(operations(page)).toContainText("Unsaved changes"); await expect(page.getByLabel("Writer instructions", { exact: true })).toBeFocused();
  await page.getByLabel("Writer instructions", { exact: true }).click(); await expect(editor(page)).toHaveValue("  Keep this exact draft.\nSecond line.  ");
  await prompt(page).getByRole("button", { name: "Reset to default", exact: true }).click(); await expect(editor(page)).toHaveValue("  Keep this exact draft.\nSecond line.  ");
  await prompt(page).getByRole("button", { name: "Keep instructions", exact: true }).click(); await expect(editor(page)).toHaveValue("  Keep this exact draft.\nSecond line.  ");
  await prompt(page).getByRole("button", { name: "Reset to default", exact: true }).click(); await prompt(page).getByRole("button", { name: "Clear instructions", exact: true }).click(); await expect(editor(page)).toHaveValue("");
  await prompt(page).getByRole("button", { name: "Full prompt as sent", exact: true }).click(); await expect.poll(() => prompt(page).getByLabel("Writer full prompt", { exact: true }).textContent()).toBe(definition.instruction_variants![0].core_instructions);
  const history = prompt(page).getByRole("region", { name: "Saved instruction changes", exact: true });
  await expect(history).toContainText("Nightjar"); await expect(history).toContainText("Local administrator"); await expect(history.locator("li").filter({ hasText: "Nightjar" }).locator("time")).toHaveAttribute("datetime", "2026-10-14T10:20:00Z");
  await history.getByRole("button", { name: "Restore revision 2", exact: true }).click(); await expect(editor(page)).toHaveValue("Lead with evidence."); expect(data.modelSaves).toHaveLength(0);
  await prompt(page).getByRole("button", { name: "Discard edits", exact: true }).click(); await expect(editor(page)).toHaveValue("Use clear examples.");
  await history.getByRole("button", { name: "Restore revision 2", exact: true }).click(); await prompt(page).getByRole("button", { name: "Save AI settings", exact: true }).click();
  await expect(prompt(page).getByRole("status")).toContainText("AI settings saved for new jobs");
  expect(data.modelSaves).toHaveLength(1); expect(data.modelSaves[0].roles!.writer.additional_instructions).toBe("Lead with evidence.");
  await expect(prompt(page)).toContainText("All changes saved."); await expect(history).toContainText("QuietRiver");
  expect(data.prepares).toEqual([]); expect(data.renders).toEqual([]); expect(data.errors).toEqual([]);
});

test("provider cards explain usage, editing groups fields and removal requires confirmation and refuses active connections", async ({ page, context }) => {
  const data = await aiOperationsFixture(context); await page.goto("/admin/ai");
  const gemini = providers(page).locator('[data-provider="gemini"]'), anthropic = providers(page).locator('[data-provider="anthropic"]');
  await expect(gemini).toContainText("Set by deployment · GEMINI_API_KEY"); await expect(anthropic).toContainText("Missing — add ANTHROPIC_API_KEY to secrets"); await expect(anthropic).toContainText("Not used");
  await expect(gemini).toContainText("No limit · up to 3 tries · waits up to 60 s"); await expect(gemini).toContainText("Used by: Writer, Checker"); await expect(gemini.getByRole("button", { name: /Remove/ })).toHaveCount(0);
  await gemini.getByRole("button", { name: "Edit Gemini provider", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit provider", exact: true });
  for (const name of ["Connection", "Key", "Limits"]) await expect(dialog.getByRole("region", { name, exact: true })).toBeVisible();
  for (const name of ["Provider requests per minute", "Provider maximum attempts", "Provider maximum retry wait"]) await expect(dialog.getByLabel(name, { exact: true }).locator("..").locator("small")).not.toBeEmpty();
  await expect(dialog.getByRole("region", { name: "Key", exact: true })).toContainText("Set by deployment · GEMINI_API_KEY"); await expect(dialog.getByLabel("Provider API key", { exact: true })).toHaveCount(0);
  await dialog.getByLabel("Provider maximum attempts", { exact: true }).fill("0"); await expect(dialog.getByRole("button", { name: "Save provider", exact: true })).toBeDisabled();
  await dialog.getByLabel("Provider maximum attempts", { exact: true }).fill("3");
  await dialog.getByRole("button", { name: "Remove Gemini provider", exact: true }).click(); expect(data.entries).toHaveLength(0); await dialog.getByRole("button", { name: "Confirm removal", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("used by Writer, Checker"); expect(data.entries).toHaveLength(0); await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
  await anthropic.getByRole("button", { name: "Edit Anthropic provider", exact: true }).click(); await dialog.getByRole("button", { name: "Remove Anthropic provider", exact: true }).click();
  await dialog.getByRole("button", { name: "Keep provider", exact: true }).click(); expect(data.entries).toHaveLength(0); expect(data.models.providers!.some(provider => provider.id === "anthropic")).toBe(true);
  await dialog.getByRole("button", { name: "Remove Anthropic provider", exact: true }).click(); await dialog.getByRole("button", { name: "Confirm removal", exact: true }).click(); await expect(dialog).toHaveCount(0); await expect(anthropic).toHaveCount(0); expect(data.entries[0].method).toBe("DELETE");
});

test("prompt template choices preserve edits, history absence is explicit, and unresolved page settings explain a disabled save", async ({ page, context }) => {
  const data = await aiOperationsFixture(context);
  const definition = data.models.roles!.find(role => role.id === "writer")!;
  definition.instruction_variants!.push({ id: "creator", label: "Creator document", core_instructions: "Preserve the exact authored document and its source references." });
  await page.goto("/admin/ai"); await trigger(page, "Writer").click(); await page.getByRole("option", { name: "Custom model…", exact: true }).click(); await page.getByLabel("Writer model ID", { exact: true }).fill("unpriced-model");
  await page.getByLabel("Writer instructions", { exact: true }).click(); await editor(page).fill("Keep the owner’s voice.");
  await expect(prompt(page)).toContainText("No saved instruction changes are available."); await expect(prompt(page).getByRole("button", { name: "Save AI settings", exact: true })).toBeDisabled(); await expect(prompt(page)).toContainText("Some model or retry settings need attention.");
  await prompt(page).getByRole("button", { name: "Creator document", exact: true }).click(); await expect(editor(page)).toHaveValue("Keep the owner’s voice.");
  await prompt(page).getByRole("button", { name: "Full prompt as sent", exact: true }).click();
  await expect.poll(() => prompt(page).getByLabel("Writer full prompt", { exact: true }).textContent()).toBe(definition.instruction_variants![1].core_instructions + definition.additional_instructions_prefix + "Keep the owner’s voice." + definition.additional_instructions_suffix);
  await closePrompt(page); await page.getByLabel("Writer instructions", { exact: true }).click(); await expect(editor(page)).toHaveValue("Keep the owner’s voice.");
  expect(data.modelSaves).toEqual([]); expect(data.prepares).toEqual([]); expect(data.renders).toEqual([]); expect(data.errors).toEqual([]);
});

for (const viewport of viewports) test(`${viewport.name} model pickers bound the list, reveal selection, and have one search focus treatment`, async ({ page, context }) => {
  test.setTimeout(60_000);
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" });
  const data = await aiOperationsFixture(context, viewport.theme);
  const model = data.models.catalog.text.find(choice => choice.provider === "gemini")!;
  for (let i = 0; i < 50; i++) data.models.catalog.text.push({ ...model, model: `model-${i}`, label: `Gemini · Model ${String(i).padStart(2, "0")}` });
  const longID = `model-${"very-long-model-id-".repeat(9)}`;
  data.models.catalog.text.push({ ...model, model: longID, label: longID }, { provider: "openai", model: "unpriced-disabled", label: "Unpriced model", ready: false, rate_known: false, unavailable_reason: "Price needed" });
  data.models.settings.roles!.judge!.model = { provider: "gemini", model: "model-49" };
  await page.goto("/admin/ai");
  await trigger(page, "Story judge").scrollIntoViewIfNeeded(); await trigger(page, "Story judge").click();
  const popup = page.locator(".system-model-search");
  await withinViewport(page, popup);
  const selected = page.getByRole("option", { name: "Gemini · Model 49", exact: true });
  await expect.poll(() => selected.evaluate(node => { const box = node.getBoundingClientRect(), list = node.closest('[role="listbox"]')!.getBoundingClientRect(); return box.top >= list.top && box.bottom <= list.bottom; })).toBe(true);
  const search = page.getByRole("searchbox", { name: "Search story judge models", exact: true });
  await expect(search).toBeFocused();
  expect(await search.evaluate(node => ({ border: getComputedStyle(node).borderTopWidth, outline: getComputedStyle(node).outlineStyle, shadow: getComputedStyle(node).boxShadow }))).toEqual({ border: "0px", outline: "none", shadow: "none" });
  await search.press("Home"); await search.press("ArrowDown"); await search.press("Enter");
  await expect(popup).toHaveCount(0); await expect(trigger(page, "Story judge")).toBeFocused();
  await trigger(page, "Story judge").press("ArrowDown"); await expect(popup).toBeVisible();
  await expect(page.getByRole("listbox").getByRole("option").first()).toHaveText("Same as default");
  await expect(page.getByRole("listbox").getByRole("option").first()).toHaveCSS("border-bottom-width", "1px");
  await expect(page.getByRole("group", { name: "Source excerpt preview", exact: true }).locator(".system-model-group-label")).toHaveCount(0);
  await search.fill("Claude fixture"); const noKey = page.getByRole("option", { name: "Claude fixture new · Needs a key", exact: true }); await expect(noKey).toBeDisabled(); await expect(noKey).toHaveCSS("opacity", "1"); await expect(noKey).toContainText("Needs a key");
  await search.fill("Unpriced model"); const noPrice = page.getByRole("option", { name: "Unpriced model · Price needed", exact: true }); await expect(noPrice).toBeDisabled(); await expect(noPrice).toContainText("Price needed");
  await search.fill(longID); const longOption = page.getByRole("option", { name: longID, exact: true }); await expect(longOption).toBeVisible();
  await expect(longOption.locator("strong")).toHaveAttribute("title", longID); await expect(longOption.locator("strong")).toHaveCSS("text-overflow", "ellipsis");
  expect(await longOption.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  await search.press("Enter"); await expect(popup).toHaveCount(0); await expect(trigger(page, "Story judge")).toBeFocused(); await expect(trigger(page, "Story judge")).toHaveAttribute("title", longID);
  expect(await trigger(page, "Story judge").evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  await trigger(page, "Story judge").press("m"); await expect(search).toHaveValue("m"); await search.fill(""); await search.press("End");
  const lastOption = page.getByRole("option", { name: "Custom model…", exact: true }); await expect.poll(() => lastOption.evaluate(node => { const box = node.getBoundingClientRect(), list = node.closest('[role="listbox"]')!.getBoundingClientRect(); return box.top >= list.top && box.bottom <= list.bottom; })).toBe(true);
  await page.keyboard.press("Escape"); await expect(popup).toHaveCount(0); await expect(trigger(page, "Story judge")).toBeFocused();
  for (const label of ["Default text", "Writer", "Checker", "Story grouping", "Segues", "Station assistant", "Story matching", "Host voices"]) {
    await trigger(page, label).scrollIntoViewIfNeeded(); await trigger(page, label).click(); await withinViewport(page, popup); await page.keyboard.press("Escape"); await expect(trigger(page, label)).toBeFocused();
  }
  await trigger(page, "Writer").click(); await page.getByRole("option", { name: "Custom model…", exact: true }).click();
  const customProvider = page.getByRole("combobox", { name: "Writer provider", exact: true }); await customProvider.click(); await withinViewport(page, page.locator(".system-ai-select")); await page.keyboard.press("Escape"); await expect(customProvider).toBeFocused();
});

test("opening a picker reveals a saved model even after it becomes unavailable", async ({ page, context }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const data = await aiOperationsFixture(context);
  const model = data.models.catalog.text.find(choice => choice.provider === "gemini")!;
  for (let i = 0; i < 40; i++) data.models.catalog.text.push({ ...model, model: `saved-${i}`, label: `Saved model ${i}`, ready: i !== 39, unavailable_reason: i === 39 ? "Needs a key" : undefined });
  data.models.settings.roles!.writer!.model = { provider: "gemini", model: "saved-39" };
  await page.goto("/admin/ai"); await trigger(page, "Writer").click();
  const selected = page.getByRole("option", { name: "Saved model 39 · Needs a key", exact: true }); await expect(selected).toBeDisabled();
  await expect.poll(() => selected.evaluate(node => { const box = node.getBoundingClientRect(), list = node.closest('[role="listbox"]')!.getBoundingClientRect(); return box.top >= list.top && box.bottom <= list.bottom; })).toBe(true);
  const search = page.getByRole("searchbox", { name: "Search writer models", exact: true });
  await search.press("Enter"); await expect(page.locator(".system-model-search")).toBeVisible();
  await search.press("ArrowUp"); await search.press("Enter"); await expect(page.locator(".system-model-search")).toHaveCount(0); await expect(trigger(page, "Writer")).toHaveText("Saved model 38");
  await page.reload(); await trigger(page, "Writer").click(); await search.press("ArrowDown"); await search.press("Enter");
  await expect(page.locator(".system-model-search")).toHaveCount(0); await expect(page.getByRole("textbox", { name: "Writer model ID", exact: true })).toHaveValue("saved-39");
});

for (const viewport of viewports) test(`${viewport.name} provider dialog selects stay above the dialog, fit the viewport and keep every option reachable`, async ({ page, context }) => {
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" });
  const data = await aiOperationsFixture(context, viewport.theme);
  for (let i = 0; i < 20; i++) data.models.provider_presets!.push({ ...data.models.provider_presets![0], id: `service-${i}`, name: `Service ${String(i).padStart(2, "0")}` });
  await page.goto("/admin/ai"); await providers(page).getByRole("button", { name: "Add provider", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Add provider", exact: true }), service = dialog.getByRole("combobox", { name: "Provider preset", exact: true });
  await service.click(); const list = page.locator(".system-ai-select"); await withinViewport(page, list);
  expect(await list.evaluate(node => { const box = node.getBoundingClientRect(); return node.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2)); })).toBe(true);
  await page.keyboard.press("End"); const last = page.getByRole("option", { name: "Service 19", exact: true }); await expect(last).toBeInViewport();
  await expect.poll(() => last.evaluate(node => { const box = node.getBoundingClientRect(), viewport = node.closest('[data-radix-select-viewport]')!.getBoundingClientRect(); return box.top >= viewport.top && box.bottom <= viewport.bottom; })).toBe(true);
  await page.keyboard.press("Enter"); await expect(list).toHaveCount(0); await expect(dialog).toBeVisible(); await expect(service).toBeFocused();
  await service.click(); await expect(page.getByRole("option", { name: "Service 19", exact: true })).toHaveAttribute("aria-selected", "true"); await expect(page.getByRole("option", { name: "Service 19", exact: true })).toBeInViewport(); await page.keyboard.press("Escape"); await expect(dialog).toBeVisible();
  const format = dialog.getByRole("combobox", { name: "Provider API format", exact: true }); await format.scrollIntoViewIfNeeded(); await format.click(); await withinViewport(page, list);
  await expect(list.getByRole("option", { name: "Anthropic", exact: true })).toBeFocused();
  await page.keyboard.type("Gemini");
  await expect(list.getByRole("option", { name: "Gemini", exact: true })).toBeFocused();
  await page.keyboard.press("Enter"); await expect(format).toHaveText("Gemini"); await expect(format).toBeFocused(); await expect(dialog).toBeVisible(); await expect(list).toHaveCount(0);
  await format.click(); await page.keyboard.press("ArrowDown"); await page.keyboard.press("Escape"); await expect(format).toBeFocused(); await expect(dialog).toBeVisible();
  await dialog.getByLabel("Provider maximum retry wait", { exact: true }).scrollIntoViewIfNeeded();
  const field = (await dialog.getByLabel("Provider maximum retry wait", { exact: true }).boundingBox())!, footer = (await dialog.getByRole("button", { name: "Save provider", exact: true }).boundingBox())!; expect(field.y + field.height).toBeLessThanOrEqual(footer.y);
  if (viewport.width === 390) {
    await page.setViewportSize({ width: 390, height: 600 }); await service.scrollIntoViewIfNeeded(); await service.click(); await withinViewport(page, list);
    await page.keyboard.press("End"); await expect(page.getByRole("option", { name: "Service 19", exact: true })).toBeInViewport(); await page.keyboard.press("Escape");
  }
  expect(data.entries).toEqual([]); expect(data.prepares).toEqual([]); expect(data.renders).toEqual([]); expect(data.errors).toEqual([]);
});

for (const viewport of viewports) test(`${viewport.name} AI evidence covers page, badges, prompt views, providers and open pickers`, async ({ page, context }) => {
  test.setTimeout(60_000);
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" });
  const data = await aiOperationsFixture(context, viewport.theme);
  data.models.settings.revision = 3;
  data.models.settings.roles!.writer!.additional_instructions = "Lead with the source’s strongest concrete example.\nKeep uncertainty audible and avoid generic introductions.";
  data.models.settings.roles!.writer!.retries = { max_attempts: 4, request_timeout_seconds: 120 };
  data.models.instruction_history = { writer: [{ revision: 3, at: "2026-10-15T08:45:00Z", actor_id: "fixture-admin", actor_label: "QuietRiver", additional_instructions: data.models.settings.roles!.writer!.additional_instructions }, { revision: 2, at: "2026-10-14T16:10:00Z", actor_id: "other-admin", actor_label: "Nightjar", additional_instructions: "Explain the practical significance before background context." }] };
  await page.goto("/admin/ai"); await expect(trigger(page, "Default text")).toBeVisible(); await capture(page, `page-top-${viewport.name}`);
  await row(page, "writer").evaluate(node => node.scrollIntoView({ block: "start" })); await expect(row(page, "writer").getByText("Customized", { exact: true })).toHaveCount(2); await capture(page, `operation-badges-${viewport.name}`);
  await page.getByLabel("Writer instructions", { exact: true }).click();
  const panelBounds = (await prompt(page).boundingBox())!; expect(panelBounds.x + panelBounds.width).toBe(viewport.width); expect(panelBounds.height).toBe(viewport.height); if (viewport.width === 390) expect(panelBounds.x).toBe(0);
  await expect(prompt(page).getByRole("heading", { name: "Always applied", exact: true })).toBeInViewport(); await capture(page, `prompt-prose-${viewport.name}`);
  await editor(page).fill(data.models.settings.roles!.writer!.additional_instructions + "\nUse plain language for technical terms."); await prompt(page).locator(".system-prompt-editor").evaluate(node => node.scrollIntoView({ block: "start" })); await expect(editor(page)).toBeInViewport(); await expect(editor(page)).toHaveCSS("font-family", await page.locator("body").evaluate(node => getComputedStyle(node).fontFamily)); await capture(page, `prompt-editor-${viewport.name}`);
  await prompt(page).getByRole("button", { name: "Full prompt as sent", exact: true }).click(); await prompt(page).getByLabel("Writer full prompt", { exact: true }).scrollIntoViewIfNeeded(); await capture(page, `prompt-full-${viewport.name}`);
  await prompt(page).getByRole("region", { name: "Saved instruction changes", exact: true }).scrollIntoViewIfNeeded(); await expect(prompt(page).getByRole("button", { name: "Restore revision 2", exact: true })).toBeInViewport(); await capture(page, `prompt-history-${viewport.name}`);
  await expect(prompt(page).getByRole("button", { name: "Save AI settings", exact: true })).toBeInViewport(); await closePrompt(page);
  await providers(page).evaluate(node => node.scrollIntoView({ block: "start" })); await capture(page, `provider-cards-${viewport.name}`);
  await providers(page).locator('[data-provider="gemini"]').evaluate(node => node.scrollIntoView({ block: "center" })); await expect(providers(page).locator('[data-provider="gemini"]')).toBeInViewport({ ratio: 1 }); await capture(page, `provider-active-${viewport.name}`);
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await page.getByRole("combobox", { name: "Provider preset", exact: true }).click(); await withinViewport(page, page.locator(".system-ai-select")); await capture(page, `add-provider-open-select-${viewport.name}`);
  await page.keyboard.press("Escape"); await page.getByRole("dialog").getByRole("button", { name: "Cancel", exact: true }).click();
  await trigger(page, "Host voices").scrollIntoViewIfNeeded(); await trigger(page, "Host voices").click(); await withinViewport(page, page.locator(".system-model-search")); await expect(page.getByRole("group", { name: "none", exact: true }).locator(".system-model-group-label")).toHaveCount(0); await capture(page, `bottom-picker-${viewport.name}`); await page.keyboard.press("Escape");
  await trigger(page, "Story judge").scrollIntoViewIfNeeded(); await trigger(page, "Story judge").click(); await withinViewport(page, page.locator(".system-model-search")); await capture(page, `bottom-operation-picker-${viewport.name}`);
  expect(data.modelSaves).toEqual([]); expect(data.entries).toEqual([]); expect(data.prepares).toEqual([]); expect(data.renders).toEqual([]); expect(data.errors).toEqual([]);
});
