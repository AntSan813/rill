import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { join } from "node:path";
import type { DeveloperSettings } from "../src/lib/developer-settings-api";
import { finishSystemStory, openSystemApp, pickSetting, playSystemStory, systemFixture } from "./fixtures/system-settings";
import { defaultDeveloperSettings as defaults } from "./fixtures/system-settings-data";

const target = process.env.DEVELOPER_SCREENSHOT_DIR;

async function developerFixture(context: BrowserContext) {
  const settings = { ...defaults }, saves: DeveloperSettings[] = [];
  const state = { conflict: false };
  await context.route("**/v1/admin/settings/developer", async route => {
    if (route.request().method() === "PATCH") {
      const patch = route.request().postDataJSON(); saves.push(patch);
      if (state.conflict || patch.revision !== settings.revision) return route.fulfill({ status: 409, json: { error: "settings_changed", message: "Developer settings changed in another window. Reload before saving." } });
      Object.assign(settings, patch, { revision: settings.revision + 1 });
    }
    return route.fulfill({ json: settings });
  });
  return { settings, saves, state };
}

const layouts = [
  { width: 1440, height: 900, theme: "light" }, { width: 1440, height: 900, theme: "dark" },
  { width: 390, height: 844, theme: "light" }, { width: 390, height: 844, theme: "dark" },
] as const;

for (const layout of layouts) test(`Developer settings edit and persist at ${layout.width} ${layout.theme}`, async ({ page, context }) => {
  const app = await systemFixture(context, { theme: layout.theme });
  const fixture = await developerFixture(context);
  await page.setViewportSize(layout); await page.goto("/admin/developer");
  await expect(page.getByRole("heading", { name: "Developer", exact: true })).toBeVisible();
  await expect(page.getByText("Switches for this stage of development. They apply to new work.")).toBeVisible();
  await expect(page.getByLabel("Prepare stories", { exact: true })).toHaveText("When I press play");
  await expect(page.getByLabel("Prepare while a story plays", { exact: true })).toHaveText("2 next stories");
  await expect(page.getByLabel("Story length", { exact: true })).toHaveText("Normal");
  await expect(page.getByRole("switch", { name: "Show story details in the player", exact: true })).toBeChecked();
  if (target) await page.screenshot({ path: join(target, `developer-${layout.width}-${layout.theme}.png`) });
  await pickSetting(page, "Prepare stories", "Ahead of time");
  await pickSetting(page, "Prepare while a story plays", "0 next stories");
  await pickSetting(page, "Story length", "Short only");
  await page.getByRole("switch", { name: "Show story details in the player", exact: true }).click();
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByText("Settings saved.", { exact: true })).toBeVisible();
  expect(fixture.saves).toEqual([{ ...defaults, prepare_stories: "ahead_of_time", preparation_depth: 0, story_length: "short", show_story_details: false }]);
  await pickSetting(page, "Prepare while a story plays", "1 next story");
  await pickSetting(page, "Story length", "Normal");
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByText("Settings saved.", { exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByLabel("Prepare stories", { exact: true })).toHaveText("Ahead of time");
  await expect(page.getByLabel("Prepare while a story plays", { exact: true })).toHaveText("1 next story");
  await expect(page.getByLabel("Story length", { exact: true })).toHaveText("Normal");
  await expect(page.getByRole("switch", { name: "Show story details in the player", exact: true })).not.toBeChecked();
  await page.getByRole("switch", { name: "Show story details in the player", exact: true }).scrollIntoViewIfNeeded();
  if (target && layout.width === 390) await page.screenshot({ path: join(target, `developer-${layout.width}-${layout.theme}-player.png`) });
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});

test("Developer conflicts retain edits until an explicit reload", async ({ page, context }) => {
  await systemFixture(context); const fixture = await developerFixture(context);
  await page.goto("/admin/developer");
  await pickSetting(page, "Story length", "Short only"); fixture.state.conflict = true;
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Reload before saving");
  await expect(page.getByLabel("Story length", { exact: true })).toHaveText("Short only");
  await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled();
  fixture.settings.revision = 2; fixture.settings.story_length = "normal"; fixture.state.conflict = false;
  await page.getByRole("button", { name: "Reload settings", exact: true }).click();
  await expect(page.getByLabel("Story length", { exact: true })).toHaveText("Normal");
  await pickSetting(page, "Story length", "Short only");
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByLabel("Story length", { exact: true })).toHaveText("Normal");
});

