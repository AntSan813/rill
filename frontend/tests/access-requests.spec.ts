import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixtureAccess } from "./fixtures/access";
import { FiniteFixture } from "./fixtures/finite-listening";
import { onboardingHosts, existingOnboarding } from "./fixtures/onboarding";
import type { AccessRequest } from "../src/lib/accounts-api";

const success = "Thanks. We'll email you an invitation.";
const first = "2026-10-14T10:00:00Z", last = "2026-10-16T09:00:00Z";
async function fixture(page: Page, options: { admin?: boolean; copy?: boolean; conflict?: boolean; failPublic?: boolean; publicGate?: Promise<void>; actionGate?: Promise<void>; pendingCount?: number } = {}) {
  const requests: { path: string; method: string; body: unknown }[] = [], errors: string[] = [];
  const pending: AccessRequest[] = Array.from({ length: options.pendingCount ?? 2 }, (_, index) => ({ id: `request-${index}`, email: `${["reader", "creator"][index] ?? `requester-${index}`}@example.test`, status: "pending", first_requested_at: first, last_requested_at: last }));
  const finite = new FiniteFixture(first);
  const station = { id: "fixture", name: "Fictional news station", description: "Local browser fixture", hosts: onboardingHosts, settings_version: 1, owner_id: "system", visibility: "public", owned: false, can_edit: false, topic_ids: [], source_ids: [] };
  const controls = { failPublic: !!options.failPublic, conflict: !!options.conflict };
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/**", async route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    const body = request.postData() ? request.postDataJSON() : undefined;
    requests.push({ path, method: request.method(), body });
    expect(request.headers()["x-finalfm-admin"]).toBeUndefined(); expect(request.headers()["x-finalfm-listener"]).toBeUndefined();
    const json = (value: unknown, status = 200) => route.fulfill({ status, json: value });
    if (path === "/v1/auth/session") return json(options.admin ? { mode: "invited", authenticated: true, recovery_available: !options.copy, principal: { account_id: "admin-fixture", listener_id: "admin-listener", role: "admin", handle: "StationDesk" }, expires_at: new Date(Date.now() + 3600000).toISOString(), access: fixtureAccess() } : { mode: "invited", authenticated: false });
    if (path === "/v1/auth/access-requests") {
      await options.publicGate;
      return controls.failPublic ? json({ error: "temporary_failure" }, 503) : json({ status: "accepted" }, 202);
    }
    if (path === "/v1/public/stations") return json({ stations: [{ id: "fixture", name: "Fictional news station", description: "Local test", hosts: [{ id: "mara", name: "Mara" }, { id: "jules", name: "Jules" }], recorded_count: 1 }] });
    if (path === "/v1/public/stations/fixture") return json({ station: { id: "fixture", name: "Fictional news station" }, segments: [{ id: "fixture-story", title: "A fictional story for this preview", summary: "Local test", published_at: last, audio_url: "/v1/public/fixture/audio", duration_seconds: 60, hosts: [{ id: "mara", name: "Mara" }, { id: "jules", name: "Jules" }], transcript: [], sources: [], writer: "fixture", review: "fixture", audio_provider: { name: "fixture", model: "fixture", mode: "preview" } }] });
    if (path === "/v1/public/ad-policy") return json({ enabled: false });
    if (path === "/v1/admin/access-requests") return json({ requests: pending.slice(0, 100), total: pending.length });
    const action = path.match(/^\/v1\/admin\/access-requests\/([^/]+)\/(invite|dismiss)$/);
    if (action) {
      await options.actionGate;
      const index = pending.findIndex(value => value.id === action[1]), value = pending[index];
      if (index >= 0) pending.splice(index, 1);
      if (controls.conflict) return json({ error: "access_request_conflict", message: "This access request has already been decided." }, 409);
      if (action[2] === "dismiss") return json({ ...value, status: "dismissed" });
      return json({ account: { account_id: "new-account" }, invitation: { id: "invite-fixture", expires_at: "2026-10-23T09:00:00Z" }, delivery_status: options.copy ? "copy" : "sent", ...(options.copy ? { acceptance_url: `${new URL(request.url()).origin}/#invite=fictional-request-invitation` } : {}) });
    }
    if (path === "/v1/admin/accounts") return json({ accounts: [] });
    if (path === "/v1/admin/invitations") return json({ invitations: [] });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" });
    if (path === "/v1/channels") return json([station]);
    if (path === "/v1/channels/fixture") return json(station);
    if (path.endsWith("/options")) return json({ topics: [], sources: [], connections: [], can_catalog_edit: true });
    if (path.endsWith("/show")) return json({ error: "no_show" }, 404);
    if (path.endsWith("/selection")) return json(finite.selection("admin-listener", station.id, [], body));
    if (path === "/v1/stories" || path === "/v1/topics" || path === "/v1/sources") return json([]);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" }, memory: "local" });
    if (path === "/v1/news/status") return json({ enabled: false, refreshing: false, producing: false, feed_errors: [] });
    return json({ error: "unexpected_fixture_request", message: path }, 404);
  });
  return { requests, pending, errors, controls };
}
async function noScroll(page: Page) { expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize()); }
async function capture(page: Page, filename: string) {
  if (!process.env.ACCESS_REQUEST_CAPTURE_DIR) return;
  await mkdir(process.env.ACCESS_REQUEST_CAPTURE_DIR, { recursive: true });
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: join(process.env.ACCESS_REQUEST_CAPTURE_DIR, filename), animations: "disabled" });
}
async function openRequest(page: Page, path: string) {
  await page.goto(path);
  if (process.env.FINALFM_E2E_BUILT === "1") await expect(page.locator('script[type="module"][src^="/assets/"]')).toHaveCount(1);
  await page.getByRole("button", { name: /^Request access/ }).click();
  await expect(page.getByRole("form", { name: "Request access", exact: true })).toBeVisible();
}
for (const theme of ["light", "dark"]) test(`sign-in request form and inline success fit phone ${theme}`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  const state = await fixture(page);
  await openRequest(page, "/sign-in");
  const form = page.getByRole("form", { name: "Request access" });
  await expect(page.getByLabel("Password", { exact: true })).toHaveCount(0);
  await expect(form.getByRole("textbox")).toHaveCount(1);
  await expect(form.locator('[name="website"]')).toHaveAttribute("tabindex", "-1");
  await expect(page.getByRole("textbox", { name: "Website" })).toHaveCount(0);
  await capture(page, `sign-in-request-phone-${theme}.png`); await noScroll(page);
  await page.getByLabel("Email", { exact: true }).fill("reader@example.test");
  await page.getByLabel("Email", { exact: true }).press("Enter");
  await expect(page.getByRole("status")).toHaveText(success);
  await expect(form).toHaveCount(0); await expect(page).toHaveURL(/\/sign-in$/);
  expect(state.requests.filter(value => value.method === "POST" && !value.path.endsWith("/selection"))).toEqual([{ path: "/v1/auth/access-requests", method: "POST", body: { email: "reader@example.test", website: "" } }]);
  await capture(page, `sign-in-request-success-phone-${theme}.png`); await noScroll(page);
  await page.getByRole("button", { name: "Back to sign in" }).click();
  await expect(page.getByLabel("Password", { exact: true })).toBeVisible(); expect(state.errors).toEqual([]);
});
for (const width of [390, 1440]) test(`the create page's closing card shares the email form at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await page.addInitScript(() => localStorage.setItem("finalfm.theme", "light"));
  const state = await fixture(page);
  await page.goto("/create");
  await expect(page.getByRole("heading", { name: "Built for creators", exact: true })).toBeVisible();
  for (const feature of ["Follow the sources you trust", "Choose a format", "Edit before it airs", "Stay on budget"]) await expect(page.getByRole("heading", { name: feature, exact: true })).toHaveCount(1);
  const card = page.locator(".closing");
  await card.scrollIntoViewIfNeeded(); await expect(card.getByRole("form", { name: "Request access", exact: true })).toBeVisible();
  await capture(page, `create-cta-${width === 390 ? "phone" : "desktop"}.png`); await noScroll(page);
  await expect(card.getByRole("textbox")).toHaveCount(1);
  await card.getByLabel("Email", { exact: true }).fill("creator@example.test");
  await card.getByRole("button", { name: "Request access", exact: true }).click();
  await expect(card.getByRole("status")).toHaveText(success);
  expect(state.requests.filter(value => value.method === "POST" && !value.path.endsWith("/selection"))).toEqual([{ path: "/v1/auth/access-requests", method: "POST", body: { email: "creator@example.test", website: "" } }]);
  await expect(card.getByRole("link", { name: "Sign in", exact: true })).toHaveAttribute("href", "/sign-in"); expect(state.errors).toEqual([]);
});
test("request failure stays retryable and an in-flight request cannot duplicate submissions", async ({ page }) => {
  let release!: () => void; const gate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { failPublic: true, publicGate: gate });
  await openRequest(page, "/sign-in");
  await page.getByLabel("Email", { exact: true }).fill("retry@example.test");
  await page.getByRole("button", { name: "Request access", exact: true }).click();
  await expect(page.getByRole("button", { name: "Sending…" })).toBeDisabled();
  await expect.poll(() => state.requests.filter(value => value.method === "POST" && !value.path.endsWith("/selection")).length).toBe(1);
  release(); await expect(page.getByRole("alert")).toContainText("We couldn’t send your request.");
  state.controls.failPublic = false;
  await page.getByRole("button", { name: "Request access", exact: true }).click();
  await expect(page.getByRole("status")).toHaveText(success); expect(state.errors).toEqual([]);
});
for (const theme of ["light", "dark"]) test(`administrator invites and dismisses pending requests ${theme}`, async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
  const state = await fixture(page, { admin: true });
  await page.goto("/admin/accounts");
  const section = page.getByRole("region", { name: "Access requests", exact: true });
  await expect(section.getByLabel("2 pending access requests")).toBeVisible();
  const reader = page.getByRole("listitem", { name: "Access request from reader@example.test", exact: true });
  await expect(reader.locator("time")).toHaveCount(2); await expect(reader.locator("time").first()).toHaveAttribute("datetime", first); await expect(reader.locator("time").last()).toHaveAttribute("datetime", last);
  await capture(page, `admin-requests-desktop-${theme}.png`); await noScroll(page);
  await reader.getByRole("button", { name: "Invite", exact: true }).click();
  await expect(reader).toHaveCount(0); await expect(section.getByLabel("1 pending access requests")).toBeVisible();
  await expect(page.getByRole("status")).toContainText("Invitation issued for email delivery.");
  await page.getByRole("listitem", { name: "Access request from creator@example.test", exact: true }).getByRole("button", { name: "Dismiss", exact: true }).click();
  await expect(section).toContainText("No pending requests.");
  expect(state.requests.filter(value => value.method === "POST" && !value.path.endsWith("/selection"))).toEqual([{ path: "/v1/admin/access-requests/request-0/invite", method: "POST", body: {} }, { path: "/v1/admin/access-requests/request-1/dismiss", method: "POST", body: {} }]);
  expect(state.errors).toEqual([]);
});
test("administrator without email delivery gets the existing protected copy link", async ({ page }) => {
  const state = await fixture(page, { admin: true, copy: true }); await page.goto("/admin/accounts");
  await page.getByRole("listitem", { name: "Access request from reader@example.test", exact: true }).getByRole("button", { name: "Invite", exact: true }).click();
  const link = page.getByRole("region", { name: "Invitation link", exact: true }); await expect(link).toBeVisible();
  await expect(link.locator("input")).toHaveAttribute("type", "password");
  await expect(link.getByRole("button", { name: "Copy link", exact: true })).toBeVisible();
  expect(await page.evaluate(() => `${JSON.stringify(localStorage)} ${JSON.stringify(sessionStorage)} ${location.href}`)).not.toContain("fictional-request-invitation");
  expect(state.errors).toEqual([]);
});
test("administrator sees the total pending count beyond the newest 100 and updates it after decisions", async ({ page }) => {
  const state = await fixture(page, { admin: true, pendingCount: 102 });
  await page.goto("/admin/accounts");
  const section = page.getByRole("region", { name: "Access requests", exact: true });
  await expect(section.getByLabel("102 pending access requests")).toHaveText("102 pending");
  await expect(section.getByText("Showing the newest 100", { exact: true })).toBeVisible();
  await expect(section.getByRole("listitem")).toHaveCount(100);
  await expect(section.getByRole("listitem", { name: "Access request from requester-100@example.test", exact: true })).toHaveCount(0);
  await section.getByRole("listitem", { name: "Access request from reader@example.test", exact: true }).getByRole("button", { name: "Invite", exact: true }).click();
  await expect(section.getByLabel("101 pending access requests")).toHaveText("101 pending");
  await expect(section.getByRole("listitem")).toHaveCount(100);
  await expect(section.getByRole("listitem", { name: "Access request from requester-100@example.test", exact: true })).toBeAttached();
  await expect(section.getByText("Showing the newest 100", { exact: true })).toBeVisible();
  await section.getByRole("listitem", { name: "Access request from creator@example.test", exact: true }).getByRole("button", { name: "Dismiss", exact: true }).click();
  await expect(section.getByLabel("100 pending access requests")).toHaveText("100 pending");
  await expect(section.getByRole("listitem")).toHaveCount(100);
  await expect(section.getByRole("listitem", { name: "Access request from requester-101@example.test", exact: true })).toBeAttached();
  await expect(section.getByText("Showing the newest 100", { exact: true })).toHaveCount(0);
  expect(state.pending).toHaveLength(100); expect(state.errors).toEqual([]);
});
test("stale administrator action reports conflict and refreshes the pending list", async ({ page }) => {
  const state = await fixture(page, { admin: true, conflict: true }); await page.goto("/admin/accounts");
  const row = page.getByRole("listitem", { name: "Access request from reader@example.test", exact: true });
  await row.getByRole("button", { name: "Dismiss", exact: true }).click();
  await expect(page.locator(".accounts-page").getByRole("alert")).toContainText("already been decided");
  await expect(row).toHaveCount(0); await expect(page.getByLabel("1 pending access requests")).toBeVisible();
  expect(state.requests.filter(value => value.method === "POST" && !value.path.endsWith("/selection"))).toHaveLength(1); expect(state.errors).toEqual([]);
});
