import { createHash } from "node:crypto";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { storyBoundaryFixture, startBoundaryStation } from "./fixtures/story-boundaries";
import { finishStageBoundary, finishStageStory, installStageClock, type StageProbe } from "./fixtures/listen-stage";
import { fixtureAccess } from "./fixtures/access";
import type { ListenerReportInput } from "../src/lib/listener-reports-api";

test.setTimeout(120_000);

async function application(page: Page, options: { lostReport?: boolean; preferenceError?: boolean; ratings?: boolean; theme?: string; realClock?: boolean } = {}) {
  if (!options.realClock) await installStageClock(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(() => {
    const probe = window as Window & { reportRenderWarnings?: string[] };
    probe.reportRenderWarnings = [];
    const log = console.error;
    console.error = (...args) => {
      if (String(args[0]).includes("Maximum update depth")) probe.reportRenderWarnings!.push(new Error("React render warning").stack || "Maximum update depth");
      log(...args);
    };
  });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), options.theme || "light");
  const state = await storyBoundaryFixture(page);
  state.preferences.player_style = "disc";
  const posts: ListenerReportInput[] = [], votes: Record<string, unknown>[] = [], receipts = new Map<string, string>(), errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "invited", authenticated: true, principal: { account_id: "report-account", listener_id: "report-listener", role: "admin", handle: "ReportFixture" }, expires_at: "2027-01-01T00:00:00Z", access: fixtureAccess("studio") } }));
  await page.route("**/v1/capabilities", route => route.fulfill({ json: { ai_generated: true, recorded_audio: true, speech_generation_available: true, features: { segment_ratings: options.ratings ?? true }, text: { name: "fixture", mode: "generated" }, speech: { name: "fixture", mode: "generated" }, memory: "local" } }));
  if (options.preferenceError) await page.route("**/preferences", route => route.fulfill({ status: 503, json: { error: "unavailable", message: "Preferences could not load." } }));
  await page.route("**/plays", route => route.fulfill({ json: { status: "recorded" } }));
  await page.route("**/client-errors", route => route.fulfill({ json: { accepted: 1, dropped: 0 } }));
  await page.route("**/v1/reports", route => {
    const value = route.request().postDataJSON() as ListenerReportInput;
    expect(route.request().method()).toBe("POST");
    expect(route.request().headers()["x-finalfm-listener"]).toBeUndefined();
    expect(route.request().headers()["x-finalfm-admin"]).toBeUndefined();
    posts.push(value);
    if (!receipts.has(value.request_id)) receipts.set(value.request_id, `R-${String(receipts.size + 1).padStart(3, "0")}`);
    if (options.lostReport) { options.lostReport = false; return route.abort("failed"); }
    return route.fulfill({ json: { id: receipts.get(value.request_id), received_at: "2026-10-27T12:00:00Z" } });
  });
  await page.route("**/ratings/*", route => {
    const value = route.request().postDataJSON(); votes.push(value);
    return route.fulfill({ json: { ...value, publication_id: new URL(route.request().url()).pathname.split("/").at(-1), report_created: value.reasons?.some((r: string) => ["fact_wrong", "audio_problem"].includes(r)) ?? false } });
  });
  await page.route("**/v1/admin/reports?*", route => route.fulfill({ json: { reports: [] } }));
  return { ...state, posts, votes, receipts, errors };
}
const sheet = (page: Page) => page.getByRole("dialog", { name: "Report a problem or idea", exact: true });
async function accountReport(page: Page) {
  await page.getByRole("button", { name: "Account: ReportFixture", exact: true }).click();
  await page.getByRole("menuitem", { name: "Report a problem or idea", exact: true }).click();
  await expect(sheet(page)).toBeVisible();
}
async function playing(page: Page) {
  await expect.poll(() => page.evaluate(() => (window as StageProbe).stageAudio.filter(audio => !audio.paused && !audio.ended).length)).toBeGreaterThan(0);
}

