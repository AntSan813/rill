import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixture, noProduction, openSources, openStation } from "./fixtures/creator";
import { openStudio } from "./fixtures/navigation";
import { pipelineSnapshot, routePipeline } from "./fixtures/admin-pipeline";
import { systemFixture } from "./fixtures/system-settings";
import { WEBSITE_LINK_PATTERN_MAX_LENGTH, WEBSITE_MIN_INTERVAL_MINUTES, type SourceConfig, type SourceDiscovery, type SourcePreviewRequest } from "../src/lib/models";

const listingURL = "https://publisher.fixture.example/news";
// Browser journeys and screenshots need headroom on the shared, loaded VM.
const websiteJourneyTimeoutMS = 120_000;
test.setTimeout(websiteJourneyTimeoutMS);
const layouts = [
  { name: "desktop-light", width: 1440, height: 950, theme: "light" },
  { name: "desktop-dark", width: 1440, height: 950, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
] as const;

function websitePreview(body: SourcePreviewRequest): SourceDiscovery {
  return {
    kind: "website", url: body.url, name: "Fictional Research Desk", website: { link_pattern: body.website?.link_pattern ?? "/news/*" }, allowed_hosts: [new URL(body.url).hostname], alternatives: [],
    items: ["A fictional research library opens", "A fictional evaluation is published", "New fictional documentation", "A later article title hint"].map((title, index) => ({ title, url: `https://publisher.fixture.example/news/article-${index + 1}`, summary: index < 3 ? "An attributed fictional page summary for this local preview." : "", summary_words: index < 3 ? 10 : 0, ...(index === 0 ? { published_at: "2026-10-18T12:00:00Z" } : {}), full_article_in_feed: false, full_article_words: 0, article_host_allowed: true })),
  };
}

test("website editing has one Preview action for the address and article pattern", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  Object.assign(state.sourceRows.find(source => source.owned)!, {
    name: "Fictional Research Desk", kind: "website", url: listingURL, website: { link_pattern: "/news/*" },
  });
  const previews: SourcePreviewRequest[] = [];
  await page.route("**/v1/sources/preview", route => {
    const body: SourcePreviewRequest = route.request().postDataJSON(); previews.push(body);
    return route.fulfill({ json: websitePreview(body) });
  });
  await page.goto("/sources");
  await page.getByRole("button", { name: "Edit Fictional Research Desk source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Edit Fictional Research Desk", exact: true });
  await expect(editor.getByRole("button", { name: /^Preview/ })).toHaveCount(1);
  await editor.getByLabel("Article link pattern", { exact: true }).fill("/research/*");
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(editor.getByRole("region", { name: "Latest items", exact: true })).toContainText("A fictional research library opens");
  expect(previews).toEqual([{ url: listingURL, kind: "website", website: { link_pattern: "/research/*" } }]);
  noProduction(state);
});

