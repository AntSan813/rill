import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fixture, noProduction } from "./fixtures/creator";
import { systemFixture } from "./fixtures/system-settings";
import { pipelineSnapshot, routePipeline } from "./fixtures/admin-pipeline";
import { BLUESKY_SEARCH_LIMIT, SOURCE_PUBLISHER_MAX_BYTES, type SourceCandidate, type SourceConfig, type SourceDiscovery, type SourcePreviewRequest } from "../src/lib/models";

// All accounts, posts and article text below are synthetic local fixtures.
const sourceName = "Fictional Research Desk";
const handle = "research.fixture.example";
const profileURL = "https://bsky.app/profile/did:plc:abcdefghijklmnopqrstuvwx";
const pastedURL = `https://bsky.app/profile/${handle}/post/fictional-one`;
const linkedURL = "https://research-news.fixture.example/report-one";
const publisher = "Fictional Research Publisher";
const longHandle = `research-${"long".repeat(12)}.${"long".repeat(12)}.fixture.example`;
const blueskyJourneyTimeoutMS = 120_000;
const screenshotDirectory = process.env.FINALFM_BLUESKY_CAPTURE_DIR || "/tmp/rill-fixes-20261013/bluesky-ui-shots";
const layouts = [
  { name: "desktop-light", width: 1440, height: 1000, theme: "light" },
  { name: "desktop-dark", width: 1440, height: 1000, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
] as const;
test.setTimeout(blueskyJourneyTimeoutMS);
test.use({ timezoneId: "UTC" });

const candidate = (index = 0): SourceCandidate => ({
  kind: "bluesky", url: index ? `https://bsky.app/profile/did:plc:${String.fromCharCode(97 + index).repeat(24)}` : profileURL,
  name: index === 1 ? "Fictional Research Desk" : index === 2 ? "Fictional Research Updates" : index === 3 ? "Fictional Research Archive" : sourceName,
  handle: index === 1 ? "impostor.fixture.example" : index === 2 ? "research-bot.fixture.example" : index === 3 ? longHandle : handle,
  description: "Fictional account description for a local connector preview, without third-party posts or images.", verified: index === 0, bot: index === 2,
});
const candidates = () => Array.from({ length: 4 }, (_, index) => candidate(index));
const profilePreview = (url = profileURL, items = true): SourceDiscovery => ({
  kind: "bluesky", url, name: sourceName, bluesky: { handle }, alternatives: [], allowed_hosts: ["research-news.fixture.example"],
  items: items ? [
    { title: "Fictional research library publishes a local example", url: `${url}/post/fictional-one`, linked_url: linkedURL, summary: "A fictional account introduces a local research library.\n\nLinked article (research-news.fixture.example): Fictional research library publishes a local example. Attributed local article card.", summary_words: 26, published_at: "2026-10-22T21:53:02Z", full_article_in_feed: false, full_article_words: 0, article_host_allowed: true },
    { title: "A fictional text post describes an evaluation", url: `${url}/post/fictional-two`, summary: "This fictional text-only post describes a local evaluation and has no linked article.", summary_words: 14, published_at: "2026-10-22T18:02:00Z", full_article_in_feed: false, full_article_words: 0, article_host_allowed: false },
  ] : [],
});

type LookupState = { searches: { kind: string; query: string }[]; previews: SourcePreviewRequest[] };
async function lookupFixture(page: Page, admin = false, values = candidates()) {
  const calls: LookupState = { searches: [], previews: [] };
  await page.route(admin ? "**/v1/admin/source-search" : "**/v1/sources/search", route => {
    const body = route.request().postDataJSON(); calls.searches.push(body);
    const found = body.query.startsWith("@") || body.query === handle || body.query.startsWith("https://bsky.app/") ? [values[0]] : values;
    return route.fulfill({ json: { candidates: found } });
  });
  await page.route(admin ? "**/v1/admin/feed-preview" : "**/v1/sources/preview", route => {
    const body: SourcePreviewRequest = route.request().postDataJSON(); calls.previews.push(body);
    const account = values.find(value => value.url === body.url) || values[0];
    const preview = { ...profilePreview(account.url), name: account.name, bluesky: { handle: account.handle } };
    if (!admin) delete preview.allowed_hosts; // Creator wire derives suggestions from linked_url.
    return route.fulfill({ json: preview });
  });
  return calls;
}

async function openCreatorEditor(page: Page) {
  await page.goto("/sources");
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  return page.getByRole("dialog", { name: "Add source", exact: true });
}
async function findAccounts(editor: Locator, query = "research desk") {
  await editor.getByRole("tab", { name: "Bluesky", exact: true }).click();
  await editor.getByLabel("Bluesky name or handle", { exact: true }).fill(query);
  await editor.getByRole("button", { name: "Find", exact: true }).click();
}
async function chooseRealAccount(editor: Locator) {
  await editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true }).getByRole("radio", { name: new RegExp(`@${handle.replaceAll(".", "\\.")}`) }).check();
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true })).toBeVisible();
}
async function capture(page: Page, name: string, layout: typeof layouts[number]) {
  await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 });
  const dialog = page.getByRole("dialog");
  if (await dialog.count()) expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
  await mkdir(screenshotDirectory, { recursive: true });
  await page.screenshot({ path: join(screenshotDirectory, `${name}-${layout.name}.png`), animations: "disabled" });
}
async function expectCandidateIdentity(editor: Locator) {
  const group = editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true });
  await expect(group.getByRole("radio")).toHaveCount(4);
  for (const value of candidates()) {
    const address = group.getByText(`@${value.handle}`, { exact: true });
    await expect(address).toBeVisible();
    // Every rendered line of a long address stays inside the viewport.
    expect(await address.evaluate(element => {
      const range = document.createRange(); range.selectNodeContents(element);
      return [...range.getClientRects()].every(rect => rect.left >= 0 && rect.right <= innerWidth);
    })).toBe(true);
  }
  await expect(group.getByLabel("Verified", { exact: true })).toHaveCount(1);
  await expect(group.getByText("Bot", { exact: true })).toHaveCount(1);
  const real = group.getByRole("radio", { name: new RegExp(`@${handle.replaceAll(".", "\\.")}`) });
  const impostor = group.getByRole("radio", { name: /@impostor\.fixture\.example/ });
  await expect(real).toBeVisible(); await expect(impostor).toBeVisible();
  await expect(real.locator("..").getByLabel("Verified", { exact: true })).toBeVisible();
  await expect(impostor.locator("..").getByLabel("Verified", { exact: true })).toHaveCount(0);
}
async function expectPostPreview(editor: Locator) {
  const posts = editor.getByRole("region", { name: "Latest posts", exact: true });
  await expect(posts).toContainText(`@${handle}`);
  await expect(posts).toContainText("Rill reads this account's own posts and quote posts.");
  await expect(posts).toContainText("It skips reposts and replies.");
  await expect(posts.getByRole("time").first()).toHaveAttribute("datetime", "2026-10-22T21:53:02Z");
  await expect(posts.getByRole("time").first()).toContainText(/\d{1,2}:53/);
  await expect(posts.getByText("Links to research-news.fixture.example", { exact: true })).toHaveCount(1);
  await expect(posts).toContainText("This fictional text-only post");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
}
async function expectReadOnlyProfile(editor: Locator) {
  await expect(editor.locator(".source-preview-kind")).toContainText("Bluesky account");
  await expect(editor.getByRole("link", { name: "Open on Bluesky", exact: true })).toHaveAttribute("href", profileURL);
  await expect(editor.getByRole("tab", { name: "Bluesky", exact: true })).toHaveCount(0);
  const address = editor.getByLabel("Source address", { exact: true });
  await expect(address).toHaveValue(`@${handle}`);
  await expect(address).not.toBeEditable();
}

