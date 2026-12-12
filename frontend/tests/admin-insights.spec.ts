import { expect, test, type Page } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { systemFixture } from "./fixtures/system-settings";
import { routePipeline } from "./fixtures/admin-pipeline";
import { insightCatalog, insightRecords, insightsResponse, routeInsights, type InsightFixtureOptions } from "./fixtures/insights";

// The real lazy Admin route crosses the full development-module graph on a
// loaded local VM. Keep interaction assertions short after that initial mount.
test.setTimeout(120_000);

const views = [
  ["overview", "Overview", "The period at a glance"],
  ["listening", "Listening", "How people are listening"],
  ["pipeline", "Pipeline", "From reporting to listening"],
  ["cost", "Cost", "What it costs to be heard"],
  ["feedback", "Feedback", "What listeners are telling us"],
] as const;

async function open(page: Page, view = "overview", options: InsightFixtureOptions = {}) {
  const app = await systemFixture(page.context());
  page.on("pageerror", error => app.errors.push(error.message));
  await routePipeline(page, "healthy");
  const insights = await routeInsights(page, options);
  await page.goto(`/admin/insights?view=${view}`);
  await expect(page.getByRole("region", { name: "System analytics", exact: true })).toBeVisible({ timeout: 30_000 });
  return { app, insights };
}

function readOnly(state: Awaited<ReturnType<typeof open>>) {
  expect(state.insights.calls.every(call => call.method === "GET")).toBe(true);
  expect(state.app.prepares).toEqual([]);
  expect(state.app.renders).toEqual([]);
  expect(state.app.errors).toEqual([]);
}

test("Overview renders catalog cards, raw ratio counts, small samples and genuine drill-down links", async ({ page }) => {
  const state = await open(page);
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await expect(panel.getByTestId("system-listeners")).toHaveText("3");
  await expect(panel.getByTestId("metric-play_completion")).toContainText("16 of 22");
  await expect(panel.getByText(/Small sample/i).first()).toBeVisible();
  await expect(panel).toContainText(/incomplete/i);
  await expect(panel).toContainText(/UTC/);
  await expect(panel).not.toContainText(/\bpp\b/);
  await expect(panel.getByRole("tablist", { name: "Insights views", exact: true }).getByRole("tab")).toHaveText(["Overview", "Listening", "Pipeline", "Cost", "Feedback"]);
  await expect(panel.getByRole("tab", { name: "Reliability", exact: true })).toHaveCount(0);
  await expect(panel.getByRole("tab", { name: "Findings", exact: true })).toHaveCount(0);
  const metric = panel.getByTestId("metric-operations_failed");
  await metric.getByRole("link").first().click();
  await expect(panel.getByRole("heading", { name: "Failed operations", exact: true })).toBeVisible();
  await expect(panel).toContainText(insightCatalog.find(item => item.id === "operations_failed")!.definition);
  const story = panel.getByRole("link", { name: /story|pipeline/i }).first();
  await expect(story).toHaveAttribute("href", /\/admin\/pipeline\?/);
  readOnly(state);
});

test("shared controls send bounded equal-period queries and persist through tabs, records and browser Back", async ({ page }) => {
  const state = await open(page);
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  await expect(page).toHaveURL(/range=28/);
  await panel.getByLabel("Station", { exact: true }).selectOption({ label: "The AI Signal" });
  await expect(page).toHaveURL(/station=ai-tech/);
  await panel.getByLabel("Cohort", { exact: true }).selectOption({ label: "Include owner and QA" });
  await expect(page).toHaveURL(/cohort=all/);
  await panel.getByRole("switch", { name: "Compare with previous period", exact: true }).click();
  await expect(panel.getByRole("switch", { name: "Compare with previous period", exact: true })).not.toBeChecked();
  await panel.getByRole("tab", { name: "Listening", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "How people are listening", exact: true })).toBeVisible();
  await expect.poll(() => state.insights.calls.filter(call => call.path.endsWith("/metrics")).some(call => {
    const query = new URLSearchParams(call.query);
    return query.get("station") === "ai-tech" && query.get("cohort") === "all" && query.get("compare") === "none" && Date.parse(query.get("to")!) - Date.parse(query.get("from")!) >= 27 * 86400000;
  })).toBe(true);
  await panel.getByRole("tab", { name: "Overview", exact: true }).click();
  await panel.getByTestId("metric-plays").getByRole("link").first().click();
  await expect(panel.getByRole("heading", { name: "Plays", exact: true })).toBeVisible();
  await expect(panel).toContainText("Listener 1");
  await expect(panel).not.toContainText("listener-a");
  await expect(panel.getByLabel("Range", { exact: true })).toHaveValue(/28/);
  await expect(panel.getByLabel("Station", { exact: true })).toHaveValue("ai-tech");
  await page.goBack();
  await expect(panel.getByRole("heading", { name: "The period at a glance", exact: true })).toBeVisible();
  await expect(panel.getByLabel("Cohort", { exact: true })).toHaveValue("all");
  await expect(panel.getByRole("switch", { name: "Compare with previous period", exact: true })).not.toBeChecked();
  readOnly(state);
});

