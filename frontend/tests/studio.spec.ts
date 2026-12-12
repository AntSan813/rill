import { installRecordingSources, type RecordingSourcesProbe } from "./fixtures/recording-sources";
import { existingOnboarding } from "./fixtures/onboarding";
import { previewSystemSettings } from "./fixtures/system-settings-data";
import { fixtureAccess } from "./fixtures/access";
import { analyticsOwnerSeed, analyticsSystemSeed } from "./fixtures/analytics";
import { feedbackReportSeed } from "./fixtures/feedback-data";
import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { withoutModernAbortSignals } from "./fixtures/older-browser";
import type { SourceConfig, Topic, Connection, Segment } from "../src/lib/api";
import type { ListeningHeartbeat } from "../src/lib/listener-api";
import { FiniteFixture } from "./fixtures/finite-listening";
import { adminNavigation, openAccountPage, openAdmin, openSection, openStation, openStudio, player } from "./fixtures/navigation";

for (const form of ["topic", "source", "interval"] as const) test(`catalog ${form} save draws the shared check and preserves its status`, async ({ page }) => {
  test.setTimeout(60_000);
  const state = await fixture(page); await openAdmin(page, "Sources & topics");
  const admin = page.getByRole("region", { name: "Sources & topics", exact: true });
  await admin.getByRole("tab", { name: form === "source" ? /^Sources/ : /^Topics/ }).click();
  await admin.getByRole("button", { name: form === "source" ? "Edit Example News source" : "Edit Research topic", exact: true }).click();
  if (form === "topic") await page.getByLabel("Topic name", { exact: true }).fill("Edited fictional topic");
  else if (form === "source") await page.getByLabel("Source name", { exact: true }).fill("Edited fictional source");
  else await page.getByLabel("Example News fetch interval (minutes)", { exact: true }).fill("17");
  const button = page.getByRole("button", { name: `Save ${form}`, exact: true });
  await page.clock.install({ time: new Date() }); await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000));
  await page.evaluate(() => {
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) { const animation = animate.call(this, frames, options); animation.pause(); return animation; };
  });
  await button.click(); await expect(button.locator(".success-check")).toHaveAttribute("aria-hidden", "true");
  await expect(button.locator("xpath=ancestor::*[contains(@class, 'station-editor-footer')]").getByRole("status")).toHaveText(`Saving ${form}…`);
  expect(await page.evaluate(() => document.getAnimations().filter(animation => animation.id === "success-check").length)).toBe(1);
  await page.clock.runFor(660); await expect(page.locator(".success-check")).toHaveCount(0);
  expect(form === "topic" ? state.savedTopics : form === "source" ? state.savedSources : state.savedConnections).toHaveLength(1);
  expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
});

test("new topic connections wait until save confirmation finishes", async ({ page }) => {
  const state = await fixture(page); await openAdmin(page, "Sources & topics");
  const admin = page.getByRole("region", { name: "Sources & topics", exact: true });
  await admin.getByRole("tab", { name: /^Topics/ }).click(); await admin.getByRole("button", { name: "Add topic", exact: true }).click();
  const dialog = page.getByRole("dialog"); await dialog.getByLabel("Topic name", { exact: true }).fill("Fictional new topic");
  await page.clock.install({ time: new Date() }); await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000));
  await dialog.getByRole("button", { name: "Save topic", exact: true }).click(); await expect(dialog.locator(".success-check")).toBeVisible();
  await expect(dialog.getByRole("combobox", { name: "Connect a source", exact: true })).toHaveCount(0);
  await page.clock.runFor(660); await expect(dialog.getByRole("combobox", { name: "Connect a source", exact: true })).toBeEnabled();
  await expect(dialog.locator(".success-check")).toHaveCount(0); expect(state.savedTopics).toHaveLength(1);
  expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
});

test("Cancel restores topic connection controls without saving", async ({ page }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width: 390, height: 844 });
  const state = await fixture(page);
  await openSection(page, "Stations"); await openStation(page, "The AI Signal"); await openStudio(page, "Sources");
  await page.getByRole("button", { name: "Edit Research topic", exact: true }).click();
  const existing = page.locator(".connection-row");
  await existing.getByLabel("Example News fetch interval (minutes)", { exact: true }).fill("40");
  await existing.getByRole("checkbox", { name: "Example News", exact: true }).uncheck();
  await existing.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(existing.getByLabel("Example News fetch interval (minutes)", { exact: true })).toHaveValue("2");
  await expect(existing.getByRole("checkbox", { name: "Example News", exact: true })).toBeChecked();
  await expect(existing.getByRole("button", { name: "Save interval", exact: true })).toBeDisabled();
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Edit AI topic", exact: true }).click();
  const added = page.locator(".new-connection");
  await added.getByRole("combobox", { name: "Connect a source", exact: true }).click();
  await page.getByRole("option", { name: "Example News", exact: true }).click();
  await added.getByLabel("Every (minutes)", { exact: true }).fill("45");
  await added.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(added.getByRole("combobox", { name: "Connect a source", exact: true })).toHaveText("Choose a source");
  await expect(added.getByLabel("Every (minutes)", { exact: true })).toHaveValue("15");
  await expect(added.getByRole("button", { name: "Connect", exact: true })).toBeDisabled();
  await page.getByLabel("Topic name", { exact: true }).fill("Unsaved topic");
  await page.locator(".catalog-editor").getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(state.savedTopics).toEqual([]); expect(state.savedConnections).toEqual([]); expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
});

for (const layout of [
  { width: 1440, height: 900, theme: "dark" }, { width: 1440, height: 900, theme: "light" },
  { width: 390, height: 844, theme: "light" }, { width: 390, height: 844, theme: "dark" },
]) test(`catalog station forms stay reachable at ${layout.width} ${layout.theme}`, async ({ page }) => {
  test.setTimeout(90_000);
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
  const state = await fixture(page);
  const capture = async (name: string) => {
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
    if (process.env.W3_CAPTURE_DIR) {
      await page.evaluate(() => document.fonts.ready);
      await page.screenshot({ path: `${process.env.W3_CAPTURE_DIR}/${process.env.W3_CAPTURE_PHASE || "after"}-${name}-${layout.width}-${layout.theme}.png`, animations: "disabled" });
    }
  };
  await openSection(page, "Stations"); await openStation(page, "The AI Signal"); await openStudio(page, "Sources");
  await page.getByRole("button", { name: "Edit Research topic", exact: true }).click();
  await expect(page.getByLabel("Topic name", { exact: true })).toBeVisible(); await capture("topic-editor");
  await page.getByRole("button", { name: "Save interval", exact: true }).scrollIntoViewIfNeeded(); await capture("topic-connections");
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Edit AI topic", exact: true }).click();
  await page.getByRole("button", { name: "Connect", exact: true }).scrollIntoViewIfNeeded(); await capture("topic-new-connection");
  await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Edit Example News source", exact: true }).click();
  await expect(page.getByLabel("Source name", { exact: true })).toBeVisible(); await capture("catalog-source-editor");
  await page.getByRole("checkbox", { name: "Active source", exact: true }).scrollIntoViewIfNeeded();
  await page.locator(".studio-dialog .admin-dialog-body").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await capture("catalog-source-actions");
  await page.getByRole("switch", { name: "Use full articles", exact: true }).click();
  await page.getByLabel("Permitted article hosts", { exact: true }).fill("example.com");
  await page.getByLabel("Permission basis", { exact: true }).fill("Fictional publisher permission for a local test capture. ".repeat(6));
  await page.getByLabel("Permitted article hosts", { exact: true }).scrollIntoViewIfNeeded(); await capture("article-permission-fields");
  await page.locator(".studio-dialog .admin-dialog-body").evaluate(element => { element.scrollTop = element.scrollHeight; });
  await capture("article-permission-actions");
  expect(state.savedTopics).toEqual([]); expect(state.savedSources).toEqual([]); expect(state.savedConnections).toEqual([]);
  expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
});

for (const layout of [
  { width: 1280, height: 900, theme: "dark" }, { width: 1440, height: 900, theme: "dark" },
  { width: 1920, height: 900, theme: "dark" }, { width: 390, height: 844, theme: "light" },
  { width: 1440, height: 900, theme: "light" }, { width: 390, height: 844, theme: "dark" },
]) test(`shared page width uses shell gutters at ${layout.width} ${layout.theme}`, async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize(layout); await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
  const state = await fixture(page);
  await page.route("**/v1/channels/ai-tech/owner-insights?*", route => route.fulfill({ json: analyticsOwnerSeed(30) }));
  await page.route("**/v1/admin/insights?*", route => route.fulfill({ json: analyticsSystemSeed(30) }));
  await page.route("**/v1/admin/reports?*", route => route.fulfill({ json: { reports: [{
    ...feedbackReportSeed, kind: "problem", legacy: true, status: "new",
    data: { description: feedbackReportSeed.text, context: {} },
  }] } }));
  const check = async (name: string, parent: string, child: string) => {
    await expect(page.locator(child).first()).toBeVisible();
    await expect(page.locator(parent).locator(".loading-indicator")).toHaveCount(0);
    await expect.poll(() => page.locator(parent).evaluate((element, selector) => {
      const style = getComputedStyle(element), content = element.querySelector(selector);
      if (!element.isConnected || !content) return Infinity;
      const available = element.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
      return Math.abs(content.getBoundingClientRect().width - available);
    }, child)).toBeLessThan(2);
    const fields = await page.locator(parent).locator('input, textarea, select, [data-slot="select-trigger"]').evaluateAll(elements => elements.map(element => element.getBoundingClientRect().width));
    expect(fields.every(width => width <= 576)).toBe(true);
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
    if (process.env.W3_CAPTURE_DIR) {
      await page.evaluate(() => document.fonts.ready);
      await page.screenshot({ path: `${process.env.W3_CAPTURE_DIR}/width-${name}-${layout.width}-${layout.theme}.png`, animations: "disabled" });
    }
  };
  await openSection(page, "Stations"); await check("stations", ".station-directory", ".station-grid");
  await openStation(page, "The AI Signal"); await check("about", ".station-detail", ".station-tab-panel");
  const studioReady = {
    "Hosts & voices": page.getByRole("heading", { name: "Hosts", exact: true }),
    "Sources": page.getByRole("button", { name: "Save topics & sources", exact: true }),
    "Selection rules": page.getByRole("heading", { name: "What airs", exact: true }),
    "Details": page.getByRole("textbox", { name: "Station name", exact: true }),
    "Audience": page.getByRole("heading", { name: "Audience", exact: true }),
  };
  for (const section of ["Hosts & voices", "Sources", "Selection rules", "Details", "Audience"] as const) {
    await openStudio(page, section);
    await expect(studioReady[section]).toBeVisible();
    await check(section.toLowerCase().replace(/[^a-z]+/g, "-"), ".station-detail", ".station-tab-panel");
  }
  for (const section of ["Your listening", "Preferences"] as const) {
    await openAccountPage(page, section);
    await expect(page.locator(".settings-page h1")).toHaveText(section);
    await check(section.toLowerCase().replace(/ /g, "-"), ".settings-page", section === "Your listening" ? ".listener-overview" : ".settings-page > .listener-section");
  }
  await openAdmin(page);
  for (const section of ["Overview", "Production", "Sources & topics", "Pipeline", "Accounts", "Reports", "Insights", "Advertising"] as const) {
    await adminNavigation(page).getByRole("link", { name: section, exact: true }).click();
    await expect(page.locator(".admin-area-panel h1")).toHaveText(section);
    await check(`admin-${section.toLowerCase().replace(/[^a-z]+/g, "-")}`, ".admin-area-panel", ".admin-area-panel > :first-child");
  }
  expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]); expect(state.auditions).toEqual([]);
});

const hosts = [
  {
    id: "mara",
    name: "Mara",
    role: "anchor",
    personality: "Clear and precise.",
    voice: "marin",
    delivery: "Warm with natural pauses.",
  },
  {
    id: "jules",
    name: "Jules",
    role: "co-host",
    personality: "Curious and technical.",
    voice: "cedar",
    delivery: "Curious and conversational.",
  },
];
const stamp = "2026-10-01T12:00:00Z";
const article = (id: string, title: string) => ({
  id: `source-${id}`,
  publisher: "Example News",
  title,
  url: `https://example.com/${id}`,
  excerpt: "Fictional evidence used for a browser test.",
  labels: ["Technology", "Research"],
  published_at: stamp,
  retrieved_at: stamp,
});
const segment = (id: string, title: string) => ({
  id,
  channel_id: "ai-tech",
  story_id: `story-${id}`,
  story_version: 1,
  title,
  hosts,
  mode: "recap",
  turns: [
    {
      host_id: "mara",
      text: title,
      kind: "fact",
      source_ids: [`source-${id}`],
    },
    {
      host_id: "jules",
      text: "What should we watch next?",
      kind: "question",
      source_ids: [],
    },
  ],
  sources: [article(id, title)],
  created_at: stamp,
  estimated_seconds: 12,
  writer: "fixture",
  review: "model-reviewed",
});
const segments = [
  segment("a", "Smaller models, bigger questions"),
  segment("b", "A new chapter for AI research"),
];
const story = (id: string, title: string, aired = true) => ({
  id: `story-${id}`,
  title,
  summary: "Fictional source excerpt.",
  version: 1,
  labels: ["Technology", "Research"],
  sources: [article(id, title)],
  latest_published_at: stamp,
  updated_at: stamp,
  importance: 0.5,
  breaking: false,
  ...(aired ? { latest_segment_id: id, latest_segment_version: 1 } : {}),
});
const stories = [
  story("a", segments[0].title),
  story("b", segments[1].title),
  story("c", "An unaired research report", false),
];
const selection = {matched_topics:["Research"],publishers:["Example News"],age_hours:1,reasons:["Unchanged reporting; introduced as a recap","Matches Research"],score:{importance:2,relevance:.5,freshness:2.9,coverage:.3,mode:-3,source_preference:0,diversity_penalty:0,total:2.7}};
const show = {
  id: "show",
  channel_id: "ai-tech",
  hosts,
  writer: "fixture",
  created_at: stamp,
  items: segments.map((s, position) => ({
    position,
    segment_id: s.id,
    story_id: s.story_id,
    title: s.title,
    mode: "recap",
    breaking: false,
    selection,
    bridge_after:
      position === 0
        ? [
            {
              host_id: "mara",
              text: "Let's move to the next story.",
              kind: "commentary",
              source_ids: [],
            },
          ]
        : [],
  })),
};

function silence(seconds = 1.6) {
  const length = Math.floor(8000 * seconds) * 2,
    data = Buffer.alloc(44 + length);
  data.write("RIFF", 0);
  data.writeUInt32LE(36 + length, 4);
  data.write("WAVEfmt ", 8);
  data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20);
  data.writeUInt16LE(1, 22);
  data.writeUInt32LE(8000, 24);
  data.writeUInt32LE(16000, 28);
  data.writeUInt16LE(2, 32);
  data.writeUInt16LE(16, 34);
  data.write("data", 36);
  data.writeUInt32LE(length, 40);
  return data;
}