for (const view of ["candidates", "preview", "card", "editor"] as const) test(`Bluesky bidi isolation protects the handle in ${view}`, async ({ page }) => {
  const hostileName = `${sourceName}\u202e`;
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  Object.assign(state.sourceRows.find(value => value.owned)!, { kind: "bluesky", name: hostileName, url: profileURL, bluesky: { handle } });
  await lookupFixture(page, false, [{ ...candidate(), name: hostileName }, candidate(1)]);
  await page.setViewportSize(layouts[0]);
  let name: Locator, address: Locator;
  if (view === "card" || view === "editor") {
    await page.goto("/sources");
    const card = page.getByRole("article", { name: hostileName, exact: true });
    if (view === "card") {
      name = card.locator("h3 > bdi"); address = card.locator(".source-card-kind bdi[dir=ltr]");
    } else {
      await card.getByRole("button", { name: `Edit ${hostileName} source`, exact: true }).click();
      const editor = page.getByRole("dialog", { name: `Edit ${hostileName}`, exact: true });
      name = editor.getByRole("heading", { name: `Edit ${hostileName}`, exact: true }).locator("bdi");
      await expect(editor.getByLabel("Source address", { exact: true })).toHaveValue(`@${handle}`);
      await expect(editor.getByLabel("Source address", { exact: true })).toHaveAttribute("dir", "ltr");
      await editor.getByRole("button", { name: "Preview", exact: true }).click();
      address = editor.locator(".source-discovery-heading bdi[dir=ltr]");
    }
  } else {
    const editor = await openCreatorEditor(page); await findAccounts(editor);
    if (view === "candidates") {
      const account = editor.locator(".source-candidate").first();
      name = account.locator(".source-candidate-name > bdi"); address = account.locator(".source-candidate-handle bdi[dir=ltr]");
    } else {
      await chooseRealAccount(editor);
      name = editor.locator(".source-discovery-heading strong > bdi").first(); address = editor.locator(".source-discovery-heading bdi[dir=ltr]");
    }
  }
  await expect(name).toHaveJSProperty("textContent", hostileName);
  await expect(name).toHaveCSS("unicode-bidi", "isolate");
  await expect(address).toHaveText(`@${handle}`);
  await expect(address).toHaveCSS("unicode-bidi", "isolate");
  await expect(address).toHaveCSS("direction", "ltr");
  await capture(page, `bluesky-bidi-${view}`, layouts[0]); noProduction(state);
});