async function capture(page: Page, name: string, layout: typeof layouts[number]) {
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  const dialog = page.getByRole("dialog");
  if (await dialog.count()) expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
  if (process.env.FINALFM_WEBSITE_CAPTURE_DIR) {
    await mkdir(process.env.FINALFM_WEBSITE_CAPTURE_DIR, { recursive: true });
    await page.screenshot({ path: join(process.env.FINALFM_WEBSITE_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" });
  }
}

for (const layout of layouts) test(`creator finds, previews a pattern and saves a website on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, theme: layout.theme });
  const previews: SourcePreviewRequest[] = [];
  await page.route("**/v1/sources/preview", route => { const body = route.request().postDataJSON(); previews.push(body); return route.fulfill({ json: websitePreview(body) }); });
  await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
  let editor = page.getByRole("dialog", { name: "Add source", exact: true });
  await editor.getByLabel("Website or feed address", { exact: true }).fill(listingURL);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByText("Website", { exact: true })).toBeVisible();
  await expect(editor.getByRole("time")).toHaveText("Oct 18, 2026");
  await expect(editor.getByText("Date when Rill first sees it", { exact: true })).toHaveCount(3);
  await expect(editor.getByText("Rill will check this page every hour for new posts.", { exact: true })).toBeVisible();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await capture(page, "creator-website-find", layout);
  await editor.getByRole("button", { name: "Change", exact: true }).click();
  await expect(editor.getByLabel("Article link pattern", { exact: true })).toHaveAttribute("maxlength", String(WEBSITE_LINK_PATTERN_MAX_LENGTH));
  await editor.getByLabel("Article link pattern", { exact: true }).fill("/research/*");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await capture(page, "creator-website-pattern", layout);
  await editor.getByLabel("Category tags", { exact: true }).fill("AI, Research");
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  const topics = page.getByRole("dialog", { name: "Choose topics for Fictional Research Desk", exact: true });
  await expect(topics).toBeVisible();
  expect(previews).toEqual([{ url: listingURL, kind: "" }, { url: listingURL, kind: "website", website: { link_pattern: "/research/*" } }]);
  expect(state.sourceSaves[0]).toMatchObject({ kind: "website", url: listingURL, website: { link_pattern: "/research/*" }, access: "public", categories: ["AI", "Research"] });
  const row = page.getByRole("article", { name: "Fictional Research Desk", exact: true });
  await topics.getByRole("checkbox", { name: "AI", exact: true }).check();
  const interval = topics.getByRole("spinbutton");
  await expect(interval).toHaveAttribute("min", String(WEBSITE_MIN_INTERVAL_MINUTES));
  await expect(interval).toHaveValue(String(WEBSITE_MIN_INTERVAL_MINUTES));
  await interval.fill(String(WEBSITE_MIN_INTERVAL_MINUTES - 1));
  await expect(topics.getByRole("button", { name: "Save connections", exact: true })).toBeDisabled();
  await interval.fill(String(WEBSITE_MIN_INTERVAL_MINUTES));
  await capture(page, "creator-website-topics", layout);
  await topics.getByRole("button", { name: "Save connections", exact: true }).click();
  await expect(topics).toHaveCount(0);
  await expect(row.getByText("Website", { exact: true })).toBeVisible();
  await expect(row.locator(".catalog-tags")).toContainText("AI");
  expect(state.connectionSaves[0].body.interval_minutes).toBe(WEBSITE_MIN_INTERVAL_MINUTES);
  await page.getByRole("button", { name: "Edit Fictional Research Desk source", exact: true }).click();
  editor = page.getByRole("dialog", { name: "Edit Fictional Research Desk", exact: true });
  await expect(editor.locator(".source-preview-kind")).toHaveText("Source kindWebsite");
  await expect(editor.getByLabel("Article link pattern", { exact: true })).toHaveValue("/research/*");
  await capture(page, "creator-website-edit", layout);
  await editor.getByRole("button", { name: "Cancel", exact: true }).click();
  await openSources(page); await page.getByRole("button", { name: "Edit Fictional Research Desk source", exact: true }).scrollIntoViewIfNeeded(); await capture(page, "creator-studio-website", layout);
  noProduction(state);
});

for (const layout of layouts) test(`website labels remain accurate in the catalog and station on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page, { sourceUI: true, theme: layout.theme });
  const website: SourceConfig = { id: "catalog-website", version: 1, name: "Fictional Public Website", kind: "website", website: { link_pattern: "/news/*" }, url: listingURL, access: "public", categories: [], enabled: true, scope: "catalog", owned: false, can_edit: false };
  state.sourceRows.push(website); state.owner.source_ids!.push(website.id);
  await page.goto("/sources");
  await page.getByRole("button", { name: "Add source", exact: true }).waitFor();
  const catalog = page.getByRole("region", { name: "Shared catalog", exact: true });
  await expect(catalog.getByRole("article", { name: website.name, exact: true }).getByText("Website", { exact: true })).toBeVisible();
  await catalog.scrollIntoViewIfNeeded(); await capture(page, "creator-website-shared-catalog", layout);
  await openStation(page);
  const readout = page.locator(".station-source-list");
  await readout.waitFor();
  await expect(readout.getByRole("link", { name: `${website.name} Website`, exact: true })).toBeVisible();
  await readout.scrollIntoViewIfNeeded(); await capture(page, "station-website-readout", layout);
  await openStudio(page, "Sources");
  const choice = page.locator(".station-source-group").getByText(website.name, { exact: true });
  await choice.waitFor();
  await expect(choice.locator("..").locator("small")).toHaveText("Website");
  await choice.scrollIntoViewIfNeeded(); await capture(page, "studio-website-selection", layout);
  noProduction(state);
});

test("a discovered feed offers the website alternative and RSS saves omit website configuration", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  const previews: SourcePreviewRequest[] = [];
  const feedURL = "https://publisher.fixture.example/news.xml";
  await page.route("**/v1/sources/preview", route => {
    const body: SourcePreviewRequest = route.request().postDataJSON(); previews.push(body);
    if (body.kind === "website") return route.fulfill({ json: websitePreview(body) });
    return route.fulfill({ json: { ...websitePreview(body), kind: "rss", website: undefined, url: feedURL, name: "Fictional RSS feed", alternatives: [{ kind: "website", url: listingURL }] } });
  });
  await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog");
  await editor.getByLabel("Website or feed address", { exact: true }).fill(listingURL); await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByText("RSS feed", { exact: true })).toBeVisible();
  await editor.getByRole("button", { name: "Follow the page instead", exact: true }).click();
  await expect(editor.getByText("Website", { exact: true })).toBeVisible();
  await expect(editor.getByLabel("Website or feed address", { exact: true })).toHaveValue(listingURL);
  await editor.getByRole("button", { name: "Use RSS feed Fictional RSS feed", exact: true }).click();
  await expect(editor.getByText("RSS feed", { exact: true })).toBeVisible();
  await editor.getByRole("button", { name: "Save source", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Choose topics for Fictional RSS feed", exact: true })).toBeVisible();
  expect(previews).toEqual([{ url: listingURL, kind: "" }, { url: listingURL, kind: "website" }, { url: feedURL, kind: "rss" }]);
  expect(state.sourceSaves[0]).toMatchObject({ kind: "rss", url: feedURL }); expect(state.sourceSaves[0]).not.toHaveProperty("website");
  noProduction(state);
});

for (const failure of [
  { code: "robots_disallowed", status: 400, text: "The site asks automated readers not to visit this page." },
  { code: "robots_unavailable", status: 400, text: "The site's robots.txt could not be read." },
  { code: "no_items_found", status: 400, text: "No article links were found on the page." },
  { code: "not_html", status: 400, text: "The address is not a web page." },
  { code: "preview_limit", status: 429, text: "Too many previews; try again in a few minutes." },
]) test(`website find explains ${failure.code} inline`, async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await page.route("**/v1/sources/preview", route => route.fulfill({ status: failure.status, json: { error: failure.code, message: "Internal fixture diagnostic." } }));
  await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog"); await editor.getByLabel("Website or feed address", { exact: true }).fill(listingURL);
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByRole("alert")).toContainText(failure.text); await expect(editor.getByRole("alert")).not.toContainText("Internal fixture diagnostic");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  noProduction(state);
});

