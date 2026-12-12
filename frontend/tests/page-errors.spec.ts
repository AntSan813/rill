import { expect, test, type Page } from "@playwright/test";
import { fixture } from "./fixtures/creator";
import { openSection, player } from "./fixtures/navigation";

// These fixtures replace source modules to exercise loading/render failures.
test.use({ extraHTTPHeaders: { "X-Rill-Dev-Fixture": "1" } });
const workspaceModule = "**/src/components/station-workspace.tsx*";
const updated = "Rill has been updated.";
const failed = "This page failed to display.";
// Reloading the document re-imports every dev-server module, which on a loaded
// machine can outlast the default timeouts.
const afterReload = { timeout: 20_000 };
test.slow();
type Probe = Window & { errorAudio: HTMLAudioElement | null };

function documentLoads(page: Page) {
  const loads: string[] = [];
  page.on("request", request => { if (request.isNavigationRequest() && request.frame() === page.mainFrame()) loads.push(request.url()); });
  return loads;
}

async function missingWorkspace(page: Page) {
  await page.route(workspaceModule, route => route.fulfill({ status: 404, contentType: "text/javascript", body: "" }));
}

async function brokenWorkspace(page: Page, message = "Private fixture traceback") {
  await page.route(workspaceModule, route => route.fulfill({ contentType: "text/javascript", body: `export function StationWorkspace() { throw new Error(${JSON.stringify(message)}); }` }));
}

async function start(page: Page, theme: "dark" | "light" = "dark") {
  const state = await fixture(page, { theme });
  await page.addInitScript(() => {
    const target = window as Probe; target.errorAudio = null;
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) { super(src); this.addEventListener("playing", () => { if (this.src.includes("/v1/segments/")) target.errorAudio = this; }); }
    };
  });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Fixture News", exact: true })).toBeVisible();
  return state;
}

async function play(page: Page) {
  await player(page).getByRole("button", { name: "Play", exact: true }).click();
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => !!(window as Probe).errorAudio && !(window as Probe).errorAudio!.paused)).toBe(true);
}

async function shellPresent(page: Page) {
  await expect(page.getByRole("link", { name: "Rill home", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Account: / })).toBeVisible();
  await expect(page.getByText("Unexpected Application Error!")).toHaveCount(0);
}

async function reload(page: Page) {
  await Promise.all([page.waitForEvent("load"), page.getByRole("button", { name: "Reload", exact: true }).click()]);
}

test("a missing account bundle offers Reload and recovers without starting playback", async ({ page }) => {
  const state = await fixture(page);
  const routerModule = "**/src/router.tsx*";
  await page.route(routerModule, route => route.fulfill({ status: 404, contentType: "text/javascript", body: "" }));
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "The app couldn’t finish loading.", exact: true })).toBeVisible();
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
  await page.unroute(routerModule);
  await reload(page);
  await expect(page.getByRole("heading", { name: "Fixture News", exact: true })).toBeVisible(afterReload);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("a missing station workspace reloads once, preserves the address and recovers through Reload", async ({ page }) => {
  const loads = documentLoads(page);
  const state = await fixture(page);
  await missingWorkspace(page);
  await page.goto("/stations/creator-desk?review=1#studio");
  await expect.poll(() => loads.length).toBe(2);
  await expect(page.getByRole("heading", { name: updated, exact: true })).toBeVisible(afterReload);
  await page.waitForLoadState("networkidle");
  expect(loads).toHaveLength(2);
  await expect(page).toHaveURL(/\/stations\/creator-desk\?review=1#studio$/);
  await shellPresent(page);
  await page.unroute(workspaceModule);
  await reload(page);
  await expect(page.getByRole("heading", { name: "Fixture Creator Desk", exact: true })).toBeVisible(afterReload);
  expect(loads).toHaveLength(3);
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]);
});

test("a missing station workspace preserves playing audio and waits for an explicit Reload", async ({ page }) => {
  const loads = documentLoads(page);
  const state = await start(page);
  await play(page);
  await missingWorkspace(page);
  await openSection(page, "Stations");
  await expect(page.getByRole("heading", { name: updated, exact: true })).toBeVisible();
  await shellPresent(page);
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  const elapsed = await page.evaluate(() => (window as Probe).errorAudio!.currentTime);
  await expect.poll(() => page.evaluate(() => !(window as Probe).errorAudio!.paused && (window as Probe).errorAudio!.currentTime)).toBeGreaterThan(elapsed);
  await page.waitForLoadState("networkidle");
  expect(loads).toHaveLength(1);
  expect(state.audio).toEqual(["/v1/segments/reported-v1/audio"]);
  await player(page).getByRole("button", { name: "Pause", exact: true }).click();
  await expect(player(page).getByRole("button", { name: "Play", exact: true })).toBeVisible();
  await page.waitForLoadState("networkidle"); expect(loads).toHaveLength(1);
  await page.unroute(workspaceModule);
  await reload(page);
  await expect(page.getByRole("heading", { name: "Stations", exact: true })).toBeVisible(afterReload);
  expect(loads).toHaveLength(2);
});

