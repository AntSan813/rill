import { e2eOrigin } from "./origin";
import { existingOnboarding } from "./onboarding";
import { fixtureAccess } from "./access";
import { defaultDeveloperSettings } from "./system-settings-data";
import { expect, type Page } from "@playwright/test";
import type { Channel, Connection, CreatorContent, CreatorDraft, CreatorPublication, CreatorToken, DraftGenerationJob, DraftGenerationRequest, Publication, PublishDraft, Segment, SourceActivity, SourceConfig, StationProgramming, StationProgrammingRequest, Story, StoryDocument, StoryDocumentSnapshot } from "../../src/lib/models";
import { WEBSITE_MIN_INTERVAL_MINUTES } from "../../src/lib/models";
import { FiniteFixture } from "./finite-listening";
import { openSection, openStation as openNamedStation, openStudio as openStationStudio } from "./navigation";

export const origin = e2eOrigin, cookie = "finalfm-creator-fixture", stamp = "2026-10-04T12:00:00Z";
const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
export const topic = { id: "topic-ai", version: 1, name: "AI", description: "Fictional shared catalog.", keywords: [], enabled: true };
export const source = { id: "catalog-source", version: 1, name: "Fixture catalog", kind: "rss", categories: ["AI"], access: "public", enabled: true };
const policy = { stories_per_show: 5, max_age_hours: 168, max_segment_seconds: 60, diversity: "balanced" as const };
export const contentSeed = (): CreatorContent => ({ title: "Fictional creator conversation", context: "Fictional author context for the local fixture; this is not reporting or reviewed provider speech.", references: [{ id: "reference-seed", title: "Fictional reference", url: "https://fixture.example/context?id=42#background" }], turns: [{ host_id: "mara", kind: "commentary", text: "This fictional example introduces a creator's point of view.", source_ids: [] }, { host_id: "jules", kind: "question", text: "Which assumptions should listeners examine in this fictional example?", source_ids: [] }] });
export const storySeed = (id: string, title: string, originType: "creator" | "reported" = "creator"): Story => ({ id, title, origin: originType, summary: "Fictional fixture story.", labels: ["AI"], sources: [], version: 1, latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false });
export const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value));
function silence() {
  const size = 60 * 8000 * 2, data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16); data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28); data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40); return data;
}