test("Bluesky candidate radios announce Verified and Bot flags", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  const both = { ...candidate(4), name: "Fictional Verified Bot", handle: "verified-bot.fixture.example", verified: true, bot: true };
  await lookupFixture(page, false, [...candidates(), both]);
  const editor = await openCreatorEditor(page); await findAccounts(editor);
  const radios = editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true }).getByRole("radio");
  await expect(radios.nth(0)).toHaveAccessibleName(`${sourceName} @${handle} Verified`);
  await expect(radios.nth(1)).toHaveAccessibleName(`${candidate(1).name} @${candidate(1).handle}`);
  await expect(radios.nth(2)).toHaveAccessibleName(`${candidate(2).name} @${candidate(2).handle} Bot`);
  await expect(radios.nth(4)).toHaveAccessibleName(`${both.name} @${both.handle} Verified Bot`);
  noProduction(state);
});

test("Bluesky switching accounts keeps the radio, preview and saved DID in sync", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  const calls = await lookupFixture(page);
  const editor = await openCreatorEditor(page); await findAccounts(editor); await chooseRealAccount(editor);
  const other = candidate(1);
  const radio = editor.getByRole("radio", { name: /@impostor\.fixture\.example/ });
  await radio.check();
  const posts = editor.getByRole("region", { name: "Latest posts", exact: true });
  await expect(posts).toContainText(`@${other.handle}`);
  await expect(radio).toBeChecked();
  await expect(editor.getByRole("radio", { name: /@research\.fixture\.example/ })).not.toBeChecked();
  // The previous account must never become an RSS alternative to this account.
  await expect(editor.locator(".source-preview-alternatives")).toHaveCount(0);
  await expect(editor.getByRole("button", { name: /Use RSS feed|Follow the page instead/ })).toHaveCount(0);
  await editor.getByRole("button", { name: "Save source", exact: true }).click();
  await expect(editor).toHaveCount(0);
  expect(calls.previews.map(value => value.url)).toEqual([profileURL, other.url]);
  expect(state.sourceSaves).toHaveLength(1);
  expect(state.sourceSaves[0]).toMatchObject({ kind: "bluesky", url: other.url, bluesky: { handle: other.handle } });
  noProduction(state);
});

