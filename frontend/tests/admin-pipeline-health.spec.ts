import { expectErrorMessage } from "./helpers/error-message";
import { expect, test, type Page } from "@playwright/test";
import { pipelineFlow, pipelineSnapshot, pipelineStories, routePipeline } from "./fixtures/admin-pipeline";
import { systemFixture } from "./fixtures/system-settings";

const forbidden = /\br\d+\b|evidence r|development \d|classification|segments?|\breports?\b|evidence revisions?|model-reviewed|\b(?:story|source|topic|show|report|segment)-[\w-]+|\bHTTP\b|\bRSS\b|\b\w+_\w+\b/i;
async function plain(page: Page) {
  // The shared reporting action is separate from pipeline prose. Check its exact
  // label before excluding it; keep other actions subject to the jargon check.
  for (const action of await page.locator('.admin-page button.report-problem-action, [role="dialog"] button.report-problem-action').all()) {
    await expect(action).toHaveText("Report a problem or idea");
  }
  // Include hover titles and accessible labels, including open disclosures.
  const text = await page.locator('.admin-page, [role="dialog"]').evaluateAll(roots => roots.map(root => {
    const visible = [...root.querySelectorAll<HTMLElement>("*")].filter(element => element.getClientRects().length && !element.closest("button.report-problem-action"));
    const prose = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    const text: string[] = [];
    while (prose.nextNode()) {
      const parent = prose.currentNode.parentElement;
      if (parent?.getClientRects().length && !parent.closest("button.report-problem-action")) text.push(prose.currentNode.textContent || "");
    }
    return [text.join("\n").replace(/\s+/g, " "), ...visible.flatMap(element => [element.title, element.getAttribute("aria-label") || "", element.getAttribute("placeholder") || ""])].join("\n");
  }).join("\n"));
  // The editor intentionally names its connector; pipeline prose and errors
  // still exclude technical identifiers and raw transport details.
  for (const kind of await page.locator(".source-preview-kind").all()) await expect(kind).toHaveText("Source kindRSS feed");
  expect(text.replace(/\bSource kind\s+RSS feed\b/g, "Source kind")).not.toMatch(forbidden);
}
const section = (page: Page, name: string) => page.getByRole("region", { name, exact: true });
async function open(page: Page) {
  await page.goto("/admin/pipeline");
  // The lazy administrator module can start cold on a loaded development host.
  await expect(page.locator(".pipeline-flow li")).not.toHaveCount(0, { timeout: 30_000 });
}