test("reporter returns keyboard focus to direct and menu entry controls", async ({ page }) => {
  // Radix schedules close autofocus with a timer; exercise native browser delivery.
  const state = await application(page, { preferenceError: true, realClock: true });
  await startBoundaryStation(page);
  const direct = page.getByRole("alert").filter({ hasText: "Preferences could not load" }).getByRole("button", { name: "Report a problem or idea", exact: true });
  for (const dismissal of ["Escape", "Cancel", "Close"] as const) {
    await direct.focus(); await direct.press("Enter");
    await expect(sheet(page)).toBeVisible();
    if (dismissal === "Escape") await page.keyboard.press("Escape");
    else await sheet(page).getByRole("button", { name: dismissal, exact: true }).click();
    await expect(sheet(page)).toHaveCount(0); await expect(direct).toBeFocused();
  }
  const account = page.getByRole("button", { name: "Account: ReportFixture", exact: true });
  await account.focus(); await account.press("Enter");
  await page.getByRole("menuitem", { name: "Report a problem or idea", exact: true }).focus();
  await page.keyboard.press("Enter"); await expect(sheet(page)).toBeVisible();
  await sheet(page).getByLabel("What happened?", { exact: true }).fill("Keep this draft when I close the sheet.");
  await page.keyboard.press("Escape"); await expect(account).toBeFocused();

  const playerMenu = page.getByRole("button", { name: "Player menu", exact: true });
  await playerMenu.focus(); await playerMenu.press("Enter");
  await page.getByRole("menuitem", { name: "Report a problem or idea", exact: true }).focus();
  await page.keyboard.press("Enter"); await expect(sheet(page)).toBeVisible();
  await expect(sheet(page).getByLabel("What happened?", { exact: true })).toHaveValue("Keep this draft when I close the sheet.");
  await sheet(page).getByRole("button", { name: "Send report", exact: true }).click();
  const receipt = page.getByRole("dialog", { name: "Thanks. We have your report.", exact: true });
  await receipt.getByRole("button", { name: "Back to listening", exact: true }).click();
  await expect(receipt).toHaveCount(0); await expect(playerMenu).toBeFocused();
  expect(state.posts).toHaveLength(1); expect(state.errors).toEqual([]);
});

// Browser clocks exercise the real persistent player with explicitly synthetic transport audio.
test("account, player overflow, story and Admin entries keep audio playing", async ({ page }) => {
  const state = await application(page);
  await startBoundaryStation(page); await page.clock.runFor(40); await playing(page);
  await accountReport(page); await playing(page); await sheet(page).getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("button", { name: "Player menu", exact: true }).click();
  await page.getByRole("menuitem", { name: "Report a problem or idea", exact: true }).click();
  await expect(sheet(page)).toBeVisible(); await playing(page); await sheet(page).getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
  const storyReport = page.getByRole("button", { name: "Report a problem", exact: true });
  await storyReport.click();
  await expect(sheet(page)).toBeVisible(); await playing(page);
  await sheet(page).getByText("View details", { exact: true }).click();
  await expect(sheet(page).getByText("a", { exact: true })).toBeVisible();
  await sheet(page).getByRole("button", { name: "Cancel", exact: true }).click();
  await page.clock.runFor(20);
  await expect(storyReport).toBeFocused();
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Account: ReportFixture", exact: true }).click();
  await page.getByRole("menuitem", { name: "Admin", exact: true }).click();
  await accountReport(page); await playing(page);
  expect(state.posts).toEqual([]); expect(state.errors).toEqual([]);
});

test("error entry defaults to playback and preserves audio", async ({ page }) => {
  const state = await application(page, { preferenceError: true });
  await startBoundaryStation(page); await page.clock.runFor(40);
  await page.getByRole("alert").filter({ hasText: "Preferences could not load" }).getByRole("button", { name: "Report a problem or idea" }).click();
  await expect(sheet(page).getByLabel("Category")).toHaveValue("playback"); await playing(page);
  expect(state.posts).toEqual([]);
});