for (const layout of layouts) test(`creator searches, previews and saves a Bluesky account on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page, { sourceUI: true, theme: layout.theme });
  const calls = await lookupFixture(page);
  const editor = await openCreatorEditor(page);
  await findAccounts(editor);
  await expectCandidateIdentity(editor);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await capture(page, "creator-bluesky-candidates", layout);
  await chooseRealAccount(editor); await expectPostPreview(editor);
  await editor.getByRole("heading", { name: "Latest posts", exact: true }).evaluate(element => { const body = element.closest<HTMLElement>(".admin-dialog-body")!; body.scrollTop += element.getBoundingClientRect().top - body.getBoundingClientRect().top; });
  await capture(page, "creator-bluesky-posts", layout);
  await editor.getByLabel("Publisher identity (optional)", { exact: true }).fill(publisher);
  await expect(editor.getByLabel("Publisher identity (optional)", { exact: true })).toHaveAttribute("maxlength", String(SOURCE_PUBLISHER_MAX_BYTES));
  await editor.getByLabel("Category tags", { exact: true }).fill("AI, Research");
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("research-news.fixture.example");
  await capture(page, "creator-bluesky-preview", layout);
  await editor.getByRole("button", { name: "Save source", exact: true }).click();
  await expect(editor).toHaveCount(0);
  const topics = page.getByRole("dialog", { name: `Choose topics for ${sourceName}`, exact: true });
  await expect(topics).toBeVisible();
  expect(calls.searches).toEqual([{ kind: "bluesky", query: "research desk" }]);
  expect(calls.previews).toEqual([{ url: profileURL, kind: "bluesky" }]);
  expect(state.sourceSaves[0]).toMatchObject({ kind: "bluesky", url: profileURL, bluesky: { handle }, publisher, access: "public", categories: ["AI", "Research"], fuller_evidence: { enabled: true, allowed_hosts: ["research-news.fixture.example"] } });
  expect(state.sourceSaves[0]).not.toHaveProperty("website");
  await topics.getByRole("checkbox", { name: "AI", exact: true }).check();
  await expect(topics.getByRole("spinbutton")).toHaveAttribute("min", "15");
  await capture(page, "creator-bluesky-topics", layout);
  await topics.getByRole("button", { name: "Save connections", exact: true }).click();
  await expect(topics).toHaveCount(0);
  const card = page.getByRole("article", { name: sourceName, exact: true });
  await expect(card.getByText("Bluesky", { exact: true })).toBeVisible();
  await expect(card.getByText(`@${handle}`, { exact: true })).toBeVisible();
  await card.scrollIntoViewIfNeeded(); await capture(page, "creator-bluesky-card", layout);
  await card.getByRole("button", { name: `Edit ${sourceName} source`, exact: true }).click();
  const editing = page.getByRole("dialog", { name: `Edit ${sourceName}`, exact: true });
  await expectReadOnlyProfile(editing);
  await expect(editing.getByLabel("Publisher identity (optional)", { exact: true })).toHaveValue(publisher);
  await editing.getByRole("button", { name: "Preview", exact: true }).click();
  await expectPostPreview(editing); await capture(page, "creator-bluesky-editor", layout);
  noProduction(state);
});

for (const query of [`@${handle}`, handle, `https://bsky.app/profile/${handle}`]) test(`explicit Bluesky account ${query} previews without a candidate list`, async ({ page }) => {
  const state = await fixture(page, { sourceUI: true }); const calls = await lookupFixture(page);
  const editor = await openCreatorEditor(page); await findAccounts(editor, query);
  await expectPostPreview(editor);
  await expect(editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true })).toHaveCount(0);
  expect(calls.searches).toEqual([{ kind: "bluesky", query }]);
  expect(calls.previews).toEqual([{ kind: "bluesky", url: profileURL }]); noProduction(state);
});