test("pattern edits cancel pending previews and preserve automatic detection", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  let release!: () => void, pending = false;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/sources/preview", async route => {
    const body: SourcePreviewRequest = route.request().postDataJSON();
    if (body.website?.link_pattern === "/waiting/*") { pending = true; await gate; }
    await route.fulfill({ json: websitePreview(body) });
  });
  try {
    await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
    const editor = page.getByRole("dialog"); await editor.getByLabel("Website or feed address", { exact: true }).fill(listingURL); await editor.getByRole("button", { name: "Find", exact: true }).click();
    await editor.getByRole("button", { name: "Change", exact: true }).click();
    await editor.getByLabel("Article link pattern", { exact: true }).fill("/waiting/*"); await editor.getByRole("button", { name: "Preview", exact: true }).click();
    await expect.poll(() => pending).toBe(true);
    await editor.getByLabel("Article link pattern", { exact: true }).fill("/current/*"); release();
    await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
    await editor.getByRole("button", { name: "Preview", exact: true }).click(); await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
    await expect(editor.getByLabel("Article link pattern", { exact: true })).toHaveValue("/current/*");
    await editor.getByLabel("Article link pattern", { exact: true }).fill("");
    await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
    await editor.getByRole("button", { name: "Preview", exact: true }).click(); await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
    await expect(editor.getByLabel("Article link pattern", { exact: true })).toHaveValue("");
    await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Choose topics for Fictional Research Desk", exact: true })).toBeVisible();
    expect(state.sourceSaves[0]).toMatchObject({ kind: "website", website: { link_pattern: "" } }); noProduction(state);
  } finally { release(); }
});

