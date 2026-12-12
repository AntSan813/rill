import { expectErrorMessage } from "./helpers/error-message";
import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { fixture, noProduction, openStation, openStudio, openSeedDraft, publishSeed, openSources, addRSS, origin, cookie, topic, source, contentSeed } from "./fixtures/creator";
import { openSection, openStudio as openStationStudio } from "./fixtures/navigation";

test("owned RSS creation, topic connections and station selection stay manual without provider work",async({page})=>{
  const state=await fixture(page,{sourceUI:true});await page.goto("/");await openSources(page);await addRSS(page);
  const connections=page.getByRole("dialog",{name:"Choose topics for My fictional RSS feed",exact:true});await connections.getByRole("checkbox",{name:"AI",exact:true}).check();await connections.getByRole("button",{name:"Save connections",exact:true}).click();await expect(page.locator(".owned-sources > .voice-saved")).toContainText("connections saved");
  await page.getByRole("button",{name:"Save topics & sources",exact:true}).click();await expect.poll(()=>state.scopes.length).toBe(1);
  expect(state.sourceSaves[0]).toMatchObject({id:"",version:0,name:"My fictional RSS feed",url:"https://owned.fixture.example/rss.xml",kind:"rss",access:"public",enabled:true});expect(state.sourceSaves[0]).not.toHaveProperty("owner_id");expect(state.connectionSaves).toHaveLength(1);expect(state.connectionSaves[0].body).toMatchObject({version:0,interval_minutes:15,enabled:true});expect(state.scopes[0].source_ids).toEqual([source.id,"owned-source-1"]);expect(state.owner.publication_mode).toBe("manual");noProduction(state);
});

test("owned RSS invalid targets remain editable and do not offer paid credentials",async({page})=>{
  const state=await fixture(page,{sourceUI:true});await page.goto("/");await openSources(page);await page.getByRole("button",{name:"Add source",exact:true}).click();await page.getByLabel("Source name",{exact:true}).fill("Rejected private target");await page.getByLabel("Website or feed address",{exact:true}).fill("http://127.0.0.1/feed");await page.getByRole("button",{name:"Find",exact:true}).click();await expect(page.getByRole("alert")).toContainText("public website or feed address");await expect(page.getByRole("dialog").getByRole("button",{name:"Save source",exact:true})).toBeDisabled();await expect(page.getByLabel("Website or feed address",{exact:true})).toHaveValue("http://127.0.0.1/feed");await expect(page.getByRole("combobox",{name:"Access designation",exact:true})).toHaveCount(0);expect(state.sourceRows).toHaveLength(1);noProduction(state);
});

test("creators manage their own feeds from the Sources tab without opening a station",async({page})=>{
  const state=await fixture(page,{sourceUI:true});await page.goto("/");await openSection(page,"Sources");
  await expect(page).toHaveURL(/\/sources$/);await expect(page.getByRole("heading",{name:"Sources",level:1})).toBeVisible();
  await expect(page.getByRole("region",{name:"Shared catalog",exact:true})).toContainText(source.name);
  await addRSS(page);const feed=page.getByRole("article",{name:"My fictional RSS feed",exact:true});
  const topics=page.getByRole("dialog",{name:"Choose topics for My fictional RSS feed",exact:true});
  // A topic's schedule appears only once the feed is connected to it.
  await expect(topics.getByRole("spinbutton")).toHaveCount(0);
  await topics.getByRole("checkbox",{name:"AI",exact:true}).check();await expect(topics.getByRole("spinbutton")).toHaveCount(1);
  await topics.getByRole("button",{name:"Save connections",exact:true}).click();await expect(topics).toHaveCount(0);await expect(feed).toContainText("Not used by a station yet");await expect(page.locator(".owned-sources > .voice-saved")).toContainText("connections saved");
  expect(state.sourceSaves[0]).toMatchObject({id:"",version:0,name:"My fictional RSS feed",url:"https://owned.fixture.example/rss.xml",kind:"rss",access:"public",enabled:true});expect(state.connectionSaves).toHaveLength(1);expect(state.connectionSaves[0].body).toMatchObject({version:0,interval_minutes:15,enabled:true});expect(state.scopes).toEqual([]);noProduction(state);
});

test("free accounts have no Sources tab, and the page explains the plan",async({page})=>{
  await fixture(page,{plan:"free"});await page.goto("/");const navigation=page.getByRole("navigation",{name:"Main navigation",exact:true});
  await expect(navigation.getByRole("link",{name:"Stations",exact:true})).toBeVisible();await expect(navigation.getByRole("link",{name:"Sources",exact:true})).toHaveCount(0);
  await page.goto("/sources");await expect(page.getByText("Your own sources come with the Creator and Studio plans.",{exact:true})).toBeVisible();
});

