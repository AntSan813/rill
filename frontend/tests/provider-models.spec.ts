import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { aiOperationsFixture as fixture } from "./fixtures/ai-operations";

const operations = (page: Page) => page.getByRole("region", { name: "Operations", exact: true });
const providers = (page: Page) => page.getByRole("region", { name: "Providers", exact: true });
const provider = (page: Page, id: string) => providers(page).locator(`[data-provider="${id}"]`);
const save = (page: Page) => operations(page).getByRole("button", { name: "Save AI settings", exact: true });
const prices = (page: Page) => operations(page).getByRole("region", { name: "Prices for selected models", exact: true });
const dialog = (page: Page) => page.getByRole("dialog");

test("thinking effort saves with each operation and default clears the additive override", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  for (const label of ["Writer", "Checker", "Story grouping", "Segues", "Station assistant", "Story matching", "Story judge"]) {
    await expect(page.getByRole("combobox", { name: `${label} thinking effort`, exact: true })).toHaveText("Default");
    await choose(page, `${label} thinking effort`, label === "Checker" ? "High" : "Low");
  }
  await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(1);
  expect(data.modelSaves[0].roles!.writer).toMatchObject({ effort: "low", model: null });
  expect(data.modelSaves[0].roles!.reviewer.effort).toBe("high");
  expect(data.modelSaves[0].roles!.judge.effort).toBe("low");
  await page.reload(); await expect(page.getByRole("combobox", { name: "Writer thinking effort", exact: true })).toHaveText("Low");
  await choose(page, "Writer thinking effort", "Default"); await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(2);
  expect(data.modelSaves[1].roles!.writer).not.toHaveProperty("effort");
  expect(data.modelSaves[1].roles!.reviewer.effort).toBe("high"); noProduction(data);
});

test("an unsupported effort response retains the administrator's edit and clear error", async ({ page, context }) => {
  const data = await fixture(context);
  await context.route("**/v1/admin/settings/models", async route => {
    if (route.request().method() !== "PUT") return route.fallback();
    return route.fulfill({ status: 400, json: { error: "unsupported_effort", message: "Writer: this model requires thinking and cannot use none." } });
  });
  await open(page); await choose(page, "Writer thinking effort", "None"); await save(page).click();
  await expect(operations(page).getByRole("alert")).toContainText("this model requires thinking");
  await expect(page.getByRole("combobox", { name: "Writer thinking effort", exact: true })).toHaveText("None");
  expect(data.models.settings.roles!.writer?.effort).toBeUndefined(); noProduction(data);
});

test("catalog prices stay suggestions until explicitly accepted and saved", async ({ page, context }) => {
  const data = await fixture(context), choice = data.models.catalog.text.find(item => item.provider === "openai")!;
  choice.ready = true; choice.rate_known = false;
  choice.suggested_rate = { provider: choice.provider, model: choice.model, namespace: "openai-fixture", input_per_million: .8, output_per_million: 2.5, cached_input_per_million: .4, source: "Fixture highest tier" };
  await open(page); await choose(page, "Writer model", choice.label);
  await expect(prices(page)).toContainText("highest listed tier"); await expect(save(page)).toBeDisabled();
  await expect(prices(page).getByRole("spinbutton", { name: `${choice.label} input price`, exact: true })).toHaveValue("");
  expect(data.modelSaves).toEqual([]);
  await prices(page).getByRole("button", { name: `Use suggested prices for ${choice.label}`, exact: true }).click();
  await expect(prices(page).getByRole("spinbutton", { name: `${choice.label} input price`, exact: true })).toHaveValue("0.8");
  expect(data.modelSaves).toEqual([]); await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(1);
  expect(data.modelSaves[0].rates).toEqual([expect.objectContaining({ input_per_million: .8, output_per_million: 2.5, cached_input_per_million: .4 })]); noProduction(data);
});