test("unavailable page and station error entries preserve the persistent player", async ({ page }) => {
  await application(page);
  await startBoundaryStation(page); await page.clock.runFor(40);
  for (const [path, heading] of [["/unknown-fixture-page", "This page doesn't exist."], ["/stations/unavailable-fixture", "This station is unavailable."]]) {
    await page.evaluate(path => { history.pushState({}, "", path); window.dispatchEvent(new PopStateEvent("popstate")); }, path);
    await expect(page.getByRole("heading", { name: heading, exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Report a problem or idea", exact: true }).click();
    await expect(sheet(page).getByLabel("Category")).toHaveValue("playback"); await playing(page);
    await sheet(page).getByRole("button", { name: "Cancel", exact: true }).click();
  }
});

test("Admin status errors offer the same reporter without interrupting audio", async ({ page }) => {
  await application(page);
  await page.route("**/v1/admin/production", route => route.fulfill({ status: 503, json: { error: "unavailable", message: "Fixture status unavailable." } }));
  await startBoundaryStation(page); await page.clock.runFor(40);
  await page.getByRole("button", { name: "Account: ReportFixture", exact: true }).click();
  await page.getByRole("menuitem", { name: "Admin", exact: true }).click();
  await page.getByRole("button", { name: "Report a problem or idea", exact: true }).click();
  await expect(sheet(page).getByLabel("Category")).toHaveValue("playback"); await playing(page);
});

test("incident envelope freezes at open; failed sends retain draft and exact idempotent retry", async ({ page }) => {
  // Injects structured errors into /src/lib/client-errors.ts module state.
  if (process.env.FINALFM_E2E_BUILT === "1") await page.setExtraHTTPHeaders({ "X-Rill-Dev-Fixture": "1" });
  const state = await application(page, { lostReport: true });
  await startBoundaryStation(page); await page.clock.runFor(1200);
  await page.evaluate(async () => {
    const { recordClientError } = await import("/src/lib/client-errors.ts");
    for (let index = 0; index < 12; index++) recordClientError("js_error", { name: "TypeError", message: "private text never attached" }, `error_${index}`);
  });
  await accountReport(page);
  const form = sheet(page);
  await form.getByText("View details", { exact: true }).click();
  await form.getByLabel("What happened?", { exact: true }).fill("The sound stopped when I locked the phone.");
  await page.evaluate(async () => { const { recordClientError } = await import("/src/lib/client-errors.ts"); recordClientError("js_error", { name: "TypeError" }, "after_open"); });
  await finishStageBoundary(page, "a", "b");
  await expect(page.locator(".current-story h2")).toHaveText("Boundary story B");
  await form.getByRole("button", { name: "Send report", exact: true }).click();
  await expect(form.getByRole("alert")).toContainText("Your draft is kept");
  await expect(form.getByLabel("What happened?", { exact: true })).toHaveValue("The sound stopped when I locked the phone.");
  await form.getByRole("button", { name: "Send report", exact: true }).click();
  await expect(page.getByRole("dialog").getByRole("status")).toContainText("Report R-001");
  expect(state.posts).toHaveLength(2); expect(state.posts[1]).toEqual(state.posts[0]); expect(state.receipts.size).toBe(1);
  const value = state.posts[0];
  expect(Object.keys(value).sort()).toEqual(["category", "context", "description", "kind", "publication_id", "request_id", "segment_id", "station_id"]);
  expect(value).toMatchObject({ station_id: "ai-tech", segment_id: "a", kind: "problem", category: "other", context: { build: "development", route: "/", client: "desktop_browser", player_style: "disc", play_state: "playing", play_id: expect.any(String) } });
  expect(value.context!.position_ms).toBeGreaterThan(0); expect(value.context!.position_ms).toBeLessThan(5000);
  expect(value.context!.recent_errors).toEqual(Array.from({ length: 10 }, (_, index) => createHash("sha256").update(`js_error|TypeError|error_${index + 2}|`).digest("hex").slice(0, 16)));
  expect(JSON.stringify(value)).not.toContain("private text"); await playing(page); expect(state.errors).toEqual([]);
});

test("now-playing ratings respect capability and capture the real play and position", async ({ page }) => {
  const state = await application(page);
  await startBoundaryStation(page); await page.clock.runFor(1200);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "What worked for you?" })).toBeVisible(); await playing(page);
  expect(state.votes[0]).toMatchObject({ rating: "up", play_id: expect.any(String), position_ms: expect.any(Number) });
  expect(state.votes[0].position_ms).toBeGreaterThan(0);
});

