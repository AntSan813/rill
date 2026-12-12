import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import { OnboardingFixture } from "./fixtures/onboarding";
import { openAccountPage, openSection } from "./fixtures/navigation";
import { betaFeatures } from "../src/lib/beta-features";

// Interests-first onboarding stays in the product but is switched off during
// the invited beta; its browser checks run again when the flag is restored.
const interestsOff = !betaFeatures.interestsOnboarding;
const interestsReason = "Interests onboarding is switched off in src/lib/beta-features.ts";

const noProduction = (state: OnboardingFixture) => {
  expect(state.prepare).toEqual([]);
  expect(state.requests.filter(request => request.method !== "GET" && /\/(?:audio|produce|audition|publish)$/.test(request.path))).toEqual([]);
  expect(state.errors).toEqual([]);
};
async function stations(page: Page) { await openSection(page, "Stations"); }
async function listenPage(page: Page) { await openSection(page, "Listen"); }
async function openFirstStation(page: Page) { await stations(page); await page.getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Your first station", exact: true })).toBeVisible(); }
async function stationDetails(page: Page) { await page.getByLabel("Station name", { exact: true }).fill("Fictional Research Desk"); await page.getByLabel("Station purpose", { exact: true }).fill("A fictional conversation about research and its assumptions."); await page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true }).click(); }
async function defaultHosts(page: Page) { await page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true }).click(); await expect(page.getByRole("region", { name: "Default station hosts" })).toContainText("Sulafat"); await expect(page.getByRole("region", { name: "Default station hosts" })).toContainText("Puck"); }
async function firstDraft(page: Page) { await page.getByRole("button", { name: "Create station & open Studio", exact: true }).click(); await expect(page.getByLabel("First station setup", { exact: true })).toBeVisible(); await page.getByRole("button", { name: "Write a segment", exact: true }).click(); await page.getByLabel("Segment title", { exact: true }).fill("Fictional first conversation"); await page.getByLabel("Text for turn 1", { exact: true }).fill("This fictional example explores a creator’s point of view."); await page.getByLabel("Text for turn 2", { exact: true }).fill("What would help listeners evaluate that view?"); }