test("compatible provider data collection defaults to deny and zero retention persists", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await choose(page, "Provider preset", "OpenRouter");
  await expect(dialog(page).getByRole("combobox", { name: "Provider data collection", exact: true })).toHaveText("Deny");
  await expect(dialog(page).getByRole("checkbox", { name: "Require zero data retention", exact: true })).not.toBeChecked();
  await dialog(page).getByRole("checkbox", { name: "Require zero data retention", exact: true }).check();
  await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click();
  await expect(provider(page, "openrouter")).toContainText("Data collection denied · Zero data retention required");
  expect(data.entries[0].body.request_options).toEqual({ data_collection: "deny", zero_data_retention: true });
  await provider(page, "openrouter").getByRole("button", { name: "Edit OpenRouter provider", exact: true }).click();
  await expect(dialog(page).getByRole("checkbox", { name: "Require zero data retention", exact: true })).toBeChecked(); noProduction(data);
});

async function open(page: Page) { await page.goto("/admin/ai"); await expect(operations(page)).toBeVisible(); await expect(providers(page)).toBeVisible(); }
async function choose(page: Page, label: string, option: string) { await page.getByRole("combobox", { name: label, exact: true }).click(); await page.getByRole("option", { name: option, exact: true }).click(); }
async function closeInstructions(page: Page) { const close = page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }); await expect(close).toBeInViewport(); await close.click(); }
async function checkInstructions(page: Page, expected: string) { await page.getByLabel("Writer instructions", { exact: true }).click(); await expect(page.getByLabel("Writer additional instructions", { exact: true })).toHaveValue(expected); await closeInstructions(page); }
async function removeProvider(page: Page, id: string, name: string) { await provider(page, id).getByRole("button", { name: `Edit ${name} provider`, exact: true }).click(); await dialog(page).getByRole("button", { name: `Remove ${name} provider`, exact: true }).click(); await dialog(page).getByRole("button", { name: "Confirm removal", exact: true }).click(); }
async function add(page: Page, preset: string, name = preset) {
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await choose(page, "Provider preset", preset);
  if (preset === "Custom") await dialog(page).getByLabel("Provider address", { exact: true }).fill("https://custom.fixture.invalid/v1");
  await dialog(page).getByLabel("Provider name", { exact: true }).fill(name); await expect(dialog(page).getByLabel("Provider API key", { exact: true })).toHaveCount(0);
  await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click(); await expect(dialog(page)).toHaveCount(0);
}
async function price(page: Page, model: string, input = "1.25") {
  await prices(page).getByRole("spinbutton", { name: `${model} input price`, exact: true }).fill(input);
  await prices(page).getByRole("spinbutton", { name: `${model} output price`, exact: true }).fill("4.5");
  await prices(page).getByRole("spinbutton", { name: `${model} cached input price`, exact: true }).fill("0.125");
}
function noProduction(data: Awaited<ReturnType<typeof fixture>>) { expect(data.prepares).toEqual([]); expect(data.renders).toEqual([]); expect(data.errors).toEqual([]); }