test("custom ranges validate before loading and apply exact requested boundaries", async ({ page }) => {
  const state = await open(page);
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "Custom" });
  await panel.getByLabel("From", { exact: true }).fill("2026-10-01");
  await panel.getByLabel("To", { exact: true }).fill("2026-10-07");
  await panel.getByRole("button", { name: "Apply range", exact: true }).click();
  await expect.poll(() => state.insights.calls.filter(call => call.path.endsWith("/metrics")).some(call => {
    const query = new URLSearchParams(call.query);
    return query.get("from") === "2026-10-01T00:00:00.000Z" && query.get("to") === "2026-10-08T00:00:00.000Z";
  })).toBe(true);
  await panel.getByLabel("From", { exact: true }).fill("2026-10-10");
  await panel.getByLabel("To", { exact: true }).fill("2026-10-01");
  const before = state.insights.calls.length;
  await panel.getByRole("button", { name: "Apply range", exact: true }).click();
  await expect(panel.getByRole("alert")).toBeVisible();
  expect(state.insights.calls.length).toBe(before);
  await panel.getByLabel("From", { exact: true }).fill("2026-10-08");
  await panel.getByLabel("To", { exact: true }).fill("2026-10-14");
  await panel.getByRole("button", { name: "Apply range", exact: true }).click();
  await expect(page).toHaveURL(/from=2026-10-08/);
  await expect.poll(() => state.insights.calls.filter(call => call.path.endsWith("/metrics")).some(call => new URLSearchParams(call.query).get("from") === "2026-10-08T00:00:00.000Z")).toBe(true);
  await page.goBack();
  await expect(panel.getByLabel("From", { exact: true })).toHaveValue("2026-10-01");
  await expect(panel.getByLabel("To", { exact: true })).toHaveValue("2026-10-07");
  readOnly(state);
});

test("Listening exposes daily values, local bands, session samples, real coverage and all experience breakdowns", async ({ page }) => {
  const state = await open(page, "listening");
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  for (const heading of ["Minutes and listeners per day", "Time of day", "Session length", "Where listening drops off", "Formats", "Player styles", "Devices"]) await expect(panel.getByRole("heading", { name: heading, exact: true })).toBeVisible();
  await expect(panel).toContainText("Listener 1");
  await expect(panel.getByRole("region", { name: "Session length", exact: true })).toContainText("12 observations");
  await expect(panel).toContainText(/small sample/i);
  await expect(panel).toContainText(/seeking/i);
  await expect(panel.getByRole("group", { name: /Minutes and listeners per day\. Daily values/ })).toHaveAccessibleName(/Daily values and period markers/);
  await panel.getByText("Show daily values", { exact: true }).click();
  await expect(panel.getByRole("table", { name: /Minutes and listeners per day: daily values/ })).toContainText("Listening minutes");
  await expect(panel.getByRole("img").first()).toHaveAccessibleName(/.+/);
  const linkedPoints = panel.locator("svg a");
  await expect(linkedPoints.first()).toBeAttached();
  await page.evaluate(() => { (window as unknown as { insightsNavigationMarker: string }).insightsNavigationMarker = "same document"; });
  await linkedPoints.first().focus();
  await expect(linkedPoints.first()).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(panel.getByRole("heading", { name: "Listening minutes", exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { insightsNavigationMarker?: string }).insightsNavigationMarker)).toBe("same document");
  readOnly(state);
});

