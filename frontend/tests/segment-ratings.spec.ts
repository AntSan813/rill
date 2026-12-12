import { expect, test, type Page } from "@playwright/test";
import { existingOnboarding } from "./fixtures/onboarding";
import { openAccountPage } from "./fixtures/navigation";

async function fixture(page: Page, enabled = true, failFirst = false) {
  const writes: Record<string, unknown>[] = [];
  const unexpected: string[] = [];
  let historyStation = "station";
  const stamp = "2026-10-13T12:00:00Z";
  await page.route("**/v1/**", async route => {
    const path = new URL(route.request().url()).pathname;
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    if (path === "/v1/auth/session") return json({ mode: "local", authenticated: false });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/capabilities") return json({ features: { segment_ratings: enabled }, text: { mode: "preview" }, speech: { mode: "preview" } });
    if (path === "/v1/channels" || path === "/v1/stories" || path === "/v1/sources" || path === "/v1/topics") return json([]);
    if (path.endsWith("/news/status")) return json({ enabled: false, refreshing: false, producing: false, feed_errors: [] });
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue", player_style: "station" });
    if (path.endsWith("/insights")) return json({ listener_id: "browser", tracking_started_at: stamp, from: stamp, to: stamp, days: 30, total: { listened_ms: 1000, sessions: 1, finished_stories: 1, completed_recordings: 1, active_days: 1 }, stations: [], daily: [], recent: [{ segment_id: "exact-segment", story_id: "story", title: "A rated story", station_id: historyStation, station_name: "Fixture station", completed_at: stamp, listened_ms: 1000 }], history_without_listening_time: 0 });
    if (path.endsWith("/segments/exact-segment/coverage")) return json({ publication_id: "exact-publication", station_id: "station", segment_id: "exact-segment" });
    if (path.endsWith("/ratings/exact-publication")) {
      expect(route.request().method()).toBe("PUT");
      const body = route.request().postDataJSON(); writes.push(body);
      if (failFirst) { failFirst = false; return json({ error: "unavailable", message: "Rating service unavailable." }, 503); }
      return json({ ...body, publication_id: "exact-publication", listener_id: "browser", station_id: "station", segment_id: "exact-segment", revision: writes.length, created_at: stamp, updated_at: stamp, report_created: body.reasons?.includes("fact_wrong") });
    }
    if (route.request().method() !== "GET") unexpected.push(path);
    return json({});
  });
  await page.goto("/");
  await openAccountPage(page, "Your listening");
  return { writes, unexpected, setHistoryStation: (station: string) => { historyStation = station; } };
}