export async function fixture(page: Page, config: { plan?: "free" | "creator" | "studio"; role?: "listener" | "admin"; local?: boolean; original?: boolean; seedDraft?: boolean; storylines?: boolean; draftConflict?: boolean; settingsConflict?: boolean; lostPublishResponse?: boolean; theme?: "light" | "dark"; sourceUI?: boolean; sourceRows?: number; sourceConflict?: boolean; connectionFailure?: boolean; connectionConflict?: boolean; activity?: Record<string, Partial<SourceActivity>> | "fail"; seedPublications?: number; storyDocuments?: boolean; lostProgramResponse?: boolean; programConflict?: boolean; lostTokenResponse?: boolean; tokenGate?: Promise<void>; revisionGate?: Promise<void>; documentConflict?: boolean; lostDocumentResponse?: boolean; generationState?: DraftGenerationJob["status"]; generationGate?: Promise<void>; lostGenerationResponse?: boolean; generationBlock?: { code: string; message: string; status: number }; generationFailure?: { code: string; message: string } } = {}) {
  await page.context().addCookies([{ name: cookie, value: "a", url: origin, httpOnly: true, sameSite: "Lax" }]);
  await page.addInitScript(theme => { localStorage.setItem("finalfm.theme", theme); localStorage.setItem("finalfm.station", "public-news"); localStorage.setItem("finalfm.listener", "listener-a"); }, config.theme || "light");
  const publicStation: Channel = { id: "public-news", name: "Fixture News", description: "Fictional source-excerpt preview.", settings_version: 1, hosts, curation: policy, labels: ["AI"], topic_ids: [topic.id], source_ids: [source.id], owned: false, can_edit: false, visibility: "public", category: "public", publication_mode: "automatic", source_mode: "catalog" };
  const owner: Channel = { ...publicStation, id: "creator-desk", name: "Fixture Creator Desk", description: "A fictional manual creator station.", visibility: "community", publication_mode: "manual", source_mode: config.original ? "original_only" : "catalog", topic_ids: config.original ? [] : [topic.id], source_ids: config.original ? [] : [source.id], labels: config.original ? [] : ["AI"], owned: true, can_edit: true, category: "my" };
  const stations = [publicStation, owner];
  const oldSource = { id: "evidence-old", publisher: "Fixture publisher", title: "Preserved fictional source", url: "https://fixture.example/report?id=7#evidence", excerpt: "Exact old evidence body, separate from current mutable reporting.", published_at: stamp, retrieved_at: stamp, labels: ["AI"] };
  const oldSegment: Segment = { id: "reported-v1", story_id: "reported-story", story_version: 1, channel_id: publicStation.id, title: "Fictional saved reporting", hosts, mode: "new", turns: [{ host_id: "mara", text: "The exact old preview excerpt remains attributed.", kind: "fact", source_ids: [oldSource.id] }, { host_id: "jules", text: "This is a fictional preview question.", kind: "question", source_ids: [] }], sources: [oldSource], created_at: stamp, estimated_seconds: 60, writer: "fixture", review: "source-excerpt-preview" };
  const newSegment: Segment = { ...clone(oldSegment), id: "reported-v2", story_version: 2, review: "model-reviewed", title: "Fictional newer reporting", turns: [{ host_id: "mara", text: "A different exact published version.", kind: "fact", source_ids: [oldSource.id] }, { host_id: "jules", text: "A different question.", kind: "question", source_ids: [] }] };
  const segments = [oldSegment, newSegment], reportedStory: Story = { ...storySeed(oldSegment.story_id, oldSegment.title, "reported"), latest_segment_id: newSegment.id, sources: [oldSource] };
  const relatedStories = config.storylines ? Array.from({ length: 12 }, (_, i): Story => ({ ...storySeed(`related-story-${i}`, `Fictional safeguard ${i + 1}: a bounded approach to model misuse`, "reported"), version: i + 1, development_version: 1, sources: [{ ...clone(oldSource), id: `related-report-${i}`, title: `Frozen safeguard report ${i + 1}`, url: `https://fixture.example/safeguard-${i}`, excerpt: `Frozen fictional safeguard evidence ${i + 1}.` }] })) : [];
  const show = { id: "fixture-news-show", channel_id: publicStation.id, hosts, writer: "fixture", created_at: stamp, items: [{ position: 0, segment_id: oldSegment.id, story_id: oldSegment.story_id, title: oldSegment.title, mode: "new", breaking: false, bridge_after: [] }] };
  const drafts: CreatorDraft[] = [], publications: CreatorPublication[] = [], requests: { account: string; path: string; method: string; body?: unknown }[] = [], violations: string[] = [], errors: string[] = [], created: Record<string, unknown>[] = [], saves: { revision: number; content: CreatorContent }[] = [], publishes: PublishDraft[] = [], audio: string[] = [], production: string[] = [], completed: string[] = [], scopes: Record<string, unknown>[] = [];
  const ready = new Set<string>(), referenceIds = new Map([[contentSeed().references[0].url, "reference-seed"]]), operations = new Map<string, CreatorPublication>();
  const finite=new FiniteFixture(stamp);
  const tokens: CreatorToken[] = [], programRequests: StationProgrammingRequest[] = [], programOperations = new Map<string, StationProgramming>();
  const programming: StationProgramming = { station_id: owner.id, revision: 0, entries: [] };
  const documentV1: StoryDocument = { id: "story-document-a", origin_station_id: owner.id, external_id: "reference-a", revision: 1, content: { title: "Fictional reference story", markdown: "## Frozen background\n\n**Frozen explanation** stays with the published segment.\n\n- One saved assumption\n- Another saved assumption\n\n[Public evidence](https://fixture.example/reading)\n\n[Unsafe link](javascript:alert(1))\n\n![Remote diagram](https://remote-image.fixture.example/pixel.png)\n\n<script>window.untrustedStoryRan = true</script>", references: [], categories: ["Fictional examples"], audience: "private" }, created_at: stamp, updated_at: stamp };
  const documentV2: StoryDocument = { ...clone(documentV1), revision: 2, content: { ...clone(documentV1.content), title: "Later reference story wording", markdown: "This latest mutable explanation must not replace the saved first revision." } };
  const documents: StoryDocument[] = config.storyDocuments ? [documentV2] : [], documentVersions = config.storyDocuments ? [documentV1, documentV2] : [];
  const documentWrites: Record<string, unknown>[] = [], documentOperations = new Map<string, { fingerprint: string; document: StoryDocument }>();
  const generationRequests: DraftGenerationRequest[] = [], generationJobs: DraftGenerationJob[] = [];
  const freezeDocument = (document: StoryDocument): StoryDocumentSnapshot => ({ id: document.id, revision: document.revision, title: document.content.title, markdown: document.content.markdown, references: clone(document.content.references), categories: clone(document.content.categories), created_at: document.created_at, updated_at: document.updated_at });
  const copiedStory: StoryDocumentSnapshot = { ...freezeDocument(documentV1), id: "copied-story-document", revision: 4, title: "Copied fictional explanation", markdown: "Exact copied reading material from the earlier publication." };
  const sourceRows: (SourceConfig & { actor?: string })[] = [{ ...source, kind: "rss", access: "public", scope: "catalog", owned: false, can_edit: false }];
  for(let i=0;i<(config.sourceRows||0);i++)sourceRows.push({ id: `owned-source-${i+1}`, version:1, name: `Private fixture feed ${i+1}`, url:`https://owned.fixture.example/feed-${i+1}.xml`,kind:"rss",access:"public",categories:["AI"],enabled:true,scope:"owned",owned:true,can_edit:true,actor:"a" });
  const sourceTopics=config.sourceUI?[topic,{...topic,id:"topic-research",name:"Research",description:"A second fictional catalog topic."}]:[topic];
  const sourceConnections:Connection[]=[],sourceSaves:Record<string,unknown>[]=[],connectionSaves:{source:string;topic:string;body:Connection}[]=[];
  const activity: Record<string, Partial<SourceActivity>> = config.activity === "fail" ? {} : config.activity || {};
  const addedSources = new Set<string>();
  let activityRequests = 0;
  const coverage=(stationID:string,segment:Segment)=>({...finite.coverage(stationID,segment),publication_id:segment.publication_id||finite.coverage(stationID,segment).publication_id});
  const seededDraft = (): CreatorDraft => ({ id: `draft-${drafts.length + 1}`, station_id: owner.id, revision: 1, origin: "creator", story_id: `original-${drafts.length + 1}`, story_snapshot: storySeed(`original-${drafts.length + 1}`, ""), evidence: [], content: { title: "", context: "", references: [], turns: [] }, word_ceiling: 1500, turn_ceiling: 24, review: "creator-authored-unreviewed", created_at: stamp, updated_at: stamp });
  const settleGeneration = (job: DraftGenerationJob) => {
    if (job.status !== "running") return;
    const state = config.generationState || "succeeded";
    if (state === "running") return;
    if (state === "failed") { job.status = "failed"; job.error = config.generationFailure || { code: "generation_review_rejected", message: "The draft did not pass model review. No draft was saved." }; return; }
    const document = documentVersions.find(value => value.id === job.document_id && value.revision === job.document_revision)!;
    const draft: CreatorDraft = { ...seededDraft(), station_id: job.station_id, content: { ...contentSeed(), title: document.content.title, context: "", references: [], story_references: [{ document_id: document.id, revision: document.revision }], turns: [{ host_id: "mara", text: "This fictional generated fixture reads the selected saved story.", kind: "fact", source_ids: [document.id] }, { host_id: "jules", text: "What should a listener understand about this fictional example?", kind: "question", source_ids: [] }] }, review: "model-reviewed", source_review: "creator-authored-unverified", generation: { generation_id: job.id, document_id: document.id, document_revision: document.revision, settings_version: job.settings_version, writer: { name: "fixture", model: "local-test", mode: "generated" }, generated_at: stamp } };
    drafts.push(draft); job.status = "succeeded"; job.draft = clone(draft);
  };
  if (config.seedDraft) { const draft = { ...seededDraft(), content: contentSeed() }; if (config.storyDocuments) { draft.content.story_references = [{ document_id: documentV1.id, revision: 1 }]; draft.content.turns[0].source_ids = [documentV1.id]; draft.copied_story_references = [copiedStory]; draft.copied_reference_audience = "private"; draft.content.turns[1].source_ids = [copiedStory.id]; } drafts.push(draft); }
  for (let i = 0; i < (config.seedPublications || 0); i++) {
    const title = ["Fictional programme one", "Fictional programme two", "Fictional programme three"][i] || `Fictional programme ${i + 1}`;
    const story = storySeed(`seed-story-${i}`, title), id = `seed-publication-${i}`, at = new Date(Date.now() - 3_600_000).toISOString();
    const refs = config.storyDocuments ? [freezeDocument(documentV1)] : [];
    const publication: Publication = { id, station_id: owner.id, segment_id: `seed-segment-${i}`, story_id: story.id, draft_id: `seed-draft-${i}`, script_revision: 1, settings_version: 1, origin: "creator", author_kind: "creator", author_handle: "StudioAuthor", audience: "private", review: "creator-authored-unreviewed", change_kind: "initial", development: 1, treatment_epoch: 0, correction_epoch: 0, first_eligible_at: at, published_at: at, story, hosts, story_references: refs };
    const segment: Segment = { id: publication.segment_id, publication_id: id, channel_id: owner.id, origin: "creator", story_id: story.id, story_version: 1, title, context: "Fictional saved context.", references: [], story_references: refs, hosts, mode: "authored", turns: contentSeed().turns.map(turn => ({ ...turn, source_ids: refs.length ? [refs[0].id] : [] })), sources: [], writer: "creator", review: publication.review, created_at: at, estimated_seconds: 60 };
    publications.push({ publication, segment }); segments.push(segment);
  }
  const expiresAt = new Date(Date.now() + 3_600_000).toISOString();
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    const account = request.headers().cookie?.match(new RegExp(`(?:^|; )${cookie}=([^;]+)`))?.[1] || "";
    const body = request.postData() ? request.postDataJSON() : undefined;
    requests.push({ account, path, method: request.method(), body });
    const json = (value: unknown, status = 200, headers?: Record<string, string>) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(value) });
    const session = (who = account) => who ? { mode: "invited", authenticated: true, principal: { account_id: `account-${who}`, listener_id: `listener-${who}`, role: config.role || "listener", handle: who === "a" ? "StudioAuthor" : "OtherListener" }, expires_at: expiresAt, access: fixtureAccess(config.plan || "studio") } : { mode: "invited", authenticated: false };
    if (!config.local && (request.headers()["x-finalfm-listener"] || request.headers()["x-finalfm-admin"] || url.searchParams.has("listener"))) violations.push(path);
    if (path === "/v1/auth/session") return json(config.local ? { mode: "local", authenticated: false } : session());
    if (path === "/v1/auth/logout") return json(session(""), 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    if (path === "/v1/auth/exchange") return json(session("b"), 200, { "Set-Cookie": `${cookie}=b; Path=/; HttpOnly; SameSite=Lax` });
    if (!account) return json({ error: "authentication_required" }, 401);
    if (path === "/v1/reports" && request.method() === "POST") {
      const exact = publications.find(value => value.publication.id === body.publication_id && value.publication.station_id === body.station_id && value.segment.id === body.segment_id);
      if (!exact || account !== "a" && exact.publication.audience !== "community" || !body.request_id || !body.description?.trim()) return json({ error: "invalid_report" }, 400);
      return json({ id: "fixture-report", received_at: stamp }, 201);
    }
    if (path === "/v1/admin/settings/developer" && request.method() === "GET" && (config.local || config.role === "admin")) return json(defaultDeveloperSettings);
    const ownerResponse = (station: Channel) => station.id === owner.id ? { ...station, ...(account!=="a"?{source_ids:null,topic_ids:undefined,curation:undefined}:{}), owned: account === "a", can_edit: account === "a", category: account === "a" ? "my" : "community" } : station;
    const visibleSources=()=>sourceRows.filter(source=>!source.actor||source.actor===account).map(({actor,...source})=>source);
    const sourceOptions=()=>({ topics: sourceTopics, sources: visibleSources(), connections: sourceConnections.filter(value=>{const row=sourceRows.find(source=>source.id===value.source_id);return row&&(!row.actor||row.actor===account);}), ...(config.sourceUI?{can_catalog_edit:false,can_create_sources:config.plan!=="free",owned_source_limit:10,owned_source_min_interval_minutes:15,website_min_interval_minutes:WEBSITE_MIN_INTERVAL_MINUTES}:{}) });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (request.method() === "GET" && path.endsWith("/ad-policy")) return json({ revision: 1, effective_tier: config.local ? null : config.plan || "studio", enabled: false, basis: "unconfigured", interval: null, ad_free: !config.local && (config.plan || "studio") === "studio", creative: null });
    if (path === "/v1/channels") {
      if (request.method() === "POST") { created.push(body); const station: Channel = { ...clone(owner), ...body, id: `created-${created.length}`, settings_version: 1, publication_mode: body.publication_mode || (config.local ? "automatic" : "manual"), source_mode: body.source_mode || "catalog", labels: body.topic_ids.length ? ["AI"] : [] }; stations.push(station); return json(ownerResponse(station), 201); }
      return json(stations.map(ownerResponse));
    }
    if (path === "/v1/topics") return json(sourceTopics);
    if (path === "/v1/sources" && request.method()==="GET") return json(visibleSources());
    // The account's Sources page and a station's Studio read the same option shape.
    if (path === "/v1/sources/options") return json(sourceOptions());
    if (path === "/v1/sources/activity") {
      activityRequests++;
      if (config.activity === "fail") return json({ error: "not_found" }, 404);
      return json({ sources: visibleSources().map(row => {
        const connected = sourceConnections.some(connection => connection.source_id === row.id && connection.enabled && sourceTopics.some(topic => topic.id === connection.topic_id && topic.enabled));
        const fresh = addedSources.has(row.id);
        const value: SourceActivity = { source_id: row.id, health: fresh ? { state: connected ? "waiting" : "needs_topic" } : { state: "healthy", last_success: stamp }, items_7d: fresh ? 0 : 7, recent: [], ...activity[row.id] };
        if (!row.enabled) value.health = { state: "paused" };
        return value;
      }) });
    }
    if (path === "/v1/sources/preview") {
      if (config.plan === "free") return json({ error: "plan_required", message: "Source previews require the Creator or Studio plan." }, 403);
      if (!/^https?:\/\//.test(body.url) || /127\.0\.0\.1|@|:8080/.test(body.url)) return json({ error: "not_public_address", message: "Use an anonymous public HTTP(S) address." }, 400);
      return json({ kind: "rss", url: body.url, name: "Fictional source feed", alternatives: [], items: [{ title: "Fictional latest article", summary: "An attributed fictional article for the source preview.", summary_words: 9, url: "https://owned.fixture.example/story", published_at: stamp, full_article_in_feed: false, full_article_words: 0, article_host_allowed: true }] });
    }
    const sourceRoute=path.match(/^\/v1\/sources(?:\/([^/]+))?(?:\/topics\/([^/]+))?$/);
    if(config.sourceUI&&sourceRoute){
      const [,id,topicID]=sourceRoute;
      if(topicID){
        const selected=sourceRows.find(value=>value.id===id&&value.actor===account);if(!selected)return json({error:"not_found"},404);
        connectionSaves.push({source:id,topic:topicID,body:clone(body)});
        const minimum=selected.kind==="website"?WEBSITE_MIN_INTERVAL_MINUTES:15;
        if(body.interval_minutes<minimum)return json({error:"invalid_configuration",message:`Use at least ${minimum} minutes.`},400);
        if(topicID==="topic-research"&&(config.connectionFailure||config.connectionConflict)){const conflict=config.connectionConflict;config.connectionFailure=false;config.connectionConflict=false;if(conflict){sourceConnections.push({source_id:id,topic_id:topicID,version:1,enabled:false,interval_minutes:30,state:"unknown"});sourceTopics.reverse();}return json({error:conflict?"settings_changed":"source_temporarily_unavailable",message:conflict?"Configuration changed in another window. Reload before saving.":"The connection could not be saved. Try again."},conflict?409:503);}
        const current=sourceConnections.find(value=>value.source_id===id&&value.topic_id===topicID);
        if(body.version!==(current?.version||0))return json({error:"settings_changed"},409);
        const saved:Connection={...body,source_id:id,topic_id:topicID,version:(current?.version||0)+1,state:"unknown"};if(current)Object.assign(current,saved);else sourceConnections.push(saved);return json(saved);
      }
      sourceSaves.push(clone(body));
      const selected=id?sourceRows.find(value=>value.id===id&&value.actor===account):undefined;if(id&&!selected)return json({error:"not_found"},404);
      if(!/^https?:\/\//.test(body.url)||/127\.0\.0\.1|@|:8080/.test(body.url))return json({error:"invalid_configuration",message:"Use an anonymous public HTTP(S) feed URL."},400);
      if(selected&&config.sourceConflict){config.sourceConflict=false;selected.version++;selected.name="Changed saved feed";return json({error:"settings_changed",message:"Configuration changed in another window. Reload before saving."},409);}
      if(selected&&body.version!==selected.version)return json({error:"settings_changed"},409);
      const saved:SourceConfig&{actor:string}={...body,id:selected?.id||`owned-source-${sourceRows.length}`,version:(selected?.version||0)+1,scope:"owned",owned:true,can_edit:true,actor:account};if(selected)Object.assign(selected,saved);else { sourceRows.push(saved); addedSources.add(saved.id); }const {actor,...wire}=saved;return json(wire);
    }
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" }, memory: "local" });
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path === "/v1/stories") return json(url.searchParams.get("channel_id") === owner.id ? publications.map(value => ({ ...value.publication.story, latest_segment_id: value.segment.id })) : [reportedStory, ...publications.filter(value => account === "a" || value.publication.audience === "community").map(value => ({ ...value.publication.story, latest_segment_id: value.segment.id }))]);
    if (path === `/v1/stories/${reportedStory.id}`) return json({ story: { ...reportedStory, version: 9, sources: [{ ...oldSource, excerpt: "Current mutable reporting body." }] }, versions: [reportedStory], segments: [oldSegment, newSegment] });
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], volume: .8, playback_rate: 1, transition_style: "cue" });
    if (path.endsWith("/insights")) return json({ listener_id: `listener-${account}`, tracking_started_at: stamp, from: stamp, to: stamp, days: 30, total: { listened_ms: 0, sessions: 0, finished_stories: 0, completed_recordings: 0, active_days: 0 }, stations: [], daily: [], recent: [], history_without_listening_time: 0 });
    if (path.includes("/sessions/")) return json({ ...body, session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp });
    // Play and error telemetry is observational; play-telemetry.spec.ts asserts its bodies.
    if (/^\/v1\/listeners\/[^/]+\/(plays|client-errors)$/.test(path)) return json(path.endsWith("/plays") ? {} : { accepted: 0, dropped: 0 });
    if (path.endsWith("/completed")) { const exact=segments.find(segment=>segment.id===body.segment_id)!;const result=finite.complete(config.local?"listener-a":`listener-${account}`,body,coverage(body.station_id,exact));if(result.first)completed.push(body.segment_id);return json(result.receipt); }
    const listeningRoute=path.match(/^\/v1\/listeners\/([^/]+)\/stations\/([^/]+)\/(.+)$/);
    if(listeningRoute){
      const [,listener,stationID,endpoint]=listeningRoute;
      const available=stationID===publicStation.id?[oldSegment]:publications.filter(value=>value.publication.station_id===stationID&&(account==="a"||value.publication.audience==="community"&&!value.publication.withdrawn_at)).map(value=>value.segment);
      if(endpoint==="selection")return json(finite.selection(listener,stationID,available.map(segment=>({...finite.candidate(stationID,segment,{audio:ready.has(`/v1/segments/${segment.id}/audio`)}),publication_id:coverage(stationID,segment).publication_id})),body));
      const segmentID=endpoint.match(/^segments\/([^/]+)\/coverage$/)?.[1];
      if(segmentID){const exact=segments.find(segment=>segment.id===segmentID);return exact?json(coverage(stationID,exact)):json({error:"coverage_unknown"},404);}
      if(endpoint==="prepare"){
        const projection=finite.selection(listener,stationID,available.map(segment=>({...finite.candidate(stationID,segment,{audio:ready.has(`/v1/segments/${segment.id}/audio`)}),publication_id:coverage(stationID,segment).publication_id})),body.selection||{});
        const selected=(body.ahead?[...projection.production_targets!,...[projection.selected,...projection.upcoming].filter(value=>value?.audio_ready)]:[projection.selected]).find(value=>value?.coverage_id===body.expected_coverage_id);
        if(!selected||selected.coverage_id!==body.expected_coverage_id)return json({error:"selection_changed"},409);
        const exact=segments.find(segment=>segment.id===selected.segment_id)!,audioPath=`/v1/segments/${exact.id}/audio`;
        if(!ready.has(audioPath)){audio.push(audioPath);ready.add(audioPath);}
        const exactShow={...show,channel_id:stationID,items:[{...show.items[0],segment_id:exact.id,story_id:exact.story_id,title:exact.title,coverage:coverage(stationID,exact)}]};
        const result=finite.prepared(stationID,exact,exactShow);result.candidate.publication_id=coverage(stationID,exact).publication_id;return json(result);
      }
    }
    const channel = path.match(/^\/v1\/channels\/([^/]+)(?:\/(.*))?$/);
    if (channel) {
      const station = stations.find(station => station.id === channel[1]); if (!station) return json({ error: "not_found" }, 404);
      const endpoint = channel[2];
      if (!endpoint) return json(ownerResponse(station));
      if (endpoint?.startsWith("creator-tokens")) {
        if (config.local || account !== "a") return json({ error: "owner_required" }, 403);
        const [, id, action] = endpoint.split("/");
        if (!id && request.method() === "GET") return json(tokens);
        if (!id && request.method() === "POST") {
          if (config.plan === "free") return json({ error: "plan_required", message: "Creator access is required." }, 403);
          const credential: CreatorToken = { id: `credential-${tokens.length + 1}`, station_id: station.id, name: body.name, revision: 1, status: "active", allow_generation: !!body.allow_generation, created_at: stamp, expires_at: new Date(Date.now() + (body.expires_in_days || 30) * 86_400_000).toISOString() };
          tokens.unshift(credential); await config.tokenGate;
          if (config.lostTokenResponse) { config.lostTokenResponse = false; return route.abort("failed"); }
          return json({ credential, token: `ffcreator_fixture_secret_${credential.id}` }, 201);
        }
        const credential = tokens.find(value => value.id === id);
        if (!credential) return json({ error: "not_found" }, 404);
        if (action === "revoke") { if (!credential.revoked_at) { if (body.revision !== credential.revision) return json({ error: "credential_changed" }, 409); credential.revision++; credential.revoked_at = stamp; credential.status = "revoked"; } return json(credential); }
      }
      if (endpoint === "programming") {
        if (account !== "a") return json({ error: "owner_required" }, 403);
        if (request.method() === "GET") return json(programming);
        programRequests.push(clone(body));
        if (programOperations.has(body.request_id)) return json(programOperations.get(body.request_id));
        if (config.programConflict) { config.programConflict = false; programming.revision++; return json({ error: "programming_changed" }, 409); }
        if (body.expected_revision !== programming.revision) return json({ error: "programming_changed" }, 409);
        if (config.plan === "free") return json({ error: "plan_required" }, 403);
        const entry = programming.entries.find(value => value.publication_id === body.publication_id);
        if (body.action === "enqueue") { if (entry) { entry.included = true; entry.position = programming.entries.filter(value => value.included && value.id !== entry.id).length; } else programming.entries.push({ id: `entry-${body.publication_id}`, publication_id: body.publication_id, included: true, position: programming.entries.filter(value => value.included).length }); }
        else if (body.action === "remove") { if (entry) { entry.included = false; entry.position = -1; } else programming.entries.push({ id: `entry-${body.publication_id}`, publication_id: body.publication_id, included: false, position: -1 }); }
        else if (body.action === "reorder") { for (const value of programming.entries.filter(value => value.included)) value.position = body.entry_ids.indexOf(value.id); }
        programming.entries.sort((a, b) => Number(b.included) - Number(a.included) || a.position - b.position);
        programming.entries.filter(value => value.included).forEach((value, index) => { value.position = index; }); programming.revision++;
        programOperations.set(body.request_id, clone(programming));
        if (config.lostProgramResponse) { config.lostProgramResponse = false; return route.abort("failed"); }
        return json(programming);
      }
      if (endpoint?.startsWith("story-documents")) {
        if (account !== "a") return json({ error: "owner_required" }, 403);
        const [, id, action, revision] = endpoint.split("/");
        if (!id && request.method() === "GET") return json(documents);
        if (request.method() === "POST" || request.method() === "PATCH") {
          documentWrites.push(clone(body));
          if (config.plan === "free") return json({ error: "plan_required", message: "Creator access is required." }, 403);
          const fingerprint = JSON.stringify({ id, body }), receipt = documentOperations.get(body.request_id);
          if (receipt) return receipt.fingerprint === fingerprint ? json(receipt.document) : json({ error: "story_document_request_changed" }, 409);
          const current = documents.find(value => value.id === id);
          if (id && !current) return json({ error: "not_found" }, 404);
          if (current && config.documentConflict) { config.documentConflict = false; const changed = { ...clone(current), revision: current.revision + 1, content: { ...clone(current.content), title: "A newer saved story" } }; documents[documents.indexOf(current)] = changed; documentVersions.push(clone(changed)); return json({ error: "story_document_changed", message: "This story changed in another window. Keep your local text and reload deliberately." }, 409); }
          if (current && body.revision !== current.revision) return json({ error: "story_document_changed" }, 409);
          const saved: StoryDocument = { id: current?.id || `authored-story-${documents.length + 1}`, origin_station_id: current?.origin_station_id || station.id, external_id: current?.external_id || body.external_id, revision: (current?.revision || 0) + 1, content: clone(body.content), created_at: current?.created_at || stamp, updated_at: stamp };
          if (current) documents[documents.indexOf(current)] = saved; else documents.unshift(saved);
          documentVersions.push(clone(saved)); documentOperations.set(body.request_id, { fingerprint, document: clone(saved) });
          if (config.lostDocumentResponse) { config.lostDocumentResponse = false; return route.abort("failed"); }
          return json(saved, id ? 200 : 201);
        }
        if (action === "revisions" && config.revisionGate) await config.revisionGate;
        const document = action === "revisions" ? documentVersions.find(value => value.id === id && value.revision === Number(revision)) : documents.find(value => value.id === id);
        return document ? json(document) : json({ error: "not_found" }, 404);
      }
      if (endpoint?.startsWith("draft-generations")) {
        if (account !== "a") return json({ error: "not_found" }, 404);
        const [, id] = endpoint.split("/");
        if (request.method() === "POST") {
          generationRequests.push(clone(body));
          if (config.plan === "free") return json({ error: "plan_required", message: "Creator access is required." }, 403);
          const old = generationJobs.find(value => value.request_id === body.request_id);
          if (old) {
            if (old.document_id !== body.document_id || old.document_revision !== body.document_revision || old.settings_version !== body.settings_version) return json({ error: "generation_request_changed" }, 409);
            settleGeneration(old); return json(old, 202);
          }
          if (body.settings_version !== station.settings_version) return json({ error: "settings_changed", message: "Station settings changed. Reload the saved cast before generating." }, 409);
          if (config.generationBlock) return json({ error: config.generationBlock.code, message: config.generationBlock.message }, config.generationBlock.status);
          if (!documentVersions.some(value => value.id === body.document_id && value.revision === body.document_revision)) return json({ error: "not_found" }, 404);
          const job: DraftGenerationJob = { id: `generation-${generationJobs.length + 1}`, station_id: station.id, request_id: body.request_id, document_id: body.document_id, document_revision: body.document_revision, settings_version: body.settings_version, status: "running", created_at: stamp, updated_at: stamp };
          generationJobs.unshift(job); settleGeneration(job); await config.generationGate;
          if (config.lostGenerationResponse) { config.lostGenerationResponse = false; return route.abort("failed"); }
          return json(job, 202);
        }
        if (!id) return json(generationJobs.filter(value => value.station_id === station.id));
        const job = generationJobs.find(value => value.id === id && value.station_id === station.id);
        if (!job) return json({ error: "not_found" }, 404);
        settleGeneration(job); return json(job);
      }
      if (config.storylines && endpoint === "storyline-options") return account === "a" ? json(relatedStories) : json({ error: "not_found" }, 404);
      if (config.storylines && endpoint === "storyline-drafts") {
        if (account !== "a") return json({ error: "not_found" }, 404);
        if (body.settings_version !== station.settings_version) return json({ error: "settings_changed" }, 409);
        if (body.story_ids.length < 2 || body.story_ids.length > 6 || !body.question.trim()) return json({ error: "invalid_creator_content" }, 422);
        const members = body.story_ids.map((id: string) => relatedStories.find(story => story.id === id)!);
        const draft = seededDraft();
        draft.content.title = draft.content.context = body.question;
        draft.evidence = clone(members.flatMap((story: Story) => story.sources));
        draft.story_snapshot.sources = clone(draft.evidence);
        draft.group = { id: draft.story_id, station_id: station.id, question: body.question, members: members.map((story: Story) => ({ story_id: story.id, development: story.development_version || 1, evidence_revision: story.version, report_ids: story.sources.map(report => report.id), relationship: "creator-selected common question" })) };
        draft.source_review = "creator-grouped-unverified";
        drafts.push(draft); return json(draft, 201);
      }
      if (endpoint === "options") return json(sourceOptions());
      if (endpoint === "owner-insights") return account === "a" ? json({ station_id: station.id, days: 30, from: stamp, to: stamp, authenticated_listeners: 0, listened_ms: 0, listening_minutes: 0, published_treatments: publications.filter(value => value.publication.station_id === station.id).length, audience_attribution_complete: true, publication_lineage_complete: true }) : json({ error: "owner_required" }, 403);
      if (endpoint === "feedback") return json({ id: "fixture-feedback", station_id: station.id, segment_id: body.segment_id, received_at: stamp }, 201);
      if (endpoint === "show") return station.id === publicStation.id ? json(show) : json({ error: "not_found" }, 404);
      if (endpoint === "produce") { production.push(station.id); return json(show); }
      if (endpoint === "curation") { if (account !== "a") return json({ error: "station_forbidden" }, 403); scopes.push(body); Object.assign(station, body, { settings_version: (station.settings_version || 1) + 1 }); return json(ownerResponse(station)); }
      if (endpoint?.startsWith("drafts")) {
        if (account !== "a") return json({ error: "station_forbidden" }, 403);
        const [, id, action] = endpoint.split("/");
        if (!id && request.method() === "GET") return json(drafts.filter(draft => draft.station_id === station.id));
        if (!id && request.method() === "POST") {
          const draft = seededDraft(); draft.station_id = station.id;
          if (body.from_segment_id) { const from = segments.find(segment => segment.id === body.from_segment_id); if (!from) return json({ error: "not_found" }, 404); Object.assign(draft, { origin: from.origin || "reported", from_segment_id: from.id, story_id: from.story_id, story_snapshot: reportedStory, evidence: clone(from.sources), content: { title: from.title, context: "Exact saved source context.", references: clone(from.references || []), turns: clone(from.turns) }, source_review: from.review, review: "creator-edited-unreviewed" }); }
          drafts.push(draft); return json(draft, 201);
        }
        const draft = drafts.find(draft => draft.id === id && draft.station_id === station.id); if (!draft) return json({ error: "not_found" }, 404);
        if (!action && request.method() === "GET") return json(draft);
        if (!action && request.method() === "PATCH") {
          saves.push(clone(body));
          if (config.draftConflict) { config.draftConflict = false; draft.revision++; draft.content.title = "A different saved revision"; return json({ error: "draft_changed", message: "This draft changed in another window. Keep your local text and reload deliberately." }, 409); }
          if (body.revision !== draft.revision) return json({ error: "draft_changed" }, 409);
          if (body.content.references.some((reference: { url: string; title: string }) => !reference.title || !/^https?:\/\//.test(reference.url) || /[?&](access_token|api_key|token)=/i.test(reference.url))) return json({ error: "invalid_creator_content", message: "Use a public reference without credential-bearing query parameters." }, 422);
          draft.content = clone(body.content); draft.content.references = draft.content.references.map(reference => { if (!referenceIds.has(reference.url)) referenceIds.set(reference.url, `reference-${referenceIds.size + 1}`); return { ...reference, id: referenceIds.get(reference.url) }; }); draft.revision++; if (draft.review === "model-reviewed") draft.review = "creator-authored-unreviewed"; return json(draft);
        }
        if (action === "publish") {
          publishes.push(clone(body));
          if (operations.has(body.request_id)) return json(operations.get(body.request_id));
          if (config.settingsConflict) { config.settingsConflict = false; owner.settings_version = 2; return json({ error: "settings_changed", message: "Station settings changed. Review the saved cast and retry publication." }, 409); }
          if (body.revision !== draft.revision) return json({ error: "draft_changed" }, 409);
          if (body.settings_version !== station.settings_version) return json({ error: "settings_changed" }, 409);
          if (station.source_mode === "original_only" && draft.origin !== "creator") return json({ error: "invalid_creator_content", message: "Original-only stations publish original authored stories." }, 422);
          if (body.audience === "community" && ((draft.content.story_references || []).some(reference => documentVersions.find(value => value.id === reference.document_id && value.revision === reference.revision)?.content.audience !== "community") || draft.copied_story_references?.some(reference => !draft.content.story_references?.some(selected => selected.document_id === reference.id)) && draft.copied_reference_audience !== "community")) return json({ error: "invalid_creator_content", message: "Community publication requires community story references." }, 422);
          const story = { ...clone(draft.story_snapshot), title: draft.content.title, summary: draft.content.context, origin: draft.origin };
          const publication: Publication = { id: `publication-${publications.length + 1}`, station_id: station.id, segment_id: `creator-segment-${publications.length + 1}`, story_id: draft.story_id, draft_id: draft.id, script_revision: draft.revision, settings_version: station.settings_version!, origin: draft.origin, author_kind: "creator", author_handle: "StudioAuthor", audience: body.audience, review: draft.review, source_review: draft.source_review, change_kind: body.change_kind, development: 1, treatment_epoch: body.change_kind === "treatment" ? 1 : 0, correction_epoch: 0, first_eligible_at: stamp, published_at: stamp, story, hosts: clone(station.hosts) };
          if (draft.group) publication.group = clone(draft.group);
          const segment: Segment = { id: publication.segment_id, publication_id: publication.id, channel_id: station.id, origin: draft.origin, story_id: draft.story_id, story_version: 1, title: draft.content.title, context: draft.content.context, references: clone(draft.content.references), hosts: clone(station.hosts), mode: "authored", turns: clone(draft.content.turns), sources: clone(draft.evidence), writer: "creator", review: draft.review, source_review: draft.source_review, author_handle: publication.author_handle, created_at: stamp, estimated_seconds: 60 };
          if (config.storyDocuments || draft.content.story_references?.length) { const selected = (draft.content.story_references || []).map(reference => documentVersions.find(value => value.id === reference.document_id && value.revision === reference.revision)!).map(freezeDocument); publication.story_references = [...selected, ...(draft.copied_story_references || []).filter(value => !selected.some(reference => reference.id === value.id))]; segment.story_references = clone(publication.story_references); }
          const value = { publication, segment }; publications.push(value); segments.push(segment); operations.set(body.request_id, clone(value));
          if (config.lostPublishResponse) { config.lostPublishResponse = false; return route.abort("failed"); }
          return json(value);
        }
      }
      if (endpoint?.startsWith("publications")) {
        const [, id, action] = endpoint.split("/");
        const visible = publications.filter(value => value.publication.station_id === station.id && (account === "a" || value.publication.audience === "community" && !value.publication.withdrawn_at));
        if (!id) return json(visible.map(value => value.publication));
        const value = visible.find(value => value.publication.id === id); if (!value) return json({ error: "not_found" }, 404);
        if (action === "withdraw") { if (account !== "a") return json({ error: "station_forbidden" }, 403); value.publication.withdrawn_at = stamp; return json(value.publication); }
        return json(value);
      }
    }
    if (path.endsWith("/audio")) {
      if (request.method() === "HEAD") return route.fulfill({ status: ready.has(path) ? 200 : 409 });
      if (request.method() === "POST") { audio.push(path); ready.add(path); return json({ url: path }); }
      const data = silence(), range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) { const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1); return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) }); }
      return route.fulfill({ contentType: "audio/wav", body: data });
    }
    const segment = segments.find(segment => path === `/v1/segments/${segment.id}`); if (segment) return json(segment);
    violations.push(`Unhandled ${request.method()} ${path}`); return json({ error: "unhandled_fixture" }, 404);
  });
  return { owner, stations, drafts, publications, requests, created, saves, publishes, audio, production, completed, scopes, violations, errors, oldSource, oldSegment, relatedStories,sourceRows,sourceConnections,sourceSaves,connectionSaves, activity, get activityRequests() { return activityRequests; }, tokens, programming, programRequests, documents, documentVersions, documentWrites, generationRequests, generationJobs };
}
export const noProduction = (state: Awaited<ReturnType<typeof fixture>>) => { expect(state.audio).toEqual([]); expect(state.requests.filter(request => request.path.endsWith("/audio"))).toEqual([]); expect(state.production).toEqual([]); expect(state.completed).toEqual([]); expect(state.errors).toEqual([]); expect(state.violations).toEqual([]); };
export async function openStation(page: Page) { await openSection(page, "Stations"); await openNamedStation(page, "Fixture Creator Desk"); }
export async function openStudio(page: Page) { await openStation(page); await openStationStudio(page, "Drafts"); await expect(page.getByRole("button", { name: "Write a segment", exact: true })).toBeVisible(); }
export async function openSeedDraft(page: Page) { await openStudio(page); await page.getByRole("button", { name: "Open draft Fictional creator conversation", exact: true }).click(); await expect(page.getByLabel("Segment title", { exact: true })).toHaveValue("Fictional creator conversation"); }
export async function publishSeed(page: Page, audience = "private") { await page.getByRole("button", { name: "Review & publish", exact: true }).click(); await page.getByRole("combobox", { name: "Publication audience", exact: true }).click(); await page.getByRole("option", { name: audience === "community" ? /^Community ·/ : /^Private ·/ }).click(); await page.getByRole("button", { name: "Publish transcript", exact: true }).click(); await expect(page.getByRole("status")).toContainText("Published as a saved transcript"); }

export async function openSources(page:Page){await openStation(page);await openStationStudio(page,"Sources");await expect(page.getByRole("region",{name:"Your sources",exact:true})).toBeVisible();}
export async function addRSS(page:Page){await page.getByRole("button",{name:"Add source",exact:true}).click();await page.getByLabel("Website or feed address",{exact:true}).fill("https://owned.fixture.example/rss.xml");await page.getByRole("button",{name:"Find",exact:true}).click();await expect(page.getByLabel("Source name",{exact:true})).toHaveValue("Fictional source feed");await page.getByLabel("Source name",{exact:true}).fill("My fictional RSS feed");await page.getByRole("dialog").getByRole("button",{name:"Save source",exact:true}).click();await expect(page.getByRole("dialog",{name:"Choose topics for My fictional RSS feed",exact:true})).toBeVisible();}
