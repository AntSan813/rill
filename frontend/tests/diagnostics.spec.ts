import { expect, test } from "@playwright/test";

test("account failures show a support reference without rendering server internals", async ({ page }) => {
  const reference = "fixture_reference_20261005";
  const unexpected: string[] = [];
  await page.route("**/v1/**", async route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "invited", authenticated: false } });
    if (path === "/v1/auth/sign-in") return route.fulfill({
      status: 500,
      headers: { "X-Request-ID": reference },
      json: { error: "internal_error", message: "private server diagnostic that must stay hidden", request_id: reference },
    });
    unexpected.push(path);
    return route.fulfill({ status: 401, json: { error: "authentication_required" } });
  });
  await page.goto("/sign-in");
  await page.getByLabel("Email", { exact: true }).fill("listener@example.test");
  await page.getByLabel("Password", { exact: true }).fill("fictional-passphrase");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveText(`Rill could not complete this account request. Please try again. Reference: ${reference}.`);
  await expect(page.getByText("private server diagnostic", { exact: false })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "A good story awaits." })).toBeVisible();
  expect(unexpected, "Failed sign-in cannot load the protected application").toEqual([]);
});