for (const layout of layouts) test(`a pasted bsky.app link finds the Bluesky kind from Website on ${layout.name}`, async ({ page }) => {
  await page.setViewportSize(layout);
  const state = await fixture(page, { sourceUI: true, theme: layout.theme }); const calls = await lookupFixture(page);
  const editor = await openCreatorEditor(page);
  await expect(editor.getByRole("tab", { name: "Website or feed", exact: true })).toHaveAttribute("aria-selected", "true");
  await editor.getByLabel("Website or feed address", { exact: true }).fill(pastedURL);
  await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expectPostPreview(editor);
  await expect(editor.getByRole("tab", { name: "Bluesky", exact: true })).toHaveAttribute("aria-selected", "true");
  expect(calls.searches).toEqual([]); expect(calls.previews).toEqual([{ kind: "", url: pastedURL }]);
  await capture(page, "creator-bluesky-pasted-link", layout); noProduction(state);
});

test("the Website input points an @handle to the Bluesky tab", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true }); const calls = await lookupFixture(page);
  const editor = await openCreatorEditor(page);
  await editor.getByLabel("Website or feed address", { exact: true }).fill(`@${handle}`);
  await expect(editor.getByText("For a Bluesky account, use the Bluesky tab.", { exact: true })).toBeVisible();
  expect(calls.searches).toEqual([]); expect(calls.previews).toEqual([]); noProduction(state);
});

for (const failure of [
  { code: "account_unavailable", status: 400, text: "The account limits who can see its posts" },
  { code: "account_not_found", status: 400, text: "The Bluesky account wasn't found" },
  { code: "rate_limited", status: 400, text: "Bluesky asked Rill to slow down; it will try again shortly" },
  { code: "invalid_response", status: 400, text: "Bluesky sent a response Rill couldn't read" },
  { code: "preview_limit", status: 429, text: "Too many previews; try again in a few minutes." },
]) test(`Bluesky find explains ${failure.code} without internal diagnostics`, async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await page.route("**/v1/sources/search", route => route.fulfill({ status: failure.status, json: { error: failure.code, message: "Internal fixture diagnostic; never display this body." } }));
  const editor = await openCreatorEditor(page); await findAccounts(editor);
  await expect(editor.getByRole("alert")).toContainText(failure.text);
  await expect(editor.getByRole("alert")).not.toContainText("Internal fixture diagnostic");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled(); noProduction(state);
});

test("Bluesky find explains no candidates and an empty account can still be saved", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  let emptySearch = true;
  await page.route("**/v1/sources/search", route => route.fulfill({ json: { candidates: emptySearch ? [] : [candidate()] } }));
  await page.route("**/v1/sources/preview", route => route.fulfill({ json: profilePreview(profileURL, false) }));
  const editor = await openCreatorEditor(page); await findAccounts(editor);
  await expect(editor.getByText("No Bluesky accounts match. Try their handle, like @name.bsky.social.", { exact: true })).toBeVisible();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  emptySearch = false;
  await editor.getByLabel("Bluesky name or handle", { exact: true }).fill(`@${handle}`); await editor.getByRole("button", { name: "Find", exact: true }).click();
  await expect(editor.getByText("This account hasn't posted yet.", { exact: true })).toBeVisible();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await editor.getByRole("button", { name: "Save source", exact: true }).click();
  await expect(page.getByRole("dialog", { name: `Choose topics for ${sourceName}`, exact: true })).toBeVisible();
  expect(state.sourceSaves[0]).toMatchObject({ kind: "bluesky", url: profileURL, bluesky: { handle } }); noProduction(state);
});

test("the named Bluesky search bound fits an eight-account result", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await lookupFixture(page, false, Array.from({ length: BLUESKY_SEARCH_LIMIT }, (_, index) => ({ ...candidate(index), handle: `account-${index}.fixture.example` })));
  const editor = await openCreatorEditor(page); await findAccounts(editor);
  await expect(editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true }).getByRole("radio")).toHaveCount(BLUESKY_SEARCH_LIMIT);
  noProduction(state);
});