test("Pipeline changes between throughput and a publication cohort and links counts through to source records", async ({ page }) => {
  const state = await open(page, "pipeline");
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await expect(panel.getByRole("heading", { name: "From reporting to listening", exact: true })).toBeVisible();
  await expect(panel.getByRole("heading", { name: "By source", exact: true })).toBeVisible();
  await expect(panel.getByRole("heading", { name: "Time to air", exact: true })).toBeVisible();
  await panel.getByText("Inspect one source’s full funnel", { exact: true }).click();
  await panel.getByLabel("Source for funnel", { exact: true }).selectOption({ label: "Fictional technology press" });
  const sourceFunnel = panel.getByRole("group", { name: "Pipeline by selected source", exact: true });
  await expect(sourceFunnel.getByRole("listitem")).toHaveCount(10);
  await expect(sourceFunnel.getByRole("link", { name: /Reports imported: 280 reports/ })).toHaveAttribute("href", /by=source&key=fixture-press/);
  await expect(sourceFunnel.getByRole("listitem").filter({ hasText: "Judged" })).toContainText("Unknown");
  await expect(panel).toContainText("Earlier judgments and script operations have no reliable source attribution");
  await panel.getByRole("button", { name: "Follow a cohort", exact: true }).click();
  await expect(panel).toContainText(/publication cohort/i);
  await expect(panel).toContainText(/unknown|unavailable/i);
  await panel.getByRole("button", { name: "Throughput", exact: true }).click();
  const imports = panel.getByRole("link", { name: /Reports imported/i }).first();
  await imports.click();
  await expect(panel.getByRole("heading", { name: "Reports imported", exact: true })).toBeVisible();
  const sourceRecord = panel.getByRole("link", { name: /report|article/i }).last();
  await expect(sourceRecord).toHaveAttribute("href", /\/admin\/pipeline\?/);
  await sourceRecord.click();
  await expect(page.getByRole("dialog")).toContainText("Article updates");
  readOnly(state);
});

test("Pipeline retains a station still writing its first publication and distinguishes zero from unavailable", async ({ page }) => {
  const state = await open(page, "pipeline");
  let unavailable = false;
  await page.route("**/v1/admin/insights/metrics/scripts_started/breakdown?*", route => {
    const url = new URL(route.request().url());
    const base = insightsResponse(url) as { key: string; label: string; numerator: number; denominator: number; unknown: number; count: number }[];
    return route.fulfill({ json: [...base, { key: "waiting-station", label: "Still writing station", numerator: 3, denominator: 0, unknown: 0, count: 3 }] });
  });
  await page.route("**/v1/admin/insights/metrics/scripts_passed/breakdown?*", route => unavailable ? route.fulfill({ status: 503, json: { error: "unavailable" } }) : route.fulfill({ json: insightsResponse(new URL(route.request().url())) }));
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  const station = panel.getByRole("table", { name: "Pipeline by station", exact: true }).getByRole("row", { name: /Still writing station/ });
  await expect(station).toBeVisible();
  await expect(station.getByRole("cell").nth(2)).toHaveText("3");
  await expect(station.getByRole("cell").nth(5)).toHaveText("0");
  unavailable = true;
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "90 days" });
  await expect(station.getByRole("cell").nth(3)).toContainText("Unknown");
  await expect(station.getByRole("cell").nth(5)).toHaveText("0");
  readOnly(state);
});

test("Listening keeps formats whose plays started before the selected window but ended within it", async ({ page }) => {
  const state = await open(page, "listening");
  await page.route("**/v1/admin/insights/metrics/plays/breakdown?*", route => {
    const url = new URL(route.request().url()), body = insightsResponse(url);
    return route.fulfill({ json: url.searchParams.get("by") === "format" ? (body as { key: string }[]).filter(row => row.key !== "solo") : body });
  });
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  const format = panel.getByRole("table", { name: "Listening by format", exact: true }).getByRole("row", { name: /Solo reporter/ });
  await expect(format).toBeVisible();
  await expect(format.getByRole("cell").nth(0)).toHaveText("0");
  await expect(format.getByRole("cell").nth(1)).toContainText("5 of 6");
  readOnly(state);
});

