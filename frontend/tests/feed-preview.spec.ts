import { expectErrorMessage } from "./helpers/error-message";
import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { systemFixture } from "./fixtures/system-settings";
import { pipelineSnapshot, routePipeline } from "./fixtures/admin-pipeline";
import { fixture, noProduction, openSources } from "./fixtures/creator";
import type { FeedPreviewItem, SourceConfig } from "../src/lib/models";
import type { FullArticleSettings } from "../src/lib/fuller-evidence-api";

const defaultNote = "Publicly available article linked from the publisher's own feed, fetched once per item to summarize and cite it for a small invited beta; not republished in full.";
const summary = "A fictional feed summary describes the library trial and its reported timetable while leaving the longer explanation in the publisher supplied article body.";
// A longer fixture catches accidental truncation by the old preview panel size.
const previewHosts = ["news.bayline.example", "bayline.example", "wire.fixture.example", "photos.fixture.example", "other.fixture.example", "extra.fixture.example", "last.fixture.example"];
const layouts = [
  { name: "desktop-light", width: 1440, height: 950, theme: "light" },
  { name: "desktop-dark", width: 1440, height: 950, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
] as const;

async function previewFixture(page: Page, context: BrowserContext, theme: "light" | "dark" = "light") {
  const app = await systemFixture(context, { generated: false, theme });
  await routePipeline(page, "healthy");
  const sources = pipelineSnapshot("healthy").sources.map(value => ({ ...value, kind: "rss" as const, access: "public" as const })) as SourceConfig[];
  sources[1].access = "paid";
  sources[2].fuller_evidence = { enabled: true, allowed_hosts: ["signal.example"], permission_note: "Existing source-specific permission." };
  const settings: FullArticleSettings = { revision: 1, permission_note: defaultNote };
  const state = { settings, sourceSaves: [] as SourceConfig[], settingsSaves: [] as FullArticleSettings[], previews: [] as { url: string; allowed_hosts: string[] }[], bulk: 0, conflict: false, previewFailure: false, defaultsGate: undefined as Promise<void> | undefined, defaultsRequests: 0, defaultsReplies: 0 };
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: { ...pipelineSnapshot("healthy"), sources } }));
  await page.route("**/v1/admin/full-article-defaults", async route => { state.defaultsRequests++; await state.defaultsGate; state.defaultsReplies++; return route.fulfill({ json: { allowed_hosts: [new URL(route.request().postDataJSON().url).hostname, "news.bayline.example"], permission_note: settings.permission_note } }); });
  await page.route("**/v1/admin/settings/fuller-evidence", route => {
    if (route.request().method() === "PUT") {
      const value = route.request().postDataJSON(); state.settingsSaves.push(value);
      if (state.conflict) return route.fulfill({ status: 409, json: { error: "settings_changed", message: "The default changed in another window. Reload before saving." } });
      Object.assign(settings, value, { revision: settings.revision + 1 });
    }
    return route.fulfill({ json: settings });
  });
  await page.route("**/v1/admin/feed-preview", route => {
    const value = route.request().postDataJSON(); state.previews.push(value);
    if (state.previewFailure) return route.fulfill({ status: 400, json: { error: "feed_unavailable", message: "The feed could not be previewed. Check its address." } });
    const allowed = value.allowed_hosts.length ? value.allowed_hosts : [new URL(value.url).hostname, "news.bayline.example", "wire.fixture.example", "photos.fixture.example"];
    const items: FeedPreviewItem[] = previewHosts.map((host, index) => ({ title: `Fictional feed item ${index + 1}`, summary, summary_words: summary.split(/\s+/).length, url: `https://${host}/story-${index + 1}`, full_article_in_feed: index % 2 === 0, full_article_words: index % 2 === 0 ? 900 : 0, article_host_allowed: allowed.includes(host) }));
    return route.fulfill({ json: { kind: "rss", url: value.url, name: "Fictional source feed", alternatives: [], items, allowed_hosts: allowed } });
  });
  await page.route("**/v1/admin/sources/*", route => {
    if (route.request().url().endsWith("/full-articles")) {
      state.bulk++;
      return route.fulfill({ json: { results: sources.map(value => {
        if (value.access === "paid") return { source_id: value.id, name: value.name, status: "failed", error: "Full articles require public anonymous RSS." };
        if (value.fuller_evidence?.enabled) return { source_id: value.id, name: value.name, status: "unchanged", source: value };
        value.fuller_evidence = { enabled: true, allowed_hosts: [new URL(value.url!).hostname], permission_note: "" }; value.version++;
        return { source_id: value.id, name: value.name, status: "enabled", source: value };
      }) } });
    }
    const value = route.request().postDataJSON() as SourceConfig; state.sourceSaves.push(value);
    const saved = { ...value, version: value.version + 1, ...(value.fuller_evidence?.enabled && !value.fuller_evidence.allowed_hosts.length ? { fuller_evidence: { ...value.fuller_evidence, allowed_hosts: [new URL(value.url!).hostname, "news.bayline.example"] } } : {}) }; sources[sources.findIndex(source => source.id === value.id)] = saved;
    return route.fulfill({ json: saved });
  });
  await page.route("**/v1/admin/sources", route => { const value = route.request().postDataJSON() as SourceConfig; state.sourceSaves.push(value); return route.fulfill({ json: { ...value, id: "added-fixture", version: 1 } }); });
  await page.route("**/v1/admin/sources/capture-stats", route => route.fulfill({ json: { from: new Date(Date.now() - 7 * 86_400_000).toISOString(), to: new Date().toISOString(), sources: sources.map((source, index) => ({ source_id: source.id, acquired: index === 0 ? 3 : 0, attempted: index === 0 ? 4 : index === 1 ? 2 : 0, most_common_failure: index < 2 ? "permanent_http_403" : "" })) } }));
  return { app, sources, state };
}