for (const viewport of [
  { name: "desktop-light", width: 1440, height: 1080, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 1080, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const }, { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
]) test(`${viewport.name} deployment key status names the environment variable and has no key input`, async ({ page, context }) => {
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" }); const data = await fixture(context, viewport.theme); await open(page);
  await expect(provider(page, "gemini")).toContainText("Set by deployment · GEMINI_API_KEY");
  await expect(provider(page, "anthropic")).toContainText("Missing — add ANTHROPIC_API_KEY to secrets");
  await expect(page.locator('input[type="password"]')).toHaveCount(0); await expect(page.getByLabel("Provider API key", { exact: true })).toHaveCount(0);
  await providers(page).evaluate(element => element.scrollIntoView({ block: "start" }));
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  const destination = process.env.FINALFM_DEPLOY_SECRETS_CAPTURE_DIR;
  if (destination) { await mkdir(destination, { recursive: true }); await page.screenshot({ path: join(destination, `ai-provider-keys-${viewport.name}.png`), animations: "disabled" }); }
  for (const [id, name, status] of [["gemini", "Gemini", "Set by deployment · GEMINI_API_KEY"], ["anthropic", "Anthropic", "Missing — add ANTHROPIC_API_KEY to secrets"]]) {
    await provider(page, id).getByRole("button", { name: `Edit ${name} provider`, exact: true }).click();
    await expect(dialog(page).getByRole("region", { name: "Key", exact: true })).toContainText(status);
    await expect(dialog(page).getByLabel("Provider API key", { exact: true })).toHaveCount(0); await expect(dialog(page).locator('input[type="password"]')).toHaveCount(0);
    await dialog(page).getByRole("button", { name: "Cancel", exact: true }).click();
  }
  noProduction(data);
});

test("AI has its own navigation and lists eight operations with current-window spend", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await expect(page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "AI", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(operations(page).locator("[data-role]")).toHaveCount(8);
  await expect(operations(page).locator('[data-role="writer"]')).toContainText("Spent this week $1.25");
  await expect(operations(page).locator('[data-role="reviewer"]')).toContainText("1 attempt has unknown cost.");
  const order = await page.locator(".system-ai-page .page-sections > section").evaluateAll(elements => elements.map(element => element.getAttribute("aria-label")));
  expect(order).toEqual(["Usage limits", "Operations", "Providers"]);
  await page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "Production", exact: true }).click();
  await expect(operations(page)).toHaveCount(0); noProduction(data);
});

test("add DeepSeek and OpenRouter with independent prices and select models while retaining instruction drafts", async ({ page, context }) => {
  const data = await fixture(context); data.deployedProviders.add("deepseek"); data.deployedProviders.add("openrouter"); await open(page);
  await page.getByLabel("Writer instructions", { exact: true }).click(); const instructions = page.getByLabel("Writer additional instructions", { exact: true }); await instructions.fill("Retain this unsaved instruction."); await closeInstructions(page);
  await add(page, "DeepSeek"); await expect(provider(page, "deepseek")).toContainText("No limit"); await checkInstructions(page, "Retain this unsaved instruction.");
  await add(page, "OpenRouter");
  expect(data.entries.map(entry => entry.body)).toEqual([
    { revision: 0, name: "DeepSeek", api_type: "openai-compatible", base_url: "https://api.deepseek.com", limits: { max_attempts: 3, max_retry_wait_seconds: 60 }, request_options: { data_collection: "deny", zero_data_retention: false } },
    { revision: 0, name: "OpenRouter", api_type: "openai-compatible", base_url: "https://openrouter.ai/api/v1", limits: { max_attempts: 3, max_retry_wait_seconds: 60 }, request_options: { data_collection: "deny", zero_data_retention: false } },
  ]);
  await choose(page, "Writer model", "DeepSeek · Shared model"); await choose(page, "Checker model", "OpenRouter · Shared model"); await expect(save(page)).toBeDisabled();
  await price(page, "DeepSeek · Shared model"); await price(page, "OpenRouter · Shared model", "2.5"); await save(page).click();
  await expect(operations(page).getByRole("status")).toContainText("AI settings saved for new jobs");
  expect(data.modelSaves[0].roles).toMatchObject({ writer: { model: { provider: "deepseek", model: "shared-model" }, additional_instructions: "Retain this unsaved instruction." }, reviewer: { model: { provider: "openrouter", model: "shared-model" } } });
  expect(data.modelSaves[0].rates).toMatchObject([{ provider: "deepseek", namespace: "deepseek-fixture", input_per_million: 1.25 }, { provider: "openrouter", namespace: "openrouter-fixture", input_per_million: 2.5 }]);
  expect(data.entries.every(entry => !Object.hasOwn(entry.body, "api_key"))).toBe(true);
  await page.reload(); await expect(page.getByRole("combobox", { name: "Writer model", exact: true })).toHaveText("DeepSeek · Shared model"); noProduction(data);
});