test("editing a query and switching tabs discard late Bluesky search results", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  let releaseFirst!: () => void, releaseSecond!: () => void, pending = 0, replied = 0;
  const first = new Promise<void>(resolve => { releaseFirst = resolve; }), second = new Promise<void>(resolve => { releaseSecond = resolve; });
  await page.route("**/v1/sources/search", async route => {
    const body = route.request().postDataJSON();
    if (body.query === "old search") { pending++; await first; }
    if (body.query === "later search") { pending++; await second; }
    await route.fulfill({ json: { candidates: candidates() } }); replied++;
  });
  try {
    const editor = await openCreatorEditor(page); await findAccounts(editor, "old search");
    await expect.poll(() => pending).toBe(1);
    await editor.getByLabel("Bluesky name or handle", { exact: true }).fill("current search"); releaseFirst();
    await expect.poll(() => replied).toBe(1);
    await expect(editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true })).toHaveCount(0);
    await expect(editor.getByRole("button", { name: "Find", exact: true })).toBeEnabled();
    await editor.getByRole("button", { name: "Find", exact: true }).click();
    await expect(editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true }).getByRole("radio")).toHaveCount(4);
    await editor.getByLabel("Bluesky name or handle", { exact: true }).fill("later search"); await editor.getByRole("button", { name: "Find", exact: true }).click();
    await expect.poll(() => pending).toBe(2);
    await editor.getByRole("tab", { name: "Website or feed", exact: true }).click(); releaseSecond();
    await expect.poll(() => replied).toBe(3);
    await expect(editor.getByLabel("Website or feed address", { exact: true })).toBeVisible();
    await expect(editor.getByRole("radiogroup", { name: "Bluesky accounts", exact: true })).toHaveCount(0);
    await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled(); noProduction(state);
  } finally { releaseFirst(); releaseSecond(); }
});

test("a late account preview cannot enable saving a changed query", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true });
  await page.route("**/v1/sources/search", route => route.fulfill({ json: { candidates: [candidate()] } }));
  let release!: () => void, pending = false, replied = false;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/v1/sources/preview", async route => { pending = true; await gate; await route.fulfill({ json: profilePreview() }); replied = true; });
  try {
    const editor = await openCreatorEditor(page); await findAccounts(editor, `@${handle}`);
    await expect.poll(() => pending).toBe(true);
    await editor.getByLabel("Bluesky name or handle", { exact: true }).fill("different account"); release();
    await expect.poll(() => replied).toBe(true);
    await expect(editor.getByRole("button", { name: "Find", exact: true })).toBeEnabled();
    await expect(editor.getByRole("region", { name: "Latest posts", exact: true })).toHaveCount(0);
    await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled(); noProduction(state);
  } finally { release(); }
});

test("an existing publisher override persists on edit and explicit empty resets it", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  Object.assign(state.sourceRows.find(value => value.owned)!, { kind: "bluesky", name: sourceName, url: profileURL, bluesky: { handle }, publisher });
  await page.goto("/sources"); await page.getByRole("button", { name: `Edit ${sourceName} source`, exact: true }).click();
  const editor = page.getByRole("dialog", { name: `Edit ${sourceName}`, exact: true });
  await expectReadOnlyProfile(editor);
  await expect(editor.getByLabel("Publisher identity (optional)", { exact: true })).toHaveValue(publisher);
  await editor.getByLabel("Source name", { exact: true }).fill(`${sourceName} renamed`);
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ name: `${sourceName} renamed`, publisher });
  await page.getByRole("button", { name: `Edit ${sourceName} renamed source`, exact: true }).click();
  const reopened = page.getByRole("dialog", { name: `Edit ${sourceName} renamed`, exact: true });
  await reopened.getByLabel("Publisher identity (optional)", { exact: true }).fill("");
  await reopened.getByRole("button", { name: "Save source", exact: true }).click(); await expect(reopened).toHaveCount(0);
  expect(state.sourceSaves[1]).toMatchObject({ publisher: "", kind: "bluesky", bluesky: { handle } }); noProduction(state);
});