for (const layout of layouts) test(`admin website cards, editing and full articles fit ${layout.name}`, async ({ page, context }) => {
  await page.setViewportSize(layout);
  const app = await systemFixture(context, { generated: false, theme: layout.theme }); await routePipeline(page, "healthy");
  const website: SourceConfig = { id: "website-fixture", version: 1, name: "Fictional Research Desk", kind: "website", website: { link_pattern: "/news/*" }, url: listingURL, access: "public", categories: ["AI", "Research"], enabled: true };
  const sources = [website, ...pipelineSnapshot("healthy").sources];
  const saves: SourceConfig[] = [], previews: SourcePreviewRequest[] = [];
  let defaultsCalls = 0;
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => {
    const snapshot = pipelineSnapshot("healthy");
    return route.fulfill({ json: { ...snapshot, sources, connections: [...snapshot.connections, { source_id: website.id, topic_id: snapshot.topics[0].id, version: 1, interval_minutes: WEBSITE_MIN_INTERVAL_MINUTES, enabled: true }] } });
  });
  await page.route("**/v1/admin/sources/capture-stats", route => route.fulfill({ json: { from: "2026-10-01T00:00:00Z", sources: [] } }));
  await page.route("**/v1/admin/settings/fuller-evidence", route => route.fulfill({ json: { revision: 1, permission_note: "Fictional default permission." } }));
  await page.route("**/v1/admin/full-article-defaults", route => { defaultsCalls++; return route.fulfill({ json: { allowed_hosts: ["wrong.fixture.example"], permission_note: "" } }); });
  await page.route("**/v1/admin/feed-preview", route => { const body = route.request().postDataJSON(); previews.push(body); return route.fulfill({ json: websitePreview(body) }); });
  await page.route("**/v1/admin/sources/website-fixture", route => { const body = route.request().postDataJSON(); saves.push(body); Object.assign(website, body, { version: website.version + 1 }); return route.fulfill({ json: website }); });
  await page.goto("/admin/sources"); await page.getByRole("tab", { name: /^Sources/ }).click();
  const card = page.locator(".catalog-card").filter({ has: page.getByRole("heading", { name: website.name, exact: true }) });
  await expect(card.getByText("Website", { exact: true })).toBeVisible(); await capture(page, "admin-website-sources", layout);
  await card.getByRole("button", { name: `Edit ${website.name} source`, exact: true }).click();
  const editor = page.getByRole("dialog", { name: `${website.name} source`, exact: true });
  await expect(editor.locator(".source-preview-kind")).toHaveText("Source kindWebsite");
  await expect(editor.getByLabel("Article link pattern", { exact: true })).toHaveValue("/news/*");
  await expect(editor.getByRole("combobox", { name: "Access designation", exact: true })).toBeDisabled();
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("publisher.fixture.example");
  await capture(page, "admin-website-edit", layout);
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(editor.getByRole("region", { name: "Latest items", exact: true })).toContainText("A fictional research library opens");
  await capture(page, "admin-website-preview", layout);
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(defaultsCalls).toBe(0); expect(previews[0]).toEqual({ url: listingURL, kind: "website", website: { link_pattern: "/news/*" }, allowed_hosts: [] });
  expect(saves[0]).toMatchObject({ kind: "website", website: { link_pattern: "/news/*" }, fuller_evidence: { enabled: true, allowed_hosts: ["publisher.fixture.example"] } });
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  const adding = page.getByRole("dialog", { name: "Add a source", exact: true });
  await adding.getByLabel("Website or feed address", { exact: true }).fill(listingURL); await adding.getByRole("button", { name: "Find", exact: true }).click();
  await expect(adding.getByText("Website", { exact: true })).toBeVisible(); await capture(page, "admin-website-find", layout);
  await adding.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("tab", { name: /^Topics/ }).click(); await page.getByRole("button", { name: "Edit Research topic", exact: true }).click();
  const topic = page.getByRole("dialog", { name: "Research topic", exact: true });
  const interval = topic.getByRole("spinbutton", { name: "Fictional Research Desk fetch interval (minutes)", exact: true });
  await expect(interval).toHaveAttribute("min", String(WEBSITE_MIN_INTERVAL_MINUTES));
  await interval.fill(String(WEBSITE_MIN_INTERVAL_MINUTES - 1));
  const connection = topic.locator("form.connection-row").filter({ has: page.getByRole("checkbox", { name: website.name, exact: true }) });
  await expect(connection.getByRole("button", { name: "Save interval", exact: true })).toBeDisabled();
  await interval.fill(String(WEBSITE_MIN_INTERVAL_MINUTES)); await connection.scrollIntoViewIfNeeded(); await capture(page, "admin-website-topic", layout);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});