async function catalog(page: Page) {
  await page.goto("/admin/sources");
  await page.getByRole("tab", { name: /^Sources/ }).click();
  await expect(page.getByRole("heading", { name: "Full articles", exact: true })).toBeVisible();
}

for (const mobile of [false, true]) test(`source capture rates and failures on ${mobile ? "mobile" : "desktop"}`, async ({ page, context }) => {
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 950 });
  const { app } = await previewFixture(page, context, mobile ? "dark" : "light"); await catalog(page);
  const source = (name: string) => page.locator(".catalog-card").filter({ has: page.getByRole("heading", { name, exact: true }) });
  const bayline = source("Bayline Post"), harbor = source("Harbor Ledger"), signal = source("Signal Desk");
  await expect(bayline.getByText("7 days · 75% captured (3/4)", { exact: true })).toBeVisible();
  await expect(bayline.getByText("Most common failure: HTTP 403", { exact: true })).toBeVisible();
  await expect(harbor.getByText("7 days · 0% captured (0/2)", { exact: true })).toBeVisible();
  await expect(signal.getByText("No capture attempts", { exact: true })).toBeVisible();
  await expect(signal.getByText("Most common failure:", { exact: false })).toHaveCount(0);
  if (process.env.FULLER_PREVIEW_CAPTURE_DIR) {
    await mkdir(process.env.FULLER_PREVIEW_CAPTURE_DIR, { recursive: true });
    await bayline.scrollIntoViewIfNeeded();
    await page.screenshot({ path: join(process.env.FULLER_PREVIEW_CAPTURE_DIR, `source-capture-rates-${mobile ? "mobile-dark" : "desktop-light"}.png`), animations: "disabled", fullPage: true });
  }
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
});

