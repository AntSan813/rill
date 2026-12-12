import { expect, test } from "@playwright/test";

for (const path of ["/health", "/v1/auth/session"]) {
  test(`unmocked ${path} fails at the test API proxy`, async ({ request }) => {
    const response = await request.get(path);
    expect(response.status()).toBe(502);
  });
}

test("browser API requests stay on the isolated development origin", async ({ page, baseURL }) => {
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "local", authenticated: false } }));
  const capabilitiesResponse = page.waitForResponse(response => new URL(response.url()).pathname === "/v1/capabilities");
  await page.goto("/");
  const response = await capabilitiesResponse;
  expect(new URL(response.url()).origin).toBe(baseURL);
  expect(response.status()).toBe(502);
});
