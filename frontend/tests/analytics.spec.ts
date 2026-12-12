import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixtureAccess } from "./fixtures/access";
import { analyticsOwnerSeed, analyticsSystemSeed } from "./fixtures/analytics";
import { insightsResponse } from "./fixtures/insights";
import type { AnalyticsPeriod } from "../src/lib/analytics-api";

type Options = { panel?: "owner" | "system"; empty?: boolean; unknown?: boolean; errorOnce?: boolean; errorsRemaining?: number; denied?: boolean; dark?: boolean };
async function fixture(page: Page, options: Options = {}) {
  const calls: { path: string; query: string; method: string }[] = [], errors: string[] = [], violations: string[] = [];
  const expires = new Date(Date.now() + 3600000).toISOString();
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url());
    calls.push({ path: url.pathname, query: url.search, method: request.method() });
    if (request.headers()["x-finalfm-listener"] || request.headers()["x-finalfm-admin"]) violations.push(url.pathname);
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    if (url.pathname === "/v1/auth/session") return json({ mode: "invited", authenticated: true, principal: { account_id: "fixture-account", listener_id: "fixture-listener", role: options.denied ? "listener" : "admin", handle: "FixtureOperator" }, expires_at: expires, access: fixtureAccess(options.denied ? "free" : "studio") });
    if (url.pathname === "/v1/channels") return json([{ id: "ai-tech", name: "The AI Signal", visibility: "public", owned: true }, { id: "politics", name: "The Politics Desk", visibility: "public", owned: false }]);
    const insight = insightsResponse(url, options);
    if (insight !== undefined) {
      if (options.denied) return json({ error: "admin_required", message: "Only an administrator can read system analytics." }, 403);
      if (options.errorOnce) { options.errorOnce = false; return json({ error: "analytics_unavailable", message: "Analytics temporarily unavailable." }, 503); }
      if (options.errorsRemaining) { options.errorsRemaining--; return json({ error: "analytics_unavailable", message: "Analytics temporarily unavailable." }, 503); }
      return json(insight);
    }
    if (url.pathname.endsWith("/owner-insights") || url.pathname === "/v1/admin/insights") {
      if (options.denied) return json(url.pathname.includes("/admin/") ? { error: "admin_required", message: "Only an administrator can read system analytics." } : { error: "plan_required", message: "Creator or Studio access is required for owner analytics. Your saved work is still available.", capability: "owner_analytics", required_tier: "creator" }, 403);
      if (options.errorOnce) { options.errorOnce = false; return json({ error: "analytics_unavailable", message: "Analytics temporarily unavailable." }, 503); }
      if (options.errorsRemaining) { options.errorsRemaining--; return json({ error: "analytics_unavailable", message: "Analytics temporarily unavailable." }, 503); }
      const days = Number(url.searchParams.get("days")) as AnalyticsPeriod;
      return json(url.pathname.includes("/admin/") ? analyticsSystemSeed(days, options) : analyticsOwnerSeed(days, options));
    }
    return json({ error: "unexpected_fixture_route", message: url.pathname }, 500);
  });
  await page.route("**/__analytics_fixture__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module">
    const refresh = (await import('/@react-refresh')).default;
    refresh.injectIntoGlobalHook(window); window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type; window.__vite_plugin_react_preamble_installed__ = true;
    window.analyticsFixtureDark = ${!!options.dark}; window.analyticsFixturePanel = ${JSON.stringify(options.panel || "owner")};
    await import('/tests/fixtures/analytics-app.tsx');
    </script></body></html>` }));
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname === "/v1/auth/session"),
    page.goto("/__analytics_fixture__"),
  ]);
  const view = page.getByRole("region", { name: options.panel === "system" ? "System analytics" : "Owner audience totals" });
  await expect(view).toBeVisible();
  return { calls, errors, violations, view };
}

function readOnly(state: Awaited<ReturnType<typeof fixture>>) {
  expect(state.calls.every(call => call.method === "GET")).toBe(true);
  expect(state.calls.some(call => call.path.endsWith("/audio") || call.path.endsWith("/produce") || call.path.includes("/transitions/"))).toBe(false);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
}

test("owner chooses bounded periods, reads daily zeroes and sees immutable publication labels", async ({ page }) => {
  const state = await fixture(page);
  await expect(state.view.getByTestId("owner-returning")).toHaveText("2");
  await state.view.getByLabel("Owner analytics period").selectOption("7");
  await expect.poll(() => state.calls.filter(call => call.path.endsWith("/owner-insights")).at(-1)?.query).toBe("?days=7");
  await state.view.getByRole("button", { name: "Show daily values" }).click();
  let daily = state.view.getByRole("table", { name: /Daily values/ });
  await expect(daily.getByRole("row")).toHaveCount(8);
  await expect(daily.getByRole("row", { name: "2026-09-29 0 0", exact: true })).toBeVisible();
  await state.view.getByLabel("Owner analytics period").selectOption("90");
  await expect.poll(() => state.calls.filter(call => call.path.endsWith("/owner-insights")).at(-1)?.query).toBe("?days=90");
  await state.view.getByRole("button", { name: "Show daily values" }).click();
  daily = state.view.getByRole("table", { name: /Daily values/ });
  await expect(daily.getByRole("row")).toHaveCount(91);
  await state.view.getByLabel("Performance grouping").selectOption("publications");
  await expect(state.view.getByRole("rowheader", { name: /Fictional architecture update/ })).toBeVisible();
  await expect(state.view.getByRole("table", { name: "Publication performance", exact: true })).toBeVisible();
  readOnly(state);
});

test("system catalog shows observed listeners and preserves unknown provider costs", async ({ page }) => {
  const state = await fixture(page, { panel: "system" });
  await expect(state.view.getByTestId("system-listeners")).toHaveText("3");
  await state.view.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  await expect.poll(() => state.calls.filter(call => call.path === "/v1/admin/insights/metrics").some(call => {
    const query = new URLSearchParams(call.query);
    return Date.parse(query.get("to")!) - Date.parse(query.get("from")!) >= 27 * 86400000;
  })).toBe(true);
  await state.view.getByRole("tab", { name: "Cost", exact: true }).click();
  await expect(state.view.getByRole("heading", { name: "What it costs to be heard", exact: true })).toBeVisible();
  await expect(state.view).toContainText("$2.73");
  await expect(state.view).toContainText(/unknown cost/i);
  readOnly(state);
});

test("unknown publication lineage stays unknown while observed audience and publication activity remain visible", async ({ page }) => {
  const state = await fixture(page, { unknown: true });
  await expect(state.view.getByTestId("owner-treatments")).toHaveText("Unknown");
  await expect(state.view.getByTestId("owner-listeners")).toHaveText("3");
  await expect(state.view.getByRole("rowheader", { name: /Fictional architecture update/ })).toBeVisible();
  readOnly(state);
});

// System Insights now uses the generic catalog; its view and failure cases live
// in admin-insights.spec.ts. Keep the owner contract independently covered.
for (const panel of ["owner"] as const) {
  test(`${panel} empty analytics and transient failures have readable recovery states`, async ({ page }) => {
    await page.clock.install();
    const state = await fixture(page, { panel, empty: true, errorOnce: true });
    const endpoint = panel === "owner" ? "/owner-insights" : "/v1/admin/insights";
    await expect.poll(() => state.calls.filter(call => call.path.endsWith(endpoint)).length).toBe(1);
    await expect(state.view.getByRole("alert")).toContainText("Analytics temporarily unavailable.");
    await state.view.getByRole("button", { name: panel === "owner" ? "Retry totals" : "Retry insights", exact: true }).click();
    await expect(state.view.getByTestId(panel === "owner" ? "owner-listeners" : "system-listeners")).toHaveText("0");
    expect(state.calls.filter(call => call.path.endsWith(endpoint))).toHaveLength(2);
    await expect(state.view.getByRole("alert")).toHaveCount(0);
    await expect(state.view.getByText(panel === "owner" ? "No publication or measured publication activity in this period." : "No recorded provider attempts in this period.", { exact: true })).toBeVisible();
    readOnly(state);
  });
  test(`${panel} analytics fail immediately and recover through the manual retry button`, async ({ page }) => {
    const time = new Date("2026-10-19T12:00:00Z");
    await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
    const state = await fixture(page, { panel, errorsRemaining: 1 });
    const endpoint = panel === "owner" ? "/owner-insights" : "/v1/admin/insights";
    const calls = () => state.calls.filter(call => call.path.endsWith(endpoint));
    await expect.poll(() => calls().length).toBe(1);
    await expect(state.view.getByRole("alert")).toContainText("Analytics temporarily unavailable.");
    const retry = state.view.getByRole("button", { name: panel === "owner" ? "Retry totals" : "Retry insights", exact: true });
    await expect(retry).toBeVisible();
    await expect(state.view.getByTestId(`${panel}-listeners`)).toHaveCount(0);
    await page.clock.runFor(60_000);
    expect(calls()).toHaveLength(1);
    await retry.click();
    await expect(state.view.getByTestId(`${panel}-listeners`)).toHaveText("3");
    await expect(state.view.getByRole("alert")).toHaveCount(0);
    expect(calls()).toHaveLength(2);
    readOnly(state);
  });
  test(`${panel} analytics authorization errors remain actionable without dispatch`, async ({ page }) => {
    const state = await fixture(page, { panel, denied: true });
    await expect(state.view.getByRole("alert")).toContainText(panel === "owner" ? "Creator or Studio access is required" : "Only an administrator");
    await expect(state.view.getByTestId(panel === "owner" ? "owner-listeners" : "system-listeners")).toHaveCount(0);
    readOnly(state);
  });
}

for (const layout of [{ name: "desktop-light", width: 1440, height: 900, dark: false }, { name: "mobile-dark", width: 390, height: 844, dark: true }]) {
  test(`analytics views fit ${layout.name} with internal scrolling`, async ({ page }) => {
    await page.setViewportSize({ width: layout.width, height: layout.height });
    const state = await fixture(page, { dark: layout.dark });
    await expect(state.view.getByTestId("owner-minutes")).toHaveText("2.5");
    await page.evaluate(() => document.fonts.ready);
    await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    const directory = process.env.FINALFM_ANALYTICS_CAPTURE_DIR;
    if (directory) {
      await mkdir(directory, { recursive: true });
      await page.screenshot({ path: join(directory, `analytics-owner-${layout.name}.png`), animations: "disabled" });
      await state.view.getByRole("table", { name: "Story version performance", exact: true }).scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(directory, `analytics-owner-performance-${layout.name}.png`), animations: "disabled" });
    }
    await page.getByRole("button", { name: "System fixture", exact: true }).click();
    const system = page.getByRole("region", { name: "System analytics" });
    await expect(system.getByTestId("system-listeners")).toHaveText("3");
    await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    if (directory) {
      await page.screenshot({ path: join(directory, `analytics-system-${layout.name}.png`), animations: "disabled" });
      await system.getByRole("tab", { name: "Cost", exact: true }).click();
      await system.getByRole("heading", { name: "What it costs to be heard", exact: true }).scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(directory, `analytics-system-costs-${layout.name}.png`), animations: "disabled" });
    }
    readOnly(state);
  });
}