test("owned RSS conflict preserves local text and reloads actor settings without admin requests",async({page})=>{
  const state=await fixture(page,{sourceUI:true,sourceRows:1,sourceConflict:true});await page.goto("/");await openSources(page);await page.getByRole("button",{name:"Edit Private fixture feed 1 source",exact:true}).click();await page.getByLabel("Source name",{exact:true}).fill("My unsaved source name");await page.getByRole("dialog").getByRole("button",{name:"Save source",exact:true}).click();await expect(page.getByRole("alert")).toContainText("changed in another window");await expect(page.getByLabel("Source name",{exact:true})).toHaveValue("My unsaved source name");await page.getByRole("button",{name:"Reload saved source",exact:true}).click();await expect(page.getByLabel("Source name",{exact:true})).toHaveValue("Changed saved feed");await page.getByRole("dialog").getByRole("button",{name:"Save source",exact:true}).click();await expect(page.getByRole("dialog")).toHaveCount(0);expect(state.sourceSaves[1].version).toBe(2);expect(state.requests.some(request=>request.path.startsWith("/v1/admin/"))).toBe(false);noProduction(state);
});

test("owned RSS partial connection save retries only remaining changes",async({page})=>{
  const state=await fixture(page,{sourceUI:true,sourceRows:1,connectionFailure:true});await page.goto("/");await openSources(page);await page.getByRole("button",{name:"Topics for Private fixture feed 1",exact:true}).click();const form=page.getByRole("dialog",{name:"Topics for Private fixture feed 1",exact:true});await form.getByRole("checkbox",{name:"AI",exact:true}).check();await form.getByRole("checkbox",{name:"Research",exact:true}).check();await form.getByRole("button",{name:"Save connections",exact:true}).click();await expect(page.getByRole("alert")).toContainText("1 connection was saved. Remaining changes were kept.");await expect(form.getByRole("checkbox",{name:"Research",exact:true})).toBeChecked();await form.getByRole("button",{name:"Save connections",exact:true}).click();await expect(page.locator(".owned-sources > .voice-saved")).toContainText("connections saved");expect(state.connectionSaves.map(value=>value.topic)).toEqual([topic.id,"topic-research","topic-research"]);expect(state.sourceConnections).toHaveLength(2);noProduction(state);
});

test("owned RSS connection conflict reload is truthful when topic order changes",async({page})=>{
  const state=await fixture(page,{sourceUI:true,sourceRows:1,connectionConflict:true});await page.goto("/");await openSources(page);await page.getByRole("button",{name:"Topics for Private fixture feed 1",exact:true}).click();const form=page.getByRole("dialog",{name:"Topics for Private fixture feed 1",exact:true});await form.getByRole("checkbox",{name:"AI",exact:true}).check();await form.getByRole("checkbox",{name:"Research",exact:true}).check();await form.getByRole("button",{name:"Save connections",exact:true}).click();await expect(page.getByRole("alert")).toContainText("Reload before saving");await form.getByRole("button",{name:"Reload connections",exact:true}).click();await expect(form.getByRole("status").filter({hasText:"Connections reloaded."})).toContainText("Connections reloaded. Review before saving.");await expect(form.getByRole("status").filter({hasText:"Connections reloaded."})).not.toContainText("connections saved");await expect(form.getByRole("checkbox",{name:"AI",exact:true})).toBeChecked();expect(state.connectionSaves).toHaveLength(2);noProduction(state);
});

test("owned RSS active source bound and another account's station view hide raw settings",async({page})=>{
  const state=await fixture(page,{sourceUI:true,sourceRows:10});await page.goto("/");await openSources(page);await expect(page.getByRole("button",{name:"Add source",exact:true})).toBeDisabled();await expect(page.getByText("All 10 active-source slots are in use;",{exact:false})).toBeVisible();await page.getByRole("button",{name:"Edit Private fixture feed 1 source",exact:true}).click();await page.getByRole("checkbox",{name:"Active source",exact:true}).uncheck();await page.getByRole("dialog").getByRole("button",{name:"Save source",exact:true}).click();await expect(page.getByRole("button",{name:"Add source",exact:true})).toBeEnabled();
  await page.context().addCookies([{name:cookie,value:"b",url:origin,httpOnly:true,sameSite:"Lax"}]);await page.goto("/?station=creator-desk");await expect(page.getByRole("heading",{name:"Fixture Creator Desk",exact:true})).toBeVisible();await expect(page.getByRole("link",{name:"Studio",exact:true})).toHaveCount(0);await expect(page.getByText("Private fixture feed 1",{exact:true})).toHaveCount(0);await expect(page.getByRole("region",{name:"Your sources",exact:true})).toHaveCount(0);expect(state.requests.filter(request=>request.account==="b").some(request=>request.method!=="GET"&&!request.path.endsWith("/selection"))).toBe(false);noProduction(state);
});

