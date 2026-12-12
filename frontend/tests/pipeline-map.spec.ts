import { mkdir } from "node:fs/promises";
import { expect, test, type Locator, type Page } from "@playwright/test";
import { bridgeTitle, captureText, feedText, ignoredReason, lengthReason, pipelineMapFixture } from "./fixtures/pipeline-map";
import { openSection } from "./fixtures/navigation";
import { openSystemApp, playSystemStory } from "./fixtures/system-settings";

const scratch = process.env.FORMATS_PR3_CAPTURE_DIR || process.env.FORMATS_PR2_CAPTURE_DIR || "/tmp/rill-pipeline-map";
const entity = (page: Page, kind: string, id: string) => page.locator(`.lineage-node[data-kind="${kind}"][data-entity-id="${id}"]`);
const sheet = (page: Page) => page.getByRole("dialog").filter({ has: page.locator(".node-detail-scroll") });
const section = (panel: Locator, name: string) => panel.getByRole("heading", { name, exact: true }).locator("..");

async function openMap(page: Page) {
  await page.goto("/admin/pipeline");
  await expect(page.getByRole("heading", { name: "Pipeline", exact: true })).toBeVisible({ timeout: 60_000 });
  await page.getByRole("tab", { name: "Map", exact: true }).click();
  await expect(page.locator(".pipeline-map")).toBeVisible();
  await expect(entity(page, "source", "harbor")).toBeVisible();
}

async function choose(page: Page, label: string, value: string) {
  await page.getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name: value, exact: true }).click();
}

async function noDocumentScroll(page: Page) {
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
}

async function capture(page: Page, name: string) {
  if ((process.env.FORMATS_PR2_CAPTURE_DIR || process.env.FORMATS_PR3_CAPTURE_DIR) && !name.startsWith("segment-details-")) return;
  if (name.startsWith("segment-details-")) {
    await section(sheet(page), "Length & format").evaluate(element => element.scrollIntoView({ block: "start", behavior: "instant" }));
    await noDocumentScroll(page);
  }
  await mkdir(scratch, { recursive: true });
  await page.screenshot({ path: `${scratch}/${name}.png`, animations: "disabled" });
}

async function expectMapTheme(page: Page) {
  const expected = await page.locator("body").evaluate(body => {
    const probe = document.createElement("span"); probe.hidden = true; probe.style.backgroundColor = "var(--card)"; probe.style.color = "var(--foreground)"; body.append(probe);
    const style = getComputedStyle(probe), value = { background: style.backgroundColor, text: style.color }; probe.remove(); return value;
  });
  expect(await page.locator(".lineage-node").first().evaluate(element => ({ background: getComputedStyle(element).backgroundColor, text: getComputedStyle(element).color }))).toEqual(expected);
}

