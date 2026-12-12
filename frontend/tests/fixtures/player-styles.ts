import { expect, type Page } from "@playwright/test";

/** Exercise retained renderers with the existing switch enabled only in this browser fixture. */
export async function enablePlayerStyles(page: Page) {
  // The renderer override edits a source module. Ask the existing fixture
  // middleware for source HTML when the rest of the suite uses built assets.
  if (process.env.FINALFM_E2E_BUILT === "1") await page.setExtraHTTPHeaders({ "X-Rill-Dev-Fixture": "1" });
  await page.route("**/src/lib/player-styles.ts*", async route => {
    const response = await route.fetch(), source = await response.text();
    const disabled = "const PLAYER_STYLES_ENABLED = false";
    expect(source).toContain(disabled);
    await route.fulfill({ response, body: source.replace(disabled, "const PLAYER_STYLES_ENABLED = true") });
  });
}