for(const layout of [{name:"desktop-light",width:1440,height:1000,theme:"light"as const},{name:"mobile-dark",width:390,height:844,theme:"dark"as const}])test(`owned RSS editor and connections ${layout.name} capture without document overflow`,async({page})=>{
  await page.setViewportSize(layout);const state=await fixture(page,{sourceUI:true,sourceRows:1,theme:layout.theme});await page.goto("/");await openSources(page);await page.getByRole("button",{name:"Edit Private fixture feed 1 source",exact:true}).click();await expect(page.getByLabel("Source address",{exact:true})).toHaveValue("https://owned.fixture.example/feed-1.xml");
  const capture=async(name:string)=>{await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollHeight<=innerHeight&&document.documentElement.scrollWidth<=innerWidth)).toBe(true);if(process.env.FINALFM_SOURCE_CAPTURE_DIR){const {mkdir}=await import("node:fs/promises");await mkdir(process.env.FINALFM_SOURCE_CAPTURE_DIR,{recursive:true});await page.screenshot({path:join(process.env.FINALFM_SOURCE_CAPTURE_DIR,`sources-${name}-${layout.name}.png`)});}};
  await capture("editor");await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).click();await page.getByRole("button",{name:"Topics for Private fixture feed 1",exact:true}).click();const panel=page.getByRole("dialog",{name:"Topics for Private fixture feed 1",exact:true}),control=panel.getByRole("button",{name:"Save connections",exact:true});await control.scrollIntoViewIfNeeded();const box=await control.boundingBox(),bounds=await panel.boundingBox();expect(box!.y).toBeGreaterThanOrEqual(bounds!.y);expect(box!.y+box!.height).toBeLessThanOrEqual(Math.min(bounds!.y+bounds!.height,layout.height));expect(await panel.evaluate(element=>element.scrollWidth<=element.clientWidth)).toBe(true);await capture("connections");noProduction(state);
});

test("invited original-only and catalog creation send explicit manual scope without production", async ({ page }) => {
  const state = await fixture(page); await page.goto("/"); await openSection(page, "Stations");
  await page.getByRole("button", { name: "Create station", exact: true }).click(); await page.getByLabel("Station name", { exact: true }).fill("My original fixture");
  await expect(page.getByRole("radio", { name: /^Write my own stories/ })).toBeChecked(); await page.getByRole("dialog").getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByRole("heading", { name: "My original fixture", exact: true })).toBeVisible(); expect(state.created[0]).toMatchObject({ publication_mode: "manual", source_mode: "original_only", source_ids: [], topic_ids: [] });
  await page.getByRole("link", { name: "All stations", exact: true }).click(); await page.getByRole("button", { name: "Create station", exact: true }).click(); await page.getByLabel("Station name", { exact: true }).fill("My catalog fixture"); await page.getByRole("radio", { name: /^Use news sources/ }).check(); await page.getByRole("dialog").getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByRole("heading", { name: "My catalog fixture", exact: true })).toBeVisible(); expect(state.created[1]).toMatchObject({ publication_mode: "manual", source_mode: "catalog", source_ids: [source.id], topic_ids: [topic.id] }); noProduction(state);
});

test("original-only settings keep empty sources/topics and hide nonadmin catalog edits", async ({ page }) => {
  const state = await fixture(page, { original: true }); await page.goto("/"); await openStation(page); await expect(page.getByRole("heading", { name: "Original stories", exact: true })).toBeVisible();
  await openStationStudio(page, "Sources"); await expect(page.getByText("Original-only stations use your own stories; connect feeds in a station with news sources.", { exact: false })).toBeVisible(); await expect(page.getByRole("button", { name: "Add source", exact: true })).toHaveCount(0);
  await openStationStudio(page, "Selection rules"); await page.getByRole("button", { name: "Edit curation", exact: true }).click(); await page.getByRole("spinbutton", { name: "Story age window (hours)", exact: true }).fill("144"); await page.getByRole("button", { name: "Save preferences", exact: true }).click(); await expect.poll(() => state.scopes.length).toBe(1); expect(state.scopes[0].labels).toEqual([]); expect(state.owner.source_ids).toEqual([]); expect(state.owner.topic_ids).toEqual([]); noProduction(state);
});

test("local creation keeps its catalog default and explicitly opts originals into manual publication", async ({ page }) => {
  await page.addInitScript(() => Object.defineProperty(crypto, "randomUUID", { value: undefined, configurable: true }));
  const state = await fixture(page, { local: true }); await page.goto("/"); await openSection(page, "Stations"); await page.getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("radio", { name: /^Use news sources/ })).toBeChecked(); await page.getByLabel("Station name", { exact: true }).fill("Legacy local catalog"); await page.getByRole("dialog").getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("heading", { name: "Legacy local catalog", exact: true })).toBeVisible(); expect(state.created[0].publication_mode).toBeUndefined(); expect(state.created[0].source_mode).toBeUndefined(); expect(state.stations.at(-1)?.publication_mode).toBe("automatic");
  await page.getByRole("link", { name: "All stations", exact: true }).click(); await page.getByRole("button", { name: "Create station", exact: true }).click(); await page.getByRole("radio", { name: /^Write my own stories/ }).check(); await page.getByLabel("Station name", { exact: true }).fill("Local original desk"); await page.getByRole("dialog").getByRole("button", { name: "Create station", exact: true }).click(); await expect(page.getByRole("heading", { name: "Local original desk", exact: true })).toBeVisible(); expect(state.created[1]).toMatchObject({ source_mode: "original_only", publication_mode: "manual", source_ids: [], topic_ids: [] }); await openStationStudio(page, "Drafts"); await page.getByRole("button", { name: "Write a segment", exact: true }).click();
  await page.getByLabel("Segment title", { exact: true }).fill("Local original conversation"); await page.getByLabel("Text for turn 1", { exact: true }).fill("A fictional local original."); await page.getByLabel("Text for turn 2", { exact: true }).fill("A fictional second perspective."); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Private draft saved"); await publishSeed(page); expect(state.publishes[0].request_id).toMatch(/^[0-9a-f]{32}$/); expect(state.publications[0].publication.station_id).toBe(state.stations.at(-1)?.id); noProduction(state);
});