for (const mobile of [false, true]) test(`capture statistics show their recorded start on ${mobile ? "mobile" : "desktop"}`, async ({ page, context }) => {
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 950 });
  const { app, sources } = await previewFixture(page, context);
  await page.route("**/v1/admin/sources/capture-stats", route => route.fulfill({ json: { from: "2026-10-12T12:00:00Z", to: "2026-10-19T12:00:00Z", sources: sources.map((source, index) => ({ source_id: source.id, acquired: 3, attempted: 4, first_recorded_at: index === 0 ? "2026-10-18T12:00:00Z" : "2026-10-10T12:00:00Z" })) } }));
  await catalog(page);
  const bayline = page.locator(".catalog-card").filter({ has: page.getByRole("heading", { name: "Bayline Post", exact: true }) });
  const harbor = page.locator(".catalog-card").filter({ has: page.getByRole("heading", { name: "Harbor Ledger", exact: true }) });
  await expect(bayline.getByText("since Oct 18 · 75% captured (3/4)", { exact: true })).toBeVisible();
  await expect(harbor.getByText("7 days · 75% captured (3/4)", { exact: true })).toBeVisible();
  if (process.env.FULLER_PREVIEW_CAPTURE_DIR) {
    await mkdir(process.env.FULLER_PREVIEW_CAPTURE_DIR, { recursive: true });
    await bayline.scrollIntoViewIfNeeded();
    await page.screenshot({ path: join(process.env.FULLER_PREVIEW_CAPTURE_DIR, `source-capture-since-${mobile ? "mobile" : "desktop"}.png`), animations: "disabled", fullPage: true });
  }
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
});

for (const layout of layouts) test(`source switch and scrolling preview on ${layout.name}`, async ({ page, context }) => {
  await page.setViewportSize(layout);
  const { app, state } = await previewFixture(page, context, layout.theme); await catalog(page);
  await page.getByRole("button", { name: "Edit Bayline Post source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Bayline Post source", exact: true });
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("bayline.example, news.bayline.example");
  await expect(editor.getByLabel("Permission basis", { exact: true })).toHaveValue("");
  await expect(editor.getByLabel("Permission basis", { exact: true })).toHaveAttribute("placeholder", defaultNote);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  expect(state.previews).toHaveLength(0);
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  const preview = editor.getByRole("region", { name: "Latest items", exact: true });
  await expect(preview.getByRole("listitem")).toHaveCount(previewHosts.length);
  await expect(preview.getByText("Full article in feed: 900 words", { exact: true })).toHaveCount(4);
  await expect(preview.getByText("Full article in feed: No", { exact: true })).toHaveCount(3);
  await expect(preview.getByText(`Summary: ${summary.split(/\s+/).length} words`, { exact: true })).toHaveCount(previewHosts.length);
  await expect(preview.getByText("Article host allowed", { exact: true })).toHaveCount(4);
  await expect(preview.getByText("Article host not allowed", { exact: true })).toHaveCount(3);
  expect(state.sourceSaves).toHaveLength(0); expect(state.previews).toHaveLength(1);
  if (process.env.FULLER_PREVIEW_CAPTURE_DIR) {
    await mkdir(process.env.FULLER_PREVIEW_CAPTURE_DIR, { recursive: true });
    await preview.scrollIntoViewIfNeeded();
    await page.screenshot({ path: join(process.env.FULLER_PREVIEW_CAPTURE_DIR, `source-editor-preview-${layout.name}.png`), animations: "disabled", fullPage: true });
  }
  await editor.getByLabel("Permitted article hosts", { exact: true }).fill("bayline.example");
  // The server authorizes both the named site and its subdomains.
  await expect(preview.getByText("Article host allowed", { exact: true })).toHaveCount(2);
  await expect(preview.getByText("Article host not allowed", { exact: true })).toHaveCount(5);
  for (let index = 0; index < previewHosts.length; index++) {
    const item = preview.getByRole("listitem").filter({ has: page.getByRole("link", { name: `Fictional feed item ${index + 1}`, exact: true }) });
    await expect(item.getByText(index < 2 ? "Article host allowed" : "Article host not allowed", { exact: true })).toHaveCount(1);
  }
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ id: "bayline", version: 1, fuller_evidence: { enabled: true, allowed_hosts: ["bayline.example"], permission_note: "" } });
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
  expect(await page.evaluate(() => ({ horizontal: document.documentElement.scrollWidth > innerWidth, vertical: document.documentElement.scrollHeight > innerHeight }))).toEqual({ horizontal: false, vertical: false });
});