test("pausing a caught-up station preserves the completed story position in reports", async ({ page }) => {
  const state = await application(page);
  state.ids.splice(1);
  await startBoundaryStation(page);
  await finishStageStory(page, "a");
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  await expect.poll(() => state.completions.map(value => value.segment_id)).toEqual(["a"]);
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Listening paused.", exact: true })).toBeVisible();
  await accountReport(page);
  await sheet(page).getByLabel("What happened?", { exact: true }).fill("The station finished its last story before I paused listening.");
  await sheet(page).getByRole("button", { name: "Send report", exact: true }).click();
  await expect.poll(() => state.posts.length).toBe(1);
  expect(state.posts[0]).toMatchObject({
    station_id: "ai-tech", segment_id: "a", publication_id: state.completions[0].publication_id,
    context: { play_state: "paused", position_ms: 60_000, play_id: expect.any(String) },
  });
  expect(state.errors).toEqual([]);
});

for (const action of ["report", "rating"] as const) test(`${action} captures native media position when background timeupdate events are withheld`, async ({ page }) => {
  const state = await application(page);
  await startBoundaryStation(page); await page.clock.runFor(20); await playing(page);
  await page.evaluate(() => {
    const probe = window as StageProbe;
    const audio = probe.stageAudio.find(audio => probe.recordingSource(audio.src).includes("/segments/a/audio") && !audio.paused)!;
    const dispatch = audio.dispatchEvent.bind(audio);
    audio.dispatchEvent = event => event.type === "timeupdate" || dispatch(event);
    audio.currentTime = 40.492;
  });
  if (action === "report") {
    await accountReport(page);
    await sheet(page).getByLabel("What happened?", { exact: true }).fill("The audio position should match the recording after background listening.");
    await sheet(page).getByRole("button", { name: "Send report", exact: true }).click();
    await expect.poll(() => state.posts.length).toBe(1);
    expect(state.posts[0].context).toMatchObject({ position_ms: 40_492, play_id: expect.any(String) });
  } else {
    await page.getByRole("button", { name: "Useful", exact: true }).click();
    await expect.poll(() => state.votes.length).toBe(1);
    expect(state.votes[0]).toMatchObject({ position_ms: 40_492, play_id: expect.any(String) });
  }
  await playing(page); expect(state.errors).toEqual([]);
});

test("ratings are absent on now-playing when the capability is off", async ({ page }) => {
  const state = await application(page, { ratings: false });
  await startBoundaryStation(page);
  await expect(page.getByText("Was this useful?", { exact: true })).toHaveCount(0);
  expect(state.votes).toEqual([]);
});

test("an idea needs only a description and can be sent without a station", async ({ page }) => {
  const state = await application(page);
  await page.route("**/v1/channels", route => route.fulfill({ json: [] }));
  await page.goto("/"); await accountReport(page);
  await sheet(page).getByRole("button", { name: "Idea", exact: true }).click();
  await expect(sheet(page).getByRole("button", { name: "Send report", exact: true })).toBeDisabled();
  await sheet(page).getByLabel("What’s your idea?", { exact: true }).fill("Let me bookmark a talking point.");
  await sheet(page).getByRole("button", { name: "Send report", exact: true }).click();
  await expect(page.getByRole("dialog").getByRole("status")).toContainText("Report R-001");
  expect(state.posts).toHaveLength(1);
  expect(state.posts[0]).toMatchObject({ kind: "idea", description: "Let me bookmark a talking point." });
  expect(state.posts[0]).not.toHaveProperty("station_id"); expect(state.posts[0]).not.toHaveProperty("segment_id"); expect(state.posts[0]).not.toHaveProperty("category");
  expect(state.prepares).toEqual([]); expect(state.audioPrepares).toEqual([]);
});

