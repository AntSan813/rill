import { expect, test, type Page } from "@playwright/test";
import { cookie, fixture, noProduction, openStudio, origin, stamp } from "./fixtures/creator";

const tokenPath = "/v1/channels/creator-desk/creator-tokens";
type FixtureState = Awaited<ReturnType<typeof fixture>>;
const issues = (state: FixtureState) => state.requests.filter(value => value.path === tokenPath && value.method === "POST");

async function openPanel(page: Page) {
  await openStudio(page);
  await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  const panel = page.getByRole("dialog", { name: "Station pipeline", exact: true });
  await expect(panel.getByRole("button", { name: "Reload credentials", exact: true })).toBeEnabled();
  return panel;
}

async function expectSecretAbsentFromStorageAndURL(page: Page, secret: string) {
  const saved = await page.evaluate(() => JSON.stringify({
    local: Object.keys(localStorage).map(key => [key, localStorage.getItem(key)]),
    session: Object.keys(sessionStorage).map(key => [key, sessionStorage.getItem(key)]),
    url: location.href,
  }));
  expect(saved).not.toContain(secret);
  expect(new URL(page.url()).searchParams.has("token")).toBe(false);
}

test("credential appears once, copies only on request and stays out of persisted browser state", async ({ page }) => {
  const state = await fixture(page, { plan: "creator" });
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/");
  await page.evaluate(() => navigator.clipboard.writeText("prior fictional clipboard text"));
  let panel = await openPanel(page);
  await panel.getByLabel("Credential name", { exact: true }).fill("Fictional local publisher");
  await panel.getByRole("combobox", { name: "Credential expiry", exact: true }).click();
  await page.getByRole("option", { name: "7 days", exact: true }).click();
  await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  const secret = "ffcreator_fixture_secret_credential-1";
  const shown = panel.getByRole("region", { name: "New API credential", exact: true });
  await expect(shown.locator("code")).toHaveText(secret);
  expect(issues(state)).toHaveLength(1);
  expect(issues(state)[0].body).toEqual({ name: "Fictional local publisher", expires_in_days: 7, allow_generation: false });
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("prior fictional clipboard text");
  await expectSecretAbsentFromStorageAndURL(page, secret);
  await shown.getByRole("button", { name: "Copy credential", exact: true }).click();
  await expect(shown.getByRole("button", { name: "Copied", exact: true })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(secret);
  await shown.getByRole("button", { name: "Hide credential", exact: true }).click();
  await expect(shown).toHaveCount(0);
  await panel.getByRole("button", { name: "Reload credentials", exact: true }).click();
  await expect(panel.getByRole("button", { name: "Revoke Fictional local publisher credential", exact: true })).toBeEnabled();
  await expect(panel.getByText(secret, { exact: true })).toHaveCount(0);
  await panel.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Pipeline", exact: true }).click();
  panel = page.getByRole("dialog", { name: "Station pipeline", exact: true });
  await expect(panel.getByRole("button", { name: "Revoke Fictional local publisher credential", exact: true })).toBeEnabled();
  await expect(panel.getByRole("region", { name: "New API credential", exact: true })).toHaveCount(0);
  await expectSecretAbsentFromStorageAndURL(page, secret);
  expect(issues(state)).toHaveLength(1);
  noProduction(state);
});

test("lost issuance is reconciled from metadata and never retried implicitly", async ({ page }) => {
  const state = await fixture(page, { lostTokenResponse: true });
  await page.goto("/");
  const panel = await openPanel(page);
  await panel.getByLabel("Credential name", { exact: true }).fill("Lost fictional credential");
  await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  await expect(panel.getByRole("alert")).toContainText("The credential response was not received");
  await expect(panel.getByRole("button", { name: "Create credential", exact: true })).toBeDisabled();
  await expect(panel.getByRole("region", { name: "New API credential", exact: true })).toHaveCount(0);
  expect(issues(state)).toHaveLength(1);
  expect(state.tokens).toHaveLength(1);
  await panel.getByRole("button", { name: "Reload credentials", exact: true }).click();
  const revoke = panel.getByRole("button", { name: "Revoke Lost fictional credential credential", exact: true });
  await expect(revoke).toBeEnabled();
  expect(issues(state)).toHaveLength(1);
  await revoke.click();
  await expect(panel.locator(".creator-token-list").getByText("Revoked", { exact: true })).toBeVisible();
  expect(state.tokens[0]).toMatchObject({ status: "revoked", revision: 2 });
  expect(state.requests.find(value => value.path.endsWith("/credential-1/revoke"))?.body).toEqual({ revision: 1 });
  await panel.getByLabel("Credential name", { exact: true }).fill("Explicit fictional replacement");
  await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  await expect(panel.getByRole("region", { name: "New API credential", exact: true }).locator("code")).toHaveText("ffcreator_fixture_secret_credential-2");
  expect(issues(state)).toHaveLength(2);
  expect(state.tokens).toHaveLength(2);
  await expectSecretAbsentFromStorageAndURL(page, "ffcreator_fixture_secret_credential-1");
  await expectSecretAbsentFromStorageAndURL(page, "ffcreator_fixture_secret_credential-2");
  noProduction(state);
});

test("account replacement fences a delayed one-time credential and preserves only owner metadata", async ({ page }) => {
  let release!: () => void;
  const tokenGate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, { tokenGate });
  try {
    await page.goto("/");
    const panel = await openPanel(page);
    await panel.getByLabel("Credential name", { exact: true }).fill("Delayed fictional credential");
    await panel.getByRole("button", { name: "Create credential", exact: true }).click();
    await expect.poll(() => state.tokens.length).toBe(1);
    await page.context().addCookies([{ name: cookie, value: "b", url: origin, httpOnly: true, sameSite: "Lax" }]);
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(page.getByRole("button", { name: "Account: OtherListener", exact: true })).toBeVisible();
    await expect(panel).toHaveCount(0);
    release();
    await expect(page.getByText("ffcreator_fixture_secret_credential-1", { exact: true })).toHaveCount(0);
    await expectSecretAbsentFromStorageAndURL(page, "ffcreator_fixture_secret_credential-1");
    expect(state.requests.filter(value => value.account === "b" && value.path.startsWith(tokenPath))).toEqual([]);
    await page.context().addCookies([{ name: cookie, value: "a", url: origin, httpOnly: true, sameSite: "Lax" }]);
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(page.getByRole("button", { name: "Account: StudioAuthor", exact: true })).toBeVisible();
    const ownerPanel = await openPanel(page);
    await expect(ownerPanel.getByRole("button", { name: "Revoke Delayed fictional credential credential", exact: true })).toBeEnabled();
    await expect(ownerPanel.getByRole("region", { name: "New API credential", exact: true })).toHaveCount(0);
    expect(issues(state)).toHaveLength(1);
    noProduction(state);
  } finally { release(); }
});