async function fixture(
  page: Page,
  options: {
    preview?: boolean;
    refusal?: boolean;
    empty?: boolean;
    productionGate?: Promise<void>;
    storyCount?: number;
    audioSeconds?: number;
    auditionGate?: Promise<void>;
    settingsConflict?: boolean;
    showCount?: number;
    audioGate?: (path: string) => Promise<void> | undefined;
    audioFailure?: (path: string) => boolean;
    usageEmpty?: boolean;
    usageError?: boolean;
    pricingConflict?: boolean;
    curationPreviewError?: boolean;
    topicConflict?: boolean;
    transitionStyle?: "cue" | "host";
    cachedAudio?: string[];
    role?: "admin" | "listener";
    background?: boolean;
    copiedBackground?: boolean;
    styleConflict?: boolean;
    legacyLengthLimits?: boolean;
  } = {},
) {
  const completed: string[] = [],
    heartbeats: {id:string;body:ListeningHeartbeat}[] = [],
    rendered: string[] = [],
    produced: string[] = [],
    auditions: { hosts: { id: string; voice: string; delivery: string }[] }[] = [],
    savedSettings: { settings_version: number; hosts: typeof hosts }[] = [],
    savedCuration: {settings_version:number;labels:string[];curation:{stories_per_show:number;max_age_hours:number;diversity:string}}[] = [],
    savedPrices: unknown[] = [], savedTopics:Topic[]=[],savedSources:SourceConfig[]=[],savedConnections:Connection[]=[];
  const topics:Topic[]=["AI","Technology","Models","Research","Products","Policy","Business","Infrastructure"].map(name=>({id:`topic-${name.toLowerCase()}`,version:1,name,description:"",keywords:name==="Technology" ? [] : [name.toLowerCase()],enabled:true}));
  const sourceConfigs:SourceConfig[]=[{id:"feed-example",version:1,name:"Example News",url:"https://example.com/rss",kind:"rss",categories:["Technology"],access:"public",enabled:true}];
  const connections:Connection[]=[{source_id:"feed-example",topic_id:"topic-research",version:1,interval_minutes:2,enabled:true,last_success:stamp,last_attempt:stamp,next_due:"2026-10-01T12:02:00Z"}];
  const ready = new Set<string>(options.cachedAudio);
  const jobs=new Map<string,Promise<void>>();
  const recording=async(path:string)=>{
    if(ready.has(path))return;
    const current=jobs.get(path);if(current)return current;
    const job=(async()=>{rendered.push(path);await options.audioGate?.(path);if(options.audioFailure?.(path))throw new Error("The voice provider is busy. Please try again shortly.");ready.add(path);})();
    jobs.set(path,job);void job.finally(()=>{if(jobs.get(path)===job)jobs.delete(path);}).catch(()=>{});return job;
  };
  const finite = new FiniteFixture(stamp);
  const systemSettings = previewSystemSettings(stamp);
  const listenerPreferences = {version:1,favorite_station_ids:[],playback_rate:1,volume:.8,transition_style:options.transitionStyle || "cue"};
  const fixtureSegments: (ReturnType<typeof segment>&Pick<Segment,"memories"|"context"|"references"|"reporting_sources">&{station_development?:number;treatment_epoch?:number;correction_epoch?:number})[] = [
    ...segments,
    ...Array.from({ length: Math.max(0, (options.showCount || 2) - 2) }, (_, index) =>
      segment(`queued-${index}`, `Another fictional report ${index + 1}`),
    ),
  ];
  if (options.background || options.copiedBackground) {
    const current = {...fixtureSegments[0]};
    const memories = ["privacy", "moderation"].map(id => ({story_id:`background-${id}`,title:`Earlier ${id} coverage`,summary:"Fictional background supplied to the hosts.",as_of:stamp,reason:"Related topic",sources:[{...article(id, `Background report about ${id}`),publisher:"Background News"}]}));
    current.reporting_sources = [...current.sources];
    current.sources = [...current.sources, ...memories.flatMap(memory => memory.sources)];
    current.memories = options.copiedBackground ? [] : memories;
    current.context = "A separate note from the author.";
    current.references = [{title:"Author reference",url:"https://example.com/author-reference"}];
    current.turns = current.turns.map((turn, index) => index === 1 ? {...turn, source_ids:["source-privacy"]} : turn);
    fixtureSegments[0] = current;
  }
  const fixtureStories = [...stories, ...fixtureSegments.slice(2).map(s => story(s.id, s.title))];
  const fixtureShow = {
    ...show,
    items: fixtureSegments.map((s, position) => ({
      ...show.items[0], position, segment_id: s.id, story_id: s.story_id, title: s.title,
      bridge_after: position < fixtureSegments.length - 1 ? show.items[0].bridge_after : [],
    })),
  };
  const stationPatches: Record<string, unknown>[] = [];
  const station = {
    id: "ai-tech", name: "The AI Signal", player_style: undefined as string | undefined,
    description: "AI and technology, explained in conversation.",
    owned:true,can_edit:true,category:"my",owner_id:"fixture-owner",visibility:"private",
    hosts: hosts.map(host => ({...host})), labels: ["AI", "Technology"], settings_version: 1,
    curation: {stories_per_show:5,max_age_hours:336,diversity:"balanced",...(options.legacyLengthLimits ? {max_segment_seconds:180,long_form_seconds:420} : {})},
  };
  const pricing = {settings:{version:1,tracking_started_at:stamp,rates:[]},models:[
    {name:"gemini",model:"gemini-3.5-flash-lite",namespace:"fixture",role:"Dialogue & review",tracking_available:true,rate:{provider:"gemini",model:"gemini-3.5-flash-lite",namespace:"fixture",input_per_million:.3,output_per_million:2.5,cached_input_per_million:.03,source:"Fixture rate"}},
    {name:"gemini",model:"gemini-3.8-flash-tts",namespace:"fixture",role:"Host voices",tracking_available:true,rate:{provider:"gemini",model:"gemini-3.8-flash-tts",namespace:"fixture",input_per_million:.5,output_per_million:9,cached_input_per_million:.125,source:"Fixture rate"}},
  ]};
  const usageTotals = {requests:12,retries:1,failed_requests:2,unknown_usage:2,unpriced_requests:2,estimated_usd:.0345,input_tokens:2400,output_tokens:1800,cached_input_tokens:100,thinking_tokens:80};
  const noUsage = {...usageTotals,requests:0,retries:0,failed_requests:0,unknown_usage:0,unpriced_requests:0,estimated_usd:0,input_tokens:0,output_tokens:0,cached_input_tokens:0,thinking_tokens:0};
  const snapshot: { library: typeof stories; edition: typeof show | null } = {
    library: options.empty ? [] : [...fixtureStories, ...Array.from({length: Math.max(0, (options.storyCount || 3) - fixtureStories.length)}, (_,index) => story(`extra-${index}`, `Fictional technology report ${index + 1}`, false))],
    edition: options.empty ? null : fixtureShow,
  };
  await page.route("**/v1/**", async (route) => {
    const request = route.request(),
      path = new URL(request.url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ contentType: "application/json", body: JSON.stringify(options.role ? { mode: "invited", authenticated: true, principal: {account_id:"fixture-account",listener_id:"fixture-listener",handle:"Fixture listener",role:options.role},expires_at:"2099-01-01T00:00:00Z",access:fixtureAccess() } : { mode: "local", authenticated: false }) });
    const json = (value: unknown, status = 200) =>
      route.fulfill({
        status,
        contentType: "application/json",
        body: JSON.stringify(value),
      });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels")
      return json([station]);
    if(path==="/v1/channels/ai-tech/options")return json({topics,sources:sourceConfigs,connections});
    if(path==="/v1/channels/ai-tech"&&request.method()==="PATCH"){
      const body=request.postDataJSON();stationPatches.push(body);
      if(options.styleConflict||body.settings_version!==station.settings_version){options.styleConflict=false;station.settings_version++;return json({error:"settings_changed",message:"Station settings changed in another window. Reload the saved settings before saving."},409);}
      const {settings_version:_version,...patch}=body;Object.assign(station,patch);if(patch.player_style===null)station.player_style=undefined;
      station.settings_version++;return json(station);
    }
    if(path==="/v1/channels/ai-tech")return json(station);
    if(path==="/v1/admin/production")return json({controls_enabled:false,admission_unit:"estimated_usd",concurrency_scope:"single_service_process",hard_dollar_limit_supported:false,report:{policy:{version:1,stopped:false},remaining_microusd:0,totals:{charged:0,settled:0,unresolved:0,unknown_usage:0,unknown_cost:0,estimated_usd:0,charged_microusd:0,unknown_charge:0}},in_flight:{attempts:0,jobs:0}});
    if (path === "/v1/admin/settings/models" && request.method() === "GET") return json(systemSettings.models);
    if (path === "/v1/admin/settings/advertising" && request.method() === "GET") return json(systemSettings.advertising);
    const listeningRoute=path.match(/^\/v1\/listeners\/([^/]+)\/stations\/ai-tech\/(.+)$/);
    if(listeningRoute){
      const listener=listeningRoute[1],endpoint=listeningRoute[2];
      const available=(snapshot.edition?.items||[]).map(item=>fixtureSegments.find(segment=>segment.id===item.segment_id)!).filter(Boolean);
      if(endpoint==="selection")return json(finite.selection(listener,"ai-tech",available.map(segment=>({...finite.candidate("ai-tech",segment,{audio:ready.has(`/v1/segments/${segment.id}/audio`)}),selection})),request.postDataJSON()));
      if(endpoint==="prepare"){
        const body=request.postDataJSON(),projection=finite.selection(listener,"ai-tech",available.map(segment=>finite.candidate("ai-tech",segment,{audio:ready.has(`/v1/segments/${segment.id}/audio`)})),body.selection||{});
        const selected=(body.ahead?[...projection.production_targets!,...[projection.selected,...projection.upcoming].filter(value=>value?.audio_ready)]:[projection.selected]).find(value=>value?.coverage_id===body.expected_coverage_id);
        if(!selected||selected.coverage_id!==body.expected_coverage_id)return json({error:"selection_changed"},409);
        await options.productionGate;
        if(options.refusal)return json({error:"production_failed",message:"Editorial review rejected the segment"},422);
        const exact=available.find(segment=>segment.id===selected.segment_id)!,audioPath=`/v1/segments/${exact.id}/audio`;
        try{await recording(audioPath);}catch(error){return json({error:"provider_busy",message:error instanceof Error?error.message:"Recording failed"},503);}
        const value=finite.prepared("ai-tech",exact,{...fixtureShow,items:(snapshot.edition?.items||[]).filter(item=>item.segment_id===exact.id)});
        if(options.preview)value.segment={...value.segment,review:"source-excerpt-preview",writer:"preview"};
        return json(value);
      }
      const coverageID=endpoint.match(/^segments\/([^/]+)\/coverage$/)?.[1];
      if(coverageID){const exact=fixtureSegments.find(segment=>segment.id===coverageID);return exact?json(finite.coverage("ai-tech",exact)):json({error:"coverage_unknown"},404);}
    }
    if(/\/v1\/listeners\/[^/]+\/preferences$/.test(path)){
      if(request.method()==="PATCH")Object.assign(listenerPreferences,request.postDataJSON(),{version:listenerPreferences.version+1});
      return json(listenerPreferences);
    }
    if(/\/v1\/listeners\/[^/]+\/sessions\//.test(path)){const id=path.split("/").at(-1)!;const body=request.postDataJSON();heartbeats.push({id,body});return json({session_id:id,...body});}
    if(/\/v1\/listeners\/[^/]+\/insights$/.test(path))return json({listener_id:"fixture",tracking_started_at:stamp,from:stamp,to:stamp,days:30,total:{listened_ms:0,sessions:0,finished_stories:0,completed_recordings:0,active_days:0},stations:[],daily:[],recent:[],history_without_listening_time:0});
    if(path==="/v1/topics")return json(topics);
    if (path === "/v1/admin/feed-preview") { const body = request.postDataJSON(); return json({ kind: "rss", url: body.url, name: "Fictional source feed", items: [], allowed_hosts: [new URL(body.url).hostname], alternatives: [] }); }
    if(path==="/v1/admin/pipeline/flow")return json({from:"2026-09-30T12:00:00Z",to:stamp,sources_checked:1,sources_total:1,reports:1,stories_updated:1,segments_made:2,segments_unfinished:0,segments_in_progress:0,unfinished_segments:[]});
    if(path==="/v1/admin/pipeline")return json({at:stamp,sources:sourceConfigs,topics,connections,counts:{sources:sourceConfigs.length,topics:topics.length,articles:4,stories:snapshot.library.length,segments:fixtureSegments.length,shows:1},news:{enabled:true,refreshing:false,producing:false},active_show_id:snapshot.edition?.id||"",editions:snapshot.edition?[snapshot.edition]:[],fetches:[{id:1,source_id:"feed-example",source_name:"Example News",source_version:1,source_snapshot:sourceConfigs[0],connection_snapshots:connections,topic_ids:["topic-research"],started_at:stamp,finished_at:stamp,status:"success",reports:3}],events:[{id:2,at:stamp,kind:"story_evidence",message:"Another source corroborates the same reported text",story_id:"story-a",report_id:"source-a"},{id:1,at:stamp,kind:"source_success",message:"Example News fetch success",source_id:"feed-example",fetch_id:1}]});
    if(path.startsWith("/v1/admin/topics")&&request.method()!=="PUT"){
      const body=request.postDataJSON() as Topic;savedTopics.push({...body});let topic=topics.find(topic=>topic.id===body.id);
      if(options.topicConflict && topic){options.topicConflict=false;topic.version++;topic.description="A newer saved description.";return json({error:"settings_changed",message:"Configuration changed in another window. Reload before saving."},409);}
      if(topic && topic.version!==body.version)return json({error:"settings_changed",message:"Reload before saving."},409);
      if(topic)Object.assign(topic,{...body,version:topic.version+1});else{topic={...body,id:`topic-created-${topics.length}`,version:1};topics.push(topic);}return json(topic);
    }
    if(path.startsWith("/v1/admin/topics/")&&request.method()==="PUT"){
      const body=request.postDataJSON(),[,topicID,sourceID]=path.match(/topics\/([^/]+)\/sources\/([^/]+)/)!;const existing=connections.find(connection=>connection.topic_id===topicID&&connection.source_id===sourceID);
      const value={...body,topic_id:topicID,source_id:sourceID,version:(existing?.version||0)+1};savedConnections.push(value);if(existing)Object.assign(existing,value);else connections.push(value);return json(value);
    }
    if(path==="/v1/admin/sources/capture-stats")return json({from:stamp,to:stamp,sources:sourceConfigs.map(source=>({source_id:source.id,acquired:0,attempted:0}))});
    if(path.startsWith("/v1/admin/sources")){
      const body=request.postDataJSON() as SourceConfig;savedSources.push({...body});let source=sourceConfigs.find(source=>source.id===body.id);if(source)Object.assign(source,{...body,version:source.version+1});else{source={...body,id:`feed-created-${sourceConfigs.length}`,version:1};sourceConfigs.push(source);}return json(source);
    }
    if(path==="/v1/admin/fetches/1")return json({run:{id:1,source_id:"feed-example",source_name:"Example News",source_version:1,source_snapshot:sourceConfigs[0],topic_ids:["topic-research"],started_at:stamp,finished_at:stamp,status:"success",reports:1},reports:[{report:article("a",segments[0].title),version:1,story_id:"story-a"}]});
    if(path==="/v1/admin/reports/source-a")return json({report:article("a",segments[0].title),versions:[{version:1,report:article("a",segments[0].title)}],sources:sourceConfigs,topics:[topics[3]],story_id:"story-a"});
    if (path === "/v1/channels/ai-tech/curation-preview") {
      if(options.curationPreviewError) {options.curationPreviewError=false;return json({error:"unavailable",message:"The lineup is temporarily unavailable."},503);}
      return json({at:stamp,settings_version:station.settings_version,curation:station.curation,total_stories:4,eligible_stories:2,excluded:{too_old:1,outside_topics:1,future_dated:0},publishers:["Example News"],items:fixtureSegments.slice(0,2).map(segment=>({story_id:segment.story_id,title:segment.title,mode:"recap",breaking:false,selection}))});
    }
    if (path === "/v1/channels/ai-tech/curation") {
      const body=request.postDataJSON();savedCuration.push(body);
      if (options.settingsConflict || body.settings_version!==station.settings_version) {
        options.settingsConflict=false;station.settings_version++;station.labels=["Research"];
        return json({error:"settings_changed",message:"Station settings changed in another window. Reload the saved settings before saving."},409);
      }
      station.labels=body.labels;station.curation=body.curation;station.settings_version++;
      return json(station);
    }
    if (path === "/v1/usage") {
      if (options.usageError) return json({error:"unavailable",message:"Usage is temporarily unavailable."},503);
      return json({total:options.usageEmpty ? noUsage : usageTotals,days:Number(new URL(request.url()).searchParams.get("days")),from:stamp,tracking_started_at:stamp,recording_failures:0,
        models:options.usageEmpty ? [] : [{...usageTotals,provider:"gemini",model:"gemini-3.5-flash-lite",namespace:"fixture"}],
        stages:options.usageEmpty ? [] : [{...usageTotals,stage:"dialogue"}],recent:[],
      });
    }
    if (path === "/v1/settings/pricing") {
      if (request.method()==="PATCH") {
        const body=request.postDataJSON();savedPrices.push(body);
        if (options.pricingConflict || body.version!==pricing.settings.version) {options.pricingConflict=false;pricing.settings.version++;return json({error:"pricing_changed",message:"Prices changed in another window. Reload rates before saving."},409);}
        for (const model of pricing.models) {const rate=body.rates.find((rate:{model:string})=>rate.model===model.model);if(rate)model.rate=rate;}
        pricing.settings.version++;
      }
      return json(pricing);
    }
    if (path === "/v1/voices") return json({auditions_available: !options.preview, voices: [
      {id:"marin",name:"Marin",description:"Clear"}, {id:"cedar",name:"Cedar",description:"Conversational"},
      {id:"soft",name:"Soft",description:"Warm"}, {id:"upbeat",name:"Upbeat",description:"Lively"},
    ]});
    if (path === "/v1/channels/ai-tech/hosts") {
      const body = request.postDataJSON();
      savedSettings.push(body);
      if (options.settingsConflict || body.settings_version !== station.settings_version) {
        options.settingsConflict = false;
        station.settings_version++;
        station.hosts[0].voice = "upbeat";
        return json({error:"settings_changed",message:"The voices changed in another window. Reload the current settings before saving."},409);
      }
      station.hosts = station.hosts.map(host => ({...host,...body.hosts.find((item: {id:string}) => item.id === host.id)}));
      station.settings_version++;
      return json(station);
    }
    if (path === "/v1/channels/ai-tech/voice-auditions") {
      const body = request.postDataJSON();
      auditions.push(body);
      await options.auditionGate;
      return json({url:"/v1/voice-auditions/sample/audio",hosts:body.hosts,turns:[],description:"Human-scripted voice audition"});
    }
    if (path === "/v1/capabilities")
      return json({
        ai_generated: true,
        recorded_audio: !options.preview,
        text: { mode: "generated" },
        speech: { mode: options.preview ? "unavailable" : "generated" },
      });
    if (path === "/v1/sources")
      return json(sourceConfigs);
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: !snapshot.edition, interval_seconds: 120, last_success: stamp, feed_errors: [] });
    if (path === "/v1/stories") return json(snapshot.library);
    if (path === "/v1/channels/ai-tech/show")
      return snapshot.edition ? json(snapshot.edition) : json({ error: "not_found" }, 404);
    if(path==="/v1/shows/show")return json(fixtureShow);
    if (path === "/v1/channels/ai-tech/produce") {
      produced.push(path);
      await options.productionGate;
      return options.refusal
        ? json(
            {
              error: "production_failed",
              message: "Editorial review rejected the segment",
            },
            422,
          )
        : json({ ...fixtureShow, id: "new-show" });
    }
    if (path === "/v1/sources/refresh")
      return json({
        feeds: [{ name: "Example News", articles: 3 }],
        import: { added: 0, updated: 0, unchanged: 3, stories: 3 },
      });
    if (path.includes("/completed")) {
      const body=request.postDataJSON(),exact=fixtureSegments.find(segment=>segment.id===body.segment_id)!;
      const result=finite.complete(path.split("/")[3],body,finite.coverage("ai-tech",exact));
      if(result.first)completed.push(body.segment_id);
      return json(result.receipt);
    }
    if (path.endsWith("/audio")) {
      if (request.method() === "HEAD")
        return route.fulfill({ status: ready.has(path) ? 200 : 409,headers:path.includes("/transitions/")&&ready.has(path)?{"Content-Location":`${path}?key=fixture-host`}:{} });
      if (request.method() === "POST") {
        try{await recording(path);}catch(error){return json({error:"provider_busy",message:error instanceof Error?error.message:"Recording failed"},503);}
        return json({ audio: { duration_seconds: 1.6 }, url: path.includes("/transitions/")?`${path}?key=fixture-host`:path });
      }
      const data = silence(path.includes("/transitions/") ? 1.8 : path.includes("/bridges/") ? 0.35 : options.audioSeconds || 1.6);
      const range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) {
        const start = Number(range[1]),
          end = Math.min(
            range[2] ? Number(range[2]) : data.length - 1,
            data.length - 1,
          );
        return route.fulfill({
          status: 206,
          contentType: "audio/wav",
          headers: {
            "Accept-Ranges": "bytes",
            "Content-Range": `bytes ${start}-${end}/${data.length}`,
          },
          body: data.subarray(start, end + 1),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: "audio/wav",
        headers: { "Accept-Ranges": "bytes" },
        body: data,
      });
    }
    if (path.startsWith("/v1/segments/")) {
      const value = fixtureSegments.find((s) => path.endsWith(`/${s.id}`));
      return json(
        options.preview && value
          ? { ...value, review: "source-excerpt-preview", writer: "preview" }
          : value,
      );
    }
    if (path.startsWith("/v1/stories/")) {
      const value = snapshot.library.find((s) => path.endsWith(`/${s.id}`))!;
      return json({
        story: value,
        versions: [value],
        segments: fixtureSegments.filter((s) => s.story_id === value.id),
      });
    }
    return json({ error: "unhandled_fixture", path }, 404);
  });
  await page.goto("/");
  await expect(
    page.getByRole("heading", { name: "The AI Signal", exact: true }),
  ).toBeVisible();
  return { completed, heartbeats, rendered, produced, snapshot, fixtureSegments, station, stationPatches, auditions, savedSettings, savedCuration, savedPrices, savedTopics,savedSources,savedConnections,topics,sourceConfigs,connections,listenerPreferences };
}