test("the revisioned Developer switch refreshes the listener capability", async ({ page }) => {
  const state = await application(page, { ratings: false });
  let enabled = false;
  const settings = { revision: 1, prepare_stories: "on_play", preparation_depth: 2, story_length: "normal", show_story_details: true, catalog_refresh_seconds: 120, segment_ratings: false };
  const patches: unknown[] = [];
  await page.route("**/v1/capabilities", route => route.fulfill({ json: { recorded_audio: true, speech_generation_available: true, features: { segment_ratings: enabled }, text: { mode: "generated" }, speech: { mode: "generated" } } }));
  await page.route("**/v1/admin/settings/developer", route => {
    if (route.request().method() === "PATCH") { const input = route.request().postDataJSON(); patches.push(input); enabled = input.segment_ratings; Object.assign(settings, input, { revision: settings.revision + 1 }); }
    return route.fulfill({ json: settings });
  });
  await page.goto("/admin/developer");
  await page.getByRole("switch", { name: "Segment ratings", exact: true }).click();
  await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByText("Settings saved.", { exact: true })).toBeVisible();
  expect(patches).toEqual([{ revision: 1, prepare_stories: "on_play", preparation_depth: 2, story_length: "normal", show_story_details: true, catalog_refresh_seconds: 120, segment_ratings: true }]);
  expect(state.prepares).toEqual([]); expect(state.audioPrepares).toEqual([]);
  await page.getByRole("link", { name: "Listen", exact: true }).first().click();
  await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click();
  await expect(page.getByText("Was this useful?", { exact: true })).toBeVisible();
});

test("a delayed now-playing vote cannot reopen details on the next story", async ({ page }) => {
  await application(page);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const writes: { publication: string; body: Record<string, unknown> }[] = [];
  await page.route("**/ratings/*", async route => {
    const publication = new URL(route.request().url()).pathname.split("/").at(-1)!;
    const body = route.request().postDataJSON(); writes.push({ publication, body });
    if (writes.length === 1) await gate;
    await route.fulfill({ json: { ...body, publication_id: publication, station_id: "ai-tech", segment_id: writes.length === 1 ? "a" : "b" } });
  });
  await startBoundaryStation(page); await page.clock.runFor(40);
  await page.getByRole("button", { name: "Useful", exact: true }).click();
  await expect.poll(() => writes.length).toBe(1);
  await finishStageBoundary(page, "a", "b");
  release();
  await page.clock.runFor(100);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Useful", exact: true })).toHaveAttribute("aria-pressed", "false");
  await page.getByRole("button", { name: "Not useful", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "What could be better?" })).toBeVisible();
  await page.getByRole("button", { name: "Too long", exact: true }).click();
  await page.getByRole("button", { name: "Save details", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(writes).toHaveLength(3);
  expect(writes[1].publication).not.toBe(writes[0].publication);
  expect(writes[2].publication).toBe(writes[1].publication);
  expect(writes[2].body).toMatchObject({ rating: "down", reasons: ["too_long"] });
});

for (const layout of [{ name: "light", width: 1440, height: 900, theme: "light" }, { name: "dark", width: 1440, height: 900, theme: "dark" }, { name: "phone", width: 390, height: 844, theme: "light" }]) test(`report and rating sheets fit ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await application(page, { theme: layout.theme });
  await startBoundaryStation(page); await page.clock.runFor(1200);
  await page.clock.resume();
  const capture = async (name: string) => {
    expect(await page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    const bounds = await page.getByRole("dialog").boundingBox();
    expect(bounds).not.toBeNull();
    expect(bounds!.x).toBeGreaterThanOrEqual(0); expect(bounds!.y).toBeGreaterThanOrEqual(0);
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(layout.width);
    expect(bounds!.y + bounds!.height).toBeLessThanOrEqual(layout.height);
    if (process.env.PR7_CAPTURE_DIR) await page.screenshot({ path: join(process.env.PR7_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" });
  };
  await page.getByRole("button", { name: "Not useful", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "What could be better?" })).toBeVisible();
  await capture("rating"); await page.getByRole("dialog").getByRole("button", { name: "Skip reasons", exact: true }).click();
  await accountReport(page);
  await sheet(page).getByLabel("What happened?", { exact: true }).fill("The audio paused when I locked my phone.");
  await capture("report"); await playing(page); expect(state.errors).toEqual([]);
  expect(await page.evaluate(() => (window as Window & { reportRenderWarnings?: string[] }).reportRenderWarnings)).toEqual([]);
});