for (const scenario of ["healthy", "paused", "problems"] as const) {
  test(`${scenario} status sentence, chain and plain-language trace`, async ({ page, context }) => {
    const fixture = await systemFixture(context);
    await routePipeline(page, scenario);
    const writes: string[] = [];
    page.on("request", request => {
      const path = new URL(request.url()).pathname;
      if (path.startsWith("/v1/") && !["GET", "HEAD"].includes(request.method()) && !/\/(selection|sessions)\b/.test(path)) writes.push(`${request.method()} ${path}`);
    });
    await open(page);
    const status = page.locator(".pipeline-health");
    await expect(status).toHaveText(scenario === "healthy" ? "Working: 3 conversations written in the last 24 hours, last source check 4 minutes ago." : scenario === "paused" ? "Paused: production is stopped." : "Needs attention: 1 source is failing and 1 conversation didn’t finish.");
    await expect(status).toHaveAttribute("data-state", scenario === "healthy" ? "healthy" : scenario === "paused" ? "paused" : "problems");
    await expect(page.locator(".pipeline-flow li")).toHaveText(scenario === "problems" ? ["Checked 3 of 4 sources", "Found 22 new or updated articles", "Updated 4 stories", "Wrote 2 conversations", "1 conversation didn’t finish"] : ["Checked 4 of 4 sources", "Found 37 new or updated articles", "Updated 6 stories", "Wrote 3 conversations"]);
    if (scenario === "problems") await expect(page.locator('.pipeline-flow li[data-problem]')).toHaveText("1 conversation didn’t finish");
    if (scenario === "paused") await expect(section(page, "Needs you").getByRole("link", { name: "Production", exact: true })).toHaveAttribute("href", "/admin/production");
    await plain(page);
    await section(page, "How a story was made").getByRole("button", { name: /Tidal power pilot doubles its output/ }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("heading", { name: "Found in 2 articles", exact: true })).toBeVisible();
    await expect(dialog).toContainText("Harbor Ledger, Signal Desk");
    await expect(dialog).toContainText("Updated once");
    await expect(dialog).toContainText("New development");
    await expect(dialog).toContainText("Update 2");
    await expect(dialog).toContainText("Mara & Jules wrote a conversation, about 1 minute long.");
    await expect(dialog).toContainText("Queued for The AI Signal");
    // Check the default trace before any exact renamed-label assertions in
    // disclosures: restoring Evidence r2 must fail this audit itself.
    await plain(page);
    await dialog.getByText("Read conversation", { exact: true }).click();
    await expect(dialog).toContainText("Checked by the writing model");
    await dialog.getByText("Dated background for the hosts", { exact: true }).click();
    await expect(dialog).toContainText("Earlier coastal energy trial");
    await expect(dialog).toContainText("What changes next?");
    for (const disclosure of await dialog.getByText("Read summary and articles", { exact: true }).all()) await disclosure.click();
    await expect(dialog).toContainText("Fictional reporting summary.");
    await plain(page);
    await page.keyboard.press("Escape");
    const log = page.getByRole("log");
    await expect(log).toBeHidden();
    await page.getByText("Activity log", { exact: true }).click();
    const filter = page.getByRole("combobox", { name: "Filter pipeline activity", exact: true });
    for (const value of ["all", "stories", "production", "errors"]) {
      await filter.selectOption(value);
      if (value === "stories") await expect(log.getByRole("button")).toHaveCount(2);
      if (value === "production") await expect(log.getByRole("button")).toHaveCount(3);
      if (value === "errors") await expect(log.getByRole("button")).toHaveCount(scenario === "problems" ? 1 : 0);
      await plain(page);
    }
    expect(writes).toEqual([]);
    expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
  });
}

test("source failures are deduplicated and two failing sources lead the answer", async ({ page, context }) => {
  await systemFixture(context); await routePipeline(page, "healthy");
  const snapshot = pipelineSnapshot("healthy");
  snapshot.connections[0].error = "HTTP 404 source-bayline";
  snapshot.connections[1].error = "HTTP 403 topic-research";
  snapshot.connections.push({ ...snapshot.connections[0], topic_id: "another-topic" });
  snapshot.connections.push({ ...snapshot.connections[2], enabled: false, error: "internal_error" });
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: snapshot }));
  await open(page);
  await expect(page.locator(".pipeline-health")).toHaveText("Needs attention: 2 sources are failing.");
  await expect(section(page, "Needs you").getByRole("listitem")).toHaveCount(2);
  await section(page, "Needs you").getByRole("button", { name: "Edit source", exact: true }).first().click();
  await expect(page.getByRole("dialog").getByLabel("Source address", { exact: true })).toHaveValue("https://bayline.example/feed.xml");
  await plain(page);
});

test("blocked writing and source checking keep their existing destinations", async ({ page, context }) => {
  await systemFixture(context); await routePipeline(page, "healthy");
  const snapshot = { ...pipelineSnapshot("healthy"), news: { ...pipelineSnapshot("healthy").news, production_block: "production_period_inactive", production_error: "segment_write_error story-bridge", error: "report_classification_error" } };
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: snapshot }));
  await open(page);
  await expect(page.locator(".pipeline-health")).toHaveText("Needs attention: new conversations for The AI Signal are blocked.");
  const needs = section(page, "Needs you");
  await expect(needs).toContainText("The usage limit period is not active.");
  await expect(needs.getByRole("link", { name: "Production", exact: true })).toHaveAttribute("href", "/admin/production");
  await expect(needs.getByRole("link", { name: "Sources & topics", exact: true })).toHaveAttribute("href", "/admin/sources");
  await plain(page);
  await needs.getByRole("link", { name: "Production", exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/production$/);
  await page.goto("/admin/pipeline");
  await section(page, "Needs you").getByRole("link", { name: "Sources & topics", exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/sources$/);
});