test("playback completes stories without spoken bridges and continues across views", async ({
  page,
}) => {
  const state = await fixture(page);
  expect(state.rendered).toEqual([]);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await openSection(page, "Stories");
  await expect(
    page
      .getByRole("contentinfo", { name: "Persistent player" })
      .getByRole("button", { name: "Pause", exact: true }),
  ).toBeVisible();
  await expect.poll(() => state.completed.slice(0, 2)).toEqual(["a", "b"]);
  expect(state.rendered.slice(0, 2)).toEqual([
    "/v1/segments/a/audio",
    "/v1/segments/b/audio",
  ]);
  expect(state.rendered.some(path=>path.includes("/bridges/"))).toBe(false);
  expect(state.produced).toEqual([]);
  await expect(
    page.getByRole("contentinfo", { name: "Persistent player" }),
  ).toContainText("Caught up");
  await page.getByRole("button", { name: "Pause waiting", exact: true }).first().click();
});

for (const motion of ["no-preference", "reduce"] as const) test(`the header mark turns only while audio is audible (${motion} motion)`, async ({ page }) => {
  await page.emulateMedia({ reducedMotion: motion });
  await fixture(page);
  const mark = page.getByRole("link", { name: "Rill home", exact: true }).locator(".rill-mark");
  const grooves = () => mark.locator(".rill-mark-groove").evaluateAll(elements => elements.flatMap(element => element.getAnimations().map(animation => animation.playState)));
  const expected = (state: "paused" | "running") => motion === "reduce" ? [] : [state];
  await expect(mark).not.toHaveAttribute("data-turning");
  expect(await grooves()).toEqual(expected("paused"));
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(mark).toHaveAttribute("data-turning", "true");
  await expect.poll(grooves).toEqual(expected("running"));
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  await expect(mark).not.toHaveAttribute("data-turning");
  await expect.poll(grooves).toEqual(expected("paused"));
});

async function openStationSettings(page:Page,section:"Hosts"|"Curation") {
  await openSection(page,"Stations");
  await openStation(page,"The AI Signal");
  await openStudio(page,section==="Hosts"?"Hosts & voices":"Selection rules");
}
async function openSystemSettings(page:Page) {
  await openAdmin(page,"Production");
}

type RadioProbe = {constructedAudio:HTMLAudioElement[];story:HTMLAudioElement|null;hosts:HTMLAudioElement[];cues:{audio:HTMLAudioElement;ended:boolean;duration:number;digest:string}[];events:{kind:"story"|"host";event:"playing"|"pause"|"ended";at:number;handledAt?:number;ended:boolean;src:string}[]};
async function observeRadio(page:Page, blockCues=false) {
  await installRecordingSources(page);
  await page.addInitScript(({blockCues})=>{
    const target=window as RecordingSourcesProbe & {finalfmRadio:RadioProbe};
    target.finalfmRadio={constructedAudio:[],story:null,hosts:[],cues:[],events:[]};
    const observedEvents = new WeakMap<Event, RadioProbe["events"][number]>();
    const NativeAudio=window.Audio;
    window.Audio=class extends NativeAudio {
      constructor(src?:string){
        super(src);
        target.finalfmRadio.constructedAudio.push(this);
        for(const event of ["playing","pause","ended"] as const)this.addEventListener(event,(nativeEvent)=>{
          const kind=target.recordingSource(this.src).includes("/v1/segments/")?"story":target.recordingSource(this.src).includes("/transitions/")?"host":null;
          if(kind){
            const observed: RadioProbe["events"][number] = {kind,event,at:performance.now(),ended:this.ended,src:target.recordingSource(this.src)};
            target.finalfmRadio.events.push(observed);
            observedEvents.set(nativeEvent, observed);
          }
          // Capture the cue before its end handler clears the shared source.
          if(event==="ended"&&target.recordingSource(this.src).startsWith("blob:")){
            const cue=target.finalfmRadio.cues.filter(cue=>cue.audio===this).at(-1);
            if(cue)cue.ended=true;
          }
        });
        this.addEventListener("playing",()=>{
          // The app installed its stop handlers before play(). Observe their
          // completion too, retaining the source captured before they replace it.
          const afterStop = (event: Event) => {
            const observed = observedEvents.get(event);
            // Natural endings pause first; accounting stops in the ended handler.
            if (event.type === "pause" && observed?.ended) return;
            if (observed) observed.handledAt = performance.now();
            this.removeEventListener("pause", afterStop);
            this.removeEventListener("ended", afterStop);
          };
          this.addEventListener("pause", afterStop);
          this.addEventListener("ended", afterStop);
          if(target.recordingSource(this.src).includes("/v1/segments/"))target.finalfmRadio.story=this;
          // One element now plays multiple cues and stories. Later speech must
          // not overwrite the duration measured for a completed cue.
          const cue=target.recordingSource(this.src).startsWith("blob:")?target.finalfmRadio.cues.filter(cue=>cue.audio===this).at(-1):null;
          if(cue&&Number.isFinite(this.duration))cue.duration=this.duration;
        });
        this.addEventListener("play",()=>{
          if(target.recordingSource(this.src).includes("/v1/segments/"))target.finalfmRadio.story=this;
          if(target.recordingSource(this.src).includes("/transitions/"))target.finalfmRadio.hosts.push(this);
          if(!target.recordingSource(this.src).startsWith("blob:"))return;
          const cue={audio:this,ended:false,duration:this.duration,digest:""};
          target.finalfmRadio.cues.push(cue);
          void fetch(this.src).then(response=>response.arrayBuffer()).then(data=>crypto.subtle.digest("SHA-256",data)).then(digest=>{cue.digest=Array.from(new Uint8Array(digest),byte=>byte.toString(16).padStart(2,"0")).join("");});
        });
      }
      override play(){if(blockCues&&target.recordingSource(this.src).startsWith("blob:"))return Promise.reject(new DOMException("Fixture blocks cosmetic audio","NotAllowedError"));return super.play();}
    };
  },{blockCues});
}
async function bufferedRadioHost(page: Page, variant: 0 | 1 = 0) {
  await expect.poll(() => page.evaluate(variant => {
    const probe = window as RecordingSourcesProbe & { finalfmRadio: RadioProbe };
    return probe.finalfmRadio.constructedAudio.some(audio => {
      const source = probe.recordingSources[audio.src];
      if (!source || audio.readyState < 3) return false;
      const url = new URL(source);
      return url.pathname === `/v1/channels/ai-tech/transitions/a/b/${variant}/audio` && url.searchParams.get("key") === "fixture-host";
    });
  }, variant), { message: `Host variant ${variant} must buffer fetched recording bytes before the boundary` }).toBe(true);
}
async function finishRadioStory(page:Page) {
  await expect.poll(()=>page.evaluate(()=>{
    const audio=(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.story;
    return !!audio&&!audio.paused&&!audio.ended&&Number.isFinite(audio.duration);
  })).toBeTruthy();
  await page.evaluate(()=>{
    const audio=(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.story;
    if(!audio||audio.paused||!Number.isFinite(audio.duration))throw new Error("Expected a playing story recording");
    audio.currentTime=audio.duration-.04;
  });
}

test("Stories keeps completed rows before incoming current and upcoming stories across batches",async({page})=>{
  await observeRadio(page);
  const state=await fixture(page,{showCount:3,audioSeconds:30});
  const panel=page.getByRole("complementary",{name:"Up next",exact:true});
  await expect(panel.getByRole("heading",{name:"Up next",exact:true})).toBeVisible();
  await expect(panel.locator(".coverage, .story-art")).toHaveCount(0);
  await expect(panel.getByRole("button",{name:`Play story: ${segments[1].title}`,exact:true})).toHaveAccessibleDescription("Queued. Being recorded.");
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  const began=await page.evaluate(()=>performance.now());
  await finishRadioStory(page);
  await expect(panel.locator('[data-story-status="current"]')).toContainText(segments[1].title);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(panel.locator('[data-story-status="played"]')).toContainText(segments[0].title);
  // Completed stories fold into Already heard, below the list in play order.
  await expect(panel.locator('[data-story-status="played"]')).toBeHidden();
  await panel.getByRole("button",{name:/^Already heard/}).click();
  await expect(panel.locator('[data-story-status="played"]')).toBeVisible();
  await expect(panel.getByRole("button",{name:`Replay story: ${segments[0].title}`,exact:true})).toHaveAccessibleDescription("Played.");
  await expect(panel.getByRole("button",{name:`Play story: ${segments[1].title}`,exact:true})).toHaveAccessibleDescription("Current story.");
  expect(await panel.locator("li").evaluateAll(rows=>rows.map(row=>row.getAttribute("data-story-status")))).toEqual(["current","queued","played"]);
  const tones=await panel.locator(".queue-copy > strong").evaluateAll(headlines=>headlines.map(headline=>getComputedStyle(headline).color));
  expect(new Set(tones).size).toBe(3);
  await finishRadioStory(page);await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(panel.locator('[data-story-status="current"]')).toContainText("Another fictional report 1");
  await finishRadioStory(page);
  await expect(page.getByRole("heading",{name:"You're caught up.",exact:true})).toBeVisible();
  expect(state.produced).toEqual([]);
  await expect(panel.locator('[data-story-status="played"]')).toHaveCount(3);
  const incoming=segment("incoming","A fresh fictional arrival");state.fixtureSegments.push(incoming);state.snapshot.library=[...state.snapshot.library,story(incoming.id,incoming.title)];state.snapshot.edition={...show,id:"incoming-show",items:[{...show.items[0],segment_id:incoming.id,story_id:incoming.story_id,title:incoming.title}]};
  await page.evaluate(()=>window.dispatchEvent(new Event("focus")));
  await expect(panel.locator('[data-story-status="current"]')).toHaveCount(1);
  await expect(panel.locator('[data-story-status="current"]')).toContainText(incoming.title);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  const elapsed=await page.evaluate(start=>performance.now()-start,began);
  await expect.poll(()=>state.heartbeats.filter(item=>item.body.ended).length).toBe(1);
  expect(new Set(state.heartbeats.map(item=>item.id)).size).toBe(1);
  const cues=await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues.map(({ended,duration,digest})=>({ended,duration,digest})));
  expect(cues).toHaveLength(3);
  for(const cue of cues){expect(cue.ended).toBeTruthy();expect(cue.duration).toBeCloseTo(1,2);expect(cue.digest).not.toBe("");}
  expect(new Set(cues.map(cue=>cue.digest)).size).toBe(3);
  expect(state.heartbeats.find(item=>item.body.ended)!.body.listened_ms).toBeLessThan(elapsed-cues.reduce((sum,cue)=>sum+cue.duration*750,0));
  expect(state.completed).toEqual(["a","b","queued-0"]);
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio","/v1/segments/incoming/audio"]);
  await panel.getByRole("button",{name:`Sources for ${segments[0].title}`,exact:true}).first().click();
  await expect(page.getByRole("dialog").getByRole("link",{name:segments[0].title,exact:true})).toBeVisible();
});

test("canceling a between-story cue stops it and a later play resumes the story directly",async({page})=>{
  await observeRadio(page);
  const state=await fixture(page,{audioSeconds:30});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await finishRadioStory(page);
  await expect(page.locator(".current-story-label").getByText("Up next",{exact:true})).toBeVisible();
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues.length)).toBe(1);
  await page.getByRole("button",{name:"Cancel audio preparation",exact:true}).first().click();
  await expect(page.getByText("Paused",{exact:true})).toBeVisible();
  await page.waitForTimeout(650);
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues[0].audio.paused)).toBeTruthy();
  expect(state.completed).toEqual(["a"]);
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.getByRole("region",{name:"Now playing",exact:true})).toContainText(segments[1].title);
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues.length)).toBe(1);
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio"]);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
});

