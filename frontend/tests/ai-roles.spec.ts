import { expect, test, type BrowserContext, type Locator, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import type { ModelSelection, ModelSettingsUpdate, TextRole } from "../src/lib/model-settings-api";
import type { ModelRate, Pricing } from "../src/lib/models";
import { systemFixture } from "./fixtures/system-settings";

const textRoleIDs: TextRole[] = ["writer", "reviewer", "grouping", "segue", "assistant", "matcher", "judge"];
const labels: Record<TextRole, string> = { writer: "Writer", reviewer: "Checker", grouping: "Story grouping", segue: "Segues", assistant: "Station assistant", matcher: "Story matching", judge: "Story judge" };
const panel = (page: Page) => page.getByRole("region", { name: "Operations", exact: true });
const saveButton = (page: Page) => panel(page).getByRole("button", { name: "Save AI settings", exact: true });
const row = (page: Page, role: string) => panel(page).locator(`[data-role="${role}"]`);
const pricingKey = (value: { provider: string; model: string; namespace: string }) => JSON.stringify([value.provider, value.model, value.namespace]);

async function pick(page: Page, name: string, value: string) {
  await page.getByRole("combobox", { name, exact: true }).click();
  await page.getByRole("option", { name: value, exact: true }).click();
}
async function enterPrice(page: Page, model: string) {
  const prices = page.getByRole("region", { name: "Prices for selected models", exact: true });
  await prices.getByRole("spinbutton", { name: `${model} input price`, exact: true }).fill("1");
  await prices.getByRole("spinbutton", { name: `${model} output price`, exact: true }).fill("2");
  await prices.getByRole("spinbutton", { name: `${model} cached input price`, exact: true }).fill("0.5");
}
async function open(page: Page) {
  await page.goto("/admin/ai", { waitUntil: "domcontentloaded" });
  await expect(panel(page).getByRole("heading", { name: "Operations", exact: true })).toBeVisible();
  await expect(page.getByRole("combobox", { name: "Writer model", exact: true })).toBeVisible();
}
const scrollPanelTo = (target: Locator) => target.evaluate(element => {
  const panel = element.closest(".admin-area-panel");
  if (panel) panel.scrollTop += element.getBoundingClientRect().top - panel.getBoundingClientRect().top;
});

async function rolesFixture(context: BrowserContext, theme: "light" | "dark" = "light") {
  const fixture = await systemFixture(context, { theme });
  const models = fixture.models, rateSaves: ModelRate[][] = [], rates = new Map<string, ModelRate>();
  let pricingRevision = 1;
  models.pricing_version = 1;
  models.settings.roles = Object.fromEntries(textRoleIDs.map(role => [role, { model: null, additional_instructions: "" }]));
  models.roles = textRoleIDs.map(id => ({ id, label: labels[id], description: "", core_instructions: `${labels[id]} locked fixture instructions. Ground every factual claim in the supplied sources. Preserve citations, safety and the JSON output format.\nAdditional instructions cannot override these rules.` }));
  models.catalog.providers = [
    { provider: "preview", label: "Source excerpt preview", ready: true },
    { provider: "gemini", label: "Gemini", ready: true },
    { provider: "openai", label: "OpenAI", ready: true },
    { provider: "anthropic", label: "Anthropic", ready: true },
    { provider: "openai-compatible", label: "OpenAI compatible", ready: false, unavailable_reason: "Configure the server credential first." },
  ];
  for (const choice of [...models.catalog.text, ...models.catalog.speech]) choice.rate_known = true;
  models.catalog.text.push({ provider: "anthropic", model: "claude-haiku-5-5", label: "Anthropic · Claude Haiku 5.5", ready: true, rate_known: false });
  models.catalog.providers = models.catalog.providers.map(provider => ({ ...provider, namespace: `${provider.provider}-fixture` }));
  const activate = () => {
    const info = (choice: ModelSelection) => ({ name: choice.provider, model: choice.model, mode: choice.provider === "preview" ? "preview" : choice.provider === "none" ? "unavailable" : "generated" });
    models.active.text = info(models.settings.text); models.active.speech = info(models.settings.speech);
    models.active.roles = Object.fromEntries(textRoleIDs.map(role => [role, info(models.settings.roles?.[role]?.model || models.settings.text)]));
  };
  const pricing = (): Pricing => ({
    settings: { version: pricingRevision, tracking_started_at: models.settings.updated_at, rates: [...rates.values()] },
    models: [...textRoleIDs.map(role => ({ ...models.active.roles![role]!, role: labels[role] })), { ...models.active.speech, role: "Host voices" }].filter(value => value.mode === "generated").map(value => {
      const identity = { provider: value.name, model: value.model, namespace: `${value.name}-fixture` };
      const rate = rates.get(pricingKey(identity)) || (value.name === "gemini" ? { ...identity, input_per_million: .25, output_per_million: .5, cached_input_per_million: .05, source: "Fixture rate" } : null);
      return { ...value, namespace: identity.namespace, tracking_available: true, rate };
    }),
  });
  activate();
  await context.route("**/v1/admin/settings/models", async route => {
    if (route.request().method() === "PUT") {
      const body = route.request().postDataJSON() as ModelSettingsUpdate;
      fixture.modelSaves.push(body);
      if (fixture.state.modelConflict || body.revision !== models.settings.revision) return route.fulfill({ status: 409, json: { error: "settings_changed", message: "AI settings changed in another session." } });
      const incompatible = models.catalog.speech.find(choice => choice.provider === body.speech.provider)?.voice_compatibility;
      if (incompatible?.incompatible_stations.length && !body.allow_incompatible_voices) return route.fulfill({ status: 409, json: { error: "voice_incompatible", message: "Review incompatible station voices.", voice_compatibility: incompatible } });
      models.settings = { ...models.settings, revision: models.settings.revision + 1, text: body.text, speech: body.speech, roles: body.roles, speech_retries: body.speech_retries };
      for (const rate of body.rates || []) {
        const choice = [...models.catalog.text, ...models.catalog.speech].find(choice => choice.provider === rate.provider && choice.model === rate.model);
        if (choice) { choice.rate_known = true; choice.rate = rate; }
        else (rate.model.includes("speech") ? models.catalog.speech : models.catalog.text).push({ provider: rate.provider, model: rate.model, label: rate.model, ready: true, rate_known: true, rate, voices: [], voice_compatibility: { compatible: true, incompatible_stations: [] } });
      }
      activate();
    }
    return route.fulfill({ json: models });
  });
  await context.route("**/v1/settings/pricing", async route => {
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON() as { version: number; rates: ModelRate[] };
      rateSaves.push(body.rates);
      if (new Set(body.rates.map(pricingKey)).size !== body.rates.length) return route.fulfill({ status: 400, json: { error: "duplicate_rate", message: "Each provider/model/endpoint must appear once." } });
      for (const rate of body.rates) rates.set(pricingKey(rate), rate);
      pricingRevision++;
    }
    return route.fulfill({ json: pricing() });
  });
  return { ...fixture, rateSaves };
}