test("blank originals save privately, publish immutable context and references, and prepare only deliberate Play", async ({ page }) => {
  const state = await fixture(page, { original: true }); await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Write a segment", exact: true }).click();
  await page.getByLabel("Segment title", { exact: true }).fill("Fictional original segment"); await page.getByLabel("Story context", { exact: true }).fill("Fictional author background, separate from published source reporting."); await page.getByLabel("Text for turn 1", { exact: true }).fill("An original fictional explanation."); await page.getByLabel("Text for turn 2", { exact: true }).fill("A fictional question about its assumptions.");
  await page.getByRole("button", { name: "Add reference", exact: true }).click(); await page.getByLabel("Reference 1 title", { exact: true }).fill("Public fixture context"); await page.getByLabel("Reference 1 URL", { exact: true }).fill("https://fixture.example/article?id=42#context"); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Private draft saved"); noProduction(state);
  await publishSeed(page); expect(state.publishes[0]).toMatchObject({ revision: 2, settings_version: 1, audience: "private", change_kind: "style" }); await expect(page.getByRole("heading", { name: "Story context", exact: true })).toBeVisible(); await expect(page.getByText("Fictional author background, separate from published source reporting.", { exact: true })).toBeVisible(); await expect(page.getByRole("link", { name: "Public fixture context", exact: true })).toHaveAttribute("href", "https://fixture.example/article?id=42#context"); noProduction(state);
  await page.getByRole("button", { name: "Play segment", exact: true }).click(); await expect(page).toHaveURL(/\/studio/); await openSection(page, "Listen"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await expect(page.locator(".player-stage")).toHaveAttribute("data-style", "disc"); await expect(page.locator(".host-tag")).toHaveText("A creator's conversation · Unreviewed"); expect(state.audio).toEqual([`/v1/segments/${state.publications[0].segment.id}/audio`]); expect(state.completed).toEqual([]); expect(state.violations).toEqual([]); expect(state.errors).toEqual([]);
});

test("draft conflict preserves local text, exports it, and reloads only after deliberate replacement", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true, draftConflict: true }); await page.goto("/"); await openSeedDraft(page); await page.getByLabel("Segment title", { exact: true }).fill("My unsaved local wording"); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("heading", { name: "Your local text is still here.", exact: true })).toBeVisible(); await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("My unsaved local wording"); expect(state.drafts[0].content.title).toBe("A different saved revision");
  const download = page.waitForEvent("download"); await page.getByRole("button", { name: "Download local draft", exact: true }).click(); const file = await download; const local = JSON.parse(await readFile((await file.path())!, "utf8")); expect(local.content.title).toBe("My unsaved local wording"); expect(local.revision).toBe(1);
  await page.getByRole("button", { name: "Reload saved draft", exact: true }).click(); await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("My unsaved local wording"); await page.getByRole("button", { name: "Replace with saved draft", exact: true }).click(); await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("A different saved revision"); noProduction(state);
});

test("published transcript copying pins the selected exact evidence and keeps preview provenance unreviewed", async ({ page }) => {
  const state = await fixture(page); await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Edit a published transcript", exact: true }).click(); await page.getByRole("button", { name: "Fictional saved reporting", exact: true }).click(); await page.getByRole("button", { name: "Edit transcript reported-v1", exact: true }).click(); await expect(page.getByLabel("Text for turn 1", { exact: true })).toHaveValue(state.oldSegment.turns[0].text); await expect(page.getByText("Creator edited · Unreviewed", { exact: true })).toBeVisible(); await expect(page.getByText("Original transcript: Source-excerpt preview", { exact: true })).toBeVisible();
  expect(state.requests.find(request => request.method === "POST" && request.path.endsWith("/drafts"))?.body).toEqual({ from_segment_id: "reported-v1" }); expect(state.drafts[0].evidence[0].excerpt).toBe(state.oldSource.excerpt); expect(state.oldSegment.turns[0].text).toBe("The exact old preview excerpt remains attributed.");
  await page.getByLabel("Story context", { exact: true }).fill("My distinct fictional treatment."); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Private draft saved"); await page.getByRole("button", { name: "Review & publish", exact: true }).click(); await page.getByRole("combobox", { name: "Type of change", exact: true }).click(); await page.getByRole("option", { name: "Distinct authored treatment", exact: true }).click(); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Published as a saved transcript"); expect(state.publishes[0].change_kind).toBe("treatment"); await expect(page.getByText(state.oldSource.excerpt, { exact: true })).toBeVisible(); await expect(page.getByText("Original transcript: Source-excerpt preview", { exact: true })).toBeVisible(); noProduction(state);
});