test("blocked transition audio does not interrupt the next story and played stories can be replayed",async({page})=>{
  await observeRadio(page,true);
  const state=await fixture(page,{audioSeconds:30});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await finishRadioStory(page);
  const panel=page.getByRole("complementary",{name:"Up next",exact:true});
  await expect(panel.locator('[data-story-status="current"]')).toContainText(segments[1].title);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
  await panel.getByRole("button",{name:/^Already heard/}).click();
  await panel.getByRole("button",{name:`Replay story: ${segments[0].title}`,exact:true}).click();
  await expect(panel.locator('[data-story-status="current"]')).toContainText(segments[0].title);
  await expect(panel.locator('[data-story-status="played"]')).toHaveCount(1);
  await expect(panel.locator('[data-story-status="queued"]')).toHaveCount(0);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  expect(state.completed).toEqual(["a"]);
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio"]);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
});

test("host segues are a saved choice, buffer one pair and stay outside story listening metrics",async({page})=>{
  test.setTimeout(60_000); // Includes a second cold Vite module startup after reload.
  await observeRadio(page);
  const state=await fixture(page,{audioSeconds:30,showCount:3});
  await openAccountPage(page,"Preferences");
  const transition=page.getByRole("radio",{name:/^Host segue/});
  await transition.check();
  await expect.poll(()=>state.listenerPreferences.transition_style).toBe("host");
  expect(state.rendered).toEqual([]);
  await page.reload();
  await expect(transition).toBeChecked();
  await openSection(page,"Listen");
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  const pair="/v1/channels/ai-tech/transitions/a/b/0/audio";
  await expect.poll(()=>state.rendered.slice().sort()).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio",pair].sort());
  await bufferedRadioHost(page, 0);
  await finishRadioStory(page);
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.hosts.length)).toBe(1);
  await expect(page.locator(".current-story-label").getByText("Up next",{exact:true})).toBeVisible();
  expect(state.completed).toEqual(["a"]);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.events.some(value=>value.event==="pause"&&value.src.includes("/v1/segments/b/audio")))).toBeTruthy();
  const intervals=await page.evaluate(()=>{
    const events=(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.events;
    const firstStory=events.find(value=>value.event==="playing"&&value.src.includes("/v1/segments/a/audio"))!;
    const firstEnded=events.find(value=>value.event==="ended"&&value.src.includes("/v1/segments/a/audio"))!;
    const nextStory=events.find(value=>value.event==="playing"&&value.src.includes("/v1/segments/b/audio"))!;
    const lastStory=events.find(value=>value.event==="pause"&&value.src.includes("/v1/segments/b/audio"))!;
    const hostStart=events.find(value=>value.kind==="host"&&value.event==="playing")!;
    const hostEnd=events.find(value=>value.kind==="host"&&value.event==="ended")!;
    if (firstEnded.handledAt === undefined || hostEnd.handledAt === undefined) throw new Error("Expected media stop observations after the app handlers");
    return {elapsed:lastStory.at-firstStory.at,segue:hostEnd.at-hostStart.at,
      stories:[firstEnded.handledAt-firstStory.at,lastStory.at-nextStory.at],
      beforeHost:hostStart.at-firstEnded.handledAt,afterHost:nextStory.at-hostEnd.handledAt};
  });
  await expect.poll(()=>state.heartbeats.filter(item=>item.body.ended).length).toBe(1);
  expect(new Set(state.heartbeats.map(item=>item.id)).size).toBe(1);
  const final=state.heartbeats.find(item=>item.body.ended)!.body;
  expect(final.segments.map(value=>value.segment_id)).toEqual(["a","b"]);
  // Handler windows must not overlap actual host speech on either side.
  expect(intervals.beforeHost).toBeGreaterThanOrEqual(0);
  expect(intervals.afterHost).toBeGreaterThanOrEqual(0);
  for(const [index,value] of final.segments.entries()){
    expect(value.listened_ms).toBeGreaterThan(0);
    expect(value.listened_ms).toBeLessThanOrEqual(Math.ceil(intervals.stories[index]));
  }
  expect(intervals.segue).toBeGreaterThan(1300);
  // Include the first story's playback before successor buffering completes,
  // and exclude the entire observed segue rather than a fixed estimate.
  expect(final.listened_ms).toBeLessThanOrEqual(Math.ceil(intervals.elapsed-intervals.segue));
  expect(state.completed).toEqual(["a"]);
  expect(state.rendered.filter(path=>path===pair)).toHaveLength(1);
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues.length)).toBe(0);
});

test("a slow host line falls back to the quick cue without late autoplay",async({page})=>{
  await observeRadio(page);
  let release=()=>{};const gate=new Promise<void>(resolve=>{release=resolve;});
  const pair="/v1/channels/ai-tech/transitions/a/b/0/audio";
  const state=await fixture(page,{audioSeconds:30,transitionStyle:"host",audioGate:path=>path===pair?gate:undefined});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect.poll(()=>state.rendered.includes(pair)).toBeTruthy();
  await finishRadioStory(page);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  release();
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  const probe=await page.evaluate(()=>{const radio=(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio;return {hosts:radio.hosts.length,cues:radio.cues.length};});
  expect(probe).toEqual({hosts:0,cues:1});
  expect(state.completed).toEqual(["a"]);
  expect(state.rendered.filter(path=>path===pair)).toHaveLength(1);
});

for (const failure of ["rejection", "stall"] as const) test(`a buffered host playback ${failure} falls back to the cue before the next story`, async ({ page }) => {
  await observeRadio(page);
  const state = await fixture(page, { audioSeconds: 30, transitionStyle: "host" });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await bufferedRadioHost(page, 0);
  await page.evaluate(failure => {
    const target = window as RecordingSourcesProbe;
    const play = HTMLMediaElement.prototype.play;
    HTMLMediaElement.prototype.play = function () {
      if (!target.recordingSource(this.src).includes("/transitions/")) return play.call(this);
      if (failure === "rejection") return Promise.reject(new DOMException("Fixture host playback rejected", "NotAllowedError"));
      const ready = play.call(this);
      void ready.then(() => this.dispatchEvent(new Event("stalled")));
      return ready;
    };
  }, failure);
  await finishRadioStory(page);
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(await page.evaluate(() => (window as Window & { finalfmRadio: RadioProbe }).finalfmRadio.cues.length)).toBe(1);
  expect(state.completed).toEqual(["a"]);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
});

test("a rejected preferred host line reuses a cached alternative without generating it",async({page})=>{
  await observeRadio(page);
  const primary="/v1/channels/ai-tech/transitions/a/b/0/audio",alternative="/v1/channels/ai-tech/transitions/a/b/1/audio";
  const state=await fixture(page,{audioSeconds:30,transitionStyle:"host",cachedAudio:[alternative],audioFailure:path=>path===primary});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await bufferedRadioHost(page, 1);
  await finishRadioStory(page);
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.hosts.length)).toBe(1);
  // The shared element loads the host line before it reports playing.
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.events.find(value=>value.kind==="host"&&value.event==="playing")?.src)).toContain("/transitions/a/b/1/audio?key=fixture-host");
  expect(state.rendered.filter(path=>path===alternative)).toEqual([]);
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  expect(state.completed).toEqual(["a"]);
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.cues.length)).toBe(0);
});

test("canceling a spoken segue stops it and resumes the next conversation directly",async({page})=>{
  await observeRadio(page);
  const state=await fixture(page,{audioSeconds:30,transitionStyle:"host"});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await bufferedRadioHost(page, 0);
  await finishRadioStory(page);
  await expect.poll(()=>page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.hosts.length)).toBe(1);
  await page.getByRole("button",{name:"Cancel audio preparation",exact:true}).first().click();
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.hosts[0].paused)).toBeTruthy();
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing",{exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  expect(state.completed).toEqual(["a"]);
  expect(await page.evaluate(()=>(window as Window & {finalfmRadio:RadioProbe}).finalfmRadio.hosts.length)).toBe(1);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
});

test("admin toggle inspects fetches, report history and editions without generation",async({page})=>{
  const state=await fixture(page);
  await openAdmin(page,"Pipeline");
  const admin=page.getByRole("region",{name:"Pipeline",exact:true});
  await expect(admin.getByRole("heading",{name:"Pipeline",exact:true})).toBeVisible();
  await admin.getByText("Activity log",{exact:true}).click();
  await admin.getByRole("log").getByRole("button",{name:/Source checked.*Example News/}).click();
  const dialog=page.getByRole("dialog");await expect(dialog).toContainText("Source settings used");
  await expect(dialog).toContainText("Article update 1");
  await dialog.getByRole("button",{name:segments[0].title,exact:false}).click();
  await expect(dialog).toContainText("Article updates");
  await dialog.getByRole("button",{name:"Follow the story",exact:false}).click();
  await expect(dialog).toContainText("From Update 1");await expect(dialog.getByRole("heading",{name:/conversations? written/,exact:false})).toBeVisible();
  await page.keyboard.press("Escape");
  await admin.getByRole("tab",{name:"Queues",exact:true}).click();
  await expect(admin.getByRole("heading",{name:"Current queue",exact:true})).toBeVisible();
  await admin.getByText("Link to the next story",{exact:true}).click();
  await expect(admin).toContainText("Let's move to the next story.");
  await openSection(page,"Listen");
  await expect(page.getByRole("heading",{name:"The AI Signal",exact:true})).toBeVisible();
  expect(state.produced).toEqual([]);expect(state.rendered).toEqual([]);expect(state.completed).toEqual([]);expect(state.savedTopics).toEqual([]);
});

test("admin creates a reusable source and connects an editable topic at its own cadence",async({page})=>{
  const state=await fixture(page);await openAdmin(page,"Sources & topics");
  const admin=page.getByRole("region",{name:"Sources & topics",exact:true});
  await admin.getByRole("tab",{name:/^Sources/}).click();await admin.getByRole("button",{name:"Add source",exact:true}).click();
  const dialog=page.getByRole("dialog");await dialog.getByLabel("Source name",{exact:true}).fill("Model Wire");await dialog.getByLabel("Website or feed address",{exact:true}).fill("https://example.com/models.xml");await dialog.getByRole("button",{name:"Find",exact:true}).click();await expect(dialog.getByRole("region",{name:"Latest items",exact:true})).toBeVisible();await dialog.getByLabel("Category tags",{exact:true}).fill("Research, Technology");await dialog.getByRole("button",{name:"Save source",exact:true}).click();await expect(dialog).not.toBeVisible();await expect(admin.getByRole("heading",{name:"Model Wire",exact:true})).toBeVisible();
  await admin.getByRole("tab",{name:/^Topics/}).click();await admin.getByRole("button",{name:"Add topic",exact:true}).click();await dialog.getByLabel("Topic name",{exact:true}).fill("Open models");await dialog.getByLabel("Keywords",{exact:true}).fill("weights, open model");await dialog.getByRole("button",{name:"Save topic",exact:true}).click();await expect(dialog.getByRole("combobox",{name:"Connect a source",exact:true})).toBeEnabled();
  await dialog.getByRole("combobox",{name:"Connect a source",exact:true}).click();await page.getByRole("option",{name:"Model Wire",exact:true}).click();await dialog.locator(".new-connection").getByLabel("Every (minutes)",{exact:true}).fill("17");await dialog.getByRole("button",{name:"Connect",exact:true}).click();await expect(dialog.getByRole("spinbutton",{name:"Model Wire fetch interval (minutes)",exact:true})).toHaveValue("17");
  expect(state.savedSources[0]).toMatchObject({name:"Model Wire",kind:"rss",categories:["Research","Technology"]});expect(state.savedTopics[0]).toMatchObject({name:"Open models",keywords:["weights","open model"]});expect(state.savedConnections[0]).toMatchObject({interval_minutes:17,enabled:true});
  await page.keyboard.press("Escape");await expect(dialog).toHaveCount(0);await openStationSettings(page,"Curation");await page.getByRole("button",{name:"Edit curation",exact:true}).click();await expect(page.getByRole("checkbox",{name:"Open models",exact:true})).toBeVisible();expect(state.produced).toEqual([]);expect(state.rendered).toEqual([]);
});

