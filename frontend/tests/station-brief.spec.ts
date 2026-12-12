import { expect, test, type Page } from "@playwright/test";
import { fixture } from "./fixtures/creator";

async function briefFixture(page: Page, theme: "light" | "dark" = "light", conflict = false) {
  const state = await fixture(page, { theme });
  const writes: { settings_version: number; brief?: string; writing_instructions?: string }[] = [];
  state.owner.brief = "AI research and useful product launches. Leave out ticket sales.";
  state.owner.writing_instructions = "Explain the context and the reported limits in plain language.";
  await page.route("**/v1/channels/creator-desk", async route => {
    const request = route.request();
    if (request.method() === "PATCH") {
      const body = request.postDataJSON(); writes.push(body);
      if (conflict) { conflict = false; state.owner.settings_version = 2; state.owner.brief = "A newer saved station brief."; return route.fulfill({ status: 409, json: { error: "settings_changed", message: "Station settings changed in another window. Reload before saving." } }); }
      expect(body.settings_version).toBe(state.owner.settings_version);
      Object.assign(state.owner, body, { settings_version: state.owner.settings_version! + 1 });
    }
    return route.fulfill({ json: { ...state.owner, can_edit: true, owned: true, category: "my" } });
  });
  await page.goto("/stations/creator-desk/studio/brief");
  const form = page.getByRole("form", { name: "Station brief and writing instructions", exact: true });
  await expect(form.getByLabel("Station brief", { exact: true })).toHaveValue(state.owner.brief);
  return { ...state, writes, form };
}

for (const layout of [
  { name: "desktop-light", width: 1440, height: 1000, theme: "light" as const },
  { name: "desktop-dark", width: 1440, height: 1000, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
]) test(`Studio saves station brief and writing instructions ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  const state = await briefFixture(page, layout.theme);
  await state.form.getByLabel("Station brief", { exact: true }).fill("AI research, meaningful launches and policy. Leave out ticket sales.");
  await state.form.getByLabel("Writing instructions", { exact: true }).fill("Give consequential stories room for a deep dive. Explain technical terms and preserve uncertainty.");
  await expect(state.form.getByRole("button", { name: "Save brief & instructions", exact: true })).toBeEnabled();
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: layout.width, height: layout.height });
  await state.form.getByRole("heading", { name: "Station brief", exact: true }).scrollIntoViewIfNeeded();
  await page.evaluate(() => document.fonts.ready);
  if (process.env.STORY_JUDGE_CAPTURE_DIR) await page.screenshot({ path: `${process.env.STORY_JUDGE_CAPTURE_DIR}/station-brief-${layout.name}.png`, animations: "disabled" });
  const detail = page.locator(".station-detail");
  await detail.evaluate(element => element.scrollTo({ top: element.scrollHeight, behavior: "instant" }));
  const writing = state.form.getByLabel("Writing instructions", { exact: true });
  await writing.click();
  await expect(writing).toBeFocused();
  await expect(page.locator("#station-writing-help")).toBeInViewport();
  if (process.env.STORY_JUDGE_CAPTURE_DIR) await page.screenshot({ path: `${process.env.STORY_JUDGE_CAPTURE_DIR}/station-writing-${layout.name}.png`, animations: "disabled" });
  await state.form.getByRole("button", { name: "Save brief & instructions", exact: true }).click();
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0]).toEqual({ settings_version: 1, brief: "AI research, meaningful launches and policy. Leave out ticket sales.", writing_instructions: "Give consequential stories room for a deep dive. Explain technical terms and preserve uncertainty." });
  await expect(state.form.getByRole("status")).toHaveText("All changes saved.");
  await page.reload();
  await expect(state.form.getByLabel("Writing instructions", { exact: true })).toHaveValue("Give consequential stories room for a deep dive. Explain technical terms and preserve uncertainty.");
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

test("Studio brief cancellation keeps edits local; clearing persists both fields", async ({ page }) => {
  const state = await briefFixture(page);
  await state.form.getByLabel("Station brief", { exact: true }).fill("Unsaved local brief.");
  await state.form.getByLabel("Writing instructions", { exact: true }).fill("Unsaved local style.");
  await state.form.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(state.form.getByLabel("Station brief", { exact: true })).toHaveValue(state.owner.brief!);
  expect(state.writes).toEqual([]);
  for (const label of ["Station brief", "Writing instructions"]) { const field = state.form.getByLabel(label, { exact: true }); await expect(field).toHaveAttribute("maxlength", "1000"); await field.fill(""); }
  await state.form.getByRole("button", { name: "Save brief & instructions", exact: true }).click();
  await expect(state.form.getByRole("status")).toHaveText("All changes saved.");
  await page.reload();
  await expect(state.form.getByLabel("Station brief", { exact: true })).toHaveValue("");
  await expect(state.form.getByLabel("Writing instructions", { exact: true })).toHaveValue("");
  expect(state.writes).toEqual([{ settings_version: 1, brief: "", writing_instructions: "" }]);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});

test("Studio brief conflict retains local text until deliberate reload", async ({ page }) => {
  const state = await briefFixture(page, "dark", true);
  await state.form.getByLabel("Station brief", { exact: true }).fill("My unsaved proposal.");
  await state.form.getByRole("button", { name: "Save brief & instructions", exact: true }).click();
  await expect(state.form.getByRole("alert")).toContainText("changed in another window");
  await expect(state.form.getByLabel("Station brief", { exact: true })).toHaveValue("My unsaved proposal.");
  await expect(state.form.getByRole("button", { name: "Save brief & instructions", exact: true })).toBeDisabled();
  await state.form.getByRole("button", { name: "Reload station", exact: true }).click();
  await expect(state.form.getByLabel("Station brief", { exact: true })).toHaveValue("A newer saved station brief.");
  expect(state.writes).toHaveLength(1); expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});
