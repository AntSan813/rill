import { e2eOrigin } from "./fixtures/origin";
import { existingOnboarding } from "./fixtures/onboarding";
import { analyticsSystemSeed } from "./fixtures/analytics";
import { insightsResponse } from "./fixtures/insights";
import { fixtureAccess } from "./fixtures/access";
import { defaultDeveloperSettings, previewSystemSettings } from "./fixtures/system-settings-data";
import { expect, test, type Locator, type Page } from "@playwright/test";
import type { ProductionPolicy } from "../src/lib/feedback-api";
import type { ListenerReportDetail } from "../src/lib/listener-reports-api";
import { feedbackStamp as stamp, feedbackTotals as totals, feedbackReportSeed as reportSeed } from "./fixtures/feedback-data";
import { adminNavigation, expectNoAdminEntry, openAdmin } from "./fixtures/navigation";

// These fixtures navigate the real application. The separate component fixture
// covers mutation/retry cases without duplicating the app's media protocol.
async function application(page: Page, role: "admin" | "listener", options: { theme?: "light" | "dark"; unconfigured?: boolean } = {}) {
  const calls: { path: string; method: string; body?: unknown; days?: string; query: string }[] = [], errors: string[] = [], violations: string[] = [];
  const expiresAt = new Date(Date.now() + 3600000).toISOString();
  const systemSettings = previewSystemSettings(stamp);
  const selectionPath = `/v1/listeners/listener-${role}/stations/fixture-station/selection`;
  const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
  const station = { id: "fixture-station", name: "Fictional Feedback Station", description: "A fictional local browser fixture.", settings_version: 1, hosts, labels: ["AI"], topic_ids: [], source_ids: [], owner_id: "system", visibility: "public", owned: false, can_edit: false, publication_mode: "automatic", source_mode: "catalog" };
  const news = { enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [], incoming_count: 0 };
  const policy: ProductionPolicy = { version: 7, stopped: !!options.unconfigured, limits: options.unconfigured ? null : { period_start: stamp, period_end: "2026-11-04T12:00:00Z", budget_microusd: 20000000, concurrent_attempts: 2, concurrent_jobs: 2, payers: [{ payer_id: "platform", budget_microusd: 15000000, concurrent_attempts: 2, concurrent_jobs: 2 }, { payer_id: "account-fixture-owner", budget_microusd: 5000000, concurrent_attempts: 1, concurrent_jobs: 1 }] } };
  const detail: ListenerReportDetail = { report: { id: reportSeed.id, kind: "problem", category: "audio", status: "new", revision: 1, legacy: true, created_at: stamp, station_id: reportSeed.station_id, segment_id: reportSeed.segment_id, publication_id: reportSeed.publication_id, data: { description: reportSeed.text || "Frozen report", context: { position_ms: 1200, build: "fixture", recent_errors: [] } } }, revisions: [{ report_id: reportSeed.id, revision: 1, legacy: true, status: "new", actor_id: "fixture-admin", at: stamp, note: "Frozen report reviewed" }] };
  await page.addInitScript(theme => { localStorage.setItem("finalfm.theme", theme); localStorage.setItem("finalfm.station", "fixture-station"); }, options.theme || "light");
  await page.context().addCookies([{ name: "finalfm-feedback-app", value: role, url: e2eOrigin, httpOnly: true, sameSite: "Lax" }]);
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    calls.push({ path, method: request.method(), body: request.postData() ? request.postDataJSON() : undefined, days: url.searchParams.get("days") || undefined, query: url.search });
    if (request.headers()["x-finalfm-listener"] || request.headers()["x-finalfm-admin"] || url.searchParams.has("listener")) violations.push(path);
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path === "/v1/auth/session") return json({ mode: "invited", authenticated: true, principal: { account_id: `feedback-${role}`, listener_id: `listener-${role}`, role, handle: "FixtureAccount" }, expires_at: expiresAt, access: fixtureAccess() });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json([station]);
    if (path === `/v1/channels/${station.id}`) return json(station);
    if (path.endsWith("/options")) return json({ topics: [], sources: [], connections: [], can_catalog_edit: role === "admin" });
    if (path === "/v1/topics" || path === "/v1/sources" || path === "/v1/stories") return json([]);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" }, memory: "local" });
    if (path === "/v1/news/status") return json(news);
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .7, transition_style: "cue" });
    if (path === selectionPath && ["GET", "POST"].includes(request.method())) return json({ station_id: station.id, at: stamp, policy_version: "station-unheard-v1-arrivals-24h", preparation_depth: 2, state: "caught_up", upcoming: [], incoming_count: 0, incoming: [], known_coverage: [], baseline_complete: true, source_health: { state: "available", connections: [] } });
    if (path.endsWith("/show")) return json({ error: "not_found", message: "No fixture publication is queued." }, 404);
    if (path.startsWith("/v1/admin/") && role !== "admin") return json({ error: "admin_required" }, 403);
    if (path === "/v1/admin/settings/developer" && request.method() === "GET") return json(defaultDeveloperSettings);
    if (path === "/v1/admin/settings/models" && request.method() === "GET") return json(systemSettings.models);
    if (path === "/v1/admin/settings/advertising" && request.method() === "GET") return json(systemSettings.advertising);
    if (path === "/v1/admin/sponsor-spots" && request.method() === "GET") return json({ spots: [], limits: { max_script_words: 80, max_daily_cap: 10, default_daily_cap: 3, max_seconds: 30 } });
    if (path === "/v1/voices" && request.method() === "GET") return json({ voices: [], auditions_available: false });
    if (path === "/v1/admin/accounts" && request.method() === "GET") return json({ accounts: [{ account_id: "account-fixture-owner", handle: "FixtureOwner" }] });
    if (path === "/v1/admin/insights") return json(analyticsSystemSeed(Number(url.searchParams.get("days") || 30) as 7 | 30 | 90));
    const insight = insightsResponse(url);
    if (insight !== undefined) return json(insight);
    if (path === "/v1/admin/pipeline") return json({ at: stamp, sources: [], topics: [], connections: [], fetches: [], events: [], counts: { sources: 0, articles: 0, stories: 0, segments: 0, shows: 0 }, editions: [], active_show_id: "", current_edition: null, news });
    if (path === "/v1/admin/reports") return json({ reports: [detail.report] });
    if (path === `/v1/admin/reports/${reportSeed.id}`) return json(detail);
    if (path === "/v1/admin/production") return json({ controls_enabled: true, admission_unit: "estimated_usd", concurrency_scope: "single_service_process", hard_dollar_limit_supported: false, report: { policy, remaining_microusd: policy.limits ? 19_990_000 : 0, totals: { charged: 3, settled: 2, unresolved: 1, unknown_usage: 2, unknown_cost: 2, estimated_usd: .01, charged_microusd: 10_000, unknown_charge: 0 } }, in_flight: { attempts: 0, jobs: 0 } });
    if (path === "/v1/usage") return json({ total: totals, models: [], stages: [], days: 30, from: stamp, tracking_started_at: stamp, recording_failures: 0 });
    if (path === "/v1/settings/pricing") return json({ settings: { version: 1, tracking_started_at: stamp, rates: [] }, models: [] });
    violations.push(`unexpected ${request.method()} ${path}`);
    return json({ error: "unexpected_fixture_route", message: path }, 500);
  });
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Account: FixtureAccount", exact: true })).toBeVisible({ timeout: 30_000 });
  return { calls, errors, violations, selectionPath };
}

