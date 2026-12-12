import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Locator, type Page } from "@playwright/test";
import { fixture, noProduction } from "./fixtures/creator";
import { openSection, openStation, openStudio } from "./fixtures/navigation";

// This fixture holds source-module imports to inspect the loading state.
test.use({ extraHTTPHeaders: { "X-Rill-Dev-Fixture": "1" } });
test.setTimeout(60_000);

const layouts = [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
];
const gate = () => { let release!: () => void; const promise = new Promise<void>(resolve => { release = resolve; }); return { promise, release }; };

async function fixedDocument(page: Page) {
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
}
async function size(element: Locator) {
  const { width, height } = (await element.boundingBox())!;
  return { width, height };
}
async function pose(loader: Locator, fraction = .5) {
  await loader.locator(".loading-sweep").evaluate((element, fraction) => {
    element.getAnimations().forEach(animation => { animation.pause(); animation.currentTime = Number(animation.effect!.getTiming().duration) * fraction; });
  }, fraction);
}
async function capture(page: Page, loader: Locator, name: string) {
  await fixedDocument(page);
  if (!process.env.RILL_M7B_CAPTURE_DIR) return;
  await mkdir(process.env.RILL_M7B_CAPTURE_DIR, { recursive: true });
  await page.evaluate(() => document.fonts.ready);
  await pose(loader);
  await page.screenshot({ path: join(process.env.RILL_M7B_CAPTURE_DIR, `${name}.png`) });
}
async function frames(page: Page, status: Locator, loader: Locator) {
  if (!process.env.RILL_M7B_CAPTURE_DIR) return;
  const directory = join(process.env.RILL_M7B_CAPTURE_DIR, "sweep-frames");
  await mkdir(directory, { recursive: true });
  const bounds = (await status.boundingBox())!;
  for (let frame = 0; frame < 26; frame++) {
    await pose(loader, frame / 26);
    await page.screenshot({ path: join(directory, `frame-${String(frame).padStart(2, "0")}.png`), clip: { ...bounds, height: bounds.height + 20 } });
  }
}
async function animated(loader: Locator) {
  await expect(loader).toHaveAttribute("aria-hidden", "true");
  await expect(loader).toHaveAttribute("focusable", "false");
  await expect(loader.locator(".loading-sweep")).toHaveCSS("animation-name", "loading-sweep");
  await expect(loader.locator(".loading-sweep")).toHaveCSS("animation-duration", "1.3s");
  await expect(loader.locator(".loading-sweep")).toHaveCSS("animation-iteration-count", "infinite");
  expect(await loader.locator(".loading-sweep").evaluate(element => element.getAnimations().length)).toBe(1);
}

for (const layout of layouts) test(`one loader preserves loading and busy save states ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  const state = await fixture(page, { original: true, theme: layout.theme });
  const workspace = gate(), library = gate(), save = gate();
  await page.route("**/src/components/station-workspace.tsx*", async route => { await workspace.promise; await route.continue(); });
  await page.route("**/v1/channels/creator-desk/story-documents", async route => {
    await (route.request().method() === "GET" ? library.promise : save.promise);
    await route.fallback();
  });
  try {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Fixture News", exact: true })).toBeVisible();
    await openSection(page, "Stations");
    const opening = page.getByRole("status").filter({ hasText: "Opening stations…" });
    await expect(opening).toHaveText("Opening stations…");
    const panel = opening.locator(".loading-indicator");
    await expect(panel).toHaveAttribute("data-placement", "panel");
    await animated(panel);
    expect(await panel.evaluate(element => element.getBoundingClientRect().width)).toBe(await opening.evaluate(element => element.getBoundingClientRect().width));
    await expect(panel).toHaveCSS("height", "2px");
    await capture(page, panel, `page-loading-${layout.name}`);
    if (layout.name === "desktop-dark") await frames(page, opening, panel);
    workspace.release();
    await openStation(page, "Fixture Creator Desk");
    await openStudio(page, "Drafts");
    await page.getByRole("button", { name: "Generate segment", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Generate segment", exact: true });
    const loading = dialog.getByRole("status").filter({ hasText: "Loading saved stories…" });
    await expect(loading).toHaveText("Loading saved stories…");
    const inline = loading.locator(".loading-indicator");
    await expect(inline).toHaveAttribute("data-placement", "inline");
    await animated(inline);
    await capture(page, inline, `inline-status-${layout.name}`);
    library.release();
    await expect(loading).toHaveCount(0);
    await dialog.getByRole("button", { name: "Write a story", exact: true }).click();
    await page.getByLabel("Story title", { exact: true }).fill("Fictional loader review");
    await page.getByLabel("Story text", { exact: true }).fill("Fictional notes for a local loading-state check. No provider speech or reporting is generated.");
    const editor = page.getByRole("dialog", { name: "Write a story", exact: true });
    const button = editor.getByRole("button", { name: "Save story", exact: true });
    await page.evaluate(() => document.fonts.ready);
    await editor.evaluate(element => Promise.all(element.getAnimations({ subtree: true }).filter(animation => animation.effect!.getTiming().iterations !== Infinity).map(animation => animation.finished.catch(() => {}))));
    const before = await size(button);
    const iconBefore = await size(button.locator("svg"));
    await expect(button).toBeEnabled();
    await expect(button).not.toHaveAttribute("aria-busy");
    await button.click();
    await expect(button).toBeDisabled();
    await expect(button).toHaveAccessibleName("Save story");
    await expect(button).not.toHaveAttribute("aria-busy");
    await expect(editor.getByRole("status")).toHaveText("Saving story…");
    await expect(page.getByLabel("Story title", { exact: true })).toBeDisabled();
    const busy = button.locator(".loading-indicator");
    await animated(busy);
    expect(await size(button)).toEqual(before);
    expect(await size(busy)).toEqual(iconBefore);
    await capture(page, busy, `busy-save-${layout.name}`);

    await page.evaluate(() => document.documentElement.style.setProperty("--loading-loop", "2700ms"));
    await expect(busy.locator(".loading-sweep")).toHaveCSS("animation-duration", "2.7s");
    await page.emulateMedia({ reducedMotion: "reduce" });
    await expect(busy.locator(".loading-sweep")).toHaveCSS("animation-name", "none");
    expect(await busy.evaluate(element => element.getAnimations({ subtree: true }).length)).toBe(0);
    const still = await busy.locator(".loading-sweep").evaluate(element => getComputedStyle(element).transform);
    expect(still).toBe("matrix(1, 0, 0, 1, 9, 0)");
    await page.waitForTimeout(100);
    await expect(busy.locator(".loading-sweep")).toHaveCSS("transform", still);
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await expect(busy.locator(".loading-sweep")).toHaveCSS("animation-name", "loading-sweep");
    await page.evaluate(() => document.documentElement.style.removeProperty("--loading-loop"));
    await expect(busy.locator(".loading-sweep")).toHaveCSS("animation-duration", "1.3s");
    save.release();
    await expect(dialog.getByRole("heading", { name: "Fictional loader review", exact: true })).toBeVisible();
    expect(state.documentWrites).toHaveLength(1);
    expect(state.generationRequests).toEqual([]);
    noProduction(state);
    await fixedDocument(page);
  } finally { workspace.release(); library.release(); save.release(); }
});