test("listening interests follow the account and complete only after audible playback", async ({ page, context, browser }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/");
  await expect(page.getByRole("heading", { name: "What keeps you curious?", exact: true })).toBeVisible();
  await expect.poll(() => state.account().listening.status).toBe("in_progress");
  expect(state.account().creation.status).toBe("not_started");
  await page.getByRole("checkbox", { name: /^Energy/ }).check(); await page.getByRole("button", { name: "Show starter stations", exact: true }).click();
  await expect(page.locator(".onboarding-starters h2").first()).toHaveText("The Energy Exchange"); noProduction(state);
  const device = await browser.newContext(); await state.attach(device); const other = await device.newPage(); await other.goto("/");
  await expect(other.getByRole("heading", { name: "Find your first conversation.", exact: true })).toBeVisible(); await other.getByRole("button", { name: "Edit interests", exact: true }).click(); await expect(other.getByRole("checkbox", { name: /^Energy/ })).toBeChecked(); await device.close();
  let release!: () => void; state.prepareGate = new Promise<void>(resolve => { release = resolve; });
  await page.getByRole("button", { name: "Listen to The Energy Exchange", exact: true }).click();
  await expect.poll(() => state.prepare).toEqual(["energy"]); expect(state.account().listening.status).toBe("in_progress");
  release(); await expect(page.getByRole("contentinfo", { name: "Persistent player", exact: true }).getByRole("button", { name: "Pause", exact: true })).toBeVisible(); await expect.poll(() => state.account().listening.status).toBe("completed");
  await expect(page.getByRole("button", { name: "Edit listening interests", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Edit listening interests", exact: true }).click(); await expect(page.getByRole("checkbox", { name: /^Energy/ })).toBeChecked(); await expect(page.getByRole("contentinfo", { name: "Persistent player", exact: true }).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await stations(page); await expect(page.getByRole("contentinfo", { name: "Persistent player", exact: true }).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await page.reload(); await listenPage(page); await expect(page.getByRole("button", { name: "Edit listening interests", exact: true })).toBeVisible(); expect(state.account().creation.status).toBe("not_started"); expect(state.errors).toEqual([]);
});

test("creator setup can come first and reuses the private draft editor", async ({ page, context }) => {
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/?station=ai-tech");
  await page.getByRole("link", { name: "All stations", exact: true }).click(); await page.getByRole("button", { name: "Create station", exact: true }).click(); await stationDetails(page); await defaultHosts(page);
  expect(state.account().listening.status).toBe("not_started"); noProduction(state);
  await firstDraft(page); await expect.poll(() => state.account().creation.choices.draft_id).toBe("draft-1"); expect(state.account().creation.status).toBe("in_progress");
  await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect.poll(() => state.account().creation.status).toBe("completed");
  expect(state.drafts[0].content.title).toBe("Fictional first conversation"); noProduction(state);
  const created = state.requests.find(request => request.method === "POST" && request.path === "/v1/channels")!.body;
  expect(created).toMatchObject({ visibility: "private", source_mode: "original_only", publication_mode: "manual", topic_ids: [], source_ids: [] });
  await stations(page); await page.getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Create your station", exact: true })).toBeVisible(); await expect(page.getByLabel("Description", { exact: true })).toBeVisible(); await expect(page.getByLabel("Station setup progress", { exact: true })).toHaveCount(0);
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click(); await listenPage(page);
  if (interestsOff) await expect(page.getByRole("region", { name: "Now playing", exact: true })).toBeVisible(); else await expect(page.getByRole("heading", { name: "What keeps you curious?", exact: true })).toBeVisible();
  await page.reload(); await stations(page); await page.getByRole("button", { name: "Edit first station", exact: true }).click(); await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("Fictional Research Desk"); noProduction(state);
});

test("dismissal retains independent choices, reload avoids repetition and resume is deliberate", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/");
  await page.getByRole("checkbox", { name: /^Energy/ }).check(); await page.getByRole("button", { name: "Skip setup", exact: true }).click();
  await expect(page.getByRole("button", { name: "Resume listening setup", exact: true })).toBeVisible(); expect(state.account().creation.status).toBe("not_started");
  expect(state.requests.find(request => request.path.endsWith("/onboarding/listening") && (request.body as { action?: string })?.action === "dismiss")!.body).toEqual({ action: "dismiss", revision: 2 });
  await openFirstStation(page); await page.getByLabel("Station name", { exact: true }).fill("Saved future station"); await page.getByLabel("Station purpose", { exact: true }).fill("My saved purpose."); await page.getByRole("button", { name: "Save & close", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0); await expect.poll(() => state.account().creation.status).toBe("dismissed");
  expect(state.requests.find(request => request.path.endsWith("/onboarding/creation") && (request.body as { action?: string })?.action === "dismiss")!.body).toEqual({ action: "dismiss", revision: 2 });
  await page.reload(); await expect(page.getByRole("button", { name: "Resume listening setup", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Resume listening setup", exact: true }).click(); await expect(page.getByRole("checkbox", { name: /^Energy/ })).toBeChecked();
  await stations(page); await page.getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Create your station", exact: true })).toBeVisible(); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Resume station setup", exact: true }).click(); await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("Saved future station"); await expect(page.getByLabel("Station purpose", { exact: true })).toHaveValue("My saved purpose."); expect(state.account().listening.status).toBe("in_progress"); noProduction(state);
});

test("another window cannot overwrite newer interest choices", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/"); await expect.poll(() => state.account().listening.status).toBe("in_progress");
  const other = await context.newPage(); await other.goto("/"); await expect(other.getByRole("heading", { name: "What keeps you curious?", exact: true })).toBeVisible();
  await page.getByRole("checkbox", { name: /^Energy/ }).check(); await other.getByRole("checkbox", { name: /^AI & technology/ }).check();
  await page.getByRole("button", { name: "Show starter stations", exact: true }).click(); await expect.poll(() => state.account().listening.choices.topic_ids).toEqual(["topic-energy"]);
  await other.getByRole("button", { name: "Show starter stations", exact: true }).click(); await expect(other.getByRole("alert")).toContainText("changed in another window"); await expect(other.getByRole("checkbox", { name: /^AI & technology/ })).toBeChecked();
  expect(state.account().listening.choices.topic_ids).toEqual(["topic-energy"]); expect(state.account().creation.status).toBe("not_started");
  await other.getByRole("button", { name: "Reload saved choices", exact: true }).click(); await other.getByRole("button", { name: "Edit interests", exact: true }).click(); await expect(other.getByRole("checkbox", { name: /^Energy/ })).toBeChecked(); await expect(other.getByRole("checkbox", { name: /^AI & technology/ })).not.toBeChecked(); noProduction(state);
});

test("resuming the first station reopens its saved draft without creating another station", async ({ page, context }) => {
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/"); await openFirstStation(page); await stationDetails(page); await defaultHosts(page); await firstDraft(page);
  await expect.poll(() => state.account().creation.choices.draft_id).toBe("draft-1");
  await page.getByLabel("First station setup", { exact: true }).getByRole("button", { name: "Skip setup", exact: true }).click(); await expect.poll(() => state.account().creation.status).toBe("dismissed");
  await page.reload(); await stations(page); await page.getByRole("button", { name: "Resume station setup", exact: true }).click();
  await expect(page.getByRole("region", { name: "Private draft editor", exact: true })).toBeVisible(); expect(state.drafts).toHaveLength(1); expect(state.channels.filter(station => station.owned)).toHaveLength(1);
  await page.getByLabel("Segment title", { exact: true }).fill("Fictional resumed draft"); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect.poll(() => state.account().creation.status).toBe("completed"); noProduction(state);
});

test("interests onboarding stays visible but switched off during the beta", async ({ page, context }) => {
  test.skip(!interestsOff, "Covered by the interests onboarding checks while it is switched on");
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/");
  await expect(page.getByRole("region", { name: "Now playing", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "What keeps you curious?", exact: true })).toHaveCount(0);
  await openAccountPage(page, "Preferences");
  await expect(page.getByText("Starter stations from your interests", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Choose interests", exact: true })).toBeDisabled();
  expect(state.requests.some(request => request.path.endsWith("/onboarding/listening") && request.method !== "GET")).toBe(false);
  expect(state.account().listening.status).toBe("not_started"); noProduction(state);
});

test("station setup dismissal retains its choices and resume is deliberate", async ({ page, context }) => {
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/");
  await openFirstStation(page); await page.getByLabel("Station name", { exact: true }).fill("Saved future station"); await page.getByLabel("Station purpose", { exact: true }).fill("My saved purpose."); await page.getByRole("button", { name: "Save & close", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0); await expect.poll(() => state.account().creation.status).toBe("dismissed");
  expect(state.requests.find(request => request.path.endsWith("/onboarding/creation") && (request.body as { action?: string })?.action === "dismiss")!.body).toMatchObject({ action: "dismiss" });
  await page.reload(); await stations(page); await page.getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Create your station", exact: true })).toBeVisible(); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Resume station setup", exact: true }).click(); await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("Saved future station"); await expect(page.getByLabel("Station purpose", { exact: true })).toHaveValue("My saved purpose."); noProduction(state);
});

test("an account switch cancels an old setup save and ignores its response", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); await state.attach(context); await page.goto("/"); await expect.poll(() => state.account().listening.status).toBe("in_progress");
  let release!: () => void; state.changeGate = new Promise<void>(resolve => { release = resolve; });
  await page.getByRole("checkbox", { name: /^Energy/ }).check(); await page.getByRole("button", { name: "Show starter stations", exact: true }).click();
  await expect.poll(() => state.requests.some(request => request.path.endsWith("/onboarding/listening") && (request.body as { action?: string })?.action === "save")).toBe(true);
  await page.getByRole("button", { name: "Account: QuietRiver", exact: true }).click(); await page.getByRole("menuitem", { name: "Sign out", exact: true }).click();
  await page.getByRole("button", { name: "Use an operator code", exact: true }).click(); await page.getByLabel("Operator code", { exact: true }).fill("fictional-account-b"); await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: "Account: PaperMoon", exact: true })).toBeVisible(); release();
  await expect(page.getByRole("checkbox", { name: /^Energy/ })).not.toBeChecked(); await expect.poll(() => page.evaluate(() => (window as Window & { onboardingAborted: string[] }).onboardingAborted.includes("/v1/listeners/listener-a/onboarding/listening"))).toBe(true);
  expect(state.account("b").listening.choices.topic_ids).toEqual([]); expect(state.account("b").creation.status).toBe("not_started"); noProduction(state);
});