test("Cost retains unknown attempts, denominators and allocation limits instead of inventing savings", async ({ page }) => {
  const state = await open(page, "cost");
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  for (const heading of ["What it costs to be heard", "Spend by operation", "Spend by model", "Spend by station", "Prepared, but not heard"]) await expect(panel.getByRole("heading", { name: heading, exact: true })).toBeVisible();
  await expect(panel).toContainText("$2.73");
  await expect(panel).toContainText(/1.*unknown cost|unknown cost.*1/i);
  await expect(panel).toContainText(/always uses real listeners/i);
  await expect(panel.getByText("Waste cost allocation", { exact: true }).locator("..")).toContainText("Unknown");
  await expect(panel).toContainText(/18/);
  await expect(panel).not.toContainText(/saved \$/i);
  readOnly(state);
});

test("Cost keeps an entirely unpriced numerator unknown with positive listening, while mixed and zero costs remain numeric", async ({ page }) => {
  const state = await open(page, "cost");
  const rows = [
    { key: "unpriced", label: "Unpriced station", numerator: 0, denominator: 1, unknown: 1, count: 1 },
    { key: "mixed", label: "Mixed station", numerator: 2, denominator: 1, unknown: 1, count: 2 },
    { key: "zero", label: "Zero-cost station", numerator: 0, denominator: 1, unknown: 0, count: 1 },
  ];
  for (const id of ["spend_usd", "cost_per_listened_hour"]) await page.route(`**/v1/admin/insights/metrics/${id}/breakdown?*`, route => route.fulfill({ json: rows.map(row => ({ ...row, denominator: id === "spend_usd" ? 0 : row.denominator })) }));
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  const table = panel.getByRole("table", { name: "Spend by station", exact: true });
  const unpriced = table.getByRole("row", { name: /Unpriced station/ });
  await expect(unpriced.getByRole("cell").nth(1)).toHaveText("Unknown");
  await expect(unpriced.getByRole("cell").nth(2)).toHaveText("60 min");
  await expect(unpriced.getByRole("cell").nth(3)).toHaveText("Unknown");
  await expect(table.getByRole("row", { name: /Mixed station/ }).getByRole("cell").nth(3)).toHaveText("≥ $2.00");
  await expect(table.getByRole("row", { name: /Zero-cost station/ }).getByRole("cell").nth(3)).toHaveText("$0.00");
  for (const title of ["Spend by operation", "Spend by model"]) await expect(panel.getByRole("table", { name: title, exact: true }).getByRole("row", { name: /Unpriced station/ }).getByRole("cell").nth(1)).toHaveText("Unknown");
  readOnly(state);
});

test("Feedback treats absent votes in successful aggregates as zero and unavailable aggregates as unknown", async ({ page }) => {
  const state = await open(page, "feedback");
  let votes: "up" | "down" | "empty" | "unavailable" = "up";
  await page.route("**/v1/admin/insights/metrics/ratings/breakdown?*", route => {
    const url = new URL(route.request().url());
    if (url.searchParams.get("by") !== "rating") return route.fulfill({ json: insightsResponse(url) });
    return votes === "unavailable" ? route.fulfill({ status: 503, json: { error: "unavailable" } }) : route.fulfill({ json: votes === "empty" ? [] : [{ key: votes, label: votes, numerator: 3, denominator: 0, unknown: 0, count: 3 }] });
  });
  await page.route("**/v1/admin/insights/metrics?*", route => {
    const metrics = insightsResponse(new URL(route.request().url())) as { id: string; value: number | null; numerator: number; count: number }[];
    return route.fulfill({ json: metrics.map(metric => metric.id === "ratings" ? { ...metric, value: votes === "empty" ? 0 : 3, numerator: votes === "empty" ? 0 : 3, count: votes === "empty" ? 0 : 3 } : metric) });
  });
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  const card = (label: string) => panel.locator(".insights-summary-card").filter({ has: page.getByText(label, { exact: true }) });
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  await expect(card("Helpful").locator("strong")).toHaveText("3");
  await expect(card("Not helpful").locator("strong")).toHaveText("0");
  await expect(card("Not helpful")).toContainText("0 of 3");
  votes = "down";
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "90 days" });
  await expect(card("Helpful").locator("strong")).toHaveText("0");
  await expect(card("Helpful")).toContainText("0 of 3");
  await expect(card("Not helpful").locator("strong")).toHaveText("3");
  votes = "empty";
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "7 days" });
  await expect(card("Helpful").locator("strong")).toHaveText("0");
  await expect(card("Not helpful").locator("strong")).toHaveText("0");
  votes = "unavailable";
  await panel.getByLabel("Range", { exact: true }).selectOption({ label: "28 days" });
  await expect(card("Helpful").locator("strong")).toHaveText("Unknown");
  await expect(card("Not helpful").locator("strong")).toHaveText("Unknown");
  readOnly(state);
});