test("new-source find is read-only, reports failures, and requires a fresh preview after an address edit", async ({ page, context }) => {
  const { state, app } = await previewFixture(page, context); await catalog(page);
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Add a source", exact: true });
  await expect(editor.getByRole("button", { name: "Find", exact: true })).toBeDisabled();
  await editor.getByLabel("Website or feed address", { exact: true }).fill("https://new.fixture.example/feed");
  state.previewFailure = true;
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expectErrorMessage(editor.getByRole("alert"), "The feed could not be previewed. Check its address.");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  state.previewFailure = false;
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByRole("listitem")).toHaveCount(previewHosts.length);
  await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("Fictional source feed");
  await editor.getByLabel("Source name", { exact: true }).fill("My source name");
  await editor.getByLabel("Website or feed address", { exact: true }).fill("https://replacement.fixture.example/feed");
  await expect(editor.getByRole("listitem")).toHaveCount(0);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("My source name");
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("replacement.fixture.example, news.bayline.example, wire.fixture.example, photos.fixture.example");
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves).toHaveLength(1); expect(state.sourceSaves[0].fuller_evidence?.permission_note).toBe("");
  expect(state.previews[0]).toMatchObject({ kind: "" });
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]);
});

test("catalog bulk action reports each source and the default note uses versioned saves", async ({ page, context }) => {
  const { state, app } = await previewFixture(page, context); await catalog(page);
  const section = page.getByRole("region", { name: "Full articles", exact: true });
  await section.getByText("Default permission basis", { exact: true }).click();
  await expect(section.getByLabel("Default permission basis", { exact: true })).toHaveValue(defaultNote);
  await section.getByLabel("Default permission basis", { exact: true }).fill("Fictional owner-approved default permission.");
  state.conflict = true;
  await section.getByRole("button", { name: "Save default", exact: true }).click();
  await expect(section.getByRole("alert")).toContainText("changed in another window");
  await expect(section.getByRole("button", { name: "Save default", exact: true })).toBeDisabled();
  state.conflict = false;
  await section.getByRole("button", { name: "Reload saved default", exact: true }).click();
  await expect(section.getByLabel("Default permission basis", { exact: true })).toHaveValue(defaultNote);
  await section.getByLabel("Default permission basis", { exact: true }).fill("Fictional owner-approved default permission.");
  await section.getByRole("button", { name: "Save default", exact: true }).click();
  await expect(section.getByRole("status")).toHaveText("Default permission basis saved.");
  expect(state.settingsSaves.at(-1)).toMatchObject({ revision: 1, permission_note: "Fictional owner-approved default permission." });
  await section.getByRole("button", { name: "Use full articles for all catalog sources", exact: true }).click();
  const results = section.getByRole("list", { name: "Full article source results", exact: true });
  await expect(results.getByRole("listitem")).toHaveCount(4);
  await expect(results.getByRole("listitem").filter({ hasText: "Bayline Post" })).toContainText("Full articles on");
  await expect(results.getByRole("listitem").filter({ hasText: "Harbor Ledger" })).toContainText("Could not update: Full articles require public anonymous RSS.");
  await expect(results.getByRole("listitem").filter({ hasText: "Signal Desk" })).toContainText("Already on");
  expect(state.bulk).toBe(1); expect(state.previews).toEqual([]); expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]);
});

for (const previewFirst of [false, true]) test(`slow host defaults ${previewFirst ? "preserve the preview's suggestions" : "still save the source's recent article hosts"}`, async ({ page, context }) => {
  const { state } = await previewFixture(page, context);
  let release!: () => void; state.defaultsGate = new Promise<void>(resolve => { release = resolve; });
  try {
    await catalog(page); await page.getByRole("button", { name: "Edit Bayline Post source", exact: true }).click();
    const editor = page.getByRole("dialog", { name: "Bayline Post source", exact: true });
    await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
    await expect.poll(() => state.defaultsRequests).toBe(1);
    if (previewFirst) {
      await editor.getByRole("button", { name: "Preview", exact: true }).click();
      await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("bayline.example, news.bayline.example, wire.fixture.example, photos.fixture.example");
      release(); await expect.poll(() => state.defaultsReplies).toBe(1);
      await expect(editor.getByLabel("Permission basis", { exact: true })).toHaveAttribute("placeholder", defaultNote);
      await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("bayline.example, news.bayline.example, wire.fixture.example, photos.fixture.example");
    }
    await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
    expect(state.sourceSaves[0].fuller_evidence?.allowed_hosts).toEqual(previewFirst ? ["bayline.example", "news.bayline.example", "wire.fixture.example", "photos.fixture.example"] : []);
    expect(state.defaultsReplies).toBe(previewFirst ? 1 : 0);
  } finally { release(); }
});