test("original-only transcript picker prevents reported publication and catalog owners cannot edit global sources", async ({ page }) => {
  const state = await fixture(page, { original: true }); await page.goto("/"); await openStudio(page); await page.getByRole("button", { name: "Edit a published transcript", exact: true }).click(); await page.getByRole("button", { name: "Fictional saved reporting", exact: true }).click(); await expect(page.getByRole("button", { name: "Edit transcript reported-v1", exact: true })).toBeDisabled(); expect(state.requests.some(request => request.method === "POST" && request.path.endsWith("/drafts"))).toBe(false); await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click(); await openStationStudio(page, "Sources"); await expect(page.getByRole("button", { name: "Add source", exact: true })).toHaveCount(0); noProduction(state);
});

test("settings conflict retains the saved draft and requires current cast settings before publication", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true, settingsConflict: true }); await page.goto("/"); await openSeedDraft(page); await page.getByRole("button", { name: "Review & publish", exact: true }).click(); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("Station settings changed"); await expect(page.getByRole("button", { name: "Publish transcript", exact: true })).toBeDisabled(); await page.getByRole("button", { name: "Reload station settings", exact: true }).click(); await expect(page.getByRole("button", { name: "Publish transcript", exact: true })).toBeEnabled(); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Published as a saved transcript"); expect(state.publishes.map(value => value.settings_version)).toEqual([1, 2]); expect(state.drafts[0].content).toEqual(contentSeed()); noProduction(state);
});

test("lost publication response retries one operation and withdrawal changes future availability without audio", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true, lostPublishResponse: true }); await page.goto("/"); await openSeedDraft(page); await page.getByRole("button", { name: "Review & publish", exact: true }).click(); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("The station is offline"); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Published as a saved transcript"); expect(state.publishes).toHaveLength(2); expect(state.publishes[0]).toEqual(state.publishes[1]); expect(state.publications).toHaveLength(1); await page.getByRole("button", { name: "Back to Studio", exact: true }).click(); await page.getByRole("button", { name: "Read publication Fictional creator conversation", exact: true }).click(); await page.getByRole("button", { name: "Withdraw publication", exact: true }).click(); await page.getByRole("button", { name: "Confirm withdrawal", exact: true }).click(); await expect(page.getByRole("button", { name: "Play segment", exact: true })).toBeDisabled(); noProduction(state);
});

test("private drafts and private publications are absent after switching to another account", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.goto("/"); await openSeedDraft(page); await publishSeed(page); await page.getByRole("button", { name: "Account: StudioAuthor", exact: true }).click(); await page.getByRole("menuitem", { name: "Sign out", exact: true }).click(); await page.getByRole("button", { name: "Use an operator code", exact: true }).click(); await page.getByLabel("Operator code", { exact: true }).fill("invite-b"); await page.getByRole("button", { name: "Sign in", exact: true }).click(); await openStation(page); await expect(page.getByRole("link", { name: "Studio", exact: true })).toHaveCount(0); await page.getByRole("navigation", { name: "Station sections", exact: true }).getByRole("link", { name: "Stories", exact: true }).click(); await expect(page.getByText("No segments have been published here yet.", { exact: true })).toBeVisible(); expect(state.requests.some(request => request.account === "b" && request.path.includes("/drafts"))).toBe(false); noProduction(state);
});

test("owner totals stay scoped and a publication report pins the exact saved segment", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.goto("/"); await openStation(page); await openStationStudio(page, "Audience");
  const totals = page.getByRole("region", { name: "Owner audience totals", exact: true }); await expect(totals.getByTestId("owner-listeners")).toHaveText("0"); await expect(totals.getByTestId("owner-minutes")).toHaveText("0");
  await openStationStudio(page, "Drafts"); await page.getByRole("button", { name: "Open draft Fictional creator conversation", exact: true }).click(); await publishSeed(page);
  await page.getByRole("button", { name: "Report a problem", exact: true }).click(); const report = page.getByRole("dialog", { name: "Report a problem or idea", exact: true }); await report.getByLabel("What happened?", { exact: true }).fill("A fictional fixture concern about this saved transcript."); await report.getByRole("button", { name: "Send report", exact: true }).click(); await expect(page.getByRole("dialog", { name: "Thanks. We have your report.", exact: true }).getByRole("status")).toContainText("Report received");
  expect(state.requests.find(request => request.method === "POST" && request.path === "/v1/reports")?.body).toMatchObject({ station_id: state.publications[0].publication.station_id, publication_id: state.publications[0].publication.id, segment_id: state.publications[0].segment.id, kind: "problem", category: "content", description: "A fictional fixture concern about this saved transcript." });
  await page.context().addCookies([{ name: cookie, value: "b", url: origin, httpOnly: true, sameSite: "Lax" }]); await page.goto("/?station=creator-desk"); await expect(page.getByRole("heading", { name: "Fixture Creator Desk", exact: true })).toBeVisible(); await expect(page.getByRole("region", { name: "Owner audience totals", exact: true })).toHaveCount(0); expect(state.requests.some(request => request.account === "b" && request.path.endsWith("/owner-insights"))).toBe(false); noProduction(state);
});