test("Feedback counts helpful ratings, optional reasons and participation separately, linking reports to their inbox", async ({ page }) => {
  const state = await open(page, "feedback");
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  for (const heading of ["What listeners are telling us", "Ratings by station", "Ratings by format", "Reasons listeners chose", "Reports inbox"]) await expect(panel.getByRole("heading", { name: heading, exact: true })).toBeVisible();
  await expect(panel).toContainText("6 of 8");
  await expect(panel).toContainText("8 of 18");
  await expect(panel).toContainText("Clear explanation");
  await expect(panel).toContainText(/small sample/i);
  await expect(panel).toContainText(/(?:signals for review|no.*ranking|not.*ranking)/i);
  await expect(panel.getByRole("link", { name: /Admin Reports/i })).toHaveAttribute("href", "/admin/reports");
  readOnly(state);
});

for (const [view, , heading] of views) for (const kind of ["empty", "unknown"] as const) test(`${view} ${kind} values remain honest`, async ({ page }) => {
  const state = await open(page, view, { [kind]: true });
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await expect(panel.getByRole("heading", { name: heading, exact: true })).toBeVisible();
  if (kind === "unknown") await expect(panel).toContainText("Unknown");
  else await expect(panel).toContainText(/no .*period|no .*record|no .*activity|no .*data|0/i);
  await expect(panel).not.toContainText(/NaN|Infinity|winning format|best style/i);
  readOnly(state);
});

test("catalog failure is retryable and an older catalog is never asked for unsupported metrics", async ({ page }) => {
  const app = await systemFixture(page.context());
  page.on("pageerror", error => app.errors.push(error.message));
  const state = await routeInsights(page, { older: true });
  let fail = true;
  await page.route("**/v1/admin/insights/catalog", route => {
    if (fail) return route.fulfill({ status: 503, json: { error: "unavailable", message: "Insights temporarily unavailable." } });
    return route.fulfill({ json: insightsResponse(new URL(route.request().url()), { older: true }) });
  });
  await page.goto("/admin/insights");
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await expect(panel).toBeVisible({ timeout: 30_000 });
  await expect(panel.getByRole("alert")).toBeVisible();
  await expect(panel.getByTestId("system-listeners")).toHaveCount(0);
  fail = false;
  await panel.getByRole("button", { name: "Retry insights", exact: true }).click();
  await expect(panel.getByTestId("system-listeners")).toHaveText("3");
  await panel.getByRole("tab", { name: "Listening", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "Session length", exact: true })).toBeVisible();
  await expect(panel).toContainText(/unknown/i);
  const allowed = (insightsResponse(new URL("http://fixture/v1/admin/insights/catalog"), { older: true }) as typeof insightCatalog).map(metric => metric.id);
  for (const call of state.calls.filter(call => call.path.endsWith("/metrics"))) expect(new URLSearchParams(call.query).get("ids")?.split(",").every(id => allowed.includes(id))).toBe(true);
  expect(app.errors).toEqual([]);
});

test("listener accounts cannot open Insights or dispatch its administrator queries", async ({ page }) => {
  const app = await systemFixture(page.context(), { admin: false });
  page.on("pageerror", error => app.errors.push(error.message));
  const state = await routeInsights(page);
  await page.goto("/admin/insights");
  await expect(page.getByRole("heading", { name: "Administrator access required", exact: true })).toBeVisible({ timeout: 30_000 });
  expect(state.calls).toEqual([]);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});