async function expectSeparateText(locator: Locator) {
  const bounds = await locator.evaluateAll(elements => elements.map(element => {
    // Text ranges include overflow beyond a grid cell's box.
    const range = document.createRange(); range.selectNodeContents(element);
    const { left, top, right, bottom } = range.getBoundingClientRect();
    return { text: element.textContent, left, top, right, bottom };
  }));
  for (const [index, first] of bounds.entries()) for (const second of bounds.slice(index + 1)) {
    expect(first.right <= second.left || second.right <= first.left || first.bottom <= second.top || second.bottom <= first.top, `${first.text} overlaps ${second.text}`).toBe(true);
  }
}

for (const width of [390, 1280, 1440, 1920]) for (const theme of ["light", "dark"] as const) test(`admin summaries and report filters fit ${width} ${theme}`, async ({ page }) => {
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  const state = await application(page, "admin", { theme, unconfigured: true });
  await openAdmin(page, "Usage limits");
  const production = page.getByRole("region", { name: "Usage limits", exact: true });
  await expect(production.getByText("Set weekly usage limits to see this summary.", { exact: true })).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  if (process.env.W7_CAPTURE_DIR) await page.screenshot({ path: `${process.env.W7_CAPTURE_DIR}/${process.env.W7_CAPTURE_PHASE || "after"}-production-${width}-${theme}.png`, animations: "disabled" });
  await expect(production.locator("input")).toHaveCount(0);
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
  await adminNavigation(page).getByRole("link", { name: "Reports", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Reports", exact: true })).toBeVisible();
  if (process.env.W7_CAPTURE_DIR) await page.screenshot({ path: `${process.env.W7_CAPTURE_DIR}/${process.env.W7_CAPTURE_PHASE || "after"}-reports-${width}-${theme}.png`, animations: "disabled" });
  const filter = page.locator(".reports-filters"), status = filter.getByRole("combobox", { name: "Status", exact: true });
  await expect(filter.getByRole("combobox")).toHaveCount(2);
  await expectSeparateText(filter.locator("label"));
  await Promise.all([
    page.waitForRequest(request => new URL(request.url()).pathname === "/v1/admin/reports" && new URL(request.url()).searchParams.get("status") === "fixed"),
    status.selectOption("fixed"),
  ]);
  await expect(status).toHaveValue("fixed");
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
  expect(state.calls.filter(call => call.method !== "GET" && !(call.method === "POST" && call.path === state.selectionPath))).toEqual([]);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

async function expectSystemSettingsLoaded(page: Page) {
  await adminNavigation(page).getByRole("link", { name: "AI", exact: true }).click();
  await expect(page.getByRole("region", { name: "Operations", exact: true }).getByLabel("Default text model", { exact: true })).toHaveText("Source excerpt preview", { timeout: 30_000 });
}

// Advertising configuration is visible; recurrence stays disabled until configured.
async function expectAdvertisingVisibleButOff(page: Page) {
  await adminNavigation(page).getByRole("link", { name: "Advertising", exact: true }).click();
  const advertising = page.getByRole("region", { name: "Advertising settings", exact: true });
  await expect(advertising.getByRole("region", { name: "Advertising status", exact: true })).toContainText("Set a break schedule, then turn on Audio breaks.", { timeout: 30_000 });
  for (const basis of ["Listening time", "Stories heard"]) await expect(advertising.getByRole("radio", { name: basis, exact: true })).not.toBeChecked();
  const preview = advertising.getByRole("switch", { name: "Audio breaks", exact: true });
  await expect(preview).not.toBeChecked();
  await expect(preview).toBeDisabled();
  await expect(advertising.getByRole("form", { name: "Sponsor spot", exact: true })).toBeVisible();
}

test("administrator reaches report context and production controls through real App tabs", async ({ page }) => {
  const state = await application(page, "admin");
  await openAdmin(page, "Reports");
  const reports = page.getByRole("region", { name: "Reports inbox", exact: true });
  await reports.getByRole("button", { name: /Problem · New · Legacy/ }).click();
  await expect(reports.getByRole("heading", { name: "Frozen report context", exact: true })).toBeVisible();
  await expect(reports.getByText("first-publication", { exact: true })).toBeVisible();
  await adminNavigation(page).getByRole("link", { name: "Production", exact: true }).click();
  await expect(page.getByRole("region", { name: "Usage and costs", exact: true })).toBeVisible();
  await expect(page.getByRole("region", { name: "Usage and costs", exact: true })).toBeVisible();
  await expectSystemSettingsLoaded(page);
  expect(state.calls.filter(call => call.path === "/v1/admin/sponsor-spots" || call.path === "/v1/voices")).toEqual([]);
  await expectAdvertisingVisibleButOff(page);
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  await expect.poll(() => state.calls.some(call => call.method === "POST" && call.path === state.selectionPath)).toBe(true);
  expect(state.calls.filter(call => call.method !== "GET" && !(call.method === "POST" && call.path === state.selectionPath))).toEqual([]);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

test("Cost names stationless sponsor recording attempts as Sponsor spots", async ({ page }) => {
  const state = await application(page, "admin");
  await page.route("**/v1/admin/insights/metrics/spend_usd/breakdown?**", route => {
    const url = new URL(route.request().url());
    const value = url.searchParams.get("by") === "stage"
      ? [{ key: "sponsor_spot", label: "sponsor_spot", numerator: .04, denominator: 0, count: 1, unknown: 0 }]
      : url.searchParams.get("by") === "station"
        ? [{ key: "scope:sponsor_spots", label: "Sponsor spots", numerator: .04, denominator: 0, count: 1, unknown: 0 }, { key: "", label: "", numerator: .01, denominator: 0, count: 1, unknown: 0 }]
        : insightsResponse(url);
    return route.fulfill({ contentType: "application/json", body: JSON.stringify(value) });
  });
  await openAdmin(page, "Insights");
  const insights = page.getByRole("region", { name: "System analytics", exact: true });
  await insights.getByRole("tab", { name: "Cost", exact: true }).click();
  const operations = insights.getByRole("table", { name: "Spend by operation", exact: true });
  await expect(operations.getByRole("link", { name: "Sponsor spots", exact: true })).toBeVisible();
  const stations = insights.getByRole("table", { name: "Spend by station", exact: true });
  await expect(stations.getByRole("link", { name: "Sponsor spots", exact: true })).toHaveAttribute("href", /key=scope%3Asponsor_spots/);
  await expect(stations.getByRole("link", { name: "Unassigned", exact: true })).toBeVisible();
  await operations.getByRole("link", { name: "Sponsor spots", exact: true }).click();
  await expect.poll(() => state.calls.some(call => call.path === "/v1/admin/insights/metrics/spend_usd/records" && new URLSearchParams(call.query).get("key") === "sponsor_spot")).toBe(true);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

test("listener App hides admin controls and makes no privileged or production requests", async ({ page }) => {
  const state = await application(page, "listener");
  await expectNoAdminEntry(page);
  await expect(page.getByRole("region", { name: "Production controls", exact: true })).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Reports inbox", exact: true })).toHaveCount(0);
  expect(state.calls.some(call => call.path.startsWith("/v1/admin/") || call.path === "/v1/usage" || call.path === "/v1/settings/pricing")).toBe(false);
  await expect.poll(() => state.calls.some(call => call.method === "POST" && call.path === state.selectionPath)).toBe(true);
  expect(state.calls.filter(call => call.method !== "GET" && !(call.method === "POST" && call.path === state.selectionPath))).toEqual([]);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
});

test("administrator navigates from system insights to reports and usage without production", async ({ page }) => {
  const state = await application(page, "admin");
  await openAdmin(page, "Insights");
  const insights = page.getByRole("region", { name: "System analytics", exact: true });
  await expect(insights.getByTestId("system-listeners")).toHaveText("3");
  await insights.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  await expect.poll(() => state.calls.some(call => {
    if (call.path !== "/v1/admin/insights/metrics") return false;
    const query = new URLSearchParams(call.query);
    return query.get("cohort") === "real" && Date.parse(query.get("to")!) - Date.parse(query.get("from")!) >= 27 * 86400000;
  })).toBe(true);
  await insights.getByRole("tab", { name: "Feedback", exact: true }).click();
  await insights.getByRole("link", { name: "Open Admin Reports", exact: true }).click();
  await expect(adminNavigation(page).getByRole("link", { name: "Reports", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("region", { name: "Reports inbox", exact: true })).toBeVisible();
  await adminNavigation(page).getByRole("link", { name: "Insights", exact: true }).click();
  await insights.getByRole("tab", { name: "Cost", exact: true }).click();
  await insights.getByRole("link", { name: "Usage & rates", exact: true }).click();
  await expect(page.getByRole("region", { name: "Usage and costs", exact: true })).toBeVisible();
  await expectSystemSettingsLoaded(page);
  await expect.poll(() => state.calls.some(call => call.method === "POST" && call.path === state.selectionPath)).toBe(true);
  expect(state.calls.filter(call => call.method !== "GET" && !(call.method === "POST" && call.path === state.selectionPath))).toEqual([]);
  expect(state.errors).toEqual([]);
  expect(state.violations).toEqual([]);
});