test("unpublishable word count and rejected reference syntax preserve private editing", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.goto("/"); await openSeedDraft(page); await page.getByLabel("Text for turn 1", { exact: true }).fill(Array.from({ length: state.drafts[0].word_ceiling + 1 }, () => "fixture").join(" ")); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Private draft saved"); await expect(page.getByRole("button", { name: "Review & publish", exact: true })).toBeDisabled(); await page.getByLabel("Reference 1 URL", { exact: true }).fill("https://fixture.example/context?api_key=fixture-secret"); await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("credential-bearing query"); await expect(page.getByLabel("Reference 1 URL", { exact: true })).toHaveValue("https://fixture.example/context?api_key=fixture-secret"); noProduction(state);
});

test("creator editing reads the served word ceiling instead of the legacy station duration", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true });
  Object.assign(state.drafts[0], { word_ceiling: 500 });
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button", { name: /^Open draft / }).click();
  await expect(page.locator(".creator-turn-editor [data-slot=badge]")).toContainText("/ 500 words");
  await page.getByLabel("Text for turn 1", { exact: true }).fill(Array.from({ length: 200 }, () => "fixture").join(" "));
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Private draft saved");
  await expect(page.getByRole("button", { name: "Review & publish", exact: true })).toBeEnabled();
  noProduction(state);
});

test("creator editing stops at the rollback-compatible 24-turn ceiling", async ({ page }) => {
  test.setTimeout(120_000);
  const state = await fixture(page, { seedDraft: true });
  const draft = state.drafts[0];
  draft.content.turns = Array.from({ length: 23 }, (_, index) => ({ ...contentSeed().turns[index % 2], text: `Turn ${index + 1} preserves a fictional supported explanation.` }));
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button", { name: /^Open draft / }).click();
  await page.getByRole("button", { name: "Add host turn", exact: true }).click();
  await page.getByLabel("Text for turn 24", { exact: true }).fill("The final fictional turn is preserved.");
  await expect(page.getByRole("button", { name: "Add host turn", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Save private draft", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("Private draft saved");
  expect(state.saves[0].content.turns).toHaveLength(24);
  await expect(page.getByRole("button", { name: "Review & publish", exact: true })).toBeEnabled();
  await publishSeed(page);
  expect(state.publications[0].segment.turns).toHaveLength(24);
  expect(state.publications[0].segment.turns.at(-1)?.text).toBe(draft.content.turns.at(-1)?.text);
  noProduction(state);
});

for (const count of [25, 48]) test(`creator can read ${count} stored turns without writing above the rollback ceiling`, async ({ page }) => {
  const state = await fixture(page, { seedDraft: true });
  state.drafts[0].content.turns = Array.from({ length: count }, (_, index) => ({ ...contentSeed().turns[index % 2], text: `Turn ${index + 1} preserves an existing explanation.` }));
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button", { name: /^Open draft / }).click();
  await expect(page.getByLabel(`Text for turn ${count}`, { exact: true })).toHaveValue(`Turn ${count} preserves an existing explanation.`);
  await page.getByLabel(`Text for turn ${count}`, { exact: true }).fill("A locally edited explanation remains available without an oversized write.");
  await expect(page.getByRole("button", { name: "Add host turn", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Save private draft", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Review & publish", exact: true })).toBeDisabled();
  await expect(page.getByText("Before publication: Use 2–24 nonempty turns from your configured hosts.", { exact: true })).toBeVisible();
  expect(state.saves).toEqual([]); expect(state.publishes).toEqual([]);
  noProduction(state);
});

test("shared exact publication link survives sign-in and reads the chosen version without audio", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.context().grantPermissions(["clipboard-read", "clipboard-write"]); await page.goto("/"); await openSeedDraft(page); await publishSeed(page, "community");
  await page.getByRole("button", { name: "Copy publication link", exact: true }).click(); const link = await page.evaluate(() => navigator.clipboard.readText()); expect(link).toBe(`${origin}/stations/creator-desk?publication=publication-1`);
  await page.getByRole("button", { name: "Account: StudioAuthor", exact: true }).click(); await page.getByRole("menuitem", { name: "Sign out", exact: true }).click(); const before = state.requests.length; await page.goto(link); await expect(page.getByLabel("Email", { exact: true })).toBeVisible(); expect(state.requests.slice(before).every(request => request.path === "/v1/auth/session")).toBe(true);
  await page.getByRole("button", { name: "Use an operator code", exact: true }).click(); await page.getByLabel("Operator code", { exact: true }).fill("invite-b"); await page.getByRole("button", { name: "Sign in", exact: true }).click(); const view = page.getByRole("dialog", { name: "Published segment", exact: true }); await expect(view.getByRole("heading", { name: "Fictional creator conversation", exact: true })).toBeVisible(); await expect(view.getByText(contentSeed().context, { exact: true })).toBeVisible(); await expect(page.getByRole("link", { name: "Studio", exact: true })).toHaveCount(0);
  expect(state.requests.filter(request => request.account === "b").some(request => request.path.includes("/drafts"))).toBe(false); noProduction(state);
});

test("private or unknown publication links show unavailable and never choose another version", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.goto("/"); await openSeedDraft(page); await publishSeed(page); await page.context().addCookies([{ name: cookie, value: "b", url: origin, httpOnly: true, sameSite: "Lax" }]);
  await page.goto("/?station=creator-desk&publication=publication-1"); let view = page.getByRole("dialog", { name: "Published segment", exact: true }); await expectErrorMessage(view.getByRole("alert"), "This publication is unavailable to your account."); await expect(view.locator(".publication-read")).toHaveCount(0);
  await page.context().addCookies([{ name: cookie, value: "a", url: origin, httpOnly: true, sameSite: "Lax" }]); await page.goto("/?station=creator-desk&publication=missing-publication"); view = page.getByRole("dialog", { name: "Published segment", exact: true }); await expectErrorMessage(view.getByRole("alert"), "This publication is unavailable to your account."); await expect(view.locator(".publication-read")).toHaveCount(0); noProduction(state);
});

test("station links and selectable clipboard fallback preserve authorization without preparation", async ({ page }) => {
  const state = await fixture(page); await page.addInitScript(() => { Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true }); }); await page.goto("/?station=creator-desk"); await expect(page.getByRole("heading", { name: "Fixture Creator Desk", exact: true })).toBeVisible(); await page.getByRole("button", { name: "Copy station link", exact: true }).click(); const dialog = page.getByRole("dialog", { name: "Link to this station", exact: true }); await expect(dialog.getByLabel("Link to copy", { exact: true })).toHaveValue(`${origin}/stations/creator-desk`); expect(state.requests.some(request => request.method === "POST" && request.path.endsWith("/produce"))).toBe(false); noProduction(state);
});