test("source owners preview through their own route while admin preview remains forbidden", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, role: "listener" });
  let adminPreviewCalls = 0;
  await page.route("**/v1/admin/feed-preview", route => { adminPreviewCalls++; return route.fulfill({ status: 403, json: { error: "admin_required", message: "Only an administrator can use this operation." } }); });
  await page.goto("/"); await openSources(page);
  await page.getByRole("button", { name: "Edit Private fixture feed 1 source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Edit Private fixture feed 1", exact: true });
  await expect(editor.getByText("RSS feed", { exact: true })).toBeVisible();
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(editor.getByRole("region", { name: "Latest items", exact: true })).toContainText("Fictional latest article");
  await expect(page.getByRole("button", { name: "Use full articles for all catalog sources", exact: true })).toHaveCount(0);
  expect(adminPreviewCalls).toBe(0);
  expect(state.requests.filter(value => value.path === "/v1/sources/preview").map(value => value.body)).toEqual([{ url: "https://owned.fixture.example/feed-1.xml", kind: "rss" }]);
  expect(state.requests.some(value => /admin\/(feed-preview|full-article-defaults)/.test(value.path))).toBe(false);
  expect(await page.evaluate(async () => (await fetch("/v1/admin/feed-preview", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ url: "https://fixture.example/feed" }) })).status)).toBe(403);
  expect(adminPreviewCalls).toBe(1); noProduction(state);
});