test("a page render error keeps audio and navigation alive without exposing the error", async ({ page }) => {
  const loads = documentLoads(page);
  await start(page); await play(page); await brokenWorkspace(page);
  await openSection(page, "Stations");
  await expect(page.getByRole("heading", { name: failed, exact: true })).toBeVisible();
  await expect(page.getByRole("main")).not.toContainText("Private fixture traceback");
  await shellPresent(page);
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await page.getByRole("link", { name: "Back to listening", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Fixture News", exact: true })).toBeVisible();
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await openSection(page, "Stations");
  await expect(page.getByRole("heading", { name: failed, exact: true })).toBeVisible();
  expect(loads).toHaveLength(1);
  await page.unroute(workspaceModule);
  await reload(page);
  await expect(page.getByRole("heading", { name: "Stations", exact: true })).toBeVisible(afterReload);
  expect(loads).toHaveLength(2);
});

test("a Shell render error uses the full-page fallback and recovers through Reload", async ({ page }) => {
  await fixture(page);
  await page.route("**/src/shell.tsx*", route => route.fulfill({ contentType: "text/javascript", body: 'export function Shell() { throw new Error("Private shell traceback"); }' }));
  await page.goto("/stations");
  await expect(page.getByRole("heading", { name: failed, exact: true })).toBeVisible();
  await expect(page.locator("body")).not.toContainText("Private shell traceback");
  await expect(page.getByText("Unexpected Application Error!")).toHaveCount(0);
  await page.unroute("**/src/shell.tsx*");
  await reload(page);
  await expect(page.getByRole("heading", { name: "Stations", exact: true })).toBeVisible(afterReload);
});

for (const operation of ["access", "write"] as const) {
  test(`unavailable session storage (${operation}) shows the update notice without reloading`, async ({ page }) => {
    const loads = documentLoads(page);
    await start(page);
    await page.evaluate(operation => {
      if (operation === "access") Object.defineProperty(window, "sessionStorage", { get() { throw new DOMException("Fixture blocks storage", "SecurityError"); } });
      else sessionStorage.setItem = () => { throw new DOMException("Fixture blocks writes", "QuotaExceededError"); };
    }, operation);
    await missingWorkspace(page); await openSection(page, "Stations");
    await expect(page.getByRole("heading", { name: updated, exact: true })).toBeVisible();
    await page.waitForLoadState("networkidle");
    expect(loads).toHaveLength(1); await shellPresent(page);
  });
}

for (const message of ["error loading dynamically imported module", "Importing a module script failed.", "Unable to preload CSS for /assets/analytics-parts-old.css"]) {
  test(`recognizes the import failure: ${message}`, async ({ page }) => {
    const loads = documentLoads(page);
    await start(page);
    await page.route(workspaceModule, route => route.fulfill({ contentType: "text/javascript", body: `throw new TypeError(${JSON.stringify(message)}); export function StationWorkspace() {}` }));
    await openSection(page, "Stations");
    await expect.poll(() => loads.length).toBe(2);
    await expect(page.getByRole("heading", { name: updated, exact: true })).toBeVisible(afterReload);
    await page.waitForLoadState("networkidle"); expect(loads).toHaveLength(2);
  });
}

test("an old automatic reload marker allows one new recovery attempt", async ({ page }) => {
  const loads = documentLoads(page);
  await start(page);
  await page.evaluate(() => sessionStorage.setItem("rill.page-reload", String(Date.now() - 120_000)));
  await missingWorkspace(page); await openSection(page, "Stations");
  await expect.poll(() => loads.length).toBe(2);
  await expect(page.getByRole("heading", { name: updated, exact: true })).toBeVisible(afterReload);
  await page.waitForLoadState("networkidle"); expect(loads).toHaveLength(2);
});

for (const [error, size, theme] of [["updated", "desktop", "dark"], ["generic", "phone", "light"]] as const) {
  test(`${error} page error fits ${size} ${theme} with reduced motion`, async ({ page }, testInfo) => {
    await page.setViewportSize(size === "desktop" ? { width: 1440, height: 900 } : { width: 390, height: 844 });
    await page.emulateMedia({ reducedMotion: "reduce" });
    await start(page, theme); await play(page);
    if (error === "updated") await missingWorkspace(page); else await brokenWorkspace(page);
    await openSection(page, "Stations");
    await expect(page.getByRole("heading", { name: error === "updated" ? updated : failed, exact: true })).toBeVisible();
    await shellPresent(page); await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
    const dimensions = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight }));
    expect(dimensions.width).toBe(dimensions.viewportWidth); expect(dimensions.height).toBe(dimensions.viewportHeight);
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({ path: testInfo.outputPath(`${error}-${size}-${theme}.png`) });
  });
}
