import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { OnboardingFixture } from "./fixtures/onboarding";
import type { SetupRequest, SetupSuggestion } from "../src/lib/station-assistant-api";

async function assistantFixture(context: BrowserContext, theme: "light" | "dark" = "light") {
 const state = new OnboardingFixture(); await state.attach(context, "a", theme);
 const jobs: SetupSuggestion[] = [], requests: { method: string; body?: unknown }[] = [];
 let blocked = false, loseResponse = false, running = false, failPoll = false, stopped = false;
 await context.route("**/v1/channels/*/setup-suggestions**", async route => {
  const request = route.request(), method = request.method(), body = request.postData() ? request.postDataJSON() : undefined;
  const stationID = new URL(request.url()).pathname.split("/")[3], station = state.channels.find(value => value.id === stationID)!;
  requests.push({ method, body });
  if (new URL(request.url()).pathname.endsWith("/apply")) {
   Object.assign(station, { name: body.proposal.name, description: body.proposal.description, brief: body.proposal.brief, source_ids: body.proposal.source_ids, topic_ids: body.proposal.topic_ids, settings_version: body.settings_version + 1, curation: { ...station.curation, allowed_formats: body.proposal.allowed_formats, preferred_depth: body.proposal.preferred_depth } });
   return route.fulfill({ json: station });
  }
  if (method === "GET") {
   const exact = request.url().split("setup-suggestions")[1];
   if (exact && failPoll) { failPoll=false; return route.fulfill({status:503,json:{error:"fixture_offline",message:"The progress check is temporarily unavailable."}}); }
   return route.fulfill({ json: exact ? jobs[0] : jobs });
  }
  if (stopped) { stopped=false; return route.fulfill({status:409,json:{error:"production_stopped",message:"Production is stopped. Your private station is preserved."}}); }
  const input = body as SetupRequest, prior = jobs.find(value => value.request_id === input.request_id);
  if (prior) return route.fulfill({ status: 202, json: prior });
  const value: SetupSuggestion = { ...input, id: `suggestion-${jobs.length + 1}`, station_id: stationID, status: blocked ? "failed" : "succeeded", writer: { name: "fictional fixture", model: "not live AI" }, created_at: "2026-10-11T10:00:00Z", updated_at: "2026-10-11T10:00:00Z", ...(blocked ? { error: { code: "allowance_exhausted", message: "This request would exceed your existing allowance. Your private station is preserved." } } : { proposal: { name: "The Research Room", description: "Research explained carefully.", brief: "Science research explained for beginners; exclude unsupported hype.", source_ids: station.source_mode === "catalog" ? ["catalog-ai"] : [], topic_ids: station.source_mode === "catalog" ? ["topic-ai"] : [], allowed_formats: ["solo_reporter"], preferred_depth: "brief", explanation: "A concise solo explanation fits beginners; length follows the reporting." } }) };
  jobs.unshift(value);
  if (loseResponse) { loseResponse = false; return route.abort("failed"); }
  return route.fulfill({ status: 202, json: running ? { ...value, status: "running", proposal: undefined } : value });
 });
 return { state, jobs, requests, block: () => { blocked = true; }, lose: () => { loseResponse = true; }, stop: () => { stopped=true; }, progress: () => { running=true; failPoll=true; } };
}
async function start(page: Page, catalog = false) {
 await page.goto("/stations"); await page.locator(".station-directory-header").getByRole("button", { name: "Create station", exact: true }).click();
 await page.getByRole("button", { name: "Start with assistant", exact: true }).click();
 if (catalog) await page.getByRole("radio", { name: /^Use news sources/ }).check();
 await page.getByRole("button", { name: "Create private station", exact: true }).click();
 await expect(page.getByRole("region", { name: "Station setup assistant", exact: true })).toBeVisible();
}
async function fixedDocument(page: Page) {
 expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
}
for (const layout of [{ name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const, catalog: false }, { name: "desktop-light", width: 1440, height: 900, theme: "light" as const, catalog: false }, { name: "phone-light", width: 390, height: 844, theme: "light" as const, catalog: true }, { name: "phone-dark", width: 390, height: 844, theme: "dark" as const, catalog: true }]) test(`private station assistant is editable and explicitly applied on ${layout.name}`, async ({ page, context }) => {
 test.setTimeout(120_000);
 await page.setViewportSize(layout); const fixture = await assistantFixture(context, layout.theme); await start(page, layout.catalog);
 const station = fixture.state.channels.at(-1)!;
 const legacyPolicy = { ...station.curation };
 expect(station).toMatchObject({ visibility: "private", publication_mode: "manual", source_mode: layout.catalog ? "catalog" : "original_only", name: "Untitled station" });
 expect(fixture.requests.filter(value => value.method === "POST")).toEqual([]);
 await page.getByLabel("Purpose or setup question", { exact: true }).fill("Explain science for beginners. Why use a short solo format?"); await page.getByRole("button", { name: "Request suggestions", exact: true }).click();
 await expect(page.getByLabel("Suggested station name", { exact: true })).toHaveValue("The Research Room"); expect(station.name).toBe("Untitled station");
 await expect(page.getByRole("checkbox", { name: "Explainer", exact: true })).toBeChecked();
 await page.getByRole("checkbox", { name: "Quick take", exact: true }).check();
 await expect(page.getByRole("checkbox", { name: "Conversation", exact: true })).not.toBeChecked();
 await expect(page.getByRole("checkbox", { name: "Host and critique", exact: true })).not.toBeChecked();
 await expect(page.getByLabel("Suggested duration ceiling", { exact: true })).toHaveCount(0);
 if (process.env.ASSISTANT_CAPTURE_DIR && !process.env.FORMATS_PR2_CAPTURE_DIR && !process.env.FORMATS_PR3_CAPTURE_DIR) {
  await page.getByRole("heading", {name:"Shape your station.",exact:true}).scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${process.env.ASSISTANT_CAPTURE_DIR}/${layout.name}-overview.png`, animations:"disabled" });
 }

 await page.getByLabel("Suggested station name", { exact: true }).fill("My Edited Research Room");
 await page.getByLabel("Suggested station brief", { exact: true }).fill("Science research with useful context. Exclude ticket sales.");
 await page.getByRole("combobox", { name: "Suggested explanation depth", exact: true }).click(); await page.getByRole("option", { name: "Deep", exact: true }).click();
 await fixedDocument(page); await page.evaluate(() => document.fonts.ready);
 if (process.env.ASSISTANT_CAPTURE_DIR) await page.screenshot({ path: `${process.env.ASSISTANT_CAPTURE_DIR}/${layout.name}.png`, animations: "disabled" });
 await page.getByRole("button", { name: "Apply suggestions", exact: true }).click(); await expect(page.getByRole("status").filter({ hasText: "Suggestions applied." })).toBeVisible();
 expect(station.curation?.max_segment_seconds).toBe(legacyPolicy.max_segment_seconds);
 expect(station.curation?.long_form_seconds).toBe(legacyPolicy.long_form_seconds);
 expect(station).toMatchObject({ name: "My Edited Research Room", brief: "Science research with useful context. Exclude ticket sales.", visibility: "private", publication_mode: "manual", curation: { preferred_depth: "deep", allowed_formats: ["solo_reporter", "quick_take"] } });
 expect(fixture.requests.filter(value => value.method === "POST")).toHaveLength(2); expect(fixture.state.prepare).toEqual([]);
 if (!layout.catalog) {
  fixture.lose(); await page.getByLabel("Purpose or setup question",{exact:true}).fill("Would a deeper weekly edition work?");
  await page.getByRole("button",{name:"Request new suggestions",exact:true}).click();
  await expect(page.getByRole("button",{name:"Retry same request",exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Retry same request",exact:true}).click();
  await expect(page.getByLabel("Suggested station name",{exact:true})).toHaveValue("The Research Room");
  const posts=fixture.requests.filter(value=>value.method==="POST"); expect(posts[2].body).toEqual(posts[3].body);
  expect(fixture.jobs).toHaveLength(2); expect(station.name).toBe("My Edited Research Room");
 }

 await page.getByRole("button", { name: "Close assistant", exact: true }).click(); await expect(page.getByRole("heading", { name: "My Edited Research Room", exact: true })).toBeVisible(); await fixedDocument(page); expect(fixture.state.errors).toEqual([]);
});
test("uncertain requests retry exactly and allowance failure preserves the private station", async ({ page, context }) => {
 const fixture = await assistantFixture(context); await start(page); fixture.lose();
 await page.getByLabel("Purpose or setup question", { exact: true }).fill("Help me create a science station."); await page.getByRole("button", { name: "Request suggestions", exact: true }).click();
 await expect(page.getByRole("button", { name: "Retry same request", exact: true })).toBeVisible();
 await page.getByRole("button", { name: "Retry same request", exact: true }).click(); await expect(page.getByLabel("Suggested station name", { exact: true })).toBeVisible();
 expect(fixture.requests.filter(value => value.method === "POST")[0].body).toEqual(fixture.requests.filter(value => value.method === "POST")[1].body); expect(fixture.jobs).toHaveLength(1);
 await page.getByRole("button", { name: "Decline suggestions", exact: true }).click(); expect(fixture.state.channels.at(-1)!.name).toBe("Untitled station");
 fixture.block(); await page.getByRole("button", { name: "Request new suggestions", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("existing allowance");
 await page.getByRole("button", { name: "Close assistant", exact: true }).click(); expect(fixture.state.channels.at(-1)).toMatchObject({ name: "Untitled station", visibility: "private" }); expect(fixture.state.prepare).toEqual([]);
});

test("Stop explains the block and failed progress checks resume without a new request", async ({ page, context }) => {
 const fixture=await assistantFixture(context); await start(page); fixture.stop();
 await page.getByLabel("Purpose or setup question",{exact:true}).fill("Help explain these station defaults.");
 await page.getByRole("button",{name:"Request suggestions",exact:true}).click();
 await expect(page.getByRole("alert")).toContainText("Production is stopped");
 await expect(page.getByRole("button",{name:"Reload saved station",exact:true})).toHaveCount(0);
 fixture.progress(); await page.getByRole("button",{name:"Request suggestions",exact:true}).click();
 await expect(page.getByRole("button",{name:"Check progress",exact:true})).toBeVisible();
 await page.getByRole("button",{name:"Check progress",exact:true}).click();
 await expect(page.getByLabel("Suggested station name",{exact:true})).toHaveValue("The Research Room");
 expect(fixture.requests.filter(value=>value.method==="POST")).toHaveLength(2);
 expect(fixture.jobs).toHaveLength(1); expect(fixture.state.prepare).toEqual([]);
});