for (const layout of layouts) test(`creator finds and selects RSS feeds on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page, { sourceUI: true, sourceRows: 1, theme: layout.theme });
  const calls: { url: string; kind: string }[] = [];
  await page.route("**/v1/sources/preview", route => {
    const body = route.request().postDataJSON(); calls.push(body);
    const selected = body.kind === "rss";
    return route.fulfill({ json: { kind: "rss", url: selected ? body.url : "https://publisher.fixture.example/news.xml", name: selected ? "Publisher research" : "Publisher news", alternatives: selected ? [] : [{ kind: "rss", url: "https://publisher.fixture.example/research.xml" }], items: [{ title: "A fictional research library opens", summary, summary_words: 25, url: "https://publisher.fixture.example/library", published_at: "2026-10-18T12:00:00Z", full_article_in_feed: false, full_article_words: 0, article_host_allowed: true }] } });
  });
  const capture = async (name: string) => {
    await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    if (process.env.FINALFM_SOURCE_CAPTURE_DIR) { await mkdir(process.env.FINALFM_SOURCE_CAPTURE_DIR, { recursive: true }); await page.screenshot({ path: join(process.env.FINALFM_SOURCE_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" }); }
  };
  await page.goto("/sources");
  await expect(page.getByRole("region", { name: "Your sources", exact: true })).toBeVisible();
  await capture("creator-sources");
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Add source", exact: true });
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await editor.getByLabel("Website or feed address", { exact: true }).fill("https://publisher.fixture.example/news");
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByLabel("Website or feed address", { exact: true })).toHaveValue("https://publisher.fixture.example/news.xml");
  await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("Publisher news");
  await expect(editor.getByText("RSS feed", { exact: true })).toBeVisible();
  await expect(editor.getByRole("time")).toHaveText("Oct 18, 2026");
  await capture("creator-source-find");
  await editor.getByRole("button", { name: "Use RSS feed https://publisher.fixture.example/research.xml", exact: true }).click();
  await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("Publisher research");
  await editor.getByLabel("Source name", { exact: true }).fill("My research source");
  await editor.getByLabel("Category tags", { exact: true }).fill("AI, Research");
  await editor.getByRole("button", { name: "Save source", exact: true }).click();
  await expect(editor).toHaveCount(0);
  await expect(page.getByRole("dialog", { name: "Choose topics for My research source", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  expect(calls).toEqual([{ url: "https://publisher.fixture.example/news", kind: "" }, { url: "https://publisher.fixture.example/research.xml", kind: "rss" }]);
  expect(state.sourceSaves[0]).toMatchObject({ kind: "rss", url: "https://publisher.fixture.example/research.xml", name: "My research source", categories: ["AI", "Research"] });
  await page.getByRole("button", { name: "Edit My research source source", exact: true }).click();
  await expect(page.getByRole("dialog").getByText("RSS feed", { exact: true })).toBeVisible();
  await capture("creator-source-edit");
  await page.getByRole("dialog").getByRole("button", { name: "Cancel", exact: true }).click();
  await openSources(page); await capture("creator-studio-sources");
  noProduction(state);
});

for (const failure of [{ code: "no_feed_found", status: 400, message: "No RSS or Atom feed was found at this address." }, { code: "preview_limit", status: 429, message: "Too many previews; try again in a few minutes." }]) test(`creator find explains ${failure.code} without enabling save`, async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await page.route("**/v1/sources/preview", route => route.fulfill({ status: failure.status, json: { error: failure.code, message: "Internal fixture diagnostic." } }));
  await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog"); await editor.getByLabel("Website or feed address", { exact: true }).fill("https://publisher.fixture.example/news");
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expectErrorMessage(editor.getByRole("alert"), failure.message);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await expect(editor.getByLabel("Website or feed address", { exact: true })).toHaveValue("https://publisher.fixture.example/news");
  expect(state.sourceSaves).toEqual([]); noProduction(state);
});

for (const layout of layouts) test(`admin source discovery fits ${layout.name}`, async ({ page, context }) => {
  await page.setViewportSize(layout);
  const { state, app } = await previewFixture(page, context, layout.theme); await catalog(page);
  const capture = async (name: string) => {
    await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
    if (process.env.FULLER_PREVIEW_CAPTURE_DIR) { await mkdir(process.env.FULLER_PREVIEW_CAPTURE_DIR, { recursive: true }); await page.screenshot({ path: join(process.env.FULLER_PREVIEW_CAPTURE_DIR, `${name}-${layout.name}.png`), animations: "disabled" }); }
  };
  await capture("admin-sources");
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Add a source", exact: true });
  await editor.getByLabel("Website or feed address", { exact: true }).fill("https://new.fixture.example/feed");
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByRole("region", { name: "Latest items", exact: true })).toBeVisible();
  await capture("admin-source-find");
  await editor.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.goto("/admin/pipeline");
  await page.getByText("Activity log", { exact: true }).click();
  await page.getByRole("log").getByRole("button", { name: /Source checked.*Harbor Ledger/ }).click();
  await expect(page.getByRole("dialog").getByRole("link", { name: "Source address", exact: true })).toBeVisible();
  await capture("admin-source-check");
  expect(state.sourceSaves).toEqual([]); expect(state.previews).toHaveLength(1);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});

test("restoring a previewed address cancels another address's in-flight discovery", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  let release!: () => void, started = false;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/sources/preview", async route => {
    const body = route.request().postDataJSON(), waiting = body.url.includes("second");
    if (waiting) { started = true; await gate; }
    return route.fulfill({ json: { kind: "rss", url: body.url, name: waiting ? "Second source" : "First source", items: [], alternatives: [] } });
  });
  try {
    await page.goto("/sources"); await page.getByRole("button", { name: "Add source", exact: true }).click();
    const editor = page.getByRole("dialog"), address = editor.getByLabel("Website or feed address", { exact: true });
    await address.fill("https://first.fixture.example/feed"); await editor.getByRole("button", { name: "Find", exact: true }).click();
    await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("First source");
    await address.fill("https://second.fixture.example/feed"); await editor.getByRole("button", { name: "Find", exact: true }).click();
    await expect.poll(() => started).toBe(true);
    const canceled = page.waitForEvent("requestfailed", { predicate: request => new URL(request.url()).pathname === "/v1/sources/preview", timeout: 7000 });
    await address.fill("https://first.fixture.example/feed"); await canceled; release();
    await expect(address).toHaveValue("https://first.fixture.example/feed");
    await expect(editor.getByLabel("Source name", { exact: true })).toHaveValue("First source");
    await expect(editor.getByRole("region", { name: "Latest items", exact: true })).toHaveCount(0);
    await expect(editor.getByRole("button", { name: "Find", exact: true })).toBeEnabled();
    await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
    expect(state.sourceSaves).toEqual([]); noProduction(state);
  } finally { release(); }
});