test("custom services allow a typed model ID and a required price without fixed pacing", async ({ page, context }) => {
  const data = await fixture(context); data.deployedProviders.add("research-models"); await open(page);
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await choose(page, "Provider preset", "Custom");
  await dialog(page).getByLabel("Provider name", { exact: true }).fill("Research models");
  await expect(dialog(page).getByRole("button", { name: "Save provider", exact: true })).toBeDisabled();
  await dialog(page).getByLabel("Provider address", { exact: true }).fill("http://models.fixture.invalid/v1"); await expect(dialog(page).getByRole("button", { name: "Save provider", exact: true })).toBeDisabled();
  await dialog(page).getByLabel("Provider address", { exact: true }).fill("https://models.fixture.invalid/v1"); await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click();
  await choose(page, "Writer model", "Custom model…"); await choose(page, "Writer provider", "Research models"); await page.getByLabel("Writer model ID", { exact: true }).fill("not-in-the-list"); await expect(save(page)).toBeDisabled();
  await expect(prices(page).getByRole("heading", { name: "Research models · not-in-the-list", exact: true })).toBeVisible(); await price(page, "Research models · not-in-the-list"); await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(1);
  expect(data.entries[0]).toMatchObject({ id: "research-models", body: { api_type: "openai-compatible", base_url: "https://models.fixture.invalid/v1" } });
  expect(data.entries[0].body.limits.requests_per_minute).toBeUndefined(); expect(data.modelSaves[0].roles!.writer.model).toEqual({ provider: "research-models", model: "not-in-the-list" }); noProduction(data);
});

test("provider creation keeps keys in deployment for compatible and native formats", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await choose(page, "Provider preset", "Custom");
  await dialog(page).getByLabel("Provider name", { exact: true }).fill("Public models"); await dialog(page).getByLabel("Provider address", { exact: true }).fill("https://public.fixture.invalid/v1");
  const submit = dialog(page).getByRole("button", { name: "Save provider", exact: true }); await expect(submit).toBeEnabled();
  await choose(page, "Provider API format", "Anthropic"); await expect(submit).toBeEnabled(); await choose(page, "Provider API format", "OpenAI compatible");
  await expect(dialog(page).locator('input[type="password"]')).toHaveCount(0);
  await submit.click(); await expect(provider(page, "public-models")).toContainText("Missing — add FINALFM_PROVIDER_KEY_PUBLIC_MODELS to secrets"); expect(data.entries[0].body).not.toHaveProperty("api_key");
  await choose(page, "Writer model", "Custom model…"); await page.getByRole("combobox", { name: "Writer provider", exact: true }).click(); await expect(page.getByRole("option", { name: "Public models · Needs a key", exact: true })).toBeDisabled(); await page.keyboard.press("Escape");
  await provider(page, "public-models").getByRole("button", { name: "Edit Public models provider", exact: true }).click(); await dialog(page).getByLabel("Provider maximum attempts", { exact: true }).fill("4"); await submit.click(); await expect(provider(page, "public-models")).toContainText("4 tries"); noProduction(data);
});