for (const query of ["?station=missing-station", "?publication=publication-1"]) {
  test(`invalid station route ${query} shows unavailable without selecting another station`, async ({ page }) => {
    const state = await fixture(page); await page.goto(`/${query}`); await expect(page.getByRole("heading", { name: "This shared link is unavailable.", exact: true })).toBeVisible(); expect(state.requests.some(request => request.path.endsWith("/show") || request.path.endsWith("/produce"))).toBe(false); await page.getByRole("link", { name: "Browse stations", exact: true }).click(); await expect(page.getByRole("heading", { name: "Stations", exact: true })).toBeVisible(); await expect(page.getByRole("heading", { name: "This shared link is unavailable.", exact: true })).toHaveCount(0); noProduction(state);
  });
}

for (const layout of [{ name: "desktop-light", width: 1440, height: 900, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const }, { name: "mobile-light", width: 390, height: 844, theme: "light" as const }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" as const }]) {
  test(`creator fixture screens fit ${layout.name}`, async ({ page }) => {
    await page.setViewportSize({ width: layout.width, height: layout.height }); const state = await fixture(page, { seedDraft: true, theme: layout.theme }); await page.goto("/"); await openSeedDraft(page);
    const capture = async (name: string) => { await expect.poll(() => page.evaluate(() => ({ x: document.documentElement.scrollWidth - innerWidth, y: document.documentElement.scrollHeight - innerHeight }))).toEqual({ x: 0, y: 0 }); const directory = process.env.FINALFM_CREATOR_CAPTURE_DIR || (name === "draft" ? process.env.FORMATS_PR2_CAPTURE_DIR : undefined); if (directory) await page.screenshot({ path: join(directory, `creator-${name}-${layout.name}.png`), animations: "disabled" }); expect(state.errors).toEqual([]); };
    await page.getByRole("heading", { name: "Host turns", exact: true }).scrollIntoViewIfNeeded(); await capture("draft"); if(layout.name==="mobile-dark"){await page.locator(".station-detail").evaluate(element=>{element.scrollTop=element.scrollHeight;}); const control=await page.getByRole("button",{name:"Add host turn",exact:true}).boundingBox(),footer=await page.locator(".creator-draft-editor .station-editor-actions").boundingBox(); expect(control!.y+control!.height).toBeLessThanOrEqual(footer!.y+1);}
    await page.getByRole("button", { name: "Review & publish", exact: true }).click(); await capture("publish-review"); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Published as a saved transcript"); const heading = await page.locator(".publication-heading").boundingBox(), container = await page.locator(".station-detail").boundingBox(); expect(heading!.y).toBeGreaterThanOrEqual(container!.y); await capture("publication"); await page.getByRole("link", { name: "All stations", exact: true }).click(); await page.getByRole("button", { name: "Create station", exact: true }).click(); await capture("station-create"); if(layout.name==="mobile-dark"){await page.locator(".station-create-form").evaluate(element=>{element.scrollTop=element.scrollHeight;});const control=await page.getByRole("checkbox",{name:/^Share with the community/}).boundingBox(),footer=await page.locator(".station-create-form .station-editor-actions").boundingBox();expect(control!.y+control!.height).toBeLessThanOrEqual(footer!.y+1);} noProduction(state);
  });
}


test("Free retains private draft reading and download while creation and publication are disabled", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true, plan: "free" }); await page.goto("/"); await openStudio(page);
  await expect(page.getByRole("button", { name: "Write a segment", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Edit a published transcript", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Open draft Fictional creator conversation", exact: true }).click();
  await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue(contentSeed().title);
  await expect(page.getByLabel("Segment title", { exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Save private draft", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Review & publish", exact: true })).toBeDisabled();
  const downloaded = page.waitForEvent("download"); await page.getByRole("button", { name: "Download draft", exact: true }).click();
  const file = await downloaded; expect(file.suggestedFilename()).toBe("rill-draft-1.json"); const path = await file.path(); expect(JSON.parse(await readFile(path!, "utf8")).content.title).toBe(contentSeed().title);
  expect(state.saves).toEqual([]); expect(state.publishes).toEqual([]); expect(state.requests.filter(request => request.path.includes("/drafts") && request.method !== "GET")).toEqual([]); noProduction(state);
});