test("Right now shows source checking, writing and only supplied check times", async ({ page, context }) => {
  // Four page loads cover active, scheduled, unscheduled and paused snapshots.
  test.setTimeout(60_000);
  await systemFixture(context); await routePipeline(page, "healthy");
  const snapshot = pipelineSnapshot("healthy");
  const flow = pipelineFlow("healthy");
  snapshot.news.refreshing = true; snapshot.news.producing = true;
  snapshot.fetches[0].finished_at = ""; snapshot.fetches[0].status = "fetching";
  flow.segments_in_progress = 2;
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: snapshot }));
  await page.route(/\/v1\/admin\/pipeline\/flow(\?.*)?$/, route => route.fulfill({ json: flow }));
  await open(page);
  await expect(section(page, "Right now")).toContainText("Checking Bayline Post.");
  await expect(section(page, "Right now")).toContainText("2 conversations are being written.");
  await plain(page);
  snapshot.news.refreshing = false; snapshot.news.producing = false; flow.segments_in_progress = 0;
  await open(page);
  await expect(section(page, "Right now")).toContainText("Idle until the next check at");
  snapshot.news.next_check = "";
  await open(page); await expect(section(page, "Right now")).toContainText("Idle.");
  await expect(section(page, "Right now")).not.toContainText("next check");
  snapshot.news.enabled = false;
  await open(page); await expect(page.locator(".pipeline-health")).toHaveText("Paused: automatic source checks are off.");
  await plain(page);
});

