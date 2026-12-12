import { e2eOrigin } from "./fixtures/origin";
import { fixtureAccess } from "./fixtures/access";
import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import type { OwnerInsights, ProductionPolicy, WeeklyUsage } from "../src/lib/feedback-api";
import type { ListenerReport, ListenerReportInput } from "../src/lib/listener-reports-api";
import { feedbackStamp as stamp, feedbackTotals as totals, feedbackReportSeed as reportSeed } from "./fixtures/feedback-data";

// This test-only page mounts the shipped components with the app's real styles
// and account transport. It contains fictional data and no media/provider job.
async function fixture(page: Page, options: { unknown?: boolean; lostReport?: boolean; triageConflict?: boolean; stopConflict?: boolean; dark?: boolean } = {}) {
  const calls: { path: string; method: string; body?: unknown }[] = [], errors: string[] = [], violations: string[] = [];
  const report: ListenerReport = { id: reportSeed.id, kind: "problem", category: "audio", status: "new", revision: 1, legacy: true, created_at: stamp, station_id: reportSeed.station_id, segment_id: reportSeed.segment_id, publication_id: reportSeed.publication_id, data: { description: reportSeed.text || "Fixture report", context: { position_ms: 1400, recent_errors: [], build: "fixture" } } }, receipts = new Map<string, { id: string; received_at: string }>();
  let policy: ProductionPolicy = { version: 7, stopped: false, weekly_configured: true, limits: { period_start: stamp, period_end: "2026-11-04T12:00:00Z", budget_microusd: 20000000, concurrent_attempts: 2, concurrent_jobs: 2, payers: [{ payer_id: "platform", budget_microusd: 20000000, concurrent_attempts: 2, concurrent_jobs: 2 }] } };
  const usage: WeeklyUsage = { configured: true, timezone: "UTC", period_start: "2026-10-12T00:00:00Z", period_end: "2026-10-19T00:00:00Z", total_microusd: 20_000_000, spent_microusd: 10_000, unknown_charge: 0, default_station_microusd: 10_000_000, stations: [{ station_id: "fixture-station", name: "Fictional station", owner: "FixtureOperator", admin_microusd: 15_000_000, effective_microusd: 15_000_000, spent_microusd: 10_000, unknown_charge: 0 }], shared: { limit_microusd: 5_000_000, spent_microusd: 0, unknown_charge: 0 } };
  const owner: OwnerInsights = { station_id: "fixture-station", days: 30, from: "2026-09-05T00:00:00Z", to: stamp, authenticated_listeners: options.unknown ? 0 : 3, listened_ms: options.unknown ? 0 : 72000, listening_minutes: options.unknown ? 0 : 1.2, published_treatments: options.unknown ? null : 2, audience_attribution_complete: !options.unknown, publication_lineage_complete: !options.unknown, publication_incomplete_reason: options.unknown ? "legacy_automatic_lineage_unknown" : undefined };
  const detail = () => ({ report, revisions: [{ report_id: report.id, revision: report.revision, status: report.status, legacy: true, actor_id: "fixture-operator", at: stamp, note: "Exact report reviewed" }] });
  page.on("pageerror", error => errors.push(error.message));
  await page.context().addCookies([{ name: "finalfm-feedback-fixture", value: "operator", url: e2eOrigin, httpOnly: true, sameSite: "Lax" }]);
  await page.route("**/v1/**", async route => {
    const request = route.request(), path = new URL(request.url()).pathname, body = request.postData() ? request.postDataJSON() : undefined;
    calls.push({ path, method: request.method(), body });
    if (request.headers()["x-finalfm-listener"] || request.headers()["x-finalfm-admin"]) violations.push(path);
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path === "/v1/auth/session") return json({ mode: "invited", authenticated: true, principal: { account_id: "fixture-account", listener_id: "fixture-listener", role: "admin", handle: "FixtureOperator" }, expires_at: new Date(Date.now() + 3600000).toISOString(), access: fixtureAccess() });
    if (path.endsWith("/owner-insights")) return json(owner);
    if (path === "/v1/reports" && request.method() === "POST") {
      const input = body as ListenerReportInput, key = `${path}:${input.request_id}`;
      if (!receipts.has(key)) receipts.set(key, { id: `receipt-${receipts.size + 1}`, received_at: stamp });
      if (options.lostReport) { options.lostReport = false; return route.abort("failed"); }
      return json(receipts.get(key));
    }
    if (path === "/v1/admin/reports") return json({ reports: [report] });
    if (path === `/v1/admin/reports/${report.id}`) {
      if (request.method() === "PATCH") {
        if (options.triageConflict) { options.triageConflict = false; report.revision++; report.status = "fixed"; return json({ error: "feedback_changed", message: "This report was triaged elsewhere. Read its current revision before changing it." }, 409); }
        if (body.revision !== report.revision) return json({ error: "feedback_changed" }, 409);
        report.revision++; report.status = body.status; return json(report);
      }
      return json(detail());
    }
    if (path === "/v1/admin/production") {
      if (request.method() === "PATCH") {
        if (options.stopConflict) { options.stopConflict = false; policy.version++; return json({ error: "production_policy_changed", message: "Usage limits changed. Read the current version before saving." }, 409); }
        if (body.version !== policy.version) return json({ error: "production_policy_changed" }, 409);
        policy = { ...policy, version: policy.version + 1, stopped: body.stopped }; return json(policy);
      }
      return json({ controls_enabled: true, admission_unit: "estimated_usd", concurrency_scope: "single_service_process", hard_dollar_limit_supported: false, report: { policy, usage_limits: usage, remaining_microusd: 19_990_000, totals: { charged: 3, settled: 2, unresolved: 1, unknown_usage: 2, unknown_cost: 2, estimated_usd: .01, charged_microusd: 10_000, unknown_charge: 0 } }, in_flight: { attempts: 1, jobs: 2 } });
    }
    return json({ error: "unexpected_fixture_route", message: path }, 500);
  });
  await page.route("**/__feedback_fixture__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module">
    const refresh = (await import('/@react-refresh')).default;
    refresh.injectIntoGlobalHook(window); window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type; window.__vite_plugin_react_preamble_installed__ = true;
    window.feedbackFixtureDark = ${!!options.dark};
    await import('/tests/fixtures/feedback-app.tsx');
    </script></body></html>` }));
  // This test-only page dynamically imports its module graph before discovering
  // the account. Finish that bootstrap before starting component assertions.
  await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname === "/v1/auth/session"),
    page.goto("/__feedback_fixture__"),
  ]);
  await expect(page.getByTestId("owner-listeners")).toBeVisible({ timeout: 30_000 });
  return { calls, errors, violations, report, receipts, owner };
}

function noProviderCalls(state: Awaited<ReturnType<typeof fixture>>) {
  expect(state.calls.some(call => call.path.endsWith("/produce") || call.path.endsWith("/audio") || call.path.includes("/transitions/"))).toBe(false);
  expect(state.errors).toEqual([]); expect(state.violations).toEqual([]);
}

test("report anchor stays frozen through a playback boundary and retry keeps one receipt", async ({ page }) => {
  const state = await fixture(page, { lostReport: true });
  await page.getByRole("button", { name: "Report a problem", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toHaveAccessibleName("Report a problem or idea");
  await dialog.getByLabel("What happened?", { exact: true }).fill("My own report text");
  await page.evaluate(() => (window as unknown as { advanceFeedbackSelection(): void }).advanceFeedbackSelection());
  await dialog.getByText("View details", { exact: true }).click();
  await expect(dialog.getByText("Fictional first publication", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Send report", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("offline");
  await expect(dialog.getByLabel("What happened?", { exact: true })).toHaveValue("My own report text");
  await dialog.getByRole("button", { name: "Send report", exact: true }).click();
  await expect(dialog.getByRole("status")).toContainText("Report received");
  const posts = state.calls.filter(call => call.method === "POST");
  expect(posts).toHaveLength(2); expect(posts[0].path).toBe("/v1/reports");
  expect(posts[1].body).toEqual(posts[0].body); expect((posts[0].body as ListenerReportInput).segment_id).toBe("first-segment"); expect(state.receipts.size).toBe(1);
  await dialog.getByRole("button", { name: "Back to listening", exact: true }).click();
  await page.getByRole("button", { name: "Report a problem", exact: true }).click();
  await dialog.getByText("View details", { exact: true }).click();
  await expect(dialog.getByText("Fictional next publication", { exact: true })).toBeVisible();
  await dialog.getByLabel("What happened?", { exact: true }).fill("Another report");
  await dialog.getByRole("button", { name: "Send report", exact: true }).click(); await expect(dialog.getByRole("status")).toContainText("Report received");
  const next = state.calls.filter(call => call.method === "POST").at(-1)!;
  expect(next.path).toBe("/v1/reports"); expect((next.body as ListenerReportInput).segment_id).toBe("second-segment"); expect((next.body as ListenerReportInput).request_id).not.toBe((posts[0].body as ListenerReportInput).request_id);
  noProviderCalls(state);
});

test("owner totals keep legacy unknowns visible and read screens submit no activity", async ({ page }) => {
  const state = await fixture(page, { unknown: true });
  const view = page.getByRole("region", { name: "Owner audience totals" });
  await expect(view.getByTestId("owner-treatments")).toHaveText("Unknown"); await expect(view.getByTestId("owner-listeners")).toHaveText("0");
  await expect(view.getByText("Older listening records are excluded.", { exact: true })).toBeVisible(); await expect(view.getByText("Older publications lack enough history to calculate this total.", { exact: true })).toBeVisible();
  expect(state.calls.filter(call => call.method !== "GET")).toEqual([]); noProviderCalls(state);
});

test("admin triage preserves the exact anchor and reloads after a revision conflict", async ({ page }) => {
  const state = await fixture(page, { triageConflict: true });
  const view = page.getByRole("region", { name: "Reports inbox" });
  await view.getByRole("button", { name: /Problem · New · Legacy/ }).click();
  await expect(view.getByRole("heading", { name: "Frozen report context", exact: true })).toBeVisible();
  await expect(view.getByText("Exact report reviewed", { exact: true })).toBeVisible();
  await view.getByLabel("New status").selectOption("fixed");
  await view.getByRole("button", { name: "Save triage", exact: true }).click();
  await expect(view.getByRole("alert")).toContainText("triaged elsewhere");
  await expect(view.getByRole("button", { name: "Save triage", exact: true })).toBeDisabled();
  await view.getByRole("button", { name: "Reload current report", exact: true }).click();
  await view.getByLabel("New status").selectOption("new");
  await view.getByRole("button", { name: "Save triage", exact: true }).click();
  await expect(view.getByRole("heading", { name: "Problem · New", exact: true })).toBeVisible();
  const patches = state.calls.filter(call => call.method === "PATCH"); expect(patches.map(call => call.body)).toEqual([{ revision: 1, status: "fixed" }, { revision: 2, status: "new" }]);
  expect(state.report.segment_id).toBe("first-segment"); expect(state.report.publication_id).toBe("first-publication"); noProviderCalls(state);
});

test("stale usage limits require reload before pausing AI work", async ({ page }) => {
  const state = await fixture(page, { stopConflict: true });
  const view = page.getByRole("region", { name: "Usage limits", exact: true });
  const pause = view.getByRole("button", { name: "Pause all AI work", exact: true });
  await pause.click();
  await expect(view.getByRole("alert").filter({ hasText: "Usage limits changed. Your edits are retained." })).toBeVisible();
  await expect(pause).toBeDisabled();
  await view.getByRole("button", { name: "Load saved limits", exact: true }).click();
  await expect(view.getByRole("alert")).toHaveCount(0);
  await expect(pause).toBeEnabled();
  await pause.click();
  await expect(view.getByRole("status")).toHaveText("AI work paused. Active requests may finish.");
  await expect(view.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
  await expect(view.locator(".stat dd").first()).toHaveText("$0.01");
  await expect(view.locator(".stat dd").nth(1)).toHaveText("$20.00");
  expect(state.calls.filter(call => call.method === "PATCH").map(call => call.body)).toEqual([{ version: 7, stopped: true }, { version: 8, stopped: true }]); noProviderCalls(state);
});

for (const layout of [{ name: "desktop-light", width: 1440, height: 900, dark: false }, { name: "mobile-dark", width: 390, height: 844, dark: true }]) {
  test(`feedback and owner component fixture fits ${layout.name}`, async ({ page }) => {
    await page.setViewportSize({ width: layout.width, height: layout.height }); const state = await fixture(page, { dark: layout.dark });
    await expect(page.getByTestId("owner-minutes")).toHaveText("1.2");
    const capture = async (name: string) => {
      await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
      if (process.env.FINALFM_FEEDBACK_CAPTURE_DIR) await page.screenshot({ path: join(process.env.FINALFM_FEEDBACK_CAPTURE_DIR, `feedback-${name}-${layout.name}.png`), animations: "disabled" });
    };
    await capture("owner");
    if (process.env.FINALFM_FEEDBACK_CAPTURE_OWNER_ONLY) { noProviderCalls(state); return; }
    const limits = page.getByRole("region", { name: "Usage limits", exact: true });
    await limits.evaluate(element => element.scrollIntoView({ block: "start" }));
    await expect(limits.getByRole("heading", { name: "Stations", exact: true })).toBeVisible();
    await capture("usage-limits");
    await page.getByRole("button", { name: "Report a problem", exact: true }).click(); await capture("report");
    await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
    await page.getByRole("region", { name: "Reports inbox" }).getByRole("button", { name: /Problem · New · Legacy/ }).click();
    const contextHeading = page.getByRole("heading", { name: "Frozen report context", exact: true });
    await contextHeading.evaluate(element => element.scrollIntoView({ block: "start" })); await expect(contextHeading).toBeVisible(); await capture("triage"); noProviderCalls(state);
  });
}