test("Developer page is unavailable to listeners", async ({ page, context }) => {
  await systemFixture(context, { admin: false });
  let reads = 0; await context.route("**/v1/admin/settings/developer", route => { reads++; return route.fulfill({ json: defaults }); });
  await page.goto("/admin/developer");
  await expect(page.getByRole("heading", { name: "Administrator access required", exact: true })).toBeVisible();
  expect(reads).toBe(0);
});

for (const depth of [0, 1, 2] as const) test(`the player follows preparation depth ${depth}`, async ({ page, context }) => {
  const app = await systemFixture(context, { ids: ["a", "b", "c", "d"], cached: ["a"], preparationDepth: depth });
  await openSystemApp(page); await playSystemStory(page);
  await expect.poll(() => app.requests.filter(value => value.path.endsWith("/selection") && (value.body as { active_publication_id?: string })?.active_publication_id).length).toBeGreaterThan(0);
  // Complete this real preparation pass before asserting that no extra work ran.
  if (depth) await expect.poll(() => app.prepares.length).toBe(depth);
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  expect(app.prepares).toEqual(["b", "c"].slice(0, depth));
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(app.errors).toEqual([]);
});

test("depth zero prepares the next story at the boundary and waits for it", async ({ page, context }) => {
  const app = await systemFixture(context, { ids: ["a", "b"], cached: ["a"], preparationDepth: 0 });
  let release!: () => void; const gate = new Promise<void>(resolve => { release = resolve; });
  let requests = 0;
  await context.route("**/v1/listeners/*/stations/*/prepare", async route => { requests++; await gate; await route.fallback(); });
  await openSystemApp(page); await playSystemStory(page);
  await expect.poll(() => app.requests.filter(value => value.path.endsWith("/selection")).length).toBeGreaterThan(1);
  expect(requests).toBe(0);
  await finishSystemStory(page);
  await expect.poll(() => requests).toBe(1);
  await expect(page.getByText("Getting this story ready. It starts on its own when the recording is done.", { exact: true })).toBeVisible();
  release();
  await expect(page.locator(".current-story h2")).toHaveText("Fictional story B");
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(app.prepares).toEqual(["b"]);
  await page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
  expect(app.errors).toEqual([]);
});

for (const mobile of [false, true]) test(`catalog refresh time limit validates and persists on ${mobile ? "mobile" : "desktop"}`, async ({ page, context }) => {
  const app = await systemFixture(context);
  const fixture = await developerFixture(context);
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 });
  await page.goto("/admin/developer");
  const limit = page.getByLabel("Catalog refresh time limit (seconds)", { exact: true });
  await expect(limit).toHaveValue("120");
  await expect(limit).toHaveAccessibleDescription(/Each feed has its own 20-second limit/);
  for (const invalid of ["", "29", "601", "90.5"]) {
    await limit.fill(invalid);
    await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled();
  }
  await limit.fill("180");
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByText("Settings saved.", { exact: true })).toBeVisible();
  expect(fixture.saves[0]).toMatchObject({ catalog_refresh_seconds: 180 });
  await page.reload();
  await expect(limit).toHaveValue("180");
  await limit.fill("200"); fixture.state.conflict = true;
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Reload before saving");
  await expect(limit).toHaveValue("200");
  fixture.state.conflict = false;
  await page.getByRole("button", { name: "Reload settings", exact: true }).click();
  await expect(limit).toHaveValue("180");
  expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await limit.scrollIntoViewIfNeeded();
  if (process.env.FEED_FIX_SCREENSHOTS) await page.screenshot({ path: join(process.env.FEED_FIX_SCREENSHOTS, `refresh-${mobile ? "mobile" : "desktop"}.png`) });
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});