test("failed record reads show recovery instead of an empty result", async ({ page }) => {
  const state = await open(page);
  let fail = true;
  await page.route("**/v1/admin/insights/metrics/plays/records?*", route => {
    if (fail) return route.fulfill({ status: 503, json: { error: "unavailable", message: "Records temporarily unavailable." } });
    return route.fulfill({ json: insightRecords("plays") });
  });
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByTestId("metric-plays").getByRole("link").first().click();
  await expect(panel.getByRole("alert")).toContainText("Records could not be loaded.");
  await expect(panel.getByText("No records in this period.", { exact: true })).toHaveCount(0);
  fail = false;
  await panel.getByRole("button", { name: "Retry records", exact: true }).click();
  await expect(panel.locator(".insights-record")).toHaveCount(4);
  await expect(panel.getByRole("alert")).toHaveCount(0);
  readOnly(state);
});

test("records pagination uses server cursors without dropping selected filters", async ({ page }) => {
  const state = await open(page);
  let requested = "", receivedStation = "";
  await page.route("**/v1/admin/insights/metrics/plays/records?*", route => {
    const query = new URL(route.request().url()).searchParams;
    requested = query.get("cursor") || "";
    receivedStation = query.get("station") || "";
    const all = insightRecords("plays").records;
    return route.fulfill({ json: { kind: "plays", records: requested ? all.slice(2) : all.slice(0, 2), ...(requested ? {} : { next_cursor: "fixture-next-page" }) } });
  });
  const panel = page.getByRole("region", { name: "System analytics", exact: true });
  await panel.getByLabel("Station", { exact: true }).selectOption({ label: "The AI Signal" });
  await expect(panel.getByTestId("metric-plays").getByRole("link").first()).toHaveAttribute("href", /station=ai-tech/);
  await panel.getByTestId("metric-plays").getByRole("link").first().click();
  await expect(panel.locator(".insights-record")).toHaveCount(2);
  await panel.getByRole("button", { name: /more records/i }).click();
  expect(requested).toBe("fixture-next-page");
  expect(receivedStation).toBe("ai-tech");
  await expect(panel.locator(".insights-record")).toHaveCount(4);
  await expect(panel).toContainText("Listener 3");
  readOnly(state);
});

for (const layout of [{ name: "light", width: 1440, height: 1000, theme: "light" }, { name: "dark", width: 1440, height: 1000, theme: "dark" }, { name: "phone", width: 390, height: 844, theme: "light" }] as const) for (const [view, , heading] of views) test(`${view} fits ${layout.name} with internal scrolling`, async ({ page }) => {
  await page.setViewportSize({ width: layout.width, height: layout.height });
  await page.emulateMedia({ reducedMotion: "reduce" });
  const app = await systemFixture(page.context(), { theme: layout.theme });
  page.on("pageerror", error => app.errors.push(error.message));
  const state = await routeInsights(page);
  await page.goto(`/admin/insights?view=${view}`);
  await expect(page.getByRole("heading", { name: heading, exact: true })).toBeVisible({ timeout: 30_000 });
  await page.evaluate(() => document.fonts.ready);
  const bounds = () => page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, innerWidth, innerHeight, contentOverflow: [...document.querySelectorAll(".admin-area-panel, [aria-label='System analytics']")].some(element => element.scrollWidth > element.clientWidth) }));
  await expect.poll(bounds).toEqual({ width: layout.width, height: layout.height, innerWidth: layout.width, innerHeight: layout.height, contentOverflow: false });
  const directory = process.env.FINALFM_INSIGHTS_CAPTURE_DIR;
  if (directory) {
    await mkdir(directory, { recursive: true });
    await page.screenshot({ path: join(directory, `${view}-${layout.name}.png`), animations: "disabled" });
    const expanded = await page.addStyleTag({ content: "html,body,#root,.studio-app,.main-content,.admin-area,.admin-area-panel,.admin-route-content{height:auto!important;max-height:none!important;overflow:visible!important}" });
    try { await page.screenshot({ path: join(directory, `${view}-${layout.name}-full.png`), fullPage: true, animations: "disabled" }); }
    finally { await expanded.evaluate(style => style.remove()); }
  }
  const last = page.getByRole("region", { name: "System analytics", exact: true }).locator("footer");
  if (await last.count()) await last.scrollIntoViewIfNeeded();
  await expect.poll(bounds).toEqual({ width: layout.width, height: layout.height, innerWidth: layout.width, innerHeight: layout.height, contentOverflow: false });
  expect(state.calls.every(call => call.method === "GET")).toBe(true);
  expect(app.prepares).toEqual([]); expect(app.renders).toEqual([]); expect(app.errors).toEqual([]);
});
