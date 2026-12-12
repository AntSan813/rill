import { e2eOrigin } from "./fixtures/origin";
import { existingOnboarding } from "./fixtures/onboarding";
import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import type { AccountAccess, AccessGrant, PlanTier } from "../src/lib/access";
import type { AdminAccount, Invitation } from "../src/lib/accounts-api";
import { FiniteFixture } from "./fixtures/finite-listening";
import { openAdmin, openSection } from "./fixtures/navigation";

const origin = e2eOrigin, cookie = "finalfm-beta-fixture";
const stamp = "2026-10-05T12:00:00Z", password = "a long fixture passphrase";

for (const layout of [
  { width: 1280, height: 900, theme: "dark" }, { width: 1440, height: 900, theme: "dark" },
  { width: 1920, height: 900, theme: "dark" }, { width: 390, height: 844, theme: "light" },
  { width: 1440, height: 900, theme: "light" }, { width: 390, height: 844, theme: "dark" },
]) test(`invited Accounts uses the shared page width at ${layout.width} ${layout.theme}`, async ({ page }) => {
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
  const state = await fixture(page, { initial: "admin" });
  await page.goto("/admin/accounts"); await expect(page.getByRole("button", { name: "Invite by email", exact: true })).toBeVisible();
  const bounds = await page.locator(".admin-area-panel").evaluate(element => {
    const style = getComputedStyle(element);
    return { available: element.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight), actual: element.querySelector(".accounts-page")!.getBoundingClientRect().width };
  });
  expect(Math.abs(bounds.available - bounds.actual)).toBeLessThan(2);
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
  if (process.env.W3_CAPTURE_DIR) await page.screenshot({ path: `${process.env.W3_CAPTURE_DIR}/width-admin-accounts-invited-${layout.width}-${layout.theme}.png`, animations: "disabled" });
  expect(state.requests.filter(request => request.method !== "GET" && request.path.startsWith("/v1/admin/"))).toEqual([]);
  expect(state.errors).toEqual([]);
});
const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
const station = { id: "beta-fixture", name: "The AI Signal", description: "Fictional account fixture. No provider calls or email delivery.", labels: ["AI"], hosts, settings_version: 1, owner_id: "system", visibility: "public", owned: false, can_edit: false, topic_ids: [], source_ids: [] };
function access(base: PlanTier = "free", grant?: AccessGrant): AccountAccess {
  const active = !!grant && !grant.revoked_at && Date.parse(grant.expires_at) > Date.now();
  const order = { free: 0, creator: 1, studio: 2 }, effective = active && order[grant!.tier] > order[base] ? grant!.tier : base;
  const creator = effective !== "free";
  return { base_tier: base, effective_tier: effective, grant, grant_active: active, capabilities: { listen: true, read_stories: true, create_stations: creator, private_stations: creator, create_sources: creator, write_scripts: creator, publish_scripts: creator, host_controls: creator, owner_analytics: creator, new_production: creator, ad_free: effective === "studio" } };
}
function makeAccount(id: string, email: string, status: AdminAccount["status"] = "active", base: PlanTier = "free"): AdminAccount {
  return { account_id: `account-${id}`, listener_id: `listener-${id}`, email, role: id === "admin" ? "admin" : "listener", handle: id === "admin" ? "StationDesk" : status === "pending" ? "" : "QuietRiver", status, active: status === "active", revision: 1, created_at: stamp, ...(status === "active" ? { activated_at: stamp } : {}), base_tier: base, access: access(base) };
}
async function fixture(page: Page, options: { initial?: "tester" | "admin"; recovery?: boolean; acceptGate?: Promise<void>; malformedAccess?: boolean; emailFailure?: boolean } = {}) {
  const tester = makeAccount("tester", "tester@example.test"), admin = makeAccount("admin", "desk@example.test", "active", "studio");
  const accounts = [admin, tester], invitations: Invitation[] = [];
  const requests: { method: string; path: string; body: any }[] = [], failures: string[] = [], errors: string[] = [];
  let currentPassword = password, accepted = false;
  const finite = new FiniteFixture(stamp);
  if (options.initial) await page.context().addCookies([{ name: cookie, value: options.initial, url: origin, httpOnly: true, sameSite: "Lax" }]);
  page.on("pageerror", error => errors.push(error.message));
  page.on("requestfailed", request => failures.push(new URL(request.url()).pathname));
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    const identity = request.headers().cookie?.match(new RegExp(`(?:^|; )${cookie}=([^;]+)`))?.[1];
    const account = identity === "admin" ? admin : identity === "tester" ? tester : undefined;
    const body = request.postData() ? request.postDataJSON() : undefined;
    requests.push({ method: request.method(), path, body });
    expect(request.headers()["x-finalfm-listener"]).toBeUndefined(); expect(request.headers()["x-finalfm-admin"]).toBeUndefined(); expect(url.searchParams.has("listener")).toBeFalsy();
    const json = (value: unknown, status = 200, headers: Record<string, string> = {}) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(value) });
    const session = (value?: AdminAccount) => value?.active ? { mode: "invited", authenticated: true, recovery_available: !!options.recovery, principal: { account_id: value.account_id, listener_id: value.listener_id, handle: value.handle, role: value.role }, expires_at: new Date(Date.now() + 3_600_000).toISOString(), access: options.malformedAccess ? { effective_tier: "studio" } : value.access } : { mode: "invited", authenticated: false, recovery_available: !!options.recovery };
    const signed = (value: "tester" | "admin") => json(session(value === "admin" ? admin : tester), 200, { "Set-Cookie": `${cookie}=${value}; Path=/; HttpOnly; SameSite=Lax` });
    if (path === "/v1/auth/session") return json(session(account));
    if (path === "/v1/auth/sign-in") return body.email === tester.email && body.password === currentPassword && tester.active ? signed("tester") : json({ error: "invalid_credentials" }, 401);
    if (path === "/v1/auth/invitations/accept") {
      await options.acceptGate;
      if (body.token !== "fictional-invitation-token" || accepted) return json({ error: "invalid_invitation" }, 401);
      if (body.handle === "TakenHandle") return json({ error: "account_conflict" }, 409);
      accepted = true; tester.handle = body.handle; currentPassword = body.password;
      tester.grant = { id: "grant-tester", account_id: tester.account_id, tier: "studio", starts_at: new Date().toISOString(), expires_at: new Date(Date.now() + 30 * 86_400_000).toISOString(), revision: 1 };
      tester.access = access("free", tester.grant); return signed("tester");
    }
    if (path === "/v1/auth/password/forgot") return options.recovery ? json({ status: "accepted" }, 202) : json({ error: "recovery_unavailable" }, 503);
    if (path === "/v1/auth/password/reset") {
      if (body.token !== "fictional-recovery-token") return json({ error: "invalid_reset" }, 401);
      currentPassword = body.password;
      return json({ status: "password_reset" }, 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    }
    if (path === "/v1/auth/logout") return json({ mode: "invited", authenticated: false, recovery_available: !!options.recovery }, 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    if (!account?.active) return json({ error: "authentication_required" }, 401);
    if (path === "/v1/admin/access-requests") return json({ requests: [], total: 0 });
    if (path.startsWith("/v1/admin/")) {
      if (account.role !== "admin") return json({ error: "admin_required" }, 403);
      if (path === "/v1/admin/accounts") { const q = (url.searchParams.get("q") || "").toLowerCase(); return json({ accounts: accounts.filter(value => `${value.email} ${value.handle}`.toLowerCase().includes(q)) }); }
      if (path === "/v1/admin/invitations") {
        if (request.method() === "GET") return json({ invitations });
        let value = accounts.find(value => value.email === body.email);
        if (!value) { value = makeAccount("pending", body.email, "pending"); accounts.push(value); }
        const invitation: Invitation = { id: "invite-pending", account_id: value.account_id, email: body.email, tier: body.tier, duration_days: body.duration_days, created_at: stamp, expires_at: new Date(Date.now() + body.expires_in_hours * 3_600_000).toISOString(), revision: 1, status: "pending" };
        invitations.push(invitation);
        return json({ account: value, invitation, delivery_status: body.delivery === "email" && options.emailFailure ? "failed" : body.delivery === "copy" ? "copy" : "sent", ...(body.delivery === "copy" ? { acceptance_url: `${origin}/#invite=fictional-admin-token` } : {}) }, 201);
      }
      const inviteMatch = path.match(/^\/v1\/admin\/invitations\/([^/]+)\/(reissue|revoke)$/);
      if (inviteMatch) {
        const invitation = invitations.find(value => value.id === inviteMatch[1])!;
        if (body.revision !== invitation.revision) return json({ error: "account_conflict", message: "Invitation changed. Reload and try again." }, 409);
        invitation.revision++;
        if (inviteMatch[2] === "revoke") { invitation.status = "revoked"; invitation.revoked_at = new Date().toISOString(); return json(invitation); }
        Object.assign(invitation, { status: "pending", revoked_at: undefined, tier: body.tier, duration_days: body.duration_days, expires_at: new Date(Date.now() + body.expires_in_hours * 3_600_000).toISOString() });
        return json({ account: accounts.find(value => value.account_id === invitation.account_id), invitation, delivery_status: body.delivery === "copy" ? "copy" : options.emailFailure ? "failed" : "sent", ...(body.delivery === "copy" ? { acceptance_url: `${origin}/#invite=fictional-reissued-token` } : {}) });
      }
      const accountMatch = path.match(/^\/v1\/admin\/accounts\/([^/]+)\/(.+)$/);
      if (accountMatch) {
        const value = accounts.find(value => value.account_id === accountMatch[1])!, action = accountMatch[2];
        if (action.startsWith("grant")) {
          if (body.revision !== (value.grant?.revision || 0)) return json({ error: "account_conflict" }, 409);
          if (action === "grant") value.grant = { id: `grant-${value.account_id}`, account_id: value.account_id, revision: (value.grant?.revision || 0) + 1, tier: body.tier, starts_at: new Date().toISOString(), expires_at: new Date(Date.now() + body.duration_days * 86_400_000).toISOString() };
          else if (action === "grant/extend") { value.grant!.revision++; value.grant!.expires_at = new Date(Math.max(Date.now(), Date.parse(value.grant!.expires_at)) + body.duration_days * 86_400_000).toISOString(); }
          else { value.grant!.revision++; value.grant!.revoked_at = new Date().toISOString(); }
          value.access = access(value.base_tier, value.grant); return json({ grant: value.grant, access: value.access });
        }
        if (body.revision !== value.revision) return json({ error: "account_conflict" }, 409);
        value.revision++;
        if (action === "suspend") { value.status = "suspended"; value.active = false; }
        else if (action === "resume") { value.status = "active"; value.active = true; }
        else if (action === "password-reset") return json({ account: value, delivery_status: body.delivery === "copy" ? "copy" : options.emailFailure ? "failed" : "sent", expires_at: new Date(Date.now() + 3_600_000).toISOString(), ...(body.delivery === "copy" ? { reset_url: `${origin}/#reset=fictional-admin-recovery` } : {}) });
        return json(value);
      }
      if (path === "/v1/admin/account-actions") return json({ actions: [{ id: 1, actor_id: admin.account_id, account_id: url.searchParams.get("account_id"), action: "fixture_account_review", at: stamp, result: "recorded", revision: 1 }] });
      return json({ error: "fixture_only", message: "Fictional fixture administration." }, 503);
    }
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json([station]);
    if (path === `/v1/channels/${station.id}`) return json(station);
    if (path.endsWith("/options")) return json({ topics: [], sources: [], connections: [], can_catalog_edit: account.role === "admin" });
    if (path === "/v1/topics" || path === "/v1/stories" || path === "/v1/sources") return json([]);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" }, memory: "local" });
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path.endsWith("/show")) return json({ error: "no_show" }, 404);
    if (path.endsWith("/selection")) return json(finite.selection(account.listener_id, station.id, [], body));
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" });
    return json({ error: "unhandled_fixture", path }, 404);
  });
  return { tester, accounts, invitations, requests, failures, errors };
}
const signedIn = (page: Page) => expect(page.getByRole("heading", { name: station.name, exact: true })).toBeVisible();
async function login(page: Page, value = password) { await page.getByLabel("Email", { exact: true }).fill("tester@example.test"); await page.getByLabel("Password", { exact: true }).fill(value); await page.getByRole("button", { name: "Sign in", exact: true }).click(); }
async function passwords(page: Page, value = password) { await page.getByLabel("New password", { exact: true }).fill(value); await page.getByLabel("Confirm password", { exact: true }).fill(value); }
async function openAccounts(page: Page) { await openAdmin(page, "Accounts"); await expect(page.getByRole("heading", { name: "Accounts", exact: true, level: 1 })).toBeVisible(); }
async function noTokenStorage(page: Page, token: string) { expect(await page.evaluate(value => `${JSON.stringify(localStorage)} ${JSON.stringify(sessionStorage)} ${location.href}`.includes(value), token)).toBeFalsy(); }