test("display names get safe independent provider identities", async ({ page, context }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const data = await fixture(context); await open(page); await add(page, "Custom", "Auto");
  await expect(provider(page, "auto-2")).toContainText("Missing — add FINALFM_PROVIDER_KEY_AUTO_2 to secrets");
  await add(page, "Custom", "302.AI"); await expect(provider(page, "302-ai")).toContainText("Missing — add FINALFM_PROVIDER_KEY_302_AI to secrets");
  const name = "Research workspace for editorial and laboratory models", id = "research-workspace-for-editorial-and-laboratory-models", status = "Missing — add FINALFM_PROVIDER_KEY_RESEARCH_WORKSPACE_FOR_EDITORIAL_AND_LABORATORY_MODELS to secrets";
  await add(page, "Custom", name); await expect(provider(page, id)).toContainText(status);
  expect(await provider(page, id).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  await provider(page, id).getByRole("button", { name: `Edit ${name} provider`, exact: true }).click(); const keyStatus = dialog(page).getByRole("region", { name: "Key", exact: true }).locator("p");
  await expect(keyStatus).toContainText(status); expect(await keyStatus.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true); noProduction(data);
});

test("provider edits save pacing and retry limits, keep deployment status, and refuse removal while in use", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await provider(page, "gemini").getByRole("button", { name: "Edit Gemini provider", exact: true }).click();
  await expect(dialog(page).getByRole("region", { name: "Key", exact: true })).toContainText("Set by deployment · GEMINI_API_KEY"); await expect(dialog(page).getByLabel("Provider API key", { exact: true })).toHaveCount(0);
  await dialog(page).getByLabel("Provider requests per minute", { exact: true }).fill("25"); await dialog(page).getByLabel("Provider maximum attempts", { exact: true }).fill("5"); await dialog(page).getByLabel("Provider maximum retry wait", { exact: true }).fill("90");
  await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click(); await expect(provider(page, "gemini")).toContainText("25 requests/min");
  expect(data.entries[0].body).toMatchObject({ limits: { requests_per_minute: 25, max_attempts: 5, max_retry_wait_seconds: 90 } }); expect(data.entries[0].body).not.toHaveProperty("api_key");
  await removeProvider(page, "gemini", "Gemini"); await expect(dialog(page).getByRole("alert")).toContainText("used by Writer, Checker"); await dialog(page).getByRole("button", { name: "Cancel", exact: true }).click(); await expect(provider(page, "gemini")).toHaveCount(1);
  await add(page, "DeepSeek"); await removeProvider(page, "deepseek", "DeepSeek"); await expect(provider(page, "deepseek")).toHaveCount(0);
  expect(data.entries.at(-1)).toEqual({ method: "DELETE", id: "deepseek", body: { revision: 1 } }); noProduction(data);
});

test("a removed provider can be added again without reusing its retired identity", async ({ page, context }) => {
  const data = await fixture(context); await open(page); await add(page, "DeepSeek");
  await removeProvider(page, "deepseek", "DeepSeek"); await expect(provider(page, "deepseek")).toHaveCount(0);
  await add(page, "DeepSeek"); await expect(provider(page, "deepseek-2")).toContainText("Missing — add FINALFM_PROVIDER_KEY_DEEPSEEK_2 to secrets");
  expect(data.entries.at(-1)).toMatchObject({ id: "deepseek-2", body: { revision: 0 } }); noProduction(data);
});

test("stale provider edits preserve the current deployment status and connection", async ({ page, context }) => {
  const data = await fixture(context); await open(page); await provider(page, "anthropic").getByRole("button", { name: "Edit Anthropic provider", exact: true }).click();
  await expect(dialog(page).getByRole("region", { name: "Key", exact: true })).toContainText("Missing — add ANTHROPIC_API_KEY to secrets"); await expect(dialog(page).getByLabel("Provider API key", { exact: true })).toHaveCount(0);
  await dialog(page).getByLabel("Provider name", { exact: true }).fill("Anthropic production");
  data.state.providerConflict = true; await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click(); await expect(dialog(page).getByRole("alert")).toContainText("Refresh AI settings"); expect(data.models.providers!.find(provider => provider.id === "anthropic")!.name).toBe("Anthropic");
  data.state.providerConflict = false; await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click(); await expect(provider(page, "anthropic")).toContainText("Anthropic production"); await expect(provider(page, "anthropic")).toContainText("Missing — add ANTHROPIC_API_KEY to secrets"); noProduction(data);
});