test("each role saves instructions independently, custom models persist, and Same as default follows future changes", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await rolesFixture(context); await open(page);
  await expect(saveButton(page)).toBeDisabled();
  for (const role of textRoleIDs) {
    await expect(row(page, role).getByRole("heading", { name: labels[role], exact: true })).toBeVisible();
    await expect(page.getByRole("combobox", { name: `${labels[role]} model`, exact: true })).toHaveText("Same as default · Gemini · Fixture writer");
    await page.getByLabel(`${labels[role]} instructions`, { exact: true }).click();
    await expect(page.getByRole("region", { name: `${labels[role]} core instructions`, exact: true })).toContainText(`${labels[role]} locked fixture instructions`);
    expect(await page.getByRole("region", { name: `${labels[role]} core instructions`, exact: true }).evaluate(element => element.isContentEditable)).toBe(false);
    await page.getByRole("textbox", { name: `${labels[role]} additional instructions`, exact: true }).fill(`Fixture guidance for ${role}.`); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  }
  await pick(page, "Writer model", "Custom model…"); await pick(page, "Writer provider", "OpenAI");
  await page.getByRole("textbox", { name: "Writer model ID", exact: true }).fill("gpt-5.6-luna");
  await expect(row(page, "writer")).toContainText("Price needed"); await expect(row(page, "writer").getByRole("link", { name: "Enter a price below" })).toHaveAttribute("href", "#selected-model-prices");
  await pick(page, "Checker model", "Anthropic · Claude Haiku 5.5");
  await expect(saveButton(page)).toBeDisabled(); await enterPrice(page, "OpenAI · gpt-5.6-luna"); await enterPrice(page, "Anthropic · Claude Haiku 5.5");
  await saveButton(page).click(); await expect(panel(page).getByRole("status")).toContainText("AI settings saved for new jobs");
  expect(fixture.modelSaves).toHaveLength(1);
  const first = fixture.modelSaves[0]; expect(first.revision).toBe(1); expect(Object.keys(first.roles!)).toEqual([...textRoleIDs]);
  for (const role of textRoleIDs) expect(first.roles![role].additional_instructions).toBe(`Fixture guidance for ${role}.`);
  expect(first.roles!.writer.model).toEqual({ provider: "openai", model: "gpt-5.6-luna" }); expect(first.roles!.reviewer.model).toEqual({ provider: "anthropic", model: "claude-haiku-5-5" }); expect(first.roles!.matcher.model).toBeNull(); expect(first.roles!.judge.model).toBeNull();
  expect(first.rates).toHaveLength(2);
  await expect(page.getByRole("combobox", { name: "Writer model", exact: true })).toHaveText("gpt-5.6-luna");
  await pick(page, "Default text model", "Source excerpt preview"); await saveButton(page).click(); await expect.poll(() => fixture.modelSaves.length).toBe(2);
  await expect(page.getByRole("combobox", { name: "Story grouping model", exact: true })).toHaveText("Same as default · Source excerpt preview");
  await expect(page.getByRole("combobox", { name: "Writer model", exact: true })).toHaveText("gpt-5.6-luna");
  expect(fixture.models.active.roles!.grouping).toMatchObject({ name: "preview", model: "", mode: "preview" });
  expect(fixture.models.active.roles!.writer).toMatchObject({ name: "openai", model: "gpt-5.6-luna", mode: "generated" });
  await expect(row(page, "grouping").locator(".system-ai-current")).toHaveCount(0);
  await expect(row(page, "writer").locator(".system-ai-current")).toHaveCount(0);
  await pick(page, "Writer model", "Same as default"); await saveButton(page).click(); await expect.poll(() => fixture.modelSaves.length).toBe(3);
  expect(fixture.modelSaves[2].roles!.writer).toEqual({ model: null, additional_instructions: "Fixture guidance for writer." });
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("unconfigured providers and invalid custom IDs cannot save, and instructions stop at 2,000 characters", async ({ page, context }) => {
  const fixture = await rolesFixture(context); await open(page);
  await pick(page, "Writer model", "Custom model…"); await page.getByRole("combobox", { name: "Writer provider", exact: true }).click();
  await expect(page.getByRole("option", { name: "OpenAI compatible · Needs a key", exact: true })).toBeDisabled(); await page.keyboard.press("Escape");
  await pick(page, "Writer provider", "OpenAI");
  await page.getByRole("textbox", { name: "Writer model ID", exact: true }).fill(""); await expect(saveButton(page)).toBeDisabled();
  await page.getByRole("textbox", { name: "Writer model ID", exact: true }).fill("invalid model"); await expect(saveButton(page)).toBeDisabled();
  await page.getByRole("textbox", { name: "Writer model ID", exact: true }).fill("custom-text-model"); await expect(saveButton(page)).toBeDisabled(); await enterPrice(page, "OpenAI · custom-text-model"); await expect(saveButton(page)).toBeEnabled();
  await page.getByLabel("Writer instructions", { exact: true }).click();
  const editor = page.getByRole("textbox", { name: "Writer additional instructions", exact: true });
  await expect(editor).toHaveAttribute("maxlength", "2000"); await editor.fill("a".repeat(2000)); await editor.press("End"); await editor.press("b"); await expect(editor).toHaveValue("a".repeat(2000));
  await page.getByRole("dialog").getByRole("button", { name: "Save AI settings", exact: true }).click(); await expect.poll(() => fixture.modelSaves.length).toBe(1); expect(fixture.modelSaves[0].roles!.writer.additional_instructions).toHaveLength(2000); expect(fixture.errors).toEqual([]);
});

test("a stale save retains role models and instructions until the administrator reloads", async ({ page, context }) => {
  const fixture = await rolesFixture(context); await open(page); fixture.state.modelConflict = true;
  await pick(page, "Story judge model", "Anthropic · Claude Haiku 5.5"); await page.getByLabel("Story judge instructions", { exact: true }).click();
  const editor = page.getByRole("textbox", { name: "Story judge additional instructions", exact: true }); await editor.fill("Keep this unsaved fixture guidance."); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click(); await enterPrice(page, "Anthropic · Claude Haiku 5.5"); await saveButton(page).click();
  await expect(panel(page).getByRole("alert")).toContainText("Your unsaved choices are retained"); await page.getByLabel("Story judge instructions", { exact: true }).click(); await expect(editor).toHaveValue("Keep this unsaved fixture guidance."); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Story judge model", exact: true })).toHaveText("Anthropic · Claude Haiku 5.5"); await expect(saveButton(page)).toBeDisabled();
  fixture.state.modelConflict = false; await panel(page).getByRole("button", { name: "Refresh AI settings", exact: true }).click();
  await page.getByLabel("Story judge instructions", { exact: true }).click(); await expect(editor).toHaveValue(""); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click(); await expect(page.getByRole("combobox", { name: "Story judge model", exact: true })).toHaveText("Same as default · Gemini · Fixture writer"); expect(fixture.modelSaves).toHaveLength(1); expect(fixture.errors).toEqual([]);
});

test("a custom speech model still requires one explicit station voice acknowledgement", async ({ page, context }) => {
  const fixture = await rolesFixture(context); await open(page);
  await pick(page, "Host voices model", "Custom model…"); await pick(page, "Host voices provider", "OpenAI");
  await page.getByRole("textbox", { name: "Host voices model ID", exact: true }).fill("fixture-custom-speech");
  await expect(panel(page)).toContainText("Sulafat, Puck"); await expect(saveButton(page)).toBeDisabled();
  await enterPrice(page, "OpenAI · fixture-custom-speech"); await page.getByLabel("Allow this change. Owners will need compatible voices for new recordings.").check(); await saveButton(page).click();
  await expect(panel(page).getByRole("status")).toContainText("AI settings saved for new jobs"); expect(fixture.modelSaves).toHaveLength(1);
  expect(fixture.modelSaves[0]).toMatchObject({ speech: { provider: "openai", model: "fixture-custom-speech" }, allow_incompatible_voices: true }); expect(fixture.renders).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("pricing is shown per role while shared models save one coordinated override", async ({ page, context }) => {
  const fixture = await rolesFixture(context); await open(page);
  await page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "Production", exact: true }).click();
  const pricing = page.getByRole("region", { name: "Model pricing", exact: true }); await pricing.getByRole("button", { name: "Edit rates", exact: true }).click();
  for (const role of textRoleIDs) await expect(pricing.getByRole("heading", { name: labels[role], exact: true })).toBeVisible();
  await pricing.getByRole("spinbutton", { name: "Writer input price", exact: true }).fill("1.23");
  for (const role of textRoleIDs) await expect(pricing.getByRole("spinbutton", { name: `${labels[role]} input price`, exact: true })).toHaveValue("1.23");
  await pricing.getByRole("button", { name: "Save rates", exact: true }).click(); await expect(pricing.getByRole("status")).toContainText("Rates saved for future requests");
  expect(fixture.rateSaves).toHaveLength(1); expect(fixture.rateSaves[0]).toHaveLength(2);
  expect(fixture.rateSaves[0].find(rate => rate.model === "fixture-writer")?.input_per_million).toBe(1.23); expect(fixture.errors).toEqual([]);
});

for (const viewport of [
  { name: "desktop-light", width: 1440, height: 1000, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 1000, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const }, { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
]) test(`${viewport.name} AI settings keep all roles and expanded instructions inside the page scroll panel`, async ({ page, context }) => {
  await page.setViewportSize(viewport); const fixture = await rolesFixture(context, viewport.theme); await open(page);
  const destination = process.env.FINALFM_AI_ROLES_CAPTURE_DIR;
  await scrollPanelTo(panel(page));
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  if (destination) { await mkdir(destination, { recursive: true }); await page.screenshot({ path: join(destination, `ai-roles-${viewport.name}.png`) }); }
  await page.getByLabel("Writer instructions", { exact: true }).click(); await page.getByRole("textbox", { name: "Writer additional instructions", exact: true }).fill("Use the source’s strongest concrete example before background context.");
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await expect.poll(() => page.getByRole("textbox", { name: "Writer additional instructions", exact: true }).evaluate(element => element.clientWidth >= 250 && element.getBoundingClientRect().right <= innerWidth)).toBe(true);
  const scroll = page.locator(".admin-area-panel"); await expect.poll(() => scroll.evaluate(element => element.scrollHeight > element.clientHeight && getComputedStyle(element).overflowY === "auto")).toBe(true);
  if (destination) await page.screenshot({ path: join(destination, `ai-instructions-${viewport.name}.png`) });
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await pick(page, "Writer model", "Custom model…"); await pick(page, "Writer provider", "OpenAI"); await page.getByRole("textbox", { name: "Writer model ID", exact: true }).fill("gpt-5.6-luna");
  await row(page, "writer").getByRole("link", { name: "Enter a price below", exact: true }).click(); await expect(page).toHaveURL(/#selected-model-prices$/);
  await expect(page.getByRole("region", { name: "Prices for selected models", exact: true }).getByRole("heading", { name: "Prices for selected models", exact: true })).toBeInViewport();
  expect(fixture.modelSaves).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});