test("Free listening setup survives upgrade and creation permission remains live", async ({ page, context }) => {
  const state = new OnboardingFixture(); state.plan = "free"; await state.attach(context); await page.goto("/");
  if (!interestsOff) await page.getByRole("button", { name: "Skip setup", exact: true }).click();
  await stations(page); await expect(page.getByRole("button", { name: "Create station", exact: true })).toBeDisabled();
  expect(state.requests.some(request => request.path.endsWith("/onboarding/creation"))).toBe(false);
  state.plan = "creator"; await page.evaluate(() => window.dispatchEvent(new Event("focus"))); await expect(page.getByRole("button", { name: "Create station", exact: true })).toBeEnabled();
  await page.getByRole("button", { name: "Create station", exact: true }).click(); await stationDetails(page); state.plan = "free"; await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true })).toBeDisabled(); expect(state.account().listening.status).toBe(interestsOff ? "not_started" : "dismissed"); expect(state.channels.filter(station => station.owned)).toHaveLength(0); noProduction(state);
});

test("empty starter catalog and unavailable recordings keep skip and navigation available", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); state.noStarters = true; await state.attach(context); await page.goto("/"); await page.getByRole("button", { name: "Show starter stations", exact: true }).click();
  await expect(page.getByRole("heading", { name: "No starter stations yet.", exact: true })).toBeVisible(); await page.getByRole("button", { name: "Browse stations", exact: true }).click(); await expect(page.getByRole("heading", { name: "Find your frequency.", exact: true })).toBeVisible();
  state.noStarters = false; await page.reload(); await page.getByRole("button", { name: "Listen to The AI Signal", exact: true }).click();
  await expect(page.getByRole("contentinfo", { name: "Persistent player", exact: true }).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect.poll(() => state.account().listening.status).toBe("completed"); expect(state.errors).toEqual([]);
});