test("a provider save advances an unchanged model baseline without losing instruction drafts", async ({ page, context }) => {
  const data = await fixture(context); await open(page); data.state.providerAdvancesModels = true;
  await page.getByLabel("Writer instructions", { exact: true }).click(); const instructions = page.getByLabel("Writer additional instructions", { exact: true }); await instructions.fill("Preserve this draft across provider changes."); await closeInstructions(page);
  await provider(page, "gemini").getByRole("button", { name: "Edit Gemini provider", exact: true }).click(); await dialog(page).getByLabel("Provider name", { exact: true }).fill("Gemini production"); await dialog(page).getByRole("button", { name: "Save provider", exact: true }).click(); await expect(dialog(page)).toHaveCount(0);
  await checkInstructions(page, "Preserve this draft across provider changes."); await save(page).click(); await expect(operations(page).getByRole("status")).toContainText("AI settings saved for new jobs"); expect(data.modelSaves[0].revision).toBe(2); expect(data.modelSaves[0].roles!.writer.additional_instructions).toBe("Preserve this draft across provider changes."); noProduction(data);
});

test("operation retries save independently and blank fields restore provider defaults including voices", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await expect(page.getByLabel("Writer maximum attempts", { exact: true })).toBeHidden(); await page.getByLabel("Writer retries", { exact: true }).click();
  await page.getByLabel("Writer maximum attempts", { exact: true }).fill("4"); await page.getByLabel("Writer request timeout", { exact: true }).fill("120");
  await page.getByLabel("Host voices retries", { exact: true }).click(); await page.getByLabel("Host voices maximum attempts", { exact: true }).fill("2"); await page.getByLabel("Host voices request timeout", { exact: true }).fill("240");
  await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(1);
  expect(data.modelSaves[0].roles!.writer.retries).toEqual({ max_attempts: 4, request_timeout_seconds: 120 }); expect(data.modelSaves[0].roles!.reviewer.retries).toBeUndefined(); expect(data.modelSaves[0].speech_retries).toEqual({ max_attempts: 2, request_timeout_seconds: 240 });
  await page.getByLabel("Writer maximum attempts", { exact: true }).fill("11"); await expect(save(page)).toBeDisabled(); await page.getByLabel("Writer maximum attempts", { exact: true }).fill(""); await page.getByLabel("Writer request timeout", { exact: true }).fill("");
  await page.getByLabel("Host voices maximum attempts", { exact: true }).fill(""); await page.getByLabel("Host voices request timeout", { exact: true }).fill(""); await save(page).click(); await expect.poll(() => data.modelSaves.length).toBe(2);
  expect(data.modelSaves[1].roles!.writer.retries).toBeUndefined(); expect(data.modelSaves[1].speech_retries).toEqual({}); noProduction(data);
});

test("AI usage summary links to station usage limits without a second editor", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  const summary = page.getByRole("region", { name: "Usage limits", exact: true });
  await expect(summary.getByRole("link", { name: "Usage limits", exact: true })).toHaveAttribute("href", "/admin/usage-limits");
  await expect(summary.locator("input")).toHaveCount(0);
  expect(data.budgets).toEqual([]); noProduction(data);
});