for (const layout of layouts) test(`admin finds and edits a Bluesky source with linked-article permission on ${layout.name}`, async ({ page, context }) => {
  await page.setViewportSize(layout);
  const app = await systemFixture(context, { generated: false, theme: layout.theme }); await routePipeline(page, "healthy");
  const sources: SourceConfig[] = [];
  const saves: SourceConfig[] = [];
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: { ...pipelineSnapshot("healthy"), sources } }));
  await page.route("**/v1/admin/sources/capture-stats", route => route.fulfill({ json: { from: "2026-10-01T00:00:00Z", sources: [] } }));
  await page.route("**/v1/admin/settings/fuller-evidence", route => route.fulfill({ json: { revision: 1, permission_note: "Fictional article permission for local fixtures." } }));
  await page.route("**/v1/admin/full-article-defaults", route => route.fulfill({ json: { allowed_hosts: ["research-news.fixture.example"], permission_note: "" } }));
  const calls = await lookupFixture(page, true);
  await page.route(/\/v1\/admin\/sources(?:\/bluesky-fixture)?$/, route => {
    const body: SourceConfig = route.request().postDataJSON(); saves.push(body);
    const current = sources.find(value => value.id === "bluesky-fixture");
    const saved: SourceConfig = { ...body, id: "bluesky-fixture", version: (current?.version || 0) + 1 };
    if (current) Object.assign(current, saved); else sources.push(saved);
    return route.fulfill({ json: saved });
  });
  await page.goto("/admin/sources"); await page.getByRole("tab", { name: /^Sources/ }).click();
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "Add a source", exact: true });
  await findAccounts(editor); await expectCandidateIdentity(editor); await capture(page, "admin-bluesky-candidates", layout);
  await chooseRealAccount(editor); await expectPostPreview(editor);
  await editor.getByRole("heading", { name: "Latest posts", exact: true }).evaluate(element => { const body = element.closest<HTMLElement>(".admin-dialog-body")!; body.scrollTop += element.getBoundingClientRect().top - body.getBoundingClientRect().top; });
  await capture(page, "admin-bluesky-posts", layout);
  const firstPost = editor.getByRole("region", { name: "Latest posts", exact: true }).getByRole("article").first();
  await expect(firstPost.getByText("Article host allowed", { exact: true })).toBeVisible();
  await expect(firstPost.getByText("Article host not allowed", { exact: true })).toHaveCount(0);
  await expect(editor.getByRole("combobox", { name: "Access designation", exact: true })).toBeDisabled();
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("research-news.fixture.example");
  await editor.getByLabel("Publisher identity (optional)", { exact: true }).fill(publisher);
  await capture(page, "admin-bluesky-preview", layout);
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(calls.searches).toEqual([{ kind: "bluesky", query: "research desk" }]);
  expect(calls.previews[0]).toEqual({ kind: "bluesky", url: profileURL, allowed_hosts: [] });
  expect(saves[0]).toMatchObject({ kind: "bluesky", url: profileURL, bluesky: { handle }, publisher, access: "public", fuller_evidence: { enabled: true, allowed_hosts: ["research-news.fixture.example"] } });
  const card = page.locator(".catalog-card").filter({ has: page.getByRole("heading", { name: sourceName, exact: true }) });
  await expect(card.getByText("Bluesky", { exact: true })).toBeVisible(); await card.scrollIntoViewIfNeeded(); await capture(page, "admin-bluesky-card", layout);
  await card.getByRole("button", { name: `Edit ${sourceName} source`, exact: true }).click();
  const editing = page.getByRole("dialog", { name: `${sourceName} source`, exact: true });
  await expectReadOnlyProfile(editing);
  await expect(editing.getByLabel("Publisher identity (optional)", { exact: true })).toHaveValue(publisher);
  await editing.getByRole("button", { name: "Preview", exact: true }).click(); await expectPostPreview(editing);
  await expect(editing.getByRole("region", { name: "Latest posts", exact: true }).getByRole("article").first().getByText("Article host allowed", { exact: true })).toBeVisible();
  await capture(page, "admin-bluesky-editor", layout);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});

test("creator Full article suggestions treat www and root article links as one site", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true }); await lookupFixture(page);
  await page.route("**/v1/sources/preview", route => {
    const preview = profilePreview(); delete preview.allowed_hosts;
    preview.items[0].linked_url = "https://www.research-news.fixture.example/report-one";
    preview.items[1].linked_url = "https://research-news.fixture.example/report-two";
    return route.fulfill({ json: preview });
  });
  const editor = await openCreatorEditor(page); await findAccounts(editor, `@${handle}`);
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true })).toBeVisible();
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("research-news.fixture.example");
  noProduction(state);
});