test("topic changes, added reporting and unknown host names stay plain in the timeline", async ({ page, context }) => {
  await systemFixture(context); await routePipeline(page, "healthy");
  const value = pipelineStories[2];
  await page.route(/\/v1\/stories\/story-library$/, route => route.fulfill({ json: {
    story: value,
    versions: [{ ...value, version: 1, change_kind: "development", change_reason: "First report creates this story" }, { ...value, version: 2, change_kind: "classification", change_reason: "Topic rules or source connections changed" }, { ...value, version: 3, change_kind: "evidence", change_reason: "Added evidence has too little novel text to qualify as a development" }],
    segments: [{ id: "segment-library", story_id: value.id, story_version: 2, hosts: [], mode: "recap", estimated_seconds: 0, created_at: value.updated_at, review: "unknown_internal_review", turns: [{ host_id: "host-internal-id", text: "Fictional saved conversation." }] }, { id: "segment-authored", story_id: value.id, story_version: 3, hosts: [{ id: "mara", name: "Mara" }], mode: "authored", estimated_seconds: 0, created_at: value.updated_at, review: "creator-authored-unreviewed", turns: [] }, { id: "segment-preview", story_id: value.id, story_version: 3, hosts: [{ id: "mara", name: "Mara" }], mode: "new", estimated_seconds: 0, created_at: value.updated_at, review: "source-excerpt-preview", turns: [] }],
  } }));
  await open(page);
  await section(page, "How a story was made").getByRole("button", { name: /City library/ }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("Topic changed"); await expect(dialog).toContainText("More reporting added");
  await expect(dialog).toContainText("More reporting was added without a new development.");
  await expect(dialog).toContainText("A saved conversation for Mara.");
  await expect(dialog).toContainText("A source excerpt preview for Mara.");
  const conversations = dialog.getByText("Read conversation", { exact: true });
  for (const disclosure of await conversations.all()) await disclosure.click();
  await expect(dialog).toContainText("Written by the station owner · Not reviewed");
  await expect(dialog).toContainText("Source excerpt preview");
  await expect(dialog).toContainText("Host: Fictional saved conversation.");
  await expect(dialog).toContainText("Saved conversation · Review status unavailable");
  await plain(page);
});

test("source checks, article history and saved queues remain inspectable and read-only", async ({ page, context }) => {
  const fixture = await systemFixture(context); await routePipeline(page, "problems");
  await open(page); await page.getByText("Activity log", { exact: true }).click();
  await page.getByRole("log").getByRole("button", { name: /Source check did not finish.*Bayline Post/ }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("Articles found in this check");
  await plain(page);
  await dialog.getByRole("button", { name: /Harbor bridge inspection/ }).first().click();
  await expect(dialog).toContainText("Article updates");
  await expect(dialog.getByRole("link", { name: "Open original article", exact: true })).toHaveAttribute("href", "https://bridge.example/report");
  await expect(dialog).toContainText("Feed excerpt used"); await plain(page);
  await dialog.getByRole("button", { name: "Follow the story", exact: true }).click();
  await expect(dialog).toContainText("Found in 2 articles"); await plain(page);
  await page.keyboard.press("Escape");
  await section(page, "How a story was made").getByRole("button", { name: /Tidal power/ }).click();
  await dialog.getByRole("button", { name: /Queued for The AI Signal/ }).click();
  await expect(dialog.getByRole("heading", { name: "Saved station queue", exact: true })).toBeVisible();
  await dialog.getByText("Why this story was chosen", { exact: true }).first().click();
  await expect(dialog).toContainText("Variety of outlets");
  await expect(dialog).toContainText("New or updated story");
  await expect(dialog).toContainText("Variety of topics and outlets");
  await plain(page);
  await page.keyboard.press("Escape");
  await page.getByRole("tab", { name: "Queues", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Current queue", exact: true })).toBeVisible(); await plain(page);
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("loading, empty and failed day counts never claim an all-clear result", async ({ page, context }) => {
  await systemFixture(context); await routePipeline(page, "healthy");
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route(/\/v1\/admin\/pipeline\/flow(\?.*)?$/, async route => { await gate; await route.fulfill({ status: 500, json: { error: "evidence_revision_error", message: "segment_table_failure story-bridge" } }); });
  await page.goto("/admin/pipeline");
  await expect(page.locator(".pipeline-health")).toContainText("Checking how many conversations");
  await expect(section(page, "Needs you")).not.toContainText("Nothing needs attention"); await plain(page);
  release();
  await expect(page.locator(".pipeline-health")).toHaveText("Needs attention: the last 24 hours could not be checked.");
  await expect(section(page, "Last 24 hours")).toContainText("The last 24 hours could not be loaded."); await plain(page);
  await page.route(/\/v1\/stories(\?.*)?$/, route => route.fulfill({ json: [] }));
  await page.route(/\/v1\/admin\/pipeline\/flow(\?.*)?$/, route => route.fulfill({ json: { ...pipelineFlow("healthy"), reports: 0, stories_updated: 0, segments_made: 0 } }));
  await open(page);
  await expect(section(page, "How a story was made")).toContainText("Stories appear when an article matches a topic."); await plain(page);
});

test("pipeline and detail loading errors show plain recovery text", async ({ page, context }) => {
  await systemFixture(context); await routePipeline(page, "healthy");
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, async route => { await gate; await route.fulfill({ status: 500, json: { message: "segment_write_error story-bridge" } }); });
  await page.goto("/admin/pipeline");
  await expect(page.getByText("Checking whether Rill is making stories…", { exact: true })).toBeVisible(); await plain(page);
  release(); await expect(page.getByRole("alert")).toContainText("The current status could not be loaded."); await plain(page);
  await page.unroute(/\/v1\/admin\/pipeline(\?.*)?$/);
  await routePipeline(page, "healthy"); await open(page);
  await page.route(/\/v1\/stories\/story-tidal$/, route => route.fulfill({ status: 500, json: { message: "report_version_missing segment-tidal" } }));
  await section(page, "How a story was made").getByRole("button", { name: /Tidal power/ }).click();
  await expectErrorMessage(page.getByRole("dialog").getByRole("alert"), "The details could not be loaded. Try opening them again."); await plain(page);
});

test("source save errors and topic schedules opened from activity stay plain", async ({ page, context }) => {
  const fixture = await systemFixture(context); await routePipeline(page, "problems");
  const snapshot = pipelineSnapshot("problems");
  snapshot.events.unshift({ id: 100, at: snapshot.at, kind: "topic_saved", message: "Cached reports reclassified", topic_id: "topic-research" } as typeof snapshot.events[number]);
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: snapshot }));
  await page.route(/\/v1\/admin\/sources\/bayline$/, route => route.fulfill({ status: 400, json: { error: "invalid_configuration", message: "not_public_address" } }));
  await open(page);
  await section(page, "Needs you").getByRole("button", { name: "Edit source", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Source address", { exact: true }).fill("https://127.0.0.1/feed");
  await dialog.getByRole("button", { name: "Save source", exact: true }).click();
  await expectErrorMessage(dialog.getByRole("alert"), "The source could not be saved. Review its settings and try again.");
  await plain(page); await page.keyboard.press("Escape");
  await page.getByText("Activity log", { exact: true }).click();
  await page.getByRole("log").getByRole("button", { name: /Topic settings saved.*Research/ }).click();
  await expect(dialog).toContainText("Sources for this topic");
  await expect(dialog).toContainText("Source check did not finish: the feed address was not found.");
  await plain(page);
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

for (const theme of ["light", "dark"] as const) for (const width of [1440, 390]) {
  test(`Pipeline and its trace fit ${width} ${theme} with internal scrolling`, async ({ page, context }) => {
    await systemFixture(context, { theme }); await routePipeline(page, "problems");
    await page.setViewportSize({ width, height: width === 1440 ? 900 : 844 });
    await page.emulateMedia({ reducedMotion: "reduce" });
    await open(page);
    const bounds = () => page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight }));
    expect(await bounds()).toEqual({ width, height: width === 1440 ? 900 : 844, viewportWidth: width, viewportHeight: width === 1440 ? 900 : 844 });
    await page.locator(".pipeline-activity").scrollIntoViewIfNeeded();
    await expect(page.getByText("Activity log", { exact: true })).toBeVisible();
    await section(page, "How a story was made").getByRole("button", { name: /Tidal power/ }).click();
    const body = page.locator(".admin-detail .admin-dialog-body");
    await body.evaluate(element => { element.scrollTop = element.scrollHeight; });
    await expect(page.getByRole("dialog").getByRole("button", { name: /Queued for The AI Signal/ })).toBeVisible();
    expect(await body.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    expect(await bounds()).toEqual({ width, height: width === 1440 ? 900 : 844, viewportWidth: width, viewportHeight: width === 1440 ? 900 : 844 });
    await plain(page);
  });
}

test("deferred story matching is waiting and article inspection stays read-only", async ({ page, context }) => {
  const fixture = await systemFixture(context);
  await routePipeline(page, "healthy");
  const snapshot = pipelineSnapshot("healthy");
  const article = pipelineStories[0].sources[0];
  snapshot.events.unshift({ id: 50, at: new Date().toISOString(), kind: "story_match_waiting", message: "Story matching is waiting; it will be tried at a later source check", report_id: article.id } as typeof snapshot.events[number]);
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: snapshot }));
  await page.route(/\/v1\/admin\/reports\/report-[\w-]+$/, route => route.fulfill({ json: {
    report: article, versions: [{ version: 1, report: article }], sources: snapshot.sources.slice(0, 1), topics: snapshot.topics,
    matching: { status: "deferred", reason: "Story matching is waiting; it will be tried at a later source check" },
  } }));
  const writes: string[] = [];
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (path.startsWith("/v1/") && !["GET", "HEAD"].includes(request.method()) && !/\/(selection|sessions)\b/.test(path)) writes.push(`${request.method()} ${path}`);
  });
  await open(page);
  await page.getByText("Activity log", { exact: true }).click();
  const waiting = page.getByRole("log").getByRole("button", { name: /Waiting to match an article/ });
  await expect(waiting).toContainText("Story matching will be tried at a later source check.");
  await page.getByRole("combobox", { name: "Filter pipeline activity", exact: true }).selectOption("errors");
  await expect(waiting).toHaveCount(0);
  await page.getByRole("combobox", { name: "Filter pipeline activity", exact: true }).selectOption("all");
  await waiting.click();
  await expect(page.getByRole("dialog")).toContainText("Waiting to match this article to a story. It will be tried at a later source check.");
  await plain(page);
  expect(writes).toEqual([]);
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});
