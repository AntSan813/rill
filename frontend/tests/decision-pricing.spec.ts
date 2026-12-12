import { expect, test } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { systemFixture, openSystemApp, openProductionSettings } from "./fixtures/system-settings";
import type { ModelRate } from "../src/lib/api";

for (const viewport of [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
]) test(`${viewport.name} decision comparison rates save without production or document overflow`, async ({ page, context }) => {
  await page.setViewportSize(viewport);
  const fixture = await systemFixture(context, { theme: viewport.theme });
  const models = [
    { model: "gemini-3.5-flash-lite", role: "Dialogue & review", input: .3, output: 2.5, cached: .03 },
    { model: "gemini-3.8-flash-tts", role: "Host voices", input: .5, output: 9, cached: .125 },
    { model: "typesafe/jev-1.13", role: "Jev comparison", input: .042, output: 0, cached: .042 },
    { model: "openai/gpt-5.6-luna", role: "Luna comparison", input: .2, output: 1.2, cached: .02 },
    { model: "anthropic/claude-haiku-4.5", role: "Haiku comparison", input: 1, output: 5, cached: .1 },
  ].map(value => {
    const provider = value.model.startsWith("gemini") ? "gemini" : "openrouter";
    return { name: provider, model: value.model, role: value.role, namespace: `fixture-${provider}`, mode: "generated", tracking_available: true, rate: { provider, model: value.model, namespace: `fixture-${provider}`, input_per_million: value.input, output_per_million: value.output, cached_input_per_million: value.cached, source: provider === "openrouter" ? `https://openrouter.ai/${value.model} · verified 2026-10-08` : "Google standard paid pricing · verified 2026-10-02" } };
  });
  const saves: { version: number; rates: ModelRate[] }[] = [];
  let version = 1;
  await page.route("**/v1/settings/pricing", async route => {
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON() as typeof saves[number];
      saves.push(body);
      expect(body.version).toBe(version);
      for (const model of models) Object.assign(model.rate, body.rates.find(value => value.model === model.model));
      version++;
    }
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ settings: { version, tracking_started_at: "2026-10-08T12:00:00Z", rates: models.map(value => value.rate) }, models }) });
  });
  await openSystemApp(page);
  await openProductionSettings(page);
  const prices = page.getByRole("region", { name: "Model pricing", exact: true });
  for (const model of models) await expect(prices.getByText(model.model, { exact: true })).toBeVisible();
  await expect(prices.locator(".rate-row").filter({ hasText: "typesafe/jev-1.13" }).locator(".rate-fields strong")).toHaveText(["$0.042", "$0.00", "$0.042"]);
  await expect(prices.locator(".rate-row").filter({ hasText: "gemini-3.8-flash-tts" }).locator(".rate-fields strong")).toHaveText(["$0.50", "$9.00", "$0.125"]);
  await prices.getByRole("button", { name: "Edit rates", exact: true }).click();
  await expect(prices.getByRole("spinbutton", { name: "Jev comparison output price", exact: true })).toHaveValue("0");
  await expect(prices.getByRole("spinbutton", { name: "Jev comparison input price", exact: true })).toHaveValue("0.042");
  await expect(prices.getByRole("spinbutton", { name: "Host voices cached input price", exact: true })).toHaveValue("0.125");
  await prices.getByRole("spinbutton", { name: "Luna comparison input price", exact: true }).fill("0.25");
  const save = prices.getByRole("button", { name: "Save rates", exact: true });
  await save.scrollIntoViewIfNeeded();
  await expect(save).toBeInViewport();
  await expect.poll(() => page.evaluate(() => ({ height: document.documentElement.scrollHeight, width: document.documentElement.scrollWidth, y: scrollY }))).toEqual({ height: viewport.height, width: viewport.width, y: 0 });
  const target = process.env.FINALFM_DECISION_CAPTURE_DIR;
  if (target) {
    await mkdir(target, { recursive: true });
    await page.screenshot({ path: join(target, `decision-rates-${viewport.name}.png`) });
  }
  await save.click();
  await expect(prices.getByRole("status")).toContainText("Rates saved for future requests");
  expect(saves).toHaveLength(1);
  expect(saves[0].rates).toHaveLength(5);
  expect(saves[0].rates.find(value => value.model === "openai/gpt-5.6-luna")?.input_per_million).toBe(.25);
  expect(fixture.modelSaves).toEqual([]);
  expect(fixture.prepares).toEqual([]);
  expect(fixture.renders).toEqual([]);
  expect(fixture.errors).toEqual([]);
});