test("admin Full article permission accepts root and subdomain links for a www site", async ({ page, context }) => {
  const app = await systemFixture(context, { generated: false }); await routePipeline(page, "healthy");
  const source: SourceConfig = { id: "bluesky-host-fixture", version: 1, name: sourceName, kind: "bluesky", url: profileURL, bluesky: { handle }, categories: ["Research"], access: "public", enabled: true, fuller_evidence: { enabled: true, allowed_hosts: ["www.research-news.fixture.example"], permission_note: "Fictional local permission." } };
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: { ...pipelineSnapshot("healthy"), sources: [source] } }));
  await page.route("**/v1/admin/sources/capture-stats", route => route.fulfill({ json: { from: "2026-10-01T00:00:00Z", sources: [] } }));
  await page.route("**/v1/admin/settings/fuller-evidence", route => route.fulfill({ json: { revision: 1, permission_note: "Fictional local permission." } }));
  await page.route("**/v1/admin/full-article-defaults", route => route.fulfill({ json: { allowed_hosts: ["research-news.fixture.example"], permission_note: "" } }));
  await page.route("**/v1/admin/feed-preview", route => {
    const preview = profilePreview();
    preview.items[1].linked_url = "https://archive.research-news.fixture.example/report-two";
    return route.fulfill({ json: preview });
  });
  await page.goto("/admin/sources"); await page.getByRole("tab", { name: /^Sources/ }).click();
  await page.getByRole("button", { name: `Edit ${sourceName} source`, exact: true }).click();
  const editor = page.getByRole("dialog", { name: `${sourceName} source`, exact: true });
  await editor.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true }).getByText("Article host allowed", { exact: true })).toHaveCount(2);
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true }).getByText("Article host not allowed", { exact: true })).toHaveCount(0);
  // A site whose own name is www must not authorize the entire DNS suffix.
  await editor.getByLabel("Permitted article hosts", { exact: true }).fill("www.example");
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true }).getByText("Article host allowed", { exact: true })).toHaveCount(0);
  await expect(editor.getByRole("region", { name: "Latest posts", exact: true }).getByText("Article host not allowed", { exact: true })).toHaveCount(2);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});

test("publisher identity enforces its UTF-8 byte limit", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true, sourceRows: 1 });
  Object.assign(state.sourceRows.find(value => value.owned)!, { kind: "bluesky", name: sourceName, url: profileURL, bluesky: { handle } });
  await page.goto("/sources"); await page.getByRole("button", { name: `Edit ${sourceName} source`, exact: true }).click();
  const editor = page.getByRole("dialog", { name: `Edit ${sourceName}`, exact: true });
  const identity = editor.getByLabel("Publisher identity (optional)", { exact: true });
  await identity.fill("é".repeat(SOURCE_PUBLISHER_MAX_BYTES / 2 + 1));
  await expect(identity).toHaveAttribute("aria-invalid", "true");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  const valid = "é".repeat(SOURCE_PUBLISHER_MAX_BYTES / 2);
  await identity.fill(valid);
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ publisher: valid }); noProduction(state);
});

test("an empty Bluesky account needs an explicit site before enabling Full article", async ({ page }) => {
  const state = await fixture(page, { sourceUI: true }); await lookupFixture(page);
  await page.route("**/v1/sources/preview", route => {
    const preview = profilePreview(profileURL, false); delete preview.allowed_hosts;
    return route.fulfill({ json: preview });
  });
  const editor = await openCreatorEditor(page); await findAccounts(editor, `@${handle}`);
  await expect(editor.getByText("This account hasn't posted yet.", { exact: true })).toBeVisible();
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await editor.getByRole("switch", { name: "Use full articles", exact: true }).check();
  await expect(editor.getByLabel("Permitted article hosts", { exact: true })).toHaveValue("");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeDisabled();
  await editor.getByLabel("Permitted article hosts", { exact: true }).fill("research-news.fixture.example");
  await expect(editor.getByRole("button", { name: "Save source", exact: true })).toBeEnabled();
  await editor.getByRole("button", { name: "Save source", exact: true }).click(); await expect(editor).toHaveCount(0);
  expect(state.sourceSaves[0]).toMatchObject({ fuller_evidence: { enabled: true, allowed_hosts: ["research-news.fixture.example"] } }); noProduction(state);
});