test("refresh and searchable grouped choices keep drafts and retain stale-save protection", async ({ page, context }) => {
  const data = await fixture(context); await open(page);
  await page.getByLabel("Writer instructions", { exact: true }).click(); const instructions = page.getByLabel("Writer additional instructions", { exact: true }); await instructions.fill("Retain my draft."); await closeInstructions(page);
  data.models.settings.revision++; data.models.settings.roles!.reviewer!.additional_instructions = "Saved by another administrator.";
  await operations(page).getByRole("button", { name: "Refresh AI settings", exact: true }).click(); await expect.poll(() => data.state.refreshes).toBe(1); await checkInstructions(page, "Retain my draft.");
  data.state.failRefresh = true; await operations(page).getByRole("button", { name: "Refresh AI settings", exact: true }).click(); await expect(operations(page).getByRole("alert")).toContainText("could not be refreshed");
  await page.getByRole("combobox", { name: "Writer model", exact: true }).click();
  await expect(page.getByRole("option", { name: "Claude fixture new · Needs a key", exact: true })).toBeDisabled(); await expect(page.getByRole("option", { name: "Gemini · Fixture writer", exact: true })).toContainText("$0.1 in · $0.2 out / 1M tokens");
  const search = page.getByRole("searchbox", { name: "Search writer models", exact: true }); await search.fill("no-such-model"); await expect(page.getByText("No matching models.", { exact: true })).toBeVisible(); await search.fill("refreshed"); await expect(page.getByRole("group", { name: "Gemini", exact: true })).toBeVisible(); await search.press("Home"); await search.press("Enter");
  await save(page).click(); await expect(operations(page).getByRole("alert")).toContainText("Your unsaved choices are retained"); await expect(save(page)).toBeDisabled(); expect(data.modelSaves[0].revision).toBe(1);
  data.state.failRefresh = false; await operations(page).getByRole("button", { name: "Refresh AI settings", exact: true }).click(); await checkInstructions(page, ""); noProduction(data);
});

for (const viewport of [
  { name: "desktop-light", width: 1440, height: 1080, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 1080, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const }, { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
]) test(`${viewport.name} AI page, add dialog, model picker and retries fit the viewport`, async ({ page, context }) => {
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" }); const data = await fixture(context, viewport.theme); await open(page);
  const destination = process.env.FINALFM_AI_OPERATIONS_CAPTURE_DIR;
  const capture = async (name: string) => {
    await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    await expect.poll(() => page.locator(".admin-area-panel").evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    if (destination) { await mkdir(destination, { recursive: true }); await page.screenshot({ path: join(destination, `ai-${name}-${viewport.name}.png`), animations: "disabled" }); }
  };
  await capture("page");
  await providers(page).getByRole("button", { name: "Add provider", exact: true }).click(); await choose(page, "Provider preset", "DeepSeek"); await capture("add-provider");
  await expect(dialog(page).getByRole("button", { name: "Save provider", exact: true })).toBeInViewport(); await dialog(page).getByLabel("Provider maximum retry wait", { exact: true }).scrollIntoViewIfNeeded();
  const waitBounds = await dialog(page).getByLabel("Provider maximum retry wait", { exact: true }).boundingBox(), saveBounds = await dialog(page).getByRole("button", { name: "Save provider", exact: true }).boundingBox(); expect(waitBounds!.y + waitBounds!.height).toBeLessThanOrEqual(saveBounds!.y);
  const dialogBounds = await dialog(page).boundingBox(); expect(dialogBounds!.x).toBeGreaterThanOrEqual(0); expect(dialogBounds!.x + dialogBounds!.width).toBeLessThanOrEqual(viewport.width);
  await dialog(page).getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("combobox", { name: "Writer model", exact: true }).click(); await capture("picker");
  const pickerBounds = await page.locator(".system-model-search").boundingBox(); expect(pickerBounds!.x).toBeGreaterThanOrEqual(0); expect(pickerBounds!.x + pickerBounds!.width).toBeLessThanOrEqual(viewport.width); await page.keyboard.press("Escape");
  await page.getByLabel("Writer retries", { exact: true }).click(); await page.getByLabel("Writer maximum attempts", { exact: true }).fill("4"); await page.getByLabel("Writer request timeout", { exact: true }).fill("120");
  await page.locator('[data-role="writer"]').evaluate(element => element.scrollIntoView({ block: "start" })); await capture("retries");
  const scroller = page.locator(".admin-area-panel"); await expect.poll(() => scroller.evaluate(element => element.scrollHeight > element.clientHeight && getComputedStyle(element).overflowY === "auto")).toBe(true); noProduction(data);
});