test("a failed recording does not complete listening setup or trap the listener", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); state.audioUnavailable = true; await state.attach(context); await page.goto("/"); await page.getByRole("button", { name: "Show starter stations", exact: true }).click(); await page.getByRole("button", { name: "Listen to The AI Signal", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("recording is unavailable"); expect(state.account().listening.status).toBe("in_progress"); await page.getByRole("button", { name: "Skip setup", exact: true }).click(); await stations(page); await expect(page.getByRole("heading", { name: "Find your frequency.", exact: true })).toBeVisible(); expect(state.errors).toEqual([]);
});

test("a first station with no ready stories keeps the ordinary waiting controls", async ({ page, context }) => {
  test.skip(interestsOff, interestsReason);
  const state = new OnboardingFixture(); state.emptyStation = true; await state.attach(context); await page.goto("/"); await page.getByRole("button", { name: "Show starter stations", exact: true }).click(); await page.getByRole("button", { name: "Listen to The AI Signal", exact: true }).click();
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible(); expect(state.account().listening.status).toBe("in_progress"); await expect(page.getByRole("button", { name: "Pause waiting", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Skip setup", exact: true }).click(); await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible(); await page.getByRole("button", { name: "Stop listening", exact: true }).click(); noProduction(state);
});

for (const layout of [{ name: "desktop-light", width: 1440, height: 1000, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 1000, theme: "dark" as const }, { name: "mobile-light", width: 390, height: 844, theme: "light" as const }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" as const }]) {
  test(`contextual onboarding ${layout.name} has internal scrolling and ready fonts`, async ({ page, context }) => {
    const state = new OnboardingFixture(); await state.attach(context, "a", layout.theme); await page.setViewportSize(layout); await page.goto("/");
    const capture = async (name: string) => {
      await page.evaluate(() => document.fonts.ready); await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
      expect(await page.evaluate(() => document.fonts.check('500 16px "Figtree Variable"') && document.fonts.check('700 16px "Bricolage Grotesque Variable"'))).toBe(true);
      if (process.env.FINALFM_ONBOARDING_CAPTURE_DIR) { const { mkdir } = await import("node:fs/promises"); await mkdir(process.env.FINALFM_ONBOARDING_CAPTURE_DIR, { recursive: true }); await page.screenshot({ path: join(process.env.FINALFM_ONBOARDING_CAPTURE_DIR, `onboarding-${name}-${layout.name}.png`), animations: "disabled" }); }
    };
    if (!interestsOff) { await expect(page.getByRole("heading", { name: "What keeps you curious?", exact: true })).toBeVisible(); await capture("interests"); await page.getByRole("checkbox", { name: /^AI & technology/ }).check(); await page.getByRole("button", { name: "Show starter stations", exact: true }).click(); await expect(page.getByRole("heading", { name: "Find your first conversation.", exact: true })).toBeVisible(); await capture("starters"); }
    await stations(page); await page.getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Your first station", exact: true })).toBeVisible(); await capture("station");
    await stationDetails(page); await capture("sources"); await defaultHosts(page); await capture("hosts"); await firstDraft(page); await page.locator(".station-detail").evaluate(element => { element.scrollTop = 0; }); await capture("draft"); noProduction(state);
  });
}

for (const layout of [{ name: "desktop", width: 1440, height: 900 }, { name: "mobile", width: 390, height: 844 }]) test(`first station explains private defaults and incomplete news selections ${layout.name}`, async ({ page, context }) => {
  const state = new OnboardingFixture(); await state.attach(context); await page.setViewportSize(layout); await page.goto("/"); await openFirstStation(page);
  await expect(page.getByLabel("Station name", { exact: true })).toHaveAttribute("required", "");
  await expect(page.getByLabel("Station purpose", { exact: true })).not.toHaveAttribute("required", "");
  await expect(page.getByRole("checkbox", { name: /^Share with the community/ })).not.toBeChecked();
  await expect(page.getByText("Only you can discover this station.", { exact: true })).toBeVisible();
  await page.getByLabel("Station name", { exact: true }).fill("My science corner"); await page.getByRole("button", { name: "Continue", exact: true }).click();
  await expect(page.getByRole("radio", { name: /^Write my own stories/ })).toBeChecked();
  await expect(page.getByText("Drafts stay private until you publish.", { exact: true })).toBeVisible();
  await page.getByRole("radio", { name: /^Use news sources/ }).check();
  await page.getByRole("checkbox", { name: /^AI & technology/ }).uncheck(); await page.getByRole("checkbox", { name: /^Energy/ }).uncheck();
  await page.getByRole("checkbox", { name: /^Fixture AI journal/ }).uncheck(); await page.getByRole("checkbox", { name: /^Fixture Energy journal/ }).uncheck();
  const hint = page.getByText("Choose at least one topic and one news source to continue, or choose Write my own stories.", { exact: true });
  await expect(hint).toBeVisible(); await expect(page.getByRole("button", { name: "Continue", exact: true })).toBeDisabled();
  const before = state.requests.length; await page.locator(".station-create-form").evaluate(form => (form as HTMLFormElement).requestSubmit());
  await expect(page.getByRole("radio", { name: /^Use news sources/ })).toBeVisible(); expect(state.requests.slice(before).filter(request => request.method !== "GET")).toEqual([]);
  await page.getByRole("checkbox", { name: /^Energy/ }).check();
  await expect(page.getByText("Choose at least one news source to continue, or choose Write my own stories.", { exact: true })).toBeVisible();
  if (process.env.FINALFM_ONBOARDING_CAPTURE_DIR) await page.screenshot({ path: join(process.env.FINALFM_ONBOARDING_CAPTURE_DIR, `onboarding-source-guidance-${layout.name}.png`), animations: "disabled" });
  await page.getByRole("radio", { name: /^Write my own stories/ }).check(); await defaultHosts(page); await page.getByRole("button", { name: "Create station & open Studio", exact: true }).click();
  await expect(page.getByLabel("First station setup", { exact: true })).toBeVisible();
  expect(state.requests.find(request => request.path === "/v1/channels" && request.method === "POST")!.body).toMatchObject({ name: "My science corner", description: "", visibility: "private", source_mode: "original_only", publication_mode: "manual", topic_ids: [], source_ids: [] });
  noProduction(state);
});
