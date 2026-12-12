import { expect, test, type Page } from "@playwright/test";
import { systemFixture } from "./fixtures/system-settings";
import { analyticsSystemSeed } from "./fixtures/analytics";
import { routeInsights } from "./fixtures/insights";
import { adminNavigation, openAccountPage, type AdminArea } from "./fixtures/navigation";

type MotionProbe = Window & {
  adminMotion: { transitions: number; targets: Element[] };
  adminNodes: Record<string, Element>;
};
const stamp = "2026-10-12T12:00:00Z";
const layouts = [
  { name: "desktop dark", width: 1440, height: 900, theme: "dark" },
  { name: "phone light", width: 390, height: 844, theme: "light" },
] as const;

async function probe(page: Page) {
  await page.addInitScript(() => {
    const state = (window as MotionProbe).adminMotion = { transitions: 0, targets: [] };
    const start = document.startViewTransition;
    document.startViewTransition = function (options) {
      state.transitions++;
      return start.call(this, options);
    };
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) {
      state.targets.push(this);
      return animate.call(this, frames, options);
    };
  });
}

async function records(page: Page) {
  await routeInsights(page);
  await page.route("**/v1/admin/pipeline?*", route => route.fulfill({ json: {
    at: stamp, sources: [{ id: "fixture-feed", name: "Fictional feed", kind: "rss", url: "https://fixture.example/rss", categories: ["AI"], access: "public", enabled: true, version: 1 }],
    topics: [{ id: "fixture-topic", name: "Fictional topic", description: "", keywords: ["model"], enabled: true, version: 1 }], connections: [],
    counts: { sources: 1, topics: 1, articles: 0, stories: 0, segments: 0, shows: 0 },
    news: { enabled: true, refreshing: false, producing: false }, editions: [], fetches: [], events: [],
  } }));
  await page.route("**/v1/admin/accounts?*", route => route.fulfill({ json: { accounts: [] } }));
  await page.route("**/v1/admin/invitations", route => route.fulfill({ json: { invitations: [] } }));
  await page.route("**/v1/admin/reports?*", route => route.fulfill({ json: { reports: [] } }));
  await page.route("**/v1/admin/insights?*", route => route.fulfill({ json: analyticsSystemSeed(30) }));
}

async function remember(page: Page, selectors: Record<string, string>) {
  await page.evaluate(selectors => {
    const nodes = (window as MotionProbe).adminNodes ||= {};
    for (const [name, selector] of Object.entries(selectors)) nodes[name] = document.querySelector(selector)!;
    (window as MotionProbe).adminMotion.targets = [];
    (window as MotionProbe).adminMotion.transitions = 0;
  }, selectors);
}

async function unchanged(page: Page, selectors: Record<string, string>) {
  expect(await page.evaluate(selectors => Object.entries(selectors).every(([name, selector]) => {
    const original = (window as MotionProbe).adminNodes[name];
    return original.isConnected && original === document.querySelector(selector);
  }), selectors)).toBe(true);
}

async function contentMotion(page: Page, selector: string, count: number) {
  expect(await page.evaluate(() => (window as MotionProbe).adminMotion.transitions)).toBe(0);
  expect(await page.evaluate(selector => (window as MotionProbe).adminMotion.targets.map(target => target === document.querySelector(selector)), selector)).toEqual(Array(count).fill(true));
}

