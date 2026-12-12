import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import { clone, fixture, noProduction, openStudio, stamp } from "./fixtures/creator";
import { FiniteFixture, type FixtureSegment } from "./fixtures/finite-listening";
import { finishStageBoundary, finishStageStory, installStageClock, type StageProbe } from "./fixtures/listen-stage";
import { openSection } from "./fixtures/navigation";
import type { Segment, Show } from "../src/lib/models";
import type { SelectionRequest, StationCandidate } from "../src/lib/finite-api";

async function fits(page: Page) {
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
}

async function readTranscript(page: Page, text: string) {
  await page.getByRole("button", { name: "Transcript & sources", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("tab", { name: "Transcript", exact: true }).click();
  await expect(dialog.locator(".transcript-turn p").first()).toHaveText(text);
  await dialog.getByRole("button", { name: "Close", exact: true }).click();
}

for (const layout of [{ name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const }, { name: "phone-light", width: 390, height: 844, theme: "light" as const }]) {
  test(`creator grouping freezes member evidence and publishes explicitly at ${layout.name}`, async ({ page }) => {
    await page.setViewportSize({ width: layout.width, height: layout.height });
    const state = await fixture(page, { storylines: true, theme: layout.theme });
    await page.goto("/"); await openStudio(page);
    await page.getByRole("button", { name: "Group related stories", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Group related stories", exact: true });
    await expect(dialog.getByRole("checkbox")).toHaveCount(12);
    const create = dialog.getByRole("button", { name: "Create private draft", exact: true });
    await expect(create).toBeDisabled();
    const question = "Which safeguards address the same fictional misuse question?";
    await dialog.getByLabel("Common question", { exact: true }).fill(question);
    await dialog.getByRole("checkbox").nth(0).check(); await expect(create).toBeDisabled();
    for (let i = 1; i < 6; i++) await dialog.getByRole("checkbox").nth(i).check();
    await expect(dialog.getByRole("checkbox").nth(6)).toBeDisabled();
    for (let i = 2; i < 6; i++) await dialog.getByRole("checkbox").nth(i).uncheck();
    await expect(dialog.getByRole("checkbox").nth(6)).toBeEnabled();
    await expect(create).toBeEnabled();
    await dialog.locator(".creator-dialog-body").evaluate(element => { element.scrollTop = 0; });
    if (layout.width < 700) expect(await dialog.locator(".creator-dialog-body").evaluate(element => element.scrollHeight > element.clientHeight)).toBe(true);
    await fits(page);
    const box = await create.boundingBox(); expect(box!.y).toBeGreaterThanOrEqual(0); expect(box!.y + box!.height).toBeLessThanOrEqual(layout.height);
    if (process.env.FINALFM_STORYLINES_CAPTURE_DIR) await page.screenshot({ path: join(process.env.FINALFM_STORYLINES_CAPTURE_DIR, `storylines-grouping-${layout.name}.png`), animations: "disabled" });
    const expected = clone(state.relatedStories.slice(0, 2));
    await create.click();
    await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue(question);
    await expect(page.locator(".creator-evidence").getByText(question, { exact: true })).toBeVisible();
    expect(state.drafts).toHaveLength(1); expect(state.drafts[0].origin).toBe("creator"); expect(state.publications).toEqual([]);
    expect(state.drafts[0].group?.members.map(value => [value.story_id, value.evidence_revision])).toEqual(expected.map(value => [value.id, value.version]));
    expect(state.requests.find(value => value.path.endsWith("/storyline-drafts"))?.body).toEqual({ question, story_ids: expected.map(value => value.id), settings_version: 1 });
    state.relatedStories.forEach(story => { story.sources[0].title = "Later mutable report title"; story.sources[0].excerpt = "Later mutable evidence."; story.version++; });
    for (const story of expected) await expect(page.locator(".creator-evidence").getByRole("link", { name: story.sources[0].title, exact: true })).toHaveAttribute("href", story.sources[0].url);
    await page.getByLabel("Text for turn 1", { exact: true }).fill("This fictional authored comparison describes two specified safeguards.");
    await page.getByLabel("Text for turn 2", { exact: true }).fill("Which assumptions and limits should listeners keep in mind?");
    await page.getByRole("button", { name: "Save private draft", exact: true }).click();
    await expect(page.getByRole("status")).toContainText("Private draft saved");
    await page.getByRole("button", { name: "Review & publish", exact: true }).click();
    await expect(page.getByRole("combobox", { name: "Publication audience", exact: true })).toContainText("Private");
    await page.getByRole("button", { name: "Publish transcript", exact: true }).click();
    await expect(page.getByRole("status")).toContainText("Published as a saved transcript");
    expect(state.publications).toHaveLength(1); expect(state.publishes[0].audience).toBe("private");
    expect(state.publications[0].publication.group).toEqual(state.drafts[0].group);
    expect(state.publications[0].segment.sources).toEqual(expected.flatMap(story => story.sources));
    for (const story of expected) await expect(page.getByText(story.sources[0].excerpt, { exact: true })).toBeVisible();
    await fits(page); noProduction(state);
  });
}

type FrameSegment = Segment & FixtureSegment;

async function listeningFixture(page: Page, returning: boolean) {
  const state = await fixture(page), finite = new FiniteFixture(stamp), station = state.stations[0];
  const make = (id: string, development: number, text: string): FrameSegment => ({ ...clone(state.oldSegment), id, origin: "editorial_frame", story_id: "fictional-frame", station_development: development, development_version: development, title: "Fictional safeguard comparison", turns: [{ host_id: "mara", kind: "fact", text, source_ids: [state.oldSource.id] }, { host_id: "jules", kind: "commentary", text: "Fixture explanation; no generated editorial or voice quality claim.", source_ids: [] }] });
  const baseline = make("frame-d1-full", 1, "The full original fictional misuse question and its two safeguards.");
  const full = make("frame-d2-full", 2, "Full explanation: the original question, both safeguards, and the new restriction.");
  const follow = make("frame-d2-follow", 2, "Contextual follow-up: the new restriction, the intervening result, and brief original orientation.");
  const lead: FrameSegment = { ...clone(state.oldSegment), id: "unrelated-lead", story_id: "unrelated-story", station_development: 1, title: "Fictional unrelated lead" };
  const frames = [baseline, full, follow, lead];
  const requests: { path: string; body: unknown }[] = [], completed: string[] = [], variants: string[] = [];
  const listener = "listener-a", stationID = station.id;
  let heardBaseline = false, leading = false, pendingID: string | undefined;
  let fullWait: Promise<void> | undefined, releaseFull = () => {};
  const acceptBaseline = () => {
    const association = finite.coverage(stationID, baseline);
    finite.complete(listener, { completion_id: "accepted-frame-baseline", station_id: stationID, publication_id: association.publication_id, segment_id: baseline.id, coverage: association.coverage }, association);
    heardBaseline = true;
  };
  if (returning) acceptBaseline();
  const selectedFrame = () => heardBaseline ? follow : full;
  const candidate = (segment: FrameSegment): StationCandidate => ({ ...finite.candidate(stationID, segment), preparation_id: `prepare-${segment.id}`, ...(segment !== lead ? { explanation_kind: segment === follow ? "follow_up" : "full" } : {}) });
  const selection = (body: SelectionRequest) => finite.selection(listener, stationID, (leading ? [lead, selectedFrame()] : [selectedFrame()]).map(candidate), body);
  await page.route("**/v1/**", async route => {
    const request = route.request(), path = new URL(request.url()).pathname, body = request.postData() ? request.postDataJSON() : undefined;
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path.includes(`/listeners/${listener}/stations/${stationID}/`)) {
      requests.push({ path, body });
      if (path.endsWith("/selection")) return json(selection(body));
      if (path.endsWith("/prepare")) {
        const value = selection(body.selection || {}), chosen = [value.selected, ...value.upcoming].find(value => value?.coverage_id === body.expected_coverage_id);
        if (!chosen) return json({ error: "selection_changed" }, 409);
        const segment = frames.find(segment => segment.id === chosen.segment_id)!;
        variants.push(segment.id);
        if (pendingID === segment.id) await fullWait;
        const show: Show = { id: `show-${segment.id}`, channel_id: stationID, created_at: stamp, writer: "fixture", hosts: station.hosts, items: [{ position: 0, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: segment.mode, breaking: false, bridge_after: [] }] };
        return json({ ...finite.prepared(stationID, segment, show), candidate: { ...chosen, audio_ready: true } });
      }
      const id = path.match(/\/segments\/([^/]+)\/coverage$/)?.[1]; if (id) return json(finite.coverage(stationID, frames.find(segment => segment.id === id)!));
    }
    if (path.endsWith(`/listeners/${listener}/completed`)) {
      const segment = frames.find(segment => segment.id === body.segment_id)!;
      const result = finite.complete(listener, body, finite.coverage(stationID, segment)); if (result.first) completed.push(segment.id); return json(result.receipt);
    }
    const id = path.match(/^\/v1\/segments\/([^/]+)$/)?.[1];
    if (id && frames.some(segment => segment.id === id)) return json(frames.find(segment => segment.id === id));
    await route.fallback();
  });
  return { state, finite, full, follow, requests, variants, completed, acceptBaseline, setLead: () => { leading = true; }, holdFull: () => { pendingID = full.id; fullWait = new Promise<void>(resolve => { releaseFull = resolve; }); }, releaseFull: () => releaseFull() };
}

for (const returning of [false, true]) test(`listening plays ${returning ? "a contextual follow-up for accepted history" : "the full explanation for a fresh listener"}`, async ({ page }) => {
  const state = await listeningFixture(page, returning);
  await installStageClock(page); await page.goto("/");
  await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  const segment = returning ? state.follow : state.full;
  await readTranscript(page, segment.turns[0].text);
  expect(state.variants).toEqual([segment.id]);
  await expect.poll(() => page.evaluate(() => (window as StageProbe).stageAudio.some(audio => audio.src.includes("/v1/segments/") && !audio.paused))).toBe(true);
  await finishStageStory(page, segment.id);
  await expect.poll(() => state.completed).toEqual([segment.id]);
  await expect(page.getByRole("heading", { name: "You're caught up.", exact: true })).toBeVisible();
  expect(state.state.production).toEqual([]); expect(state.state.errors).toEqual([]); expect(state.state.violations).toEqual([]);
});

test("successor preparation changes from full to follow-up without changing coverage", async ({ page }) => {
  const state = await listeningFixture(page, false); state.setLead(); state.holdFull();
  try {
    await installStageClock(page); await page.goto("/");
    await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click();
    await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
    await expect.poll(() => state.variants.includes(state.full.id)).toBe(true);
    // Another device's accepted baseline changes the explanation, retaining coverage.
    state.acceptBaseline(); await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect.poll(() => state.variants.includes(state.follow.id)).toBe(true);
    expect(state.finite.coverage("public-news", state.full).coverage_id).toBe(state.finite.coverage("public-news", state.follow).coverage_id);
    await finishStageBoundary(page, "unrelated-lead", state.follow.id);
    await readTranscript(page, state.follow.turns[0].text);
    expect(state.completed).toEqual(["unrelated-lead"]);
    expect(state.state.errors).toEqual([]);
    await openSection(page, "Stations");
    expect(state.state.production).toEqual([]);
  } finally { state.releaseFull(); }
});