test("the Studio turn track marks edited and host-changed turns against the published transcript", async ({ page }) => {
  const state = await fixture(page); await page.goto("/"); await openStudio(page);
  await page.getByRole("button", { name: "Edit a published transcript", exact: true }).click(); await page.getByRole("button", { name: "Fictional saved reporting", exact: true }).click(); await page.getByRole("button", { name: "Edit transcript reported-v1", exact: true }).click();
  const track = page.locator(".creator-turn-editor .turn-track");
  // An unchanged copy has nothing to mark; durations are labeled estimates.
  await expect(track).toHaveAccessibleName(/^Host turns: 2 turns, about 0:\d\d\. Mara \d+%, Jules \d+%\.$/);
  await expect(page.locator(".creator-turn-editor .script-track-meta")).toContainText("estimated from word count");
  await expect(page.locator(".creator-turn-editor .script-track-meta")).toContainText("0 turns changed");
  await expect(track.locator("canvas")).toHaveAttribute("aria-hidden", "true");
  await page.getByLabel("Text for turn 1", { exact: true }).fill("A rewritten fictional opening that is clearly longer than the published one.");
  await page.getByRole("combobox", { name: "Host for turn 2", exact: true }).click(); await page.getByRole("option", { name: "Mara", exact: true }).click();
  await expect(track).toHaveAccessibleName(/2 changed since publication\. Mara 100%, Jules 0%\.$/);
  await expect(page.locator(".creator-turn-editor .track-legend")).toContainText("Edited since publication");
  await expect(page.locator(".creator-turn-editor .track-legend")).toContainText("Host changed");
  await expect(page.locator(".creator-turn-editor .track-legend")).toContainText("Turn you are editing");
  // The canvas draws the host-change marker in the problem color above the moved turn.
  const marked = await track.locator("canvas").evaluate((canvas: HTMLCanvasElement) => {
    const { width, height } = canvas, data = canvas.getContext("2d")!.getImageData(0, 0, width, height).data, alert = getComputedStyle(canvas).getPropertyValue("--destructive");
    const probe = document.createElement("canvas").getContext("2d")!; probe.fillStyle = alert; const [r, g, b] = [1, 3, 5].map(i => parseInt(String(probe.fillStyle).slice(i, i + 2), 16));
    let count = 0; for (let i = 0; i < data.length; i += 4) if (data[i + 3] > 200 && Math.abs(data[i] - r) < 12 && Math.abs(data[i + 1] - g) < 12 && Math.abs(data[i + 2] - b) < 12) count++;
    return count;
  });
  expect(marked).toBeGreaterThan(10);
  await page.getByRole("button", { name: "Save private draft", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Private draft saved");
  await page.getByRole("button", { name: "Review & publish", exact: true }).click();
  const review = page.getByRole("dialog");
  await expect(review.getByRole("img", { name: /^Published transcript: 2 turns/ })).toBeVisible();
  await expect(review.getByRole("img", { name: /^This draft: 2 turns, about 0:\d\d, 2 changed since publication\./ })).toBeVisible();
  await expect(review.getByText(/^This draft, revision 2 · about 0:\d\d · 2 turns changed$/)).toBeVisible();
  await review.getByRole("button", { name: "Keep private", exact: true }).click();
  noProduction(state);
});

test("the published transcript shows its turn track, estimated from word count without reading recordings", async ({ page }) => {
  const state = await fixture(page, { seedDraft: true }); await page.goto("/"); await openSeedDraft(page); await publishSeed(page);
  const track = page.locator(".publication-transcript .turn-track");
  await expect(track).toHaveAccessibleName(/^Who speaks when: \d+ turns, about \d:\d\d\./);
  await expect(page.locator(".publication-transcript .script-track-meta")).toContainText("estimated from word count");
  noProduction(state);
});