for (const layout of layouts) {
  test(`Admin navigation preserves the sidebar and chrome and animates only content on ${layout.name}`, async ({ page, context }) => {
    const state = await systemFixture(context, { theme: layout.theme });
    await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "no-preference" });
    await probe(page); await records(page); await page.goto("/admin");
    await expect(page.getByRole("heading", { name: "Overview", exact: true })).toBeVisible();
    const selectors = { sidebar: ".admin-nav", header: ".app-header", main: "#main", scroller: ".admin-area-panel" };
    await remember(page, selectors);
    const areas: AdminArea[] = ["Production", "AI", "Sources & topics", "Pipeline", "Accounts", "Reports", "Insights", "Advertising", "Overview"];
    for (const [index, area] of areas.entries()) {
      await adminNavigation(page).getByRole("link", { name: area, exact: true }).click();
      await expect(page.locator(".admin-area-panel h1")).toHaveText(area);
      await unchanged(page, selectors); await contentMotion(page, ".admin-route-content", index + 1);
    }
    await page.goBack(); await expect(page.locator(".admin-area-panel h1")).toHaveText("Advertising");
    await unchanged(page, selectors); await contentMotion(page, ".admin-route-content", areas.length + 1);
    expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]); expect(state.errors).toEqual([]);
  });

  test(`Admin inner tabs keep their bar and heading mounted and honor reduced motion on ${layout.name}`, async ({ page, context }) => {
    const state = await systemFixture(context, { theme: layout.theme });
    await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "no-preference" });
    await probe(page); await records(page); await page.goto("/admin/sources");
    const tabs = page.getByRole("tablist", { name: "Sources & topics sections", exact: true });
    await expect(tabs).toBeVisible();
    const selectors = { sidebar: ".admin-nav", header: ".app-header", heading: ".page-header", tabs: '[role="tablist"]' };
    await remember(page, selectors);
    await tabs.getByRole("tab", { name: /^Topics/ }).click(); await expect(page.getByRole("heading", { name: "Topics", exact: true })).toBeVisible();
    await unchanged(page, selectors); await contentMotion(page, ".admin-tab-panel", 1);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await tabs.getByRole("tab", { name: /^Sources/ }).click(); await expect(page.getByRole("heading", { name: "Sources", exact: true })).toBeVisible();
    await unchanged(page, selectors); await contentMotion(page, ".admin-tab-panel", 1);
    await adminNavigation(page).getByRole("link", { name: "Pipeline", exact: true }).click();
    const pipeline = page.getByRole("tablist", { name: "Pipeline sections", exact: true }); await expect(pipeline).toBeVisible();
    await remember(page, { tabs: '[role="tablist"]', heading: ".page-header" });
    await pipeline.getByRole("tab", { name: "Queues", exact: true }).click(); await expect(page.getByRole("heading", { name: "From story to show", exact: true })).toBeVisible();
    await unchanged(page, selectors); await contentMotion(page, ".admin-tab-panel", 0);
    await adminNavigation(page).getByRole("link", { name: "Production", exact: true }).click();
    await expect(page.locator(".admin-area-panel h1")).toHaveText("Production"); await unchanged(page, { sidebar: selectors.sidebar, header: selectors.header });
    await contentMotion(page, ".admin-route-content", 0);
    expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]); expect(state.errors).toEqual([]);
  });

  test(`Account menu returns to Admin Overview without a page transition on ${layout.name}`, async ({ page, context }) => {
    const state = await systemFixture(context, { theme: layout.theme });
    await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "no-preference" });
    await probe(page); await records(page); await page.goto("/admin/production");
    await expect(page.getByRole("heading", { name: "Production", exact: true })).toBeVisible();
    const selectors = { sidebar: ".admin-nav", header: ".app-header", main: "#main", scroller: ".admin-area-panel" };
    await remember(page, selectors);
    await openAccountPage(page, "Admin"); await expect(page.locator(".admin-area-panel h1")).toHaveText("Overview");
    await unchanged(page, selectors); await contentMotion(page, ".admin-route-content", 1);
    await adminNavigation(page).getByRole("link", { name: "Production", exact: true }).click();
    await expect(page.locator(".admin-area-panel h1")).toHaveText("Production");
    await page.emulateMedia({ reducedMotion: "reduce" }); await remember(page, selectors);
    await openAccountPage(page, "Admin"); await expect(page.locator(".admin-area-panel h1")).toHaveText("Overview");
    await unchanged(page, selectors); await contentMotion(page, ".admin-route-content", 0);
    expect(state.prepares).toEqual([]); expect(state.renders).toEqual([]); expect(state.errors).toEqual([]);
  });
}

test("the phone admin strip highlights the current area and keeps it in view", async ({ page, context }) => {
  const state = await systemFixture(context, { theme: "dark" });
  await page.setViewportSize({ width: 390, height: 844 }); await records(page);
  const strip = adminNavigation(page);
  const inView = (name: string) => strip.getByRole("link", { name, exact: true }).evaluate(link => {
    const box = link.getBoundingClientRect(), frame = link.parentElement!.getBoundingClientRect();
    return box.left >= frame.left - 1 && box.right <= frame.right + 1;
  });
  const expectCurrent = async (name: AdminArea) => {
    await expect(page.locator(".admin-area-panel h1")).toHaveText(name);
    await expect(strip.locator('[aria-current="page"]')).toHaveText(name);
    await expect.poll(() => inView(name)).toBe(true);
  };
  await page.goto("/admin/insights");
  expect(await strip.evaluate(element => element.scrollWidth > element.clientWidth)).toBe(true);
  await expectCurrent("Insights");
  await strip.getByRole("link", { name: "Pipeline", exact: true }).click(); await expectCurrent("Pipeline");
  await strip.getByRole("link", { name: "Overview", exact: true }).click(); await expectCurrent("Overview");
  await page.goBack(); await expectCurrent("Pipeline");
  expect(state.errors).toEqual([]);
});
