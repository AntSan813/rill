import { expect, test, type Page } from "@playwright/test";
import type { ListenerReport } from "../src/lib/listener-reports-api";
import { storyBoundaryFixture } from "./fixtures/story-boundaries";
import { fixtureAccess } from "./fixtures/access";

const stamp = "2026-10-27T12:00:00Z";
const seed: ListenerReport = { id: "manual-report", kind: "idea", status: "new", revision: 1, legacy: false, created_at: stamp, data: { description: "Keep this exact listener idea", context: { build: "fixture", route: "stations", position_ms: 1200, recent_errors: ["0123456789abcdef"] } } };
async function fixture(page: Page, conflict = false, unavailable = false) {
  const calls: { method: string; url: string; body: unknown }[] = [];
  const report = structuredClone(seed);
  await page.route("**/v1/**", async route => {
    const req = route.request(), url = new URL(req.url());
    calls.push({ method: req.method(), url: url.pathname + url.search, body: req.postData() ? req.postDataJSON() : undefined });
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    if (url.pathname === "/v1/auth/session") return json({ mode: "local", authenticated: false });
    if (unavailable) return json({ error: "not_found", message: "Not found" }, 404);
    if (url.pathname === "/v1/admin/reports") return json({ reports: url.searchParams.get("cursor") ? [{ ...report, id: "legacy-report", kind: "problem", legacy: true, status: "fixed" }] : [report], ...(!url.searchParams.get("cursor") ? { next_cursor: "opaque-next" } : {}) });
    if (req.method() === "PATCH") {
      if (conflict) { conflict = false; report.revision++; return json({ error: "report_changed", message: "Read current revision." }, 409); }
      const body = req.postDataJSON(); report.revision++; report.status = body.status; return json(report);
    }
    return json({ report, revisions: [{ report_id: report.id, revision: report.revision, legacy: false, status: report.status, actor_id: "operator", at: stamp, note: "Review evidence" }] });
  });
  await page.route("**/__reports_admin_fixture__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module">
    const refresh = (await import('/@react-refresh')).default; refresh.injectIntoGlobalHook(window); window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type; window.__vite_plugin_react_preamble_installed__ = true;
    await import('/tests/fixtures/listener-reports-admin-app.tsx');
  </script></body></html>` }));
  await page.goto("/__reports_admin_fixture__");
  await expect(page.getByRole("heading", { name: "Reports", exact: true })).toBeVisible({ timeout: 30_000 });
  return calls;
}

test("administrator notification link opens the exact report through the app router", async ({ page }) => {
  test.setTimeout(90_000);
  const state = await storyBoundaryFixture(page);
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "invited", authenticated: true, principal: { account_id: "report-admin", listener_id: "report-admin", role: "admin", handle: "ReportAdmin" }, expires_at: "2027-01-01T00:00:00Z", access: fixtureAccess("studio") } }));
  // A notification can point to a report outside the inbox's current page.
  await page.route("**/v1/admin/reports?*", route => route.fulfill({ json: { reports: [] } }));
  await page.route(`**/v1/admin/reports/${seed.id}`, route => route.fulfill({ json: { report: seed, revisions: [] } }));
  await page.goto(`/admin/reports/${seed.id}`);
  const inbox = page.getByRole("region", { name: "Reports inbox" });
  await expect(inbox.getByRole("heading", { name: "Reports", exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(inbox.getByRole("heading", { name: "Frozen report context", exact: true })).toBeVisible();
  await expect(inbox.getByText(seed.id, { exact: true })).toBeVisible();
  await expect(inbox.getByText(seed.data.description!, { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Reports", exact: true })).toHaveAttribute("aria-current", "page");
  expect(state.prepares).toEqual([]); expect(state.audioPrepares).toEqual([]);
  // Finite selection is a read-only POST used by the persistent shell.
  expect(state.requests.filter(request => request.method !== "GET" && !request.path.endsWith("/selection"))).toEqual([]);
});

test("unified inbox filters, opaque pagination and frozen detail", async ({ page }) => {
  const calls = await fixture(page);
  await page.getByRole("button", { name: /Idea · New/ }).click();
  await expect(page.getByRole("heading", { name: "Frozen report context" })).toBeVisible();
  await expect(page.getByText("0123456789abcdef", { exact: true })).toBeVisible();
  await expect(page.getByText("Review evidence", { exact: true })).toBeVisible();
  await page.getByLabel("Kind", { exact: true }).selectOption("idea");
  await page.getByLabel("Status", { exact: true }).selectOption("planned");
  await page.getByLabel("Station ID").fill("station-a");
  await expect.poll(() => calls.at(-1)?.url).toContain("station=station-a");
  await page.getByRole("button", { name: "Next page" }).click();
  await expect(page.getByRole("button", { name: /Problem · Fixed · Legacy/ })).toBeVisible();
  expect(calls.some(call => call.url.includes("cursor=opaque-next"))).toBe(true);
  expect(calls.filter(call => call.method !== "GET")).toEqual([]);
});

test("conflicting triage blocks writes until the current revision is reloaded", async ({ page }) => {
  const calls = await fixture(page, true);
  await page.getByRole("button", { name: /Idea · New/ }).click();
  await page.getByLabel("New status").selectOption("planned");
  await page.getByLabel("Administrator note").fill("Investigate this idea");
  await page.getByRole("button", { name: "Save triage" }).click();
  await expect(page.getByRole("alert")).toContainText("Reload before saving again");
  await expect(page.getByRole("button", { name: "Save triage" })).toBeDisabled();
  await page.getByRole("button", { name: "Reload current report" }).click();
  await expect(page.getByLabel("New status")).toBeEnabled();
  await page.getByLabel("New status").selectOption("fixed");
  await page.getByRole("button", { name: "Save triage" }).click();
  await expect(page.getByRole("heading", { name: "Idea · Fixed", exact: true })).toBeVisible();
  const writes = calls.filter(call => call.method === "PATCH");
  expect(writes.map(call => call.body)).toEqual([{ revision: 1, status: "planned", note: "Investigate this idea" }, { revision: 2, status: "fixed" }]);
});

test("older server reports an unavailable feature without a legacy mutation fallback", async ({ page }) => {
  const calls = await fixture(page, false, true);
  await expect(page.getByRole("alert")).toContainText("Reports are unavailable on this server version");
  expect(calls.some(call => call.url.includes("/feedback"))).toBe(false);
  expect(calls.filter(call => call.method !== "GET")).toEqual([]);
});
