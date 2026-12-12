import { expect, test } from "@playwright/test";
import { join } from "node:path";
import { olderStoryLabel } from "../src/lib/up-next";
import { advanceStageBoundary, finishStageStory, installStageClock } from "./fixtures/listen-stage";
import { startBoundaryStation, storyBoundaryFixture } from "./fixtures/story-boundaries";

// A taller phone viewport keeps the waiting card and its Up next rows in one capture.
for (const size of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 1200 }]) {
  for (const theme of ["light", "dark"] as const) test(`older waiting story stays labeled through playback on ${size.name} in ${theme}`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: size.width, height: size.height });
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
    const errors: string[] = [];
    page.on("pageerror", error => errors.push(error.message));
    await installStageClock(page);
    const state = await storyBoundaryFixture(page, { ready: ["a"] });
    state.writing.add("b");
    state.candidateOverrides.b = {
      older: true, first_eligible_at: "2026-10-07T06:00:00Z",
      preparation: { id: "0123456789abcdef01234567", state: "running", stage: "review", message: "Checking this story against its saved reporting." },
    };
    let release = () => {};
    state.prepareGate = new Promise<void>(resolve => { release = resolve; });
    try {
      await startBoundaryStation(page);
      await expect.poll(() => state.prepares).toContain("b");
      await finishStageStory(page, "a");
      const wait = page.locator('.station-wait[data-wait="preparing"]');
      await expect(wait.getByRole("heading", { name: "Boundary story B", exact: true })).toBeVisible();
      await expect(wait.getByText("From earlier", { exact: true })).toBeVisible();
      await expect(wait.locator(".wait-steps li")).toHaveText(["Writing", "Checking facts", "Recording"]);
      await expect(wait.locator('[aria-current="step"]')).toHaveText("Checking facts");
      await expect(wait.getByText("Usually about a minute", { exact: true })).toBeVisible();
      const upNext = page.getByRole("complementary", { name: "Up next", exact: true });
      await expect(upNext.getByText("From earlier", { exact: true })).toBeVisible();
      await expect(upNext.getByText("Checking facts", { exact: true })).toBeVisible();
      await page.clock.runFor(640);
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight)).toBe(true);
      // Long labels must stay inside the waiting surface, including on a narrow phone.
      const bounds = await wait.evaluate(element => ({ width: element.clientWidth, content: element.scrollWidth }));
      expect(bounds.content).toBeLessThanOrEqual(bounds.width);
      await page.screenshot({ animations: "disabled", path: join(process.env.STATION_QUEUE_SCREENSHOT_DIR || testInfo.outputDir, `waiting-up-next-${size.name}-${theme}.png`) });
      if (size.name === "phone") {
        await page.setViewportSize({ width: size.width, height: 844 });
        await wait.getByText("Usually about a minute", { exact: true }).scrollIntoViewIfNeeded();
        await expect(wait.getByText("Usually about a minute", { exact: true })).toBeVisible();
        await upNext.getByText("From earlier", { exact: true }).scrollIntoViewIfNeeded();
        await expect(upNext.getByText("From earlier", { exact: true })).toBeVisible();
      }
    } finally { release(); }
    await advanceStageBoundary(page, "b");
    await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
    await expect(page.locator(".current-story .story-age")).toHaveText("From earlier");
    await expect(page.locator(".station-wait")).toHaveCount(0);
    expect(errors).toEqual([]);
  });
}

test("a cached older selection shows the localized weekday on now playing and Up next", async ({ page }) => {
  await installStageClock(page);
  const state = await storyBoundaryFixture(page);
  state.candidateOverrides.a = { older: true, first_eligible_at: "2026-10-05T12:00:00Z" };
  await startBoundaryStation(page);
  await expect(page.locator(".current-story .story-age")).toHaveText("From Monday");
  await expect(page.getByRole("complementary", { name: "Up next", exact: true }).getByText("From Monday", { exact: true })).toBeVisible();
  expect(state.prepares).not.toContain("a");
});

test("manually playing an older Up next row retains its label", async ({ page }) => {
  await installStageClock(page);
  const state = await storyBoundaryFixture(page);
  state.candidateOverrides.b = { older: true, first_eligible_at: "2026-10-05T12:00:00Z" };
  await startBoundaryStation(page);
  const upNext = page.getByRole("complementary", { name: "Up next", exact: true });
  await expect(upNext.getByText("From Monday", { exact: true })).toBeVisible();
  await expect(upNext.getByRole("button", { name: "Play story: Boundary story B", exact: true })).toHaveAccessibleDescription("Queued. Ready. From Monday.");
  await upNext.getByRole("button", { name: "Play story: Boundary story B", exact: true }).click();
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await expect(page.locator(".current-story .story-age")).toHaveText("From Monday");
  await expect(upNext.locator('[data-story-status="current"]').getByText("From Monday", { exact: true })).toBeVisible();
});

test("a future eligibility date on an older story shows From earlier", () => {
  expect(olderStoryLabel({ older: true, first_eligible_at: "2026-10-26T12:00:00Z" }, Date.parse("2026-10-25T12:00:00Z"), "en-US")).toBe("From earlier");
});

test("preparing stops estimating when an admitted job waits on budget or Production Stop", async ({ page }) => {
  await installStageClock(page);
  const state = await storyBoundaryFixture(page, { ready: ["a"] });
  state.writing.add("b");
  const preparation = { id: "0123456789abcdef01234567", state: "running", stage: "review", message: "Checking this story against its saved reporting." };
  state.candidateOverrides.b = { preparation };
  let release = () => {};
  state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await startBoundaryStation(page);
    await expect.poll(() => state.prepares).toContain("b");
    await finishStageStory(page, "a");
    const wait = page.locator('.station-wait[data-wait="preparing"]');
    await expect(wait.getByText("Usually about a minute", { exact: true })).toBeVisible();
    for (const code of ["station_budget_exhausted", "shared_budget_exhausted", "owner_budget_exhausted", "allowance_exhausted", "platform_cap", "production_stopped"]) {
      const message = code === "production_stopped"
        ? "Waiting for an administrator to release Production Stop. Saved recordings can play."
        : "Waiting for room in the production budget. Other ready stories can play.";
      state.candidateOverrides.b = { preparation: { ...preparation, state: "waiting", code, message } };
      const updated = page.waitForResponse(async response => response.url().endsWith("/selection") && (await response.json()).selected?.preparation?.code === code);
      await page.clock.fastForward(11_000);
      await updated;
      await expect(wait.getByText(message, { exact: true })).toBeVisible();
      await expect(wait.getByText("Usually about a minute", { exact: true })).toHaveCount(0);
    }
    state.candidateOverrides.b = { preparation: { ...preparation, state: "waiting", code: "provider_busy", message: "Waiting for the recording or writing provider. Other ready stories can play." } };
    await page.clock.fastForward(11_000);
    await expect(wait.getByText("Usually about a minute", { exact: true })).toBeVisible();
  } finally { release(); }
});