test("five invalidated credentials preserve history and permit a current replacement", async ({ page }) => {
  const state = await fixture(page, { plan: "creator" });
  state.tokens.push(...Array.from({ length: 5 }, (_, index) => ({
    id: `recovered-credential-${index + 1}`, station_id: state.owner.id, name: `Before recovery ${index + 1}`,
    revision: 1, status: "invalidated" as const, created_at: stamp, expires_at: new Date(Date.now() + 86_400_000).toISOString(),
  })));
  await page.goto("/");
  const panel = await openPanel(page);
  await expect(panel.locator(".creator-token-list").getByText("Invalidated", { exact: true })).toHaveCount(5);
  await expect(panel.getByRole("button", { name: /^Revoke / })).toHaveCount(0);
  await panel.getByLabel("Credential name", { exact: true }).fill("After recovery replacement");
  await expect(panel.getByRole("button", { name: "Create credential", exact: true })).toBeEnabled();
  await panel.getByRole("button", { name: "Create credential", exact: true }).click();
  await expect(panel.getByRole("region", { name: "New API credential", exact: true }).locator("code")).toHaveText("ffcreator_fixture_secret_credential-6");
  expect(state.tokens.filter(value => value.status === "invalidated")).toHaveLength(5);
  expect(state.tokens.filter(value => value.status === "active")).toHaveLength(1);
  expect(issues(state)).toHaveLength(1);
  noProduction(state);
});

test("same-account grant loss updates an open panel and never lets admin bypass credential capability", async ({ page }) => {
  const config = { plan: "creator" as "creator" | "free", role: "admin" as const };
  const state = await fixture(page, config);
  await page.goto("/");
  const panel = await openPanel(page);
  await panel.getByLabel("Credential name", { exact: true }).fill("Preserved fictional name");
  await expect(panel.getByRole("button", { name: "Create credential", exact: true })).toBeEnabled();
  config.plan = "free";
  const refreshed = page.waitForResponse(response => new URL(response.url()).pathname === "/v1/auth/session");
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await refreshed;
  await expect(panel).toBeVisible();
  await expect(panel.getByLabel("Credential name", { exact: true })).toHaveValue("Preserved fictional name");
  await expect(panel.getByRole("button", { name: "Create credential", exact: true })).toBeDisabled();
  await expect(panel.getByLabel("Credential name", { exact: true })).toBeDisabled();
  await panel.getByRole("button", { name: "Reload credentials", exact: true }).click();
  await expect(panel.getByRole("button", { name: "Reload credentials", exact: true })).toBeEnabled();
  expect(issues(state)).toEqual([]);
  noProduction(state);
});