test("email/password sign-in is primary and Free keeps discovery without creation", async ({ page }) => {
  const state = await fixture(page);
  await page.goto("/sign-in"); await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Operator code", { exact: true })).toHaveCount(0);
  await login(page, "incorrect password"); await expect(page.getByRole("alert")).toContainText("The email or password is incorrect.");
  await login(page); await signedIn(page);
  await openSection(page, "Stations");
  await expect(page.getByRole("button", { name: "Create station", exact: true })).toBeDisabled();
  await expect(page.getByRole("link", { name: `Open ${station.name}`, exact: true })).toBeVisible();
  expect(state.requests.filter(value => value.method === "POST" && !value.path.startsWith("/v1/auth/") && !value.path.endsWith("/selection"))).toEqual([]); expect(state.errors).toEqual([]);
});

test("fragment invitation chooses password and handle on the same account, then clears its token", async ({ page }) => {
  const state = await fixture(page); const id = state.tester.account_id;
  await page.goto("/#invite=fictional-invitation-token"); await expect(page.getByRole("heading", { name: "Set your password." })).toBeVisible();
  await expect(page.getByLabel("Invitation code", { exact: true })).toHaveValue("fictional-invitation-token");
  await noTokenStorage(page, "fictional-invitation-token");
  await page.getByLabel("Public handle", { exact: true }).fill("TakenHandle"); await passwords(page); await page.getByRole("button", { name: "Set your password", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("That public handle is unavailable.");
  await page.getByLabel("Public handle", { exact: true }).fill("CloudListener"); await page.getByRole("button", { name: "Set your password", exact: true }).click(); await signedIn(page);
  expect(state.tester.account_id).toBe(id); expect(state.tester.handle).toBe("CloudListener"); expect(state.tester.access.effective_tier).toBe("studio");
  // The plan banner is switched off for the beta; the account menu carries the same plan details.
  await expect(page.getByRole("note", { name: "Complimentary plan" })).toHaveCount(0);
  await page.getByRole("button", { name: "Account: CloudListener", exact: true }).click(); const summary = page.locator(".account-access-summary"); await expect(summary).toContainText("Studio complimentary access"); await expect(summary).toContainText("After expiry: Free"); await expect(summary).toContainText("Your saved work remains available");
  expect(state.requests.filter(value => value.path === "/v1/auth/invitations/accept")).toHaveLength(2); expect(state.errors).toEqual([]);
});

test("forgot-password acknowledgement is uniform and reset requires sign-in without changing access", async ({ page }) => {
  const state = await fixture(page, { recovery: true }); const before = structuredClone(state.tester.access);
  await page.goto("/sign-in"); await page.getByRole("button", { name: "Reset password", exact: true }).click();
  for (const email of ["tester@example.test", "unknown@example.test"]) {
    await page.getByLabel("Email", { exact: true }).fill(email); await page.getByRole("button", { name: "Send recovery link", exact: true }).click(); await expect(page.getByRole("status")).toContainText("If this email can use password recovery");
  }
  await page.goto("/#reset=fictional-recovery-token"); await expect(page.getByLabel("Recovery code", { exact: true })).toHaveValue("fictional-recovery-token"); await noTokenStorage(page, "fictional-recovery-token");
  const next = "another long fixture passphrase"; await passwords(page, next); await page.getByRole("button", { name: "Reset password", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Your password has been reset"); await expect(page.getByLabel("Email", { exact: true })).toBeVisible();
  expect(state.tester.access).toEqual(before); await login(page, next); await signedIn(page); expect(state.errors).toEqual([]);
});

test("unconfigured email recovery offers manual reset and rejects an invalid code", async ({ page }) => {
  await fixture(page);
  await page.goto("/sign-in"); await page.getByRole("button", { name: "Reset password", exact: true }).click();
  await expect(page.getByText("Ask your administrator for a recovery link, then enter its code to set a new password.", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send recovery link", exact: true })).toHaveCount(0); await page.getByRole("button", { name: "I have a recovery code" }).click();
  await page.getByLabel("Recovery code", { exact: true }).fill("invalid-token"); await passwords(page); await page.getByRole("button", { name: "Reset password", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("This recovery code is invalid");
});

test("malformed authority cannot open listener effects", async ({ page }) => {
  const state = await fixture(page, { initial: "tester", malformedAccess: true }); await page.goto("/");
  await expect(page.getByRole("alert")).toContainText("could not verify your account access"); expect(state.requests.every(value => value.path === "/v1/auth/session")).toBeTruthy();
});

test("canceling invitation acceptance fences its late response", async ({ page }) => {
  let release!: () => void; const gate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { acceptGate: gate });
  await page.goto("/#invite=fictional-invitation-token"); await page.getByLabel("Public handle", { exact: true }).fill("CloudListener"); await passwords(page); await page.getByRole("button", { name: "Set your password", exact: true }).click();
  await expect.poll(() => state.requests.some(value => value.path.endsWith("/invitations/accept"))).toBeTruthy();
  await page.getByRole("button", { name: "Back to sign in", exact: true }).click(); release(); await expect.poll(() => state.failures.includes("/v1/auth/invitations/accept")).toBeTruthy();
  await expect(page.getByLabel("Email", { exact: true })).toBeVisible(); expect(state.requests.some(value => value.path === "/v1/channels")).toBeFalsy(); expect(state.errors).toEqual([]);
});

test("administrator copy invitation can be revoked and reissued with edited tier and duration", async ({ page }) => {
  const state = await fixture(page, { initial: "admin" }); await page.goto("/"); await signedIn(page); await openAccounts(page);
  await page.getByRole("button", { name: "Invite by email", exact: true }).click(); await page.getByLabel("Recipient email", { exact: true }).fill("new-listener@example.test");
  await page.getByLabel("Assigned plan", { exact: true }).selectOption("creator"); await page.getByLabel("Complimentary days", { exact: true }).fill("14"); await page.getByLabel("Accept within (hours)", { exact: true }).fill("72");
  await page.getByRole("button", { name: "Create invitation for copy", exact: true }).click();
  await expect(page.getByRole("region", { name: "Invitation link", exact: true })).toBeVisible(); await expect(page.getByRole("region", { name: "Invitation link", exact: true }).locator("input")).toHaveAttribute("type", "password");
  const id = state.invitations[0].account_id; expect(state.accounts.filter(value => value.email === "new-listener@example.test")).toHaveLength(1);
  await page.getByRole("button", { name: "Dismiss account link" }).click(); await page.getByRole("button", { name: "Revoke invitation", exact: true }).click(); await expect(page.locator(".account-invitation")).toContainText("Revoked");
  await page.getByLabel("Assigned plan", { exact: true }).selectOption("studio"); await page.getByLabel("Complimentary days", { exact: true }).fill("45"); await page.getByRole("button", { name: "Reissue invitation for copy", exact: true }).click();
  await expect(page.getByRole("region", { name: "Invitation link", exact: true })).toBeVisible(); expect(state.invitations[0].account_id).toBe(id); expect(state.invitations[0].tier).toBe("studio"); expect(state.invitations[0].duration_days).toBe(45);
  expect(state.requests.filter(value => value.path.includes("/invitations") && value.body).every(value => value.body.delivery !== "email")).toBeTruthy(); await noTokenStorage(page, "fictional-reissued-token"); expect(state.errors).toEqual([]);
});

test("account Copy link draws the shared decorative check and keeps Copied text", async ({ page }) => {
  const state = await fixture(page, { initial: "admin" });
  await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async () => {} } }));
  await page.goto("/"); await signedIn(page); await openAccounts(page);
  await page.getByRole("button", { name: "Invite by email", exact: true }).click(); await page.getByLabel("Recipient email", { exact: true }).fill("check-fixture@example.test");
  await page.getByRole("button", { name: "Create invitation for copy", exact: true }).click();
  const link = page.getByRole("region", { name: "Invitation link", exact: true });
  await expect(link).toBeVisible();
  await page.clock.install(); await page.clock.pauseAt(new Date(Date.now() + 1000));
  await page.evaluate(() => {
    const target = window as Window & { accountChecks: number }; target.accountChecks = 0;
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) {
      const animation = animate.call(this, frames, options);
      if (this.closest(".success-check")) { target.accountChecks++; animation.pause(); }
      return animation;
    };
  });
  await link.getByRole("button", { name: "Copy link", exact: true }).click();
  await expect(link.getByRole("button", { name: "Copied", exact: true }).locator(".success-check")).toHaveAttribute("aria-hidden", "true");
  expect(await page.evaluate(() => (window as Window & { accountChecks: number }).accountChecks)).toBe(1);
  await page.clock.runFor(660); await expect(link.locator(".success-check")).toHaveCount(0); await expect(link.getByRole("button", { name: "Copied", exact: true })).toBeVisible();
  await link.getByRole("button", { name: "Copied", exact: true }).click(); await expect(link.locator(".success-check")).toBeVisible();
  expect(await page.evaluate(() => (window as Window & { accountChecks: number }).accountChecks)).toBe(2); expect(state.errors).toEqual([]);
});

test("administrator grant changes, suspension and session revocation preserve account identity", async ({ page }) => {
  const state = await fixture(page, { initial: "admin" }); await page.goto("/"); await signedIn(page); await openAccounts(page);
  await page.getByLabel("Search accounts", { exact: true }).fill("tester"); await page.getByRole("button", { name: "Find accounts", exact: true }).click();
  await page.getByRole("button", { name: "Manage tester@example.test", exact: true }).click();
  await page.getByLabel("Grant plan", { exact: true }).selectOption("creator"); await page.getByLabel("Grant days", { exact: true }).fill("14"); await page.getByRole("button", { name: "Assign grant", exact: true }).click();
  await expect(page.locator(".accounts-facts")).toContainText("Creator · Active"); const expiry = state.tester.grant!.expires_at;
  await page.getByLabel("Grant days", { exact: true }).fill("7"); await page.getByRole("button", { name: "Extend grant", exact: true }).click(); await expect.poll(() => state.tester.grant!.expires_at).not.toBe(expiry);
  await page.getByRole("button", { name: "Revoke grant", exact: true }).click(); await expect(page.locator(".accounts-facts")).toContainText("Creator · Revoked"); expect(state.tester.access.effective_tier).toBe("free");
  await page.getByRole("button", { name: "Revoke sessions", exact: true }).click(); await expect(page.locator(".accounts-notice")).toContainText("Existing sessions");
  await page.getByRole("button", { name: "Suspend account", exact: true }).click(); await expect(page.getByRole("button", { name: "Resume account", exact: true })).toBeVisible(); await page.getByRole("button", { name: "Resume account", exact: true }).click(); await expect(page.getByRole("button", { name: "Suspend account", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Create recovery link for copy", exact: true }).click(); await expect(page.getByRole("region", { name: "Password recovery link", exact: true })).toBeVisible();
  expect(state.tester.account_id).toBe("account-tester"); expect(state.tester.role).toBe("listener"); expect(state.tester.access.effective_tier).toBe("free"); expect(state.errors).toEqual([]);
});

test("explicit email delivery failure stays visible with manual recovery guidance", async ({ page }) => {
  const state = await fixture(page, { initial: "admin", recovery: true, emailFailure: true }); await page.goto("/"); await signedIn(page); await openAccounts(page);
  await page.getByRole("button", { name: "Invite by email", exact: true }).click(); await page.getByLabel("Recipient email", { exact: true }).fill("mail-failure@example.test"); await page.getByLabel("Deliver by", { exact: true }).selectOption("email"); await page.getByRole("button", { name: "Create and email invitation", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Invitation saved, but email delivery failed"); await expect(page.getByRole("alert")).toContainText("Reissue it for copy"); expect(state.invitations).toHaveLength(1);
  await page.getByRole("button", { name: "Manage tester@example.test", exact: true }).click(); await page.getByLabel("Deliver by", { exact: true }).selectOption("email"); await page.getByRole("button", { name: "Email recovery link", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Recovery link created, but email delivery failed"); expect(state.errors).toEqual([]);
});

for (const view of [{ label: "desktop-light", width: 1440, height: 900 }, { label: "mobile-dark", width: 390, height: 844 }]) {
  test(`invitation and account workspace fit ${view.label}`, async ({ page }) => {
    await page.setViewportSize({ width: view.width, height: view.height }); await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), view.label === "mobile-dark" ? "dark" : "light");
    const state = await fixture(page); await page.goto("/#invite=fictional-invitation-token"); await expect(page.getByLabel("Public handle", { exact: true })).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    const captures = process.env.FINALFM_BETA_CAPTURE_DIR;
    if (captures) await page.screenshot({ path: join(captures, `beta-accept-${view.label}.png`), animations: "disabled" });
    let dimensions = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight })); expect(dimensions.width).toBe(dimensions.viewportWidth); expect(dimensions.height).toBe(dimensions.viewportHeight);
    await page.context().addCookies([{ name: cookie, value: "admin", url: origin, httpOnly: true, sameSite: "Lax" }]); await page.goto("/"); await signedIn(page); await openAccounts(page); await page.getByRole("button", { name: "Manage tester@example.test", exact: true }).click();
    if (captures) await page.screenshot({ path: join(captures, `beta-accounts-${view.label}.png`), animations: "disabled" });
    dimensions = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight })); expect(dimensions.width).toBe(dimensions.viewportWidth); expect(dimensions.height).toBe(dimensions.viewportHeight); expect(state.errors).toEqual([]);
  });
}