test("mobile admin and its connection editor preserve a fixed document",async({page})=>{
  await page.setViewportSize({width:390,height:844});await fixture(page);
  for(const [area,sections] of [["Pipeline",["Pipeline","Queues"]],["Sources & topics",["Topics","Sources"]]] as const){await openAdmin(page,area);const page_admin=page.getByRole("region",{name:area,exact:true});for(const section of sections){await page_admin.getByRole("tab",{name:new RegExp(`^${section}`)}).click();expect(await page.evaluate(()=>({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual({width:390,height:844});}}
  const admin=page.getByRole("region",{name:"Sources & topics",exact:true});
  await admin.getByRole("tab",{name:/^Topics/}).click();await admin.getByRole("button",{name:"Edit Research topic",exact:true}).click();
  const dialog=page.getByRole("dialog");await dialog.locator(".connection-editor").scrollIntoViewIfNeeded();
  await expect(dialog.getByRole("spinbutton",{name:"Example News fetch interval (minutes)",exact:true})).toBeInViewport();
  await expect(dialog.getByRole("heading",{name:"Research topic",exact:true})).toBeInViewport();await expect(dialog.getByRole("button",{name:"Close",exact:true})).toBeInViewport();
  expect(await dialog.evaluate(element=>element.scrollTop)).toBe(0);expect(await dialog.locator(".admin-dialog-body").evaluate(element=>element.scrollTop)).toBeGreaterThan(0);
  expect(await page.evaluate(()=>({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual({width:390,height:844});
  await dialog.getByRole("button",{name:"Close",exact:true}).click();await expect(dialog).not.toBeVisible();await openSection(page,"Listen");await expect(admin).not.toBeVisible();
});

test("a stale topic save keeps the draft until its saved rules are reloaded",async({page})=>{
  const state=await fixture(page,{topicConflict:true});await openAdmin(page,"Sources & topics");const admin=page.getByRole("region",{name:"Sources & topics",exact:true});await admin.getByRole("tab",{name:/^Topics/}).click();await admin.getByRole("button",{name:"Edit Research topic",exact:true}).click();const dialog=page.getByRole("dialog");await dialog.getByLabel("Description",{exact:true}).fill("My unsaved description.");await dialog.getByRole("button",{name:"Save topic",exact:true}).click();await expect(dialog.getByRole("alert")).toContainText("Reload before saving");await expect(dialog.getByLabel("Description",{exact:true})).toHaveValue("My unsaved description.");await dialog.getByRole("button",{name:"Reload saved topic",exact:true}).click();await expect(dialog.getByLabel("Description",{exact:true})).toHaveValue("A newer saved description.");expect(state.produced).toEqual([]);expect(state.rendered).toEqual([]);
});

test("active station playback bounds each occurrence's preparation and reuses saved recordings", async ({page}) => {
  const state = await fixture(page, {audioSeconds:60,showCount:4});
  expect(state.rendered).toEqual([]);
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio"]);
  await expect(async () => {
    const selected = page.waitForRequest(request => new URL(request.url()).pathname.endsWith("/selection"), { timeout: 1000 });
    const [request] = await Promise.all([selected, page.evaluate(() => window.dispatchEvent(new Event("focus")))]);
    const response = await request.response();
    expect(response).not.toBeNull(); await response!.finished();
    await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  }).toPass({ timeout: 7000 });
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio"]);
  await page.getByRole("button", {name:"Pause",exact:true}).first().click();
  expect(state.completed).toEqual([]);
  expect(state.produced).toEqual([]);
  await page.reload();
  await expect(page.getByRole("button", {name:"Play",exact:true}).first()).toBeVisible();
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio"]);
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio","/v1/segments/queued-0/audio","/v1/segments/queued-1/audio"]);
  await page.getByRole("button", {name:"Pause",exact:true}).first().click();
  for (const path of state.rendered) expect(state.rendered.filter(value => value === path)).toHaveLength(1);
  expect(state.produced).toEqual([]); expect(state.completed).toEqual([]);
});

test("a slow next recording is awaited at the boundary without issuing it twice", async ({page}) => {
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, {audioSeconds:60,audioGate:path => path === "/v1/segments/b/audio" ? gate : undefined});
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio"]);
  const seek = page.getByRole("slider", {name:"Playback position",exact:true}).first();
  await expect(seek).toHaveAttribute("aria-valuemax", "60");
  await seek.focus();
  await page.keyboard.press("End");
  await expect.poll(() => state.completed).toEqual(["a"]);
  await expect(page.locator('.station-wait[data-wait="preparing"]').getByRole("heading",{name:segments[1].title,exact:true})).toBeVisible();
  await expect(page.locator(".player-stage")).toHaveAttribute("data-preparing", "true");
  expect(state.rendered).toEqual(["/v1/segments/a/audio","/v1/segments/b/audio"]);
  release();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await page.getByRole("button", {name:"Pause",exact:true}).first().click();
  expect(state.rendered.filter(path => path === "/v1/segments/b/audio")).toHaveLength(1);
  expect(state.completed).toEqual(["a"]);
});

test("pausing abandons the next recording without letting a late result autoplay",async({page})=>{
  let release=()=>{};const gate=new Promise<void>(resolve=>{release=resolve;});
  const next="/v1/segments/b/audio";
  const state=await fixture(page,{audioSeconds:60,showCount:4,audioGate:path=>path===next ? gate : undefined});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio",next,"/v1/segments/queued-0/audio"]);
  const abandoned=page.waitForEvent("requestfailed",request=>new URL(request.url()).pathname==="/v1/listeners/"+request.headers()["x-finalfm-listener"]+"/stations/ai-tech/prepare"&&request.method()==="POST");
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  await abandoned;release();
  await expect(page.getByText("Paused",{exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[0].title);
  expect(state.completed).toEqual([]);expect(state.produced).toEqual([]);
  expect(state.rendered).toEqual(["/v1/segments/a/audio",next,"/v1/segments/queued-0/audio"]);
});

for (const action of ["cancel", "replace the queue"] as const) {
  test(`${action} leaves a pending recording without accepting its late response`, async ({page}) => {
    let release = () => {};
    const gate = new Promise<void>(resolve => { release = resolve; });
    const active = "/v1/segments/a/audio";
    const state = await fixture(page, {audioSeconds:60,showCount:4,audioGate:path => path === active ? gate : undefined});
    await page.getByRole("button", {name:"Play",exact:true}).first().click();
    await expect.poll(() => state.rendered).toEqual([active]);
    const canceled = page.waitForEvent("requestfailed", request => new URL(request.url()).pathname.endsWith("/stations/ai-tech/prepare") && request.method() === "POST");
    if (action === "cancel") {
      await page.locator(".station-wait").getByRole("button", {name:"Pause",exact:true}).click();
      await expect(page.getByRole("button", {name:"Resume listening",exact:true})).toBeVisible();
    } else {
      await page.getByRole("button", {name:"Search stories",exact:true}).click();
      await page.getByRole("textbox", {name:"Search the story library"}).fill("A new chapter");
      await page.locator(".library-story").getByRole("button", {name:"Listen",exact:true}).click();
      const footer = player(page);
      await expect(footer).toContainText(segments[1].title);
      await expect(footer.getByRole("button", {name:"Pause",exact:true})).toBeVisible();
    }
    release();
    await canceled;
    expect(state.rendered).toEqual(action === "cancel" ? [active] : [active,"/v1/segments/b/audio"]);
    expect(state.completed).toEqual([]);
    if (action === "cancel") await expect(page.getByText("Now playing", {exact:true})).not.toBeVisible();
    else await player(page).getByRole("button", {name:"Pause",exact:true}).click();
  });
}

test("a delayed next recording holds its boundary and retries automatically", async ({page}) => {
  let busy = true;
  const next = "/v1/segments/b/audio";
  const state = await fixture(page, {audioSeconds:60,audioFailure:path => path === next && busy});
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio",next]);
  await expect(page.getByRole("alert")).toHaveCount(0);
  const seek = page.getByRole("slider", {name:"Playback position",exact:true}).first();
  await expect(seek).toHaveAttribute("aria-valuemax", "60");
  await seek.focus();
  await page.keyboard.press("End");
  await expect(page.locator('.station-wait[data-wait="preparing"]').getByText("Getting this story ready. It starts on its own when the recording is done.",{exact:true})).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expect.poll(() => state.rendered.filter(path => path === next).length).toBeGreaterThanOrEqual(2);
  busy = false;
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await page.getByRole("button", {name:"Pause",exact:true}).first().click();
  expect(state.rendered.filter(path => path === next).length).toBeGreaterThanOrEqual(3);
  expect(state.completed).toEqual(["a"]);
});

test("listener completion works without secure-context randomUUID", async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(window.crypto, "randomUUID", { value: undefined });
  });
  const state = await fixture(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.completed.slice(0, 2)).toEqual(["a", "b"]);
  const id = await page.evaluate(() =>
    localStorage.getItem("finalfm.listener"),
  );
  expect(id).toMatch(/^[a-f0-9]{32}$/);
  await expect(
    player(page).getByRole("heading", { name: "You're caught up.", exact: true }),
  ).toBeVisible();
});

test("skipping and pausing do not mark a segment as completed", async ({
  page,
}) => {
  // Keep A on air until the test pauses/skips it, even on a loaded host.
  const state = await fixture(page, { audioSeconds: 60 });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page
    .getByRole("button", { name: "Pause", exact: true })
    .first()
    .click();
  await expect(page.getByText("Paused", { exact: true })).toBeVisible();
  expect(state.completed).toEqual([]);
  await page
    .getByRole("button", { name: "Next story", exact: true })
    .first()
    .click();
  await expect(page.locator(".current-story h2")).toHaveText(segments[1].title);
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  expect(state.completed).toEqual([]);
  // Only B's native ending may record a completion.
  await page.getByRole("slider", { name: "Playback position", exact: true }).first().press("End");
  await expect.poll(() => state.completed).toEqual(["b"]);
});

test("a library story plays independently without advancing into the show", async ({
  page,
}) => {
  const state = await fixture(page);
  await page
    .getByRole("button", { name: "Search stories", exact: true })
    .click();
  await page
    .getByRole("textbox", { name: "Search the story library" })
    .fill("Smaller");
  await expect(page.locator(".library-story")).toHaveCount(1);
  await page
    .locator(".library-story")
    .getByRole("button", { name: "Listen", exact: true })
    .click();
  await expect.poll(() => state.completed).toEqual(["a"]);
  await expect(
    page.getByRole("button", { name: "Play", exact: true }).first(),
  ).toBeVisible();
  expect(state.rendered).toEqual(["/v1/segments/a/audio"]);
});

test("sources and transcripts are accessible, and unaired sources still open", async ({
  page,
}) => {
  await fixture(page);
  await page
    .getByRole("button", { name: "Transcript & sources", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByRole("link", { name: segments[0].title }),
  ).toHaveAttribute("href", "https://example.com/a");
  await dialog.getByRole("tab", { name: "Transcript", exact: true }).click();
  await expect(
    dialog.getByText("What should we watch next?", { exact: true }),
  ).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).not.toBeVisible();
  await page
    .getByRole("button", { name: "Search stories", exact: true })
    .click();
  await page
    .getByRole("textbox", { name: "Search the story library" })
    .fill("unaired");
  await expect(
    page.getByRole("button", { name: "Not aired yet", exact: true }),
  ).toBeDisabled();
  await page
    .locator(".library-story")
    .getByRole("button", { name: "1 source", exact: true })
    .click();
  await expect(
    dialog.getByRole("link", { name: "An unaired research report" }),
  ).toHaveAttribute("href", "https://example.com/c");
  await expect(
    dialog.getByRole("tab", { name: "Transcript", exact: true }),
  ).toHaveCount(0);
});

test("seek, volume and playback speed control the audio element", async ({
  page,
}) => {
  await page.addInitScript(() => {
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      constructor(src?: string) {
        super(src);
        this.addEventListener("play", () => {
          (window as Window & { finalfmTestAudio: HTMLAudioElement }).finalfmTestAudio = this;
        });
      }
    };
  });
  await fixture(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await page
    .getByRole("button", { name: "Pause", exact: true })
    .first()
    .click();
  await page
    .getByRole("slider", { name: "Playback position", exact: true })
    .first()
    .focus();
  await page.keyboard.press("ArrowRight");
  await expect
    .poll(async () =>
      Number(
        await page
          .getByRole("slider", { name: "Playback position", exact: true })
          .first()
          .getAttribute("aria-valuenow"),
      ),
    )
    .toBeGreaterThan(0);
  expect(
    await page.evaluate(
      () =>
        (window as Window & { finalfmTestAudio: HTMLAudioElement })
          .finalfmTestAudio.currentTime,
    ),
  ).toBeGreaterThan(0);
  await page.getByRole("button", { name: "Mute", exact: true }).click();
  await expect(
    page.getByRole("slider", { name: "Volume", exact: true }),
  ).toHaveAttribute("aria-valuenow", "0");
  expect(
    await page.evaluate(
      () =>
        (window as Window & { finalfmTestAudio: HTMLAudioElement })
          .finalfmTestAudio.volume,
    ),
  ).toBe(0);
  await page
    .getByRole("button", { name: "Playback speed 1x", exact: true })
    .first()
    .click();
  await expect(
    page
      .getByRole("button", { name: "Playback speed 1.25x", exact: true })
      .first(),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () =>
        (window as Window & { finalfmTestAudio: HTMLAudioElement })
          .finalfmTestAudio.playbackRate,
    ),
  ).toBe(1.25);
});

test("incoming-story provider rejection stays visible after current station coverage ends", async ({
  page,
}) => {
  const state=await fixture(page, { refusal: true,cachedAudio:["/v1/segments/a/audio","/v1/segments/b/audio"] });
  const next=segment("refused","A fictional incoming story");state.fixtureSegments.push(next);state.snapshot.edition={...show,items:[...show.items,{...show.items[0],segment_id:next.id,story_id:next.story_id,title:next.title}]};
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Refresh news", exact: true })).toHaveCount(0);
  await expect(page.getByRole("alert")).toContainText(
    "Editorial review rejected",
  );
  await expect(page.getByRole("heading",{name:"Recording unavailable.",exact:true})).toBeVisible();
  expect(state.completed).toEqual(["a","b"]);
});

test("preview disclosure follows the segment and never claims recorded AI hosts", async ({
  page,
}) => {
  const state = await fixture(page, { preview: true });
  await expect(page.locator(".voice-disclosure")).toHaveText("Device voices");
  await expect(page.getByText("AI hosts", { exact: true })).toHaveCount(0);
  await page
    .getByRole("button", { name: "Excerpt preview: about these voices", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toContainText(
    "your device's speech voices",
  );
  expect(state.rendered).toEqual([]);
});

test("mobile keeps its player and navigation accessible without overflow", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await fixture(page);
  const nav = page.getByRole("navigation", {
    name: "Mobile navigation",
    exact: true,
  });
  await expect(nav).toBeVisible();
  await nav.getByRole("link", { name: "Stories", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Stories", exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("contentinfo", { name: "Persistent player" }),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    ),
  ).toBe(false);
  await nav.getByRole("link", { name: "Stations", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Stations", exact: true }),
  ).toBeVisible();
});

test("an empty station receives its first edition without browser production or autoplay", async ({
  page,
}) => {
  const state = await fixture(page, { empty: true });
  await expect(
    page.getByRole("heading", { name: "Ready for your first story.", exact: true }),
  ).toBeVisible();
  expect(state.rendered).toEqual([]);
  expect(state.produced).toEqual([]);
  state.snapshot.library = stories;
  state.snapshot.edition = show;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("button", {name:"Play",exact:true}).first()).toBeEnabled();
  expect(state.rendered).toEqual([]);
  expect(state.produced).toEqual([]);
});

test("new station stories join at a story boundary without interrupting the current exact conversation", async ({
  page,
}) => {
  const state = await fixture(page, { audioSeconds: 60, showCount:4 });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
  state.snapshot.edition = { ...show, id: "automatic-show", items:[{...show.items[0],segment_id:"queued-0",story_id:"story-queued-0",title:"Another fictional report 1"}] };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(page.getByRole("complementary",{name:"Up next",exact:true}).getByRole("button",{name:"Play story: Another fictional report 1",exact:true})).toBeVisible();
  await expect(page.locator(".current-story h2")).toHaveText(segments[0].title);
  expect(state.completed).toEqual([]);
  const seek=page.getByRole("slider",{name:"Playback position",exact:true}).first();
  await seek.focus();await page.keyboard.press("End");
  await expect.poll(() => state.completed).toEqual(["a"]);
  await expect(page.locator(".current-story h2")).toHaveText("Another fictional report 1");
  await expect(page.getByRole("button",{name:"Pause",exact:true}).first()).toBeVisible();
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  await expect(
    page.getByRole("button", { name: "Play new stories now", exact: true }),
  ).not.toBeVisible();
});

test("canceling explicit station preparation prevents its late response from restarting playback", async ({
  page,
}) => {
  let release = () => {};
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  const state = await fixture(page, { productionGate: gate });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.locator('.station-wait[data-wait="preparing"]')).toBeVisible();
  await page.locator(".station-wait")
    .getByRole("button", { name: "Pause", exact: true })
    .click();
  release();
  await expect(page.getByRole("button",{name:"Resume listening",exact:true})).toBeVisible();
  expect(state.completed).toEqual([]);
  await expect.poll(()=>state.rendered).toEqual(["/v1/segments/a/audio"]);
  await expect(page.getByText("Now playing",{exact:true})).toHaveCount(0);
});

test("counted story updates keep the library and paused audio stable until accepted", async ({ page }) => {
  const state = await fixture(page, {audioSeconds:60});
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(() => state.rendered.length).toBe(2);
  await page.getByRole("button", { name: "Pause", exact: true }).first().click();
  const recordingsBeforeUpdates = [...state.rendered];
  await openSection(page,"Stories");
  const region = page.getByRole("region",{name:"Story results",exact:true});
  await expect(region.locator(".library-story")).toHaveCount(3);
  state.snapshot.library = [
    {...stories[0],version:2,title:"A corrected model announcement"},
    ...stories.slice(1), story("fresh","A new research development",false),
  ];
  const correction={...segment("a-corrected","A corrected model announcement"),story_id:"story-a",station_development:2};const fresh=segment("fresh","A new research development");state.fixtureSegments.push(correction,fresh);state.snapshot.edition={...show,items:[{...show.items[0],segment_id:correction.id,story_id:correction.story_id,title:correction.title},show.items[1],{...show.items[0],segment_id:fresh.id,story_id:fresh.story_id,title:fresh.title}]};
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  const updates = page.getByRole("button",{name:"Show new stories",exact:true});
  const arrivals = page.getByRole("navigation",{name:"Main navigation",exact:true}).getByRole("link",{name:"Stories 2 new stories",exact:true});
  await expect(updates).toBeVisible();
  await expect(arrivals).toBeVisible();
  await expect(region.locator(".library-story")).toHaveCount(3);
  await expect(region).toContainText(segments[0].title);
  const footer=page.getByRole("contentinfo",{name:"Persistent player"});
  await expect(footer.getByRole("button",{name:"Play",exact:true})).toBeVisible();
  await expect(footer).toContainText(segments[0].title);
  await updates.click();
  await expect(region.locator(".library-story")).toHaveCount(4);
  await expect(region).toContainText("A corrected model announcement");
  await expect(region).toContainText("A new research development");
  await expect(updates).toHaveCount(0);
  await expect(arrivals).toBeVisible(); // Seeing the library does not accept a listening boundary.
  expect(state.produced).toEqual([]);
  expect(state.rendered).toEqual(recordingsBeforeUpdates);
  expect(state.completed).toEqual([]);
});

test("all views keep the document fixed while story results scroll on desktop and mobile", async ({page}) => {
  await fixture(page,{storyCount:70});
  for (const viewport of [{width:1440,height:900},{width:390,height:844}]) {
    await page.setViewportSize(viewport);
    const navigation=page.getByRole("navigation",{name:viewport.width>700?"Main navigation":"Mobile navigation",exact:true});
    for (const view of ["Listen","Stories","Stations","Your listening"] as const) {
      if (view==="Your listening") await openAccountPage(page,view); else await navigation.getByRole("link",{name:view,exact:true}).click();
      const dimensions=await page.evaluate(() => ({height:document.documentElement.scrollHeight,width:document.documentElement.scrollWidth,screenHeight:innerHeight,screenWidth:innerWidth}));
      expect(dimensions.height).toBeLessThanOrEqual(dimensions.screenHeight);
      expect(dimensions.width).toBeLessThanOrEqual(dimensions.screenWidth);
      await expect(player(page)).toBeInViewport();
    }
    await navigation.getByRole("link",{name:"Stories",exact:true}).click();
    // The Stories page scrolls as a whole inside the app; the document stays put.
    await page.getByRole("region",{name:"Story results",exact:true}).hover();
    await page.mouse.wheel(0,900);
    await expect.poll(() => page.locator(".story-library").evaluate(element => element.scrollTop)).toBeGreaterThan(0);
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
  }
});

test("Listen in Stories plays in place, and the story on air pauses and resumes from its row", async ({page}) => {
  await fixture(page, {audioSeconds:60});
  await openSection(page,"Stories");
  const story=page.getByRole("region",{name:"Story results",exact:true}).locator(".library-story").filter({has:page.getByRole("heading",{name:segments[1].title,exact:true})});
  await story.getByRole("button",{name:"Listen",exact:true}).click();
  await expect(player(page)).toContainText(segments[1].title);
  await expect(page).toHaveURL(/\/stories$/);
  await expect(story).toHaveAttribute("aria-current","true");
  await story.getByRole("button",{name:"Pause story",exact:true}).click();
  await expect(story).toContainText("Paused");
  await expect(player(page).getByRole("button",{name:"Play",exact:true})).toBeVisible();
  await story.getByRole("button",{name:"Resume story",exact:true}).click();
  await expect(story).toContainText("Playing");
});

test("the story library marks the story on air and follows pause", async ({page}) => {
  await fixture(page, {audioSeconds:60});
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await openSection(page,"Stories");
  const onAir=page.getByRole("region",{name:"Story results",exact:true}).locator('.library-story[aria-current="true"]');
  await expect(onAir).toHaveCount(1);
  await expect(onAir.getByRole("heading")).toHaveText(segments[0].title);
  await expect(onAir).toContainText("Playing");
  await player(page).getByRole("button",{name:"Pause",exact:true}).click();
  await expect(onAir).toContainText("Paused");
});

test("station voices persist without replacing the current recording or generating audio on save", async ({page}) => {
  const state = await fixture(page, {audioSeconds:60});
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(() => state.rendered.length).toBe(2);
  await page.getByRole("button", {name:"Pause",exact:true}).first().click();
  const recordingsBeforeSave = [...state.rendered];
  const footer = page.getByRole("contentinfo", {name:"Persistent player"});
  await openStationSettings(page,"Hosts");
  expect(state.auditions).toEqual([]);
  await page.getByRole("button", {name:"Edit hosts",exact:true}).click();
  await page.getByRole("combobox", {name:"Mara voice",exact:true}).click();
  await page.getByRole("option", {name:"Soft · Warm",exact:true}).click();
  await page.getByRole("textbox", {name:"Mara delivery",exact:true}).fill("Warm, reflective, with room for a pause.");
  await page.getByRole("button", {name:"Save hosts",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Hosts saved");
  expect(state.savedSettings).toHaveLength(1);
  expect(state.savedSettings[0]).toMatchObject({settings_version:1,hosts:[{id:"mara",voice:"soft",delivery:"Warm, reflective, with room for a pause."},{id:"jules",voice:"cedar"}]});
  expect(state.auditions).toEqual([]);
  expect(state.produced).toEqual([]);
  expect(state.rendered).toEqual(recordingsBeforeSave);
  expect(state.completed).toEqual([]);
  await expect(footer).toContainText(segments[0].title);
  await expect(footer.getByRole("button", {name:"Play",exact:true})).toBeVisible();
  await page.reload();
  await openStationSettings(page,"Hosts");
  await page.getByRole("button", {name:"Edit hosts",exact:true}).click();
  await expect(page.getByRole("combobox", {name:"Mara voice",exact:true})).toContainText("Soft");
  await expect(page.getByRole("textbox", {name:"Mara delivery",exact:true})).toHaveValue("Warm, reflective, with room for a pause.");
});

test("explicit voice auditions pause the radio and cancel late samples without recording listening", async ({page}) => {
  let release = () => {};
  const gate = new Promise<void>(resolve => { release = resolve; });
  const state = await fixture(page, {audioSeconds:60,auditionGate:gate});
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await expect.poll(() => state.rendered.length).toBe(2);
  const recordingsBeforeAudition = [...state.rendered];
  await openStationSettings(page,"Hosts");
  await page.getByRole("button", {name:"Edit hosts",exact:true}).click();
  await page.getByRole("button", {name:"Preview Mara",exact:true}).click();
  await expect.poll(() => state.auditions.length).toBe(1);
  const footer = page.getByRole("contentinfo", {name:"Persistent player"});
  await expect(footer.getByRole("button", {name:"Play",exact:true})).toBeVisible();
  await page.getByRole("textbox", {name:"Mara delivery",exact:true}).fill("Quiet, measured delivery.");
  release();
  await expect(page.locator("audio[aria-label='Voice audition']")).toHaveCount(0);
  await page.getByRole("button", {name:"Hear hosts together",exact:true}).click();
  const audio = page.locator("audio[aria-label='Voice audition']");
  await expect(audio).toBeVisible();
  await expect.poll(() => audio.evaluate(element => (element as HTMLAudioElement).paused)).toBe(false);
  expect(state.auditions[1].hosts).toMatchObject([{id:"mara",delivery:"Quiet, measured delivery."},{id:"jules"}]);
  await footer.getByRole("button", {name:"Play",exact:true}).click();
  await expect.poll(() => audio.evaluate(element => (element as HTMLAudioElement).paused)).toBe(true);
  await footer.getByRole("button", {name:"Pause",exact:true}).click();
  expect(state.savedSettings).toEqual([]);
  expect(state.completed).toEqual([]);
  expect(state.rendered).toEqual(recordingsBeforeAudition);
});

for (const supported of [true, false]) test(`voice auditions ${supported ? "play genuine Opus" : "keep a usable hint after a native playback failure"} without publishing or completing a story`, async ({ page }) => {
  if (!supported) await withoutModernAbortSignals(page);
  if (!supported) await page.addInitScript(() => {
    const canPlay = HTMLMediaElement.prototype.canPlayType, play = HTMLMediaElement.prototype.play;
    HTMLMediaElement.prototype.canPlayType = function(type) { return type === 'audio/mp4; codecs="opus"' ? "" : canPlay.call(this, type); };
    HTMLMediaElement.prototype.play = function() {
      return this.getAttribute("aria-label") === "Voice audition" ? Promise.reject(new DOMException("Unsupported codec", "NotSupportedError")) : play.call(this);
    };
  });
  const state = await fixture(page, { audioSeconds: 60 });
  const methods: string[] = [];
  await page.route("**/v1/voice-auditions/sample/audio**", route => {
    methods.push(route.request().method());
    return route.fulfill({ contentType: "audio/mp4", body: readFileSync(new URL("./fixtures/opus-tone.mp4", import.meta.url)) });
  });
  await openStationSettings(page, "Hosts"); await page.getByRole("button", { name: "Edit hosts", exact: true }).click();
  await page.getByRole("button", { name: "Preview Mara", exact: true }).click();
  const audio = page.getByLabel("Voice audition", { exact: true });
  await expect(audio).toBeVisible();
  if (supported) {
    await expect.poll(() => audio.evaluate(element => !(element as HTMLAudioElement).paused)).toBe(true);
    expect(await audio.evaluate(element => (element as HTMLAudioElement).duration)).toBeCloseTo(2, 4);
  } else {
    await expect(page.getByText("Your sample is ready. Press play to listen.", { exact: true })).toBeVisible();
    expect(methods).not.toContain("HEAD");
  }
  expect(state.auditions).toHaveLength(1); expect(state.savedSettings).toEqual([]);
  expect(state.rendered).toEqual([]); expect(state.produced).toEqual([]); expect(state.completed).toEqual([]);
});

test("conflicting station edits require loading the saved settings before retrying", async ({page}) => {
  const state = await fixture(page, {settingsConflict:true});
  await openStationSettings(page,"Hosts");
  await page.getByRole("button", {name:"Edit hosts",exact:true}).click();
  await page.getByRole("textbox", {name:"Mara delivery",exact:true}).fill("My unsaved delivery.");
  await page.getByRole("button", {name:"Save hosts",exact:true}).click();
  await expect(page.getByRole("alert")).toContainText("another window");
  await expect(page.getByRole("textbox", {name:"Mara delivery",exact:true})).toHaveValue("My unsaved delivery.");
  await expect(page.getByRole("button", {name:"Save hosts",exact:true})).toBeDisabled();
  await page.getByRole("button", {name:"Reload settings",exact:true}).click();
  await expect(page.getByRole("combobox", {name:"Mara voice",exact:true})).toContainText("Upbeat");
  await expect(page.getByRole("textbox", {name:"Mara delivery",exact:true})).toHaveValue(hosts[0].delivery);
  await page.getByRole("button", {name:"Save hosts",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Hosts saved");
  expect(state.savedSettings[1].settings_version).toBe(2);
  expect(state.rendered).toEqual([]);
  expect(state.auditions).toEqual([]);
});

test("expanded station settings scroll internally with the save controls reachable on mobile", async ({page}) => {
  await page.setViewportSize({width:390,height:844});
  await fixture(page);
  const nav = page.getByRole("navigation", {name:"Mobile navigation",exact:true});
  await openStationSettings(page,"Hosts");
  await page.getByRole("button", {name:"Edit hosts",exact:true}).click();
  await page.getByRole("textbox", {name:"Jules delivery",exact:true}).fill("Easygoing and curious.");
  const save = page.getByRole("button", {name:"Save hosts",exact:true});
  await save.scrollIntoViewIfNeeded();
  await expect(save).toBeInViewport();
  await expect(page.getByRole("contentinfo", {name:"Persistent player"})).toBeInViewport();
  expect(await page.evaluate(() => ({height:document.documentElement.scrollHeight,width:document.documentElement.scrollWidth,y:scrollY}))).toEqual({height:844,width:390,y:0});
  await save.click();
  await expect(page.getByRole("status")).toContainText("Hosts saved");
});

test("light and dark choices persist and system appearance responds to preference changes", async ({page}) => {
  test.setTimeout(60_000); // Several full module startups on slower local browsers.
  await fixture(page);
  await page.getByRole("button",{name:/^Account: /}).click();
  await page.getByRole("menuitemradio",{name:"Light",exact:true}).click();
  await expect(page.locator("html")).toHaveClass("light");
  await page.reload();
  await expect(page.locator("html")).toHaveClass("light");
  await page.getByRole("button",{name:/^Account: /}).click();
  await expect(page.getByRole("menuitemradio",{name:"Light",exact:true})).toHaveAttribute("aria-checked","true");
  await page.getByRole("menuitemradio",{name:"Dark",exact:true}).click();
  await expect(page.locator("html")).toHaveClass("dark");
  await page.emulateMedia({colorScheme:"light"});
  await page.getByRole("button",{name:/^Account: /}).click();
  await page.getByRole("menuitemradio",{name:"Use system setting",exact:true}).click();
  await expect(page.locator("html")).toHaveClass("light");
  await page.emulateMedia({colorScheme:"dark"});
  await expect(page.locator("html")).toHaveClass("dark");
});

test("publisher preferences persist without generating or replacing a conversation", async ({page}) => {
  test.setTimeout(60_000); // Persistence is checked through a full page reload.
  const state=await fixture(page);
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await page.getByRole("combobox",{name:"Example News priority",exact:true}).click();
  await page.getByRole("option",{name:"Prefer",exact:true}).click();
  await page.getByRole("button",{name:"Save preferences",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Preferences saved");
  expect(state.savedCuration[0]).toMatchObject({settings_version:1,curation:{sources:[{publisher:"Example News",weight:1.5}]}});
  await expect(page.getByText("Example News: prefer",{exact:true})).toBeVisible();
  await page.reload();
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("combobox",{name:"Example News priority",exact:true})).toContainText("Prefer");
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);expect(state.completed).toEqual([]);
});

test("producer preview and listening selection reasons stay read-only", async ({page}) => {
  const state=await fixture(page);
  await page.getByRole("button",{name:`Sources for ${segments[0].title}`,exact:true}).click();
  await page.getByRole("tab",{name:"Why this story",exact:true}).click();
  await expect(page.getByRole("tabpanel")).not.toContainText("Selected with the edition");
  await expect(page.getByRole("tabpanel")).toContainText("Unchanged reporting; introduced as a recap");
  await page.getByText("How it ranked",{exact:true}).click();
  await expect(page.getByRole("tabpanel")).toContainText("2.70");
  await page.keyboard.press("Escape");
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Preview next lineup",exact:true}).click();
  const preview=page.getByRole("region",{name:"Producer preview",exact:true});
  await expect(preview).toContainText("2 eligible of 4 stories");
  await expect(preview).toContainText("1 outside the age window");
  await expect(preview).toContainText("Matches Research");
  await expect(preview.getByRole("heading",{name:segments[0].title,exact:true})).toBeVisible();
  await expect(page.getByRole("contentinfo",{name:"Persistent player"})).toContainText(segments[0].title);
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);expect(state.savedCuration).toEqual([]);
});

test("producer preview errors recover and expanded mobile content stays inside the viewport", async ({page}) => {
  await page.setViewportSize({width:390,height:844});
  const state=await fixture(page,{curationPreviewError:true});
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Preview next lineup",exact:true}).click();
  await expect(page.getByRole("alert")).toContainText("The lineup is temporarily unavailable");
  await page.getByRole("button",{name:"Retry preview",exact:true}).click();
  const preview=page.getByRole("region",{name:"Producer preview",exact:true});
  await expect(preview).toContainText("2 eligible of 4 stories");
  await preview.getByText("How it ranked",{exact:true}).first().click();
  await expect(preview.getByText("Selection score",{exact:true}).first()).toBeVisible();
  expect(await page.evaluate(()=>[document.documentElement.scrollWidth,document.documentElement.scrollHeight])).toEqual([390,844]);
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);
});

test("station curation saves persistent preferences while the selected recording stays paused", async ({page}) => {
  test.setTimeout(60_000); // Persistence is checked through a full page reload.
  const state=await fixture(page,{audioSeconds:60,legacyLengthLimits:true});
  await page.getByRole("button",{name:"Play",exact:true}).first().click();
  await expect.poll(()=>state.rendered.length).toBe(2);
  await page.getByRole("button",{name:"Pause",exact:true}).first().click();
  const before=[...state.rendered];
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await page.getByRole("checkbox",{name:"Research",exact:true}).check();
  await page.getByRole("checkbox",{name:"Technology",exact:true}).uncheck();
  await page.getByRole("spinbutton",{name:"Stories lined up at once",exact:true}).fill("3");
  await page.getByRole("spinbutton",{name:"Story age window (hours)",exact:true}).fill("72");
  await expect(page.getByRole("spinbutton",{name:"Story length limit (minutes)",exact:true})).toHaveCount(0);
  await expect(page.getByRole("spinbutton",{name:"Long-form limit (minutes)",exact:true})).toHaveCount(0);
  await page.getByRole("combobox",{name:"Explanation depth",exact:true}).click();
  await page.getByRole("option",{name:"Deep",exact:true}).click();
  await page.getByRole("combobox",{name:"Lineup selection",exact:true}).click();
  await page.getByRole("option",{name:"Priority · highest-ranked stories first",exact:true}).click();
  await page.getByRole("button",{name:"Save preferences",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Preferences saved");
  expect(state.savedCuration).toEqual([{settings_version:1,labels:["AI","Research"],curation:{stories_per_show:3,max_age_hours:72,max_segment_seconds:180,long_form_seconds:420,diversity:"priority",allowed_formats:["two_host"],preferred_depth:"deep"}}]);
  expect(state.produced).toEqual([]);expect(state.rendered).toEqual(before);expect(state.completed).toEqual([]);
  const footer=page.getByRole("contentinfo",{name:"Persistent player"});
  await expect(footer).toContainText(segments[0].title);
  await expect(footer.getByRole("button",{name:"Play",exact:true})).toBeVisible();
  await page.reload();
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("spinbutton",{name:"Stories lined up at once",exact:true})).toHaveValue("3");
  await expect(page.getByRole("spinbutton",{name:"Story age window (hours)",exact:true})).toHaveValue("72");
  await expect(page.getByRole("spinbutton",{name:"Story length limit (minutes)",exact:true})).toHaveCount(0);
  await expect(page.getByRole("spinbutton",{name:"Long-form limit (minutes)",exact:true})).toHaveCount(0);
  await expect(page.getByRole("combobox",{name:"Explanation depth",exact:true})).toContainText("Deep");
  await expect(page.getByRole("checkbox",{name:"Technology",exact:true})).not.toBeChecked();
});

test("station curation rejects empty topics and preserves a conflicting draft until reloaded", async ({page}) => {
  const state=await fixture(page,{settingsConflict:true});
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await page.getByRole("checkbox",{name:"AI",exact:true}).uncheck();
  await page.getByRole("checkbox",{name:"Technology",exact:true}).uncheck();
  await expect(page.getByRole("button",{name:"Save preferences",exact:true})).toBeDisabled();
  await page.getByRole("checkbox",{name:"Policy",exact:true}).check();
  await page.getByRole("button",{name:"Save preferences",exact:true}).click();
  await expect(page.getByRole("alert")).toContainText("changed in another window");
  await expect(page.getByRole("checkbox",{name:"Policy",exact:true})).toBeChecked();
  await expect(page.getByRole("button",{name:"Save preferences",exact:true})).toBeDisabled();
  await page.getByRole("button",{name:"Reload preferences",exact:true}).click();
  await expect(page.getByRole("checkbox",{name:"Research",exact:true})).toBeChecked();
  await expect(page.getByRole("checkbox",{name:"Policy",exact:true})).not.toBeChecked();
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);
});

test("usage shows partial costs and saves model rates without generating a conversation", async ({page}) => {
  const state=await fixture(page);
  await openSystemSettings(page);
  await expect(page.getByTestId("estimated-spend")).toHaveText("$0.03+");
  await expect(page.getByText("2 requests have no complete cost estimate.", {exact:false})).toBeVisible();
  await expect(page.getByRole("region",{name:"Usage by activity"})).toContainText("Host dialogue");
  await page.getByRole("button",{name:"7 days",exact:true}).click();
  await expect(page.getByRole("button",{name:"7 days",exact:true})).toHaveAttribute("aria-pressed","true");
  await page.getByRole("button",{name:"Edit rates",exact:true}).click();
  await page.getByRole("spinbutton",{name:"Dialogue & review input price",exact:true}).fill("0.075");
  await page.getByRole("button",{name:"Save rates",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Rates saved for future requests");
  expect(state.savedPrices).toMatchObject([{version:1,rates:[{model:"gemini-3.5-flash-lite",input_per_million:.075},{model:"gemini-3.8-flash-tts",output_per_million:9}]}]);
  await expect(page.getByRole("region",{name:"Model pricing",exact:true}).locator(".rate-row").filter({hasText:"gemini-3.5-flash-lite"}).getByText("$0.075",{exact:true})).toBeVisible();
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);expect(state.auditions).toEqual([]);
  await page.reload();
  await openSystemSettings(page);
  await page.getByRole("button",{name:"Edit rates",exact:true}).click();
  await expect(page.getByRole("spinbutton",{name:"Dialogue & review input price",exact:true})).toHaveValue("0.075");
});

test("pricing conflicts require reloading and empty usage stays truthful", async ({page}) => {
  const state=await fixture(page,{usageEmpty:true,pricingConflict:true});
  await openSystemSettings(page);
  await expect(page.getByRole("heading",{name:"Your next conversation starts the ledger.",exact:true})).toBeVisible();
  await expect(page.locator(".tracking-note")).toHaveText(await page.evaluate(value => `Totals exclude production before ${new Date(value).toLocaleDateString()}.`, stamp));
  await page.getByRole("button",{name:"Edit rates",exact:true}).click();
  await page.getByRole("spinbutton",{name:"Host voices output price",exact:true}).fill("");
  await expect(page.getByRole("button",{name:"Save rates",exact:true})).toBeDisabled();
  await page.getByRole("spinbutton",{name:"Host voices output price",exact:true}).fill("0");
  await page.getByRole("button",{name:"Save rates",exact:true}).click();
  await expect(page.getByRole("alert")).toContainText("Prices changed in another window");
  await expect(page.getByRole("spinbutton",{name:"Host voices output price",exact:true})).toHaveValue("0");
  await expect(page.getByRole("button",{name:"Save rates",exact:true})).toBeDisabled();
  await page.getByRole("button",{name:"Reload rates",exact:true}).click();
  await expect(page.getByRole("spinbutton",{name:"Host voices output price",exact:true})).toHaveValue("9");
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);
});

test("usage errors remain visible with no fabricated totals", async ({page}) => {
  const state=await fixture(page,{usageError:true});
  await openSystemSettings(page);
  await expect(page.getByRole("alert")).toContainText("Usage is temporarily unavailable");
  await expect(page.getByTestId("estimated-spend")).toHaveText("—");
  await expect(page.getByText("Provider requests",{exact:true})).toHaveCount(0);
  await expect(page.getByRole("heading",{name:"Your next conversation starts the ledger."})).toHaveCount(0);
  expect(state.rendered).toEqual([]);expect(state.produced).toEqual([]);
});

test("mobile curation and rate editors scroll internally with their save controls reachable", async ({page}) => {
  await page.setViewportSize({width:390,height:844});
  await fixture(page);
  const navigation=page.getByRole("navigation",{name:"Mobile navigation"});
  await openStationSettings(page,"Curation");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  const preferences=page.getByRole("button",{name:"Save preferences",exact:true});
  await preferences.scrollIntoViewIfNeeded();
  await expect(preferences).toBeInViewport();
  await openSystemSettings(page);
  await page.getByRole("button",{name:"Edit rates",exact:true}).click();
  const rates=page.getByRole("button",{name:"Save rates",exact:true});
  await rates.scrollIntoViewIfNeeded();
  await expect(rates).toBeInViewport();
  await expect(page.getByRole("contentinfo",{name:"Persistent player"})).toBeInViewport();
  expect(await page.evaluate(()=>({height:document.documentElement.scrollHeight,width:document.documentElement.scrollWidth,y:scrollY}))).toEqual({height:844,width:390,y:0});
});

test("device preview resumes with changed settings, ignores canceled callbacks and waits after unheard stories", async ({
  page,
}) => {
  await page.addInitScript(() => {
    const utterances: SpeechSynthesisUtterance[] = [];
    const speech = {
      paused: false,
      getVoices: () => [],
      speak: (utterance: SpeechSynthesisUtterance) => {
        utterances.push(utterance);
        queueMicrotask(() =>
          utterance.onstart?.call(
            utterance,
            new SpeechSynthesisEvent("start", { utterance }),
          ),
        );
      },
      cancel: () => {
        speech.paused = false;
      },
      pause: () => {
        speech.paused = true;
      },
      resume: () => {
        speech.paused = false;
      },
    };
    Object.defineProperty(window, "speechSynthesis", { value: speech });
    (
      window as Window & { finalfmTestSpeech: SpeechSynthesisUtterance[] }
    ).finalfmTestSpeech = utterances;
  });
  const state = await fixture(page, { preview: true });
  const count = () =>
    page.evaluate(
      () =>
        (window as Window & { finalfmTestSpeech: SpeechSynthesisUtterance[] })
          .finalfmTestSpeech.length,
    );
  const end = (index: number) =>
    page.evaluate((index) => {
      const utterance = (
        window as Window & { finalfmTestSpeech: SpeechSynthesisUtterance[] }
      ).finalfmTestSpeech[index];
      utterance.onend?.call(
        utterance,
        new SpeechSynthesisEvent("end", { utterance }),
      );
    }, index);
  await page
    .getByRole("button", { name: "Play preview", exact: true })
    .first()
    .click();
  await expect.poll(count).toBe(1);
  await page.evaluate(() => {
    const utterance = (
      window as Window & { finalfmTestSpeech: SpeechSynthesisUtterance[] }
    ).finalfmTestSpeech[0];
    utterance.onboundary?.call(
      utterance,
      new SpeechSynthesisEvent("boundary", { utterance, charIndex: 7 }),
    );
  });
  await page
    .getByRole("button", { name: "Pause", exact: true })
    .first()
    .click();
  await page
    .getByRole("button", { name: "Playback speed 1x", exact: true })
    .first()
    .click();
  await page
    .getByRole("button", { name: "Play preview", exact: true })
    .first()
    .click();
  await expect.poll(count).toBe(2);
  expect(
    await page.evaluate(
      () =>
        (window as Window & { finalfmTestSpeech: SpeechSynthesisUtterance[] })
          .finalfmTestSpeech[1].text,
    ),
  ).toBe(segments[0].title.slice(7));
  await end(0);
  expect(await count()).toBe(2);
  expect(state.completed).toEqual([]);
  await end(1);
  await end(2);
  await expect.poll(count).toBe(4);
  expect(state.completed).toEqual(["a"]);
  await end(3);
  await end(4);
  await expect(page.getByRole("heading",{name:"You're caught up.",exact:true})).toBeVisible();
  expect(await count()).toBe(5);
  expect(state.produced).toEqual([]);
  expect(state.completed).toEqual(["a", "b"]);
  expect(state.rendered).toEqual([]);
});


const storyLayouts = [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
] as const;
for (const layout of storyLayouts) {
  test(`story view visual review ${layout.name}`, async ({ page }) => {
    await page.setViewportSize(layout);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), layout.theme);
    const state = await fixture(page);
    await openSection(page, "Stories");
    await expect(page.locator(".story-library")).toBeVisible();
    const capture = async (view: string) => {
      if (process.env.RILL_UI_CAPTURE_DIR) {
        await page.evaluate(async () => {
          await document.fonts.ready;
          await Promise.all(document.getAnimations().map(animation => animation.finished.catch(() => {})));
          await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
        });
        await page.screenshot({ path: `${process.env.RILL_UI_CAPTURE_DIR}/${view}-${layout.name}.png`, animations:"disabled" });
      }
      expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: layout.width, height: layout.height });
    };
    await capture("stories");
    for (const [id, kind] of [["a", "aired"], ["c", "unaired"]]) {
      await page.locator(`#story-title-story-${id}`).getByRole("button").click();
      const dialog = page.getByRole("dialog");
      await expect(dialog.getByRole("heading")).toHaveText(state.snapshot.library.find(story => story.id === `story-${id}`)!.title);
      await expect(dialog.getByRole("button", { name: "Close", exact: true })).toBeInViewport();
      await capture(kind);
      await page.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
    }
    expect(state.rendered).toEqual([]); expect(state.produced).toEqual([]);
    if (process.env.RILL_UI_CAPTURE_DIR) {
      const background = await fixture(page, {background:true});
      await expect(page.getByRole("complementary", {name:"Up next",exact:true}).getByRole("button", {name:`Play story: ${segments[0].title}`,exact:true}).locator(".queue-meta")).toHaveText(/· 1 source$/);
      if (layout.width === 390) await page.locator(".listening-layout").evaluate(element => { element.scrollTop = element.scrollHeight; });
      await capture("lineup");
      await openSection(page, "Stories");
      await page.locator("#story-title-story-a").getByRole("button").click();
      await page.getByRole("tab", {name:"Related coverage",exact:true}).click();
      await capture("related");
      expect(background.rendered).toEqual([]); expect(background.produced).toEqual([]);
    }
  });
}


test("story sources match library counts and separate background from author notes", async ({ page }) => {
  const state = await fixture(page, { background: true });
  await expect(page.getByRole("complementary", { name: "Up next", exact: true }).getByRole("button", { name: `Play story: ${segments[0].title}`, exact: true }).locator(".queue-meta")).toHaveText(/· 1 source$/);
  await openSection(page, "Stories");
  const row = page.locator(".library-story").filter({ has: page.locator("#story-title-story-a") });
  await expect(row.locator(".library-source-link")).toHaveText("1 source");
  const read = page.waitForRequest(request => new URL(request.url()).pathname === "/v1/stories/story-a");
  await row.locator(".library-source-link").click();
  expect(new URL((await read).url()).searchParams.get("channel_id")).toBe("ai-tech");
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("tab", { name: "Sources 1", exact: true })).toHaveAttribute("data-state", "active");
  await expect(dialog.locator('[data-slot="dialog-description"]')).toHaveText(state.snapshot.library[0].summary);
  await expect(dialog.getByRole("tablist", { name: "Story details", exact: true })).toHaveAttribute("data-variant", "line");
  await expect(dialog.getByRole("tabpanel").locator(".source-list > li")).toHaveCount(1);
  await expect(dialog.getByRole("link", { name: /Background report/ })).toHaveCount(0);
  await dialog.getByRole("tab", { name: "Related coverage", exact: true }).click();
  await expect(dialog.getByRole("tab", { name: "Related coverage", exact: true })).toHaveAttribute("data-state", "active");
  await expect(dialog.locator(".related-coverage")).toHaveCount(2);
  await expect(dialog.getByRole("link", { name: /Background report/ })).toHaveCount(2);
  await expect(dialog.getByRole("link", { name: segments[0].title })).toHaveCount(0);
  await expect(dialog.getByRole("tabpanel").getByText("A separate note from the author.", { exact: true })).toHaveCount(0);
  await dialog.getByRole("tab", { name: "Author notes", exact: true }).click();
  await expect(dialog.getByText("A separate note from the author.", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("link", { name: "Author reference" })).toHaveAttribute("href", "https://example.com/author-reference");
  await expect(dialog.getByRole("link", { name: /Background report/ })).toHaveCount(0);
  await dialog.getByRole("tab", { name: "Transcript", exact: true }).click();
  await expect(dialog.getByRole("link", { name: "Background News" })).toHaveAttribute("href", "https://example.com/privacy");
  expect(state.rendered).toEqual([]); expect(state.produced).toEqual([]);
});

for (const layout of storyLayouts) {
  test(`copied background stays outside reporting and retains its transcript citations ${layout.name}`, async ({ page }) => {
    await page.setViewportSize(layout);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme",theme), layout.theme);
    const state = await fixture(page, { copiedBackground: true });
    await openSection(page, "Stories");
    await page.locator("#story-title-story-a").getByRole("button").click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("tab", {name:"Sources 1",exact:true})).toBeVisible();
    await expect(dialog.getByRole("tabpanel").locator(".source-list > li")).toHaveCount(1);
    await expect(dialog.getByRole("link", {name:/Background report/})).toHaveCount(0);
    await dialog.getByRole("tab", {name:"Related coverage",exact:true}).click();
    await expect(dialog.getByRole("heading", { name: "Other reporting", exact: true })).toBeVisible();
    await expect(dialog.getByRole("link", {name:/Background report/})).toHaveCount(2);
    const details = await dialog.locator(".evidence-tabs").evaluate(element => ({lastTabBottom:Math.max(...Array.from(element.querySelectorAll('[role="tab"]')).map(tab => tab.getBoundingClientRect().bottom)),panelTop:element.querySelector('[role="tabpanel"][data-state="active"]')!.getBoundingClientRect().top}));
    expect(details.lastTabBottom).toBeLessThanOrEqual(details.panelTop);
    if (process.env.RILL_UI_CAPTURE_DIR) await page.screenshot({path:`${process.env.RILL_UI_CAPTURE_DIR}/copied-${layout.name}.png`, animations:"disabled"});
    expect(await page.evaluate(() => ({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual({width:layout.width,height:layout.height});
    await dialog.getByRole("tab", {name:"Transcript",exact:true}).click();
    await expect(dialog.getByRole("link", {name:"Background News",exact:true})).toHaveAttribute("href","https://example.com/privacy");
    expect(state.rendered).toEqual([]); expect(state.produced).toEqual([]);
  });
}

for (const role of ["admin", "listener"] as const) {
  test(`story selection explanation is ${role === "admin" ? "shown to administrators" : "hidden from listeners"}`, async ({ page }) => {
    await fixture(page, { role });
    await page.getByRole("button", { name: `Sources for ${segments[0].title}`, exact: true }).click();
    const tab = page.getByRole("tab", { name: "Why this story", exact: true });
    if (role === "admin") {
      await expect(tab).toBeVisible(); await tab.click();
      await expect(page.getByRole("tabpanel")).toContainText(selection.reasons[0]);
    } else {
      await expect(tab).toHaveCount(0);
      await expect(page.getByText(selection.reasons[0], { exact: true })).toHaveCount(0);
    }
  });
}

test("the story view listens in place and shares Pause and Resume with its row", async ({ page }) => {
  const state = await fixture(page, { audioSeconds: 60 });
  await openSection(page, "Stories");
  const row = page.locator(".library-story").filter({ has: page.locator("#story-title-story-b") });
  await row.locator(".library-title").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Fictional source excerpt.", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Listen", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Pause story", exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/stories$/);
  await dialog.getByRole("button", { name: "Pause story", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Resume story", exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Resume story", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Pause story", exact: true })).toBeVisible();
  await expect(dialog.locator(".story-view-footer").getByRole("button", { name: "Report a problem", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(row.getByRole("button", { name: "Pause story", exact: true })).toBeVisible();
  expect(state.rendered).toEqual(["/v1/segments/b/audio"]); expect(state.completed).toEqual([]);
});

test("the story view shares the row's playback state while an earlier conversation is on air", async ({ page }) => {
  const state = await fixture(page, { audioSeconds: 120 });
  const latest = {...state.fixtureSegments[0],id:"a-latest",story_version:2};
  state.fixtureSegments.push(latest);
  state.snapshot.library[0] = {...state.snapshot.library[0],version:2,latest_segment_id:latest.id,latest_segment_version:2};
  await page.goto("/");
  await page.getByRole("button", {name:"Play",exact:true}).first().click();
  await expect(page.getByText("Now playing", {exact:true})).toBeVisible();
  await openSection(page, "Stories");
  const row = page.locator(".library-story").filter({has:page.locator("#story-title-story-a")});
  await expect(row.getByRole("button", {name:"Pause story",exact:true})).toBeVisible();
  await row.locator(".library-title").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("button", {name:"Pause story",exact:true})).toBeVisible();
  await dialog.getByRole("button", {name:"Pause story",exact:true}).click();
  await expect(row.locator(".library-play")).toHaveAttribute("aria-label", "Resume story");
  await expect(dialog.getByRole("button", {name:"Resume story",exact:true})).toBeVisible();
  await dialog.getByRole("tab", {name:"Transcript",exact:true}).click();
  await expect(dialog.locator(".transcript-turn.turn-active")).toHaveCount(0);
  await dialog.getByRole("button", {name:"Resume story",exact:true}).click();
  await expect(row.locator(".library-play")).toHaveAttribute("aria-label", "Pause story");
  await expect(dialog.getByRole("button", {name:"Pause story",exact:true})).toBeVisible();
  expect(state.rendered).not.toContain(`/v1/segments/${latest.id}/audio`);
  expect(state.completed).toEqual([]);
});

for (const width of [1280, 1440, 1920, 390]) {
  test(`Stories uses its content width and the story view scrolls internally at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.emulateMedia({ reducedMotion: "reduce" });
    const state = await fixture(page);
    const title = "A fictional research team reports a new result for smaller models and explains the next steps";
    state.snapshot.library[0] = {...state.snapshot.library[0],title,summary:"Fictional summary. ".repeat(500)};
    state.fixtureSegments[0] = {...state.fixtureSegments[0],title,sources:[{...article("a",title),excerpt:"Fictional reporting. ".repeat(600)}]};
    await openSection(page, "Stories");
    const geometry = await page.locator(".story-library").evaluate(element => {
      const style = getComputedStyle(element);
      const available = element.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
      return {available,results:element.querySelector(".library-results")!.getBoundingClientRect().width,toolbar:element.querySelector(".library-toolbar")!.getBoundingClientRect().width,metaRight:element.querySelector(".library-meta")!.getBoundingClientRect().right,resultsRight:element.querySelector(".library-results")!.getBoundingClientRect().right,titleWidth:element.querySelector(".library-story h3")!.getBoundingClientRect().width,summaryWidth:element.querySelector(".library-story-body > p")!.getBoundingClientRect().width};
    });
    expect(geometry.results).toBeCloseTo(geometry.available, 0); expect(geometry.toolbar).toBeCloseTo(geometry.available, 0);
    if (width >= 1280) expect(geometry.metaRight).toBeCloseTo(geometry.resultsRight, 0);
    if (width >= 1440) { expect(geometry.titleWidth).toBeLessThan(800); expect(geometry.summaryWidth).toBeLessThan(800); }
    await page.locator("#story-title-story-a").getByRole("button").click();
    const dialog = page.getByRole("dialog"), header = dialog.locator('[data-slot="dialog-header"]');
    const before = await header.boundingBox();
    const bounds = await dialog.boundingBox();
    if (width === 390) expect(bounds).toMatchObject({ x: 0, y: 0, width, height: 844 });
    else { expect(bounds!.width).toBeGreaterThanOrEqual(720); expect(bounds!.width).toBeLessThanOrEqual(800); }
    if (process.env.RILL_UI_CAPTURE_DIR) await page.screenshot({path:`${process.env.RILL_UI_CAPTURE_DIR}/long-story-${width}.png`});
    await dialog.getByRole("tabpanel").hover(); await page.mouse.wheel(0, 800);
    await expect.poll(() => dialog.getByRole("tabpanel").evaluate(element => element.scrollTop)).toBeGreaterThan(0);
    expect(await header.boundingBox()).toEqual(before);
    await expect(dialog.getByRole("button", { name: "Close", exact: true })).toBeInViewport();
    await expect(dialog.getByRole("button", { name: "Listen", exact: true })).toBeInViewport();
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, y: scrollY }))).toEqual({ width, height: width === 390 ? 844 : 900, y: 0 });
  });
}

test("Studio hides player styles, preserves a saved style and supports old section links", async ({ page }) => {
  const state = await fixture(page);
  state.station.player_style = "lines";
  await page.reload();
  await openSection(page, "Stations"); await openStation(page, "The AI Signal"); await openStudio(page, "Details");
  await expect(page.getByRole("link", { name: "Player style", exact: true })).toHaveCount(0);
  await expect(page.locator(".player-style-picker")).toHaveCount(0);
  await page.getByRole("textbox", { name: "Station name", exact: true }).fill("Renamed fixture station");
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "All changes saved." })).toBeVisible();
  expect(state.station.player_style).toBe("lines");
  expect(state.stationPatches).toHaveLength(1);
  expect(state.stationPatches[0]).not.toHaveProperty("player_style");
  // A bookmarked retired section safely opens the first available Studio section.
  await page.goto("/stations/ai-tech/studio/style");
  await expect(page.locator(".player-style-picker")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Hosts", exact: true })).toBeVisible();
  await openSection(page, "Listen");
  await expect(page.locator(".player-stage")).toHaveAttribute("data-style", "disc");
  expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
});

for (const size of [{ name: "desktop", width: 1440, height: 900 }, { name: "phone", width: 390, height: 844 }]) for (const theme of ["light", "dark"]) {
  test(`Studio hides the player-style picker on ${size.name} in ${theme}`, async ({ page }) => {
    await page.setViewportSize(size);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.addInitScript(theme => localStorage.setItem("finalfm.theme", theme), theme);
    const state = await fixture(page);
    await openSection(page, "Stations"); await openStation(page, "The AI Signal"); await openStudio(page, "Hosts & voices");
    await expect(page.getByRole("link", { name: "Player style", exact: true })).toHaveCount(0);
    await expect(page.locator(".player-style-picker")).toHaveCount(0);
    expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual({ width: size.width, height: size.height });
    expect(state.stationPatches).toEqual([]);
    expect(state.produced).toEqual([]); expect(state.rendered).toEqual([]);
  });
}