test("Map keeps the Pipeline overview, loads lineage on demand, and browses without production", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await page.goto("/admin/pipeline");
  await expect(page.getByRole("list", { name: "Last 24 hours", exact: true })).toBeVisible();
  expect(fixture.graphRequests).toEqual([]);
  await page.getByRole("tab", { name: "Map", exact: true }).click();
  await expect(page.locator(".lineage-node")).toHaveCount(fixture.expectedNodeCount);
  await expect(page.locator(".react-flow__minimap")).toBeVisible();
  await expect(page.getByRole("button", { name: "Fit View", exact: true })).toBeVisible();
  for (const name of ["Sources", "Articles", "Stories", "Segments", "Stations", "Ignored"]) await expect(page.locator(".pipeline-map .lineage-lane").getByText(name, { exact: true })).toBeVisible();
  expect(fixture.detailRequests).toEqual([]);
  const range = fixture.graphRequests[0];
  expect(new Date(range.to).getTime() - new Date(range.from).getTime()).toBe(24 * 60 * 60 * 1000);
  await page.locator(".pipeline-map").scrollIntoViewIfNeeded();
  const transform = () => page.locator(".react-flow__viewport").evaluate(element => { const value = new DOMMatrixReadOnly(getComputedStyle(element).transform); return { x: value.e, zoom: value.a }; });
  const initialZoom = (await transform()).zoom;
  await page.getByRole("button", { name: "Zoom In", exact: true }).click();
  await expect.poll(async () => (await transform()).zoom).toBeGreaterThan(initialZoom);
  await page.getByRole("button", { name: "Fit View", exact: true }).click();
  const beforePan = (await transform()).x, canvas = (await page.locator(".pipeline-map").boundingBox())!;
  await page.mouse.move(canvas.x + canvas.width / 2, canvas.y + 18); await page.mouse.down();
  await page.mouse.move(canvas.x + canvas.width / 2 + 32, canvas.y + 32, { steps: 3 }); await page.mouse.up();
  await expect.poll(async () => (await transform()).x - beforePan).toBeGreaterThan(20);
  await page.getByRole("tab", { name: "Pipeline", exact: true }).click();
  await expect(page.getByRole("list", { name: "Last 24 hours", exact: true })).toBeVisible();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.externalRequests).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("map filters send the selected date, station, source and status and replace the graph", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  await choose(page, "Date range", "Last 7 days");
  await expect.poll(() => { const value = fixture.graphRequests.at(-1)!; return new Date(value.to).getTime() - new Date(value.from).getTime(); }).toBe(7 * 24 * 60 * 60 * 1000);
  await choose(page, "Station", "Coastline");
  await expect.poll(() => fixture.graphRequests.at(-1)?.station_id).toBe("coastal");
  await expect(entity(page, "station", "coastal")).toBeVisible();
  await expect(entity(page, "station", "ai-tech")).toHaveCount(0);
  await choose(page, "Station", "All stations");
  await choose(page, "Source", "Signal Desk");
  await expect.poll(() => fixture.graphRequests.at(-1)?.source_id).toBe("signal");
  await expect(entity(page, "story", "story-waiting")).toBeVisible();
  await expect(entity(page, "story", "story-bridge")).toHaveCount(0);
  await choose(page, "Source", "All sources");
  for (const [label, status, visible, absent] of [["Aired", "aired", "story-bridge", "story-waiting"], ["Waiting", "waiting", "story-waiting", "story-bridge"], ["Ignored", "ignored", "story-ignored", "story-bridge"]]) {
    await choose(page, "Status", label);
    await expect.poll(() => fixture.graphRequests.at(-1)?.status).toBe(status);
    await expect(entity(page, "story", visible)).toBeVisible();
    await expect(entity(page, "story", absent)).toHaveCount(0);
  }
  await choose(page, "Status", "All stories");
  await choose(page, "Date range", "Custom");
  const from = page.getByLabel("From", { exact: true }), to = page.getByLabel("To", { exact: true });
  await from.fill(await from.getAttribute("type") === "datetime-local" ? "2026-10-13T00:00" : "2026-10-13");
  await to.fill(await to.getAttribute("type") === "datetime-local" ? "2026-10-15T23:59" : "2026-10-15");
  await expect.poll(() => fixture.graphRequests.at(-1)?.from.slice(0, 10)).toBe("2026-10-13");
  await expect.poll(() => fixture.graphRequests.at(-1)?.to.slice(0, 10)).toBe(await to.getAttribute("type") === "datetime-local" ? "2026-10-15" : "2026-10-16");
  expect(fixture.graphRequests.at(-1)?.station_id).toBeUndefined();
  expect(fixture.graphRequests.at(-1)?.source_id).toBeUndefined();
  expect(fixture.graphRequests.at(-1)?.status).toBeUndefined();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("hover traces all upstream and downstream lineage without including sibling stories", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  await entity(page, "article", "report-bridge").hover();
  for (const [kind, id] of [["source", "harbor"], ["article", "report-bridge"], ["story", "story-bridge"], ["segment", "a"], ["segment", "legacy"], ["station", "ai-tech"], ["station", "coastal"]]) await expect(entity(page, kind, id)).toHaveAttribute("data-connected", "true");
  for (const [kind, id] of [["article", "report-library"], ["story", "story-ignored"], ["article", "group-harbor-ignored"], ["source", "signal"]]) await expect(entity(page, kind, id)).toHaveAttribute("data-connected", "false");
  await expect(page.locator(".lineage-edge-active")).toHaveCount(7);
  await expect(page.locator(".lineage-edge-dim")).toHaveCount(5);
  await page.getByRole("combobox", { name: "Station", exact: true }).hover();
  await expect(page.locator('.lineage-node[data-connected="false"]')).toHaveCount(0);
  expect(fixture.detailRequests).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("on-demand details preserve stored article text and connect source, digest, segment and stations", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  expect(fixture.detailRequests).toEqual([]);
  await entity(page, "source", "harbor").click();
  const panel = sheet(page);
  await expect(panel.getByRole("heading", { name: "Harbor Ledger", exact: true })).toBeVisible();
  await expect(section(panel, "Source")).toContainText("Active");
  await section(panel, "Articles").getByRole("button", { name: bridgeTitle, exact: true }).click();
  await expect(section(panel, "Full article")).toBeVisible();
  expect(await section(panel, "Full article").locator(".node-detail-text").textContent()).toBe(captureText);
  expect(await section(panel, "Original feed summary").locator(".node-detail-text").textContent()).toBe(feedText);
  await expect(panel.getByRole("link", { name: "Open original article", exact: true })).toHaveAttribute("href", "https://harbor.example/bridge");
  await expect(section(panel, "Grouping")).toContainText("Both reports describe the same bridge inspection.");
  await panel.getByRole("button", { name: "Open story", exact: true }).click();
  await expect(section(panel, "Story digest")).toContainText("A source-grounded digest:");
  await expect(section(panel, "Story history")).toContainText("A second report adds the cable count.");
  await expect(section(panel, "Grouping decisions")).toContainText("Both reports describe the same bridge inspection.");
  await expect(section(panel, "Story review")).toContainText("A concrete new finding with clear local consequences.");
  await section(panel, "Segments").getByRole("button", { name: bridgeTitle, exact: true }).click();
  await expect(section(panel, "Length & format")).toContainText(lengthReason);
  await expect(section(panel, "Length & format")).toContainText("Conversation");
  await expect(section(panel, "Length & format")).toContainText("318 of 450 maximum");
  await expect(section(panel, "Length & format")).toContainText("127 seconds");
  await expect(section(panel, "Listening")).toContainText("Listeners12");
  await expect(section(panel, "Listening")).toContainText("Completions19");
  await expect(section(panel, "Models & cost")).toContainText("fixture-writer");
  await expect(section(panel, "Models & cost")).toContainText("fixture-checker");
  await expect(section(panel, "Models & cost")).toContainText("fixture-voices");
  await expect(section(panel, "Models & cost")).toContainText("$0.0142 + unknown");
  await expect(section(panel, "Script")).toContainText("Inspectors found 17 worn bridge cables");
  await expect(section(panel, "Stations").getByRole("button")).toHaveCount(2);
  await section(panel, "Stations").getByRole("button", { name: "Coastline", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "Coastline", exact: true })).toBeVisible();
  await expect(section(panel, "Station")).toContainText("Community");
  await expect(section(panel, "Published segments").getByRole("button", { name: "Open segment", exact: true })).toBeVisible();
  await panel.getByRole("button", { name: "Back", exact: true }).click();
  await expect(section(panel, "Length & format")).toContainText(lengthReason);
  await panel.getByRole("button", { name: "Close", exact: true }).click();
  await expect(panel).toHaveCount(0);
  expect(fixture.completedDetailRequests).toEqual(["source:harbor", "article:report-bridge", "story:story-bridge", "segment:a", "station:coastal", "segment:a"]);
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.externalRequests).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("segment details show Auto depth, long-form state, evidence and format choice", async ({ page, context }) => {
  test.setTimeout(120_000);
  const fixture = await pipelineMapFixture(context, page);
  const segment = fixture.details.get("segment:a")!.segment!;
  Object.assign(segment.length!, { depth: "auto", weight: "segment", long_form: "permitted", evidence: "rich", cap: "evidence", word_ceiling: 800, reason: "Up to 800 words, twice the supplied reporting." });
  Object.assign(segment.script, { format_reason: "Two reports describe a mechanism worth talking through.", format_shortlist: ["solo_reporter", "two_host", "host_critique"] });
  await openMap(page);
  await entity(page, "segment", "a").click();
  const length = section(sheet(page), "Length & format");
  await expect(length).toContainText("DepthAuto");
  await expect(length).toContainText("Long-formPermitted");
  await expect(length).toContainText("EvidenceRich");
  await expect(length).toContainText("Up to 800 words, twice the supplied reporting.");
  await expect(length).toContainText("Why this formatTwo reports describe a mechanism worth talking through.");
  await expect(length).toContainText("ShortlistExplainer · Conversation · Host and critique");
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

for (const [format, label] of [["quick_take", "Quick take"], ["solo_reporter", "Explainer"]]) test(`segment details label ${format} from saved format evidence`, async ({ page, context }) => {
  test.setTimeout(120_000);
  const fixture = await pipelineMapFixture(context, page);
  const segment = fixture.details.get("segment:a")!.segment!;
  Object.assign(segment, { format });
  Object.assign(segment.script, { format_reason: "One report gives one clear supported point.", format_shortlist: [format] });
  await openMap(page);
  await entity(page, "segment", "a").click();
  const length = section(sheet(page), "Length & format");
  await expect(length).toContainText(`Format${label}`);
  await expect(length).toContainText(`Shortlist${label}`);
  await expect(length).toContainText("Why this formatOne report gives one clear supported point.");
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("ignored decisions and missing historical length and listener records remain explicit", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  await entity(page, "story", "story-ignored").click();
  await expect(section(sheet(page), "Story review")).toContainText(ignoredReason);
  await sheet(page).getByRole("button", { name: "Close", exact: true }).click();
  await entity(page, "segment", "legacy").click();
  await expect(section(sheet(page), "Length & format")).toContainText("Not recorded for stories written before October 15");
  await expect(section(sheet(page), "Listening")).toContainText("Listener activity was not recorded for this segment.");
  await expect(section(sheet(page), "Models & cost")).toContainText("Unknown");
  await expect(section(sheet(page), "Models & cost")).not.toContainText("$0.00");
  expect(fixture.errors).toEqual([]);
});

test("an unfinished story review stays unknown instead of labelling the story ignored", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  fixture.details.get("story:story-bridge")!.story!.judgments = [{ station_id: "ai-tech", state: "attempted", judgment: { fit: false, weight: "skip", kind: "", reason: "" } }];
  await openMap(page);
  await entity(page, "story", "story-bridge").click();
  const review = section(sheet(page), "Story review");
  await expect(review).toContainText("Review not completed");
  await expect(review).toContainText("No decision was recorded.");
  await expect(review).not.toContainText("Ignored");
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("expanding a collapsed group refetches a narrower graph and returns to the overview", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  const original = { ...fixture.graphRequests[0] };
  await entity(page, "article", "group-harbor-ignored").click();
  await expect.poll(() => fixture.graphRequests.at(-1)).toMatchObject({ from: original.from, to: original.to, source_id: "harbor", status: "ignored", offset: "0" });
  await expect(page.locator(".lineage-node")).toHaveCount(3);
  await expect(entity(page, "story", "story-ignored")).toBeVisible();
  await expect(sheet(page)).toHaveCount(0);
  await page.getByRole("button", { name: "Back to overview", exact: true }).click();
  await expect(page.locator(".lineage-node")).toHaveCount(fixture.expectedNodeCount);
  expect(fixture.graphRequests.at(-1)).toEqual(original);
  expect(fixture.detailRequests).toEqual([]); expect(fixture.prepares).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("a failed detail read can retry without changing the graph or requesting production", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await openMap(page);
  const graphReads = fixture.graphRequests.length;
  fixture.lineageState.detailFailure = true;
  await entity(page, "article", "report-bridge").click();
  await expect(sheet(page).getByRole("alert")).toContainText("These details could not be loaded.");
  fixture.lineageState.detailFailure = false;
  await sheet(page).getByRole("button", { name: "Try again", exact: true }).click();
  await expect(section(sheet(page), "Full article")).toBeVisible();
  expect(fixture.completedDetailRequests).toEqual(["article:report-bridge", "article:report-bridge"]);
  expect(fixture.graphRequests).toHaveLength(graphReads); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]);
});

test("map read failures retry and a filter with no matching lineage shows an empty view", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  fixture.lineageState.graphFailure = true;
  await page.goto("/admin/pipeline");
  await page.getByRole("tab", { name: "Map", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("The map could not be loaded.");
  fixture.lineageState.graphFailure = false;
  await page.getByRole("button", { name: "Try again", exact: true }).click();
  await expect(page.locator(".lineage-node")).toHaveCount(fixture.expectedNodeCount);
  await choose(page, "Station", "Coastline");
  await choose(page, "Source", "Signal Desk");
  await expect(page.getByRole("heading", { name: "No activity in this view", exact: true })).toBeVisible();
  await expect(page.locator(".pipeline-map")).toHaveCount(0);
  await choose(page, "Source", "All sources");
  await expect(entity(page, "story", "story-bridge")).toBeVisible();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("administrators open the current player's segment details when the flag is absent", async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page);
  await openSystemApp(page); await playSystemStory(page);
  const player = page.getByRole("region", { name: "Now playing", exact: true });
  await player.getByRole("button", { name: "Details", exact: true }).click();
  await expect(section(sheet(page), "Length & format")).toContainText(lengthReason);
  await expect(section(sheet(page), "Why this story")).toContainText("First coverage on this station");
  expect(fixture.detailRequests).toEqual(["segment:a"]);
  await sheet(page).getByRole("button", { name: "Close", exact: true }).click();
  await openSection(page, "Stories");
  const persistent = page.getByRole("contentinfo", { name: "Persistent player", exact: true });
  await persistent.getByRole("button", { name: "Details", exact: true }).click();
  await expect(section(sheet(page), "Length & format")).toContainText(lengthReason);
  expect(fixture.detailRequests).toEqual(["segment:a", "segment:a"]);
  expect(fixture.errors).toEqual([]); expect(fixture.externalRequests).toEqual([]);
});

for (const config of [{ name: "listener", admin: false }, { name: "administrator with details turned off", admin: true, showDetails: false }]) test(`${config.name} has no player Details control or detail fetch`, async ({ page, context }) => {
  const fixture = await pipelineMapFixture(context, page, config);
  await openSystemApp(page); await playSystemStory(page);
  await expect(page.getByRole("region", { name: "Now playing", exact: true })).toBeVisible();
  if (config.admin) {
    await expect.poll(() => fixture.developerRequests.length).toBeGreaterThan(0);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  }
  await expect(page.getByRole("button", { name: "Details", exact: true })).toHaveCount(0);
  await openSection(page, "Stories");
  await expect(page.getByRole("button", { name: "Details", exact: true })).toHaveCount(0);
  expect(fixture.detailRequests).toEqual([]); expect(fixture.errors).toEqual([]);
  if (!config.admin) expect(fixture.developerRequests).toEqual([]);
});

for (const theme of ["light", "dark"] as const) for (const viewport of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) test(`${theme} ${viewport.name} map and 500-node canvas stay bounded and responsive`, async ({ page, context }) => {
  test.setTimeout(60_000);
  await page.setViewportSize(viewport); await page.emulateMedia({ reducedMotion: "reduce" });
  const fixture = await pipelineMapFixture(context, page, { theme });
  await openMap(page);
  await noDocumentScroll(page);
  await expectMapTheme(page);
  if (viewport.name === "phone") await expect.poll(() => page.locator(".lineage-node-label").first().evaluate(element => {
    const viewport = element.closest(".react-flow__viewport")!;
    return parseFloat(getComputedStyle(element).fontSize) * new DOMMatrixReadOnly(getComputedStyle(viewport).transform).a;
  })).toBeGreaterThanOrEqual(11);
  if (viewport.name === "desktop") await expect(page.locator(".react-flow__minimap")).toBeVisible();
  else await expect(page.locator(".react-flow__minimap")).toBeHidden();
  await page.locator(".pipeline-map").scrollIntoViewIfNeeded();
  await expect(entity(page, "article", "report-bridge")).toBeInViewport();
  await capture(page, `map-${theme}-${viewport.name}`);
  await entity(page, "article", "report-bridge").click();
  await expect(section(sheet(page), "Full article")).toBeVisible();
  const bounds = (await sheet(page).boundingBox())!;
  expect(bounds.x + bounds.width).toBe(viewport.width);
  expect(bounds.height).toBe(viewport.height);
  if (viewport.name === "phone") expect(bounds.x).toBe(0);
  await noDocumentScroll(page);
  await capture(page, `article-details-${theme}-${viewport.name}`);
  await sheet(page).getByRole("button", { name: "Close", exact: true }).click();
  Object.assign(fixture.details.get("segment:a")!.segment!.length!, { depth: "auto", weight: "segment", long_form: "permitted", evidence: "rich", cap: "evidence", word_ceiling: 800, reason: "Auto depth · segment · rich reporting · long-form permitted · up to 800 words (twice the supplied reporting)." });
  Object.assign(fixture.details.get("segment:a")!.segment!.script, { format_reason: "Two reports explain the inspection's findings and limits.", format_shortlist: ["solo_reporter", "two_host", "host_critique"] });
  await entity(page, "segment", "a").click();
  await expect(section(sheet(page), "Length & format")).toContainText("Long-formPermitted");
  await noDocumentScroll(page);
  await capture(page, `segment-details-${theme}-${viewport.name}`);
  await sheet(page).getByRole("button", { name: "Close", exact: true }).click();
  fixture.lineageState.dense = true;
  const started = Date.now();
  await choose(page, "Date range", "Last 7 days");
  await expect(page.locator(".lineage-node")).toHaveCount(500, { timeout: 10_000 });
  expect(Date.now() - started).toBeLessThan(10_000);
  const denseArticle = entity(page, "article", "dense-article-000");
  await denseArticle.focus();
  await expect(page.locator('.lineage-node[data-connected="true"]')).toHaveCount(5, { timeout: 2000 });
  await page.locator(".pipeline-map").scrollIntoViewIfNeeded();
  await noDocumentScroll(page);
  await capture(page, `dense-500-${theme}-${viewport.name}`);
  await page.getByRole("button", { name: "Fit View", exact: true }).click();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.externalRequests).toEqual([]); expect(fixture.errors).toEqual([]);
});