for (const [rating, dismissal] of [["Useful", "Escape"], ["Not useful", "Skip reasons"], ["Useful", "Close"], ["Not useful", "Save details"]] as const) {
  test(`rating sheet returns keyboard focus to ${rating} after ${dismissal}`, async ({ page }) => {
    await fixture(page);
    const trigger = page.getByRole("button", { name: rating, exact: true });
    await trigger.focus(); await trigger.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
    if (dismissal === "Escape") await page.keyboard.press("Escape");
    else await page.getByRole("dialog").getByRole("button", { name: dismissal, exact: true }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(trigger).toBeFocused();
  });
}

for (const [rating, dismissal] of [["Useful", "Escape"], ["Not useful", "Close"], ["Useful", "Skip reasons"]] as const) {
  test(`rating sheet returns focus after ${dismissal} while saving details`, async ({ page }) => {
    const state = await fixture(page);
    const trigger = page.getByRole("button", { name: rating, exact: true });
    await trigger.focus(); await trigger.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.getByRole("textbox", { name: "Add a note (optional)", exact: true }).fill("Saved after dismissal.");
    let release!: () => void;
    const gate = new Promise<void>(resolve => { release = resolve; });
    let requests = 0;
    await page.route("**/ratings/exact-publication", async route => {
      requests++;
      await gate;
      await route.fallback();
    });
    try {
      await page.getByRole("button", { name: "Save details", exact: true }).click();
      await expect.poll(() => requests).toBe(1);
      await expect(page.getByRole("button", { name: "Save details", exact: true })).toBeDisabled();
      if (dismissal === "Escape") await page.keyboard.press("Escape");
      else await page.getByRole("dialog").getByRole("button", { name: dismissal, exact: true }).click();
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(trigger).toBeFocused();
      // Focus restoration must not allow another vote while this save is pending.
      await trigger.press("Enter"); await trigger.press("Space");
      expect(requests).toBe(1);
    } finally { release(); }
    await expect(page.getByRole("status").filter({ hasText: "Saving rating…" })).toHaveCount(0);
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(requests).toBe(1);
    expect(state.writes).toHaveLength(2);
    expect(state.writes[1]).toMatchObject({ rating: rating === "Useful" ? "up" : "down", note: "Saved after dismissal." });
    expect(state.unexpected).toEqual([]);
  });
}

test("ratings save immediately, keep vote when dismissed, change and remove", async ({ page }) => {
  const state = await fixture(page);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  expect(state.writes[0]).toEqual({ rating: "up", position_ms: 0 });
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toHaveAttribute("aria-pressed", "true");
  await page.getByRole("button", { name: "Not useful", exact: true }).click();
  await page.getByRole("button", { name: "Fact seems wrong", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Tell us about the problem" })).toBeVisible();
  await page.getByRole("textbox", { name: "What happened?" }).fill("The date sounds incorrect.");
  await page.getByRole("button", { name: "Save details", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.writes.at(-1)).toMatchObject({ rating: "down", reasons: ["fact_wrong"], note: "The date sounds incorrect." });
  expect(state.unexpected).toEqual([]);
  await page.getByRole("button", { name: "Not useful", exact: true }).click();
  await expect(page.getByRole("button", { name: "Not useful", exact: true })).toHaveAttribute("aria-pressed", "false");
  expect(state.writes.at(-1)).toEqual({ rating: "none", position_ms: 0 });
});

test("failed rating stays visible and retries the same vote", async ({ page }) => {
  const state = await fixture(page, true, true);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.locator(".segment-rating-error")).toContainText("Rating service unavailable");
  await page.getByRole("button", { name: "Retry rating", exact: true }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  expect(state.writes).toEqual([{ rating: "up", position_ms: 0 }, { rating: "up", position_ms: 0 }]);
  await page.keyboard.press("Escape");
  // The transient Retry button disappears after success; return to its original thumb.
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toBeFocused();
});

test("disabled capability hides history rating controls", async ({ page }) => {
  const state = await fixture(page, false);
  await expect(page.getByRole("heading", { name: "Recently finished", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toHaveCount(0);
  expect(state.writes).toEqual([]);
});

test("up details save reason chips and a note", async ({ page }) => {
  const state = await fixture(page);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await page.getByRole("button", { name: "Good depth", exact: true }).click();
  await page.getByRole("button", { name: "Natural voices", exact: true }).click();
  await page.getByRole("textbox", { name: "Add a note (optional)", exact: true }).fill("Clear and concise.");
  await page.getByRole("button", { name: "Save details", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.writes.at(-1)).toMatchObject({ rating: "up", reasons: ["good_depth", "natural_voices"], note: "Clear and concise." });
});

test("audio problem opens linked details and sends only the rating", async ({ page }) => {
  const state = await fixture(page);
  await page.getByRole("button", { name: "Not useful", exact: true }).click();
  await page.getByRole("button", { name: "Audio problem", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Tell us about the problem" })).toBeVisible();
  await page.getByRole("textbox", { name: "What happened?", exact: true }).fill("Speech cut out.");
  await page.getByRole("button", { name: "Save details", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.writes.at(-1)).toMatchObject({ rating: "down", reasons: ["audio_problem"], note: "Speech cut out." });
  expect(state.unexpected).toEqual([]);
});

test("legacy history never invents a publication and failed resolution can retry", async ({ page }) => {
  const state = await fixture(page);
  let failures = 1;
  await page.route("**/stations/station/segments/exact-segment/coverage", async route => {
    if (failures--) return route.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ error: "not_found" }) });
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ publication_id: "exact-publication" }) });
  });
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.locator(".segment-rating-error")).toContainText("unavailable for this older recording");
  expect(state.writes).toEqual([]);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  expect(state.writes).toEqual([{ rating: "up", position_ms: 0 }]);
});

test("a delayed rating response cannot reopen details after history changes station", async ({ page }) => {
  const state = await fixture(page);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  let requested = false;
  await page.route("**/ratings/exact-publication", async route => {
    requested = true;
    await gate;
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ ...route.request().postDataJSON(), publication_id: "exact-publication", station_id: "station", segment_id: "exact-segment" }) });
  });
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect.poll(() => requested).toBe(true);
  state.setHistoryStation("different-station");
  const updated = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/insights"));
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await updated;
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toBeEnabled();
  const ratingResponse = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/ratings/exact-publication"));
  release();
  await ratingResponse;
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toHaveAttribute("aria-pressed", "false");
});

test("browser-confirmed vote survives reload and tapping it removes it", async ({ page }) => {
  const state = await fixture(page);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.reload();
  await openAccountPage(page, "Your listening");
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect.poll(() => state.writes.length).toBe(2);
  expect(state.writes.at(-1)).toEqual({ rating: "none", position_ms: 0 });
  await expect(page.getByRole("dialog")).toHaveCount(0);
});
