import type { BrowserContext, Page, Request } from "@playwright/test";
import type { Article, Channel, SourceConfig, Story } from "../../src/lib/models";
import type { LineageEdge, LineageGraph, LineageKind, LineageNode, PipelineNodeDetail } from "../../src/lib/pipeline-lineage";
import { pipelineSnapshot, routePipeline } from "./admin-pipeline";
import { e2eOrigin } from "./origin";
import { systemFixture } from "./system-settings";

const at = "2026-10-15T12:00:00Z";
export const bridgeTitle = "Harbor bridge inspection finds worn cables";
export const feedText = "  The inspection team recorded 17 worn cables.\n\nThe council has not ordered a closure.  ";
export const captureText = "Harbor inspection report\n\nThe team counted 17 worn cables; \"urgent\" referred to the next survey.\n\nNo closure has been ordered.\n";
export const lengthReason = "Standard depth: two sources, 3,400 characters of evidence; capped at 450 words by the station's 3-minute limit.";
export const ignoredReason = "The event is outside this station's selected topics.";
const source: SourceConfig = { id: "harbor", version: 1, name: "Harbor Ledger", kind: "rss", url: "https://harbor.example/feed.xml", categories: ["Research"], access: "public", enabled: true, scope: "catalog" };
const report: Article = { id: "report-bridge", publisher: source.name, title: bridgeTitle, url: "https://harbor.example/bridge", excerpt: feedText, labels: ["Research"], published_at: at, retrieved_at: at, fuller_evidence: { status: "acquired", source_id: source.id, source_version: 1, url: "https://harbor.example/bridge", acquired_at: at, text: captureText } };
const story: Story = { id: "story-bridge", title: bridgeTitle, summary: "A source-grounded digest: inspectors found worn cables, and the next survey will establish whether repairs are needed.", version: 2, development_version: 2, change_kind: "development", change_reason: "A second report adds the cable count.", labels: ["Research"], sources: [report], latest_published_at: at, updated_at: at, importance: .7, breaking: false, latest_segment_id: "a" };
const selectionReason = "First coverage on this station; fresh reporting from a selected source.";
const key = (kind: LineageKind, id: string) => `${kind}:${id}`;
const node = (kind: LineageKind, id: string, label: string, status = "waiting", counts: Record<string, number> = {}): LineageNode => ({ kind, id, label, status, at, counts });
const edge = (fromKind: LineageKind, from: string, toKind: LineageKind, to: string, kind: LineageEdge["kind"]): LineageEdge => ({ from: key(fromKind, from), to: key(toKind, to), kind });

const nodes: LineageNode[] = [
  node("source", source.id, source.name, "active", { articles: 45 }),
  node("source", "signal", "Signal Desk", "active", { articles: 1 }),
  node("article", report.id, report.title, "grouped"),
  node("article", "report-library", "Library evening opening", "ignored"),
  node("article", "report-waiting", "Tidal power trial receives a permit", "grouped"),
  node("story", story.id, story.title, "aired", { articles: 2, segments: 2 }),
  node("story", "story-ignored", "Library evening opening", "ignored", { articles: 1 }),
  node("story", "story-waiting", "Tidal power trial receives a permit", "waiting", { articles: 1 }),
  node("segment", "a", bridgeTitle, "aired", { stations: 2 }),
  node("segment", "legacy", "Earlier bridge discussion", "aired", { stations: 1 }),
  node("station", "ai-tech", "The AI Signal", "aired", { publications: 2 }),
  node("station", "coastal", "Coastline", "aired", { publications: 1 }),
  { ...node("article", "group-harbor-ignored", "42 ignored articles from Harbor Ledger", "ignored", { total: 42 }), collapsed: true, expand: { source_id: "harbor", status: "ignored", offset: 0 } },
];
const edges: LineageEdge[] = [
  edge("source", "harbor", "article", report.id, "pulled"),
  edge("article", report.id, "story", story.id, "grouped"),
  edge("story", story.id, "segment", "a", "written"),
  edge("story", story.id, "segment", "legacy", "written"),
  edge("segment", "a", "station", "ai-tech", "aired"),
  edge("segment", "a", "station", "coastal", "aired"),
  edge("segment", "legacy", "station", "ai-tech", "aired"),
  edge("source", "harbor", "article", "report-library", "pulled"),
  edge("article", "report-library", "story", "story-ignored", "ignored"),
  edge("source", "signal", "article", "report-waiting", "pulled"),
  edge("article", "report-waiting", "story", "story-waiting", "grouped"),
  edge("source", "harbor", "article", "group-harbor-ignored", "pulled"),
];

function graphFor(query: URLSearchParams, dense: boolean): LineageGraph {
  const range = { from: query.get("from") || "2026-10-14T12:00:00Z", to: query.get("to") || at };
  if (dense) {
    const denseNodes: LineageNode[] = [], denseEdges: LineageEdge[] = [];
    for (let i = 0; i < 100; i++) {
      const suffix = String(i).padStart(3, "0");
      for (const kind of ["source", "article", "story", "segment", "station"] as const) denseNodes.push(node(kind, `dense-${kind}-${suffix}`, `${kind[0].toUpperCase() + kind.slice(1)} ${suffix}`, kind === "source" ? "active" : "aired"));
      denseEdges.push(edge("source", `dense-source-${suffix}`, "article", `dense-article-${suffix}`, "pulled"), edge("article", `dense-article-${suffix}`, "story", `dense-story-${suffix}`, "grouped"), edge("story", `dense-story-${suffix}`, "segment", `dense-segment-${suffix}`, "written"), edge("segment", `dense-segment-${suffix}`, "station", `dense-station-${suffix}`, "aired"));
    }
    return { ...range, nodes: denseNodes, edges: denseEdges, total_nodes: 500, collapsed_count: 0, limit: 500 };
  }
  const expanded = query.has("offset") && query.get("source_id") === "harbor" && query.get("status") === "ignored";
  let picked = [...nodes];
  if (expanded) picked = picked.filter(value => ["harbor", "report-library", "story-ignored"].includes(value.id));
  else {
    if (query.get("station_id")) picked = picked.filter(value => ["harbor", report.id, story.id, "a", query.get("station_id"), ...(query.get("station_id") === "ai-tech" ? ["legacy"] : [])].includes(value.id));
    if (query.get("source_id") === "signal") picked = picked.filter(value => ["signal", "report-waiting", "story-waiting"].includes(value.id));
    if (query.get("source_id") === "harbor") picked = picked.filter(value => !["signal", "report-waiting", "story-waiting", "group-harbor-ignored"].includes(value.id));
    if (query.get("status") === "ignored") picked = picked.filter(value => ["harbor", "report-library", "story-ignored", "group-harbor-ignored"].includes(value.id));
    if (query.get("status") === "waiting") picked = picked.filter(value => ["signal", "report-waiting", "story-waiting"].includes(value.id));
    if (query.get("status") === "aired") picked = picked.filter(value => ["harbor", report.id, story.id, "a", "legacy", "ai-tech", "coastal"].includes(value.id));
  }
  const pickedIDs = new Set(picked.map(value => key(value.kind, value.id)));
  return { ...range, nodes: picked.map(value => value.collapsed ? { ...value, expand: { ...value.expand, ...range } } : value), edges: edges.filter(value => pickedIDs.has(value.from) && pickedIDs.has(value.to)), total_nodes: expanded ? 3 : 54, collapsed_count: picked.some(value => value.collapsed) ? 42 : 0, limit: 500 };
}

/** Every record is fictional; all API and external-network traffic stays inside this fixture. */
export async function pipelineMapFixture(context: BrowserContext, page: Page, config: { theme?: "light" | "dark"; admin?: boolean; showDetails?: boolean; dense?: boolean } = {}) {
  const system = await systemFixture(context, { theme: config.theme, admin: config.admin, ids: ["a"], cached: ["a"] });
  page.on("pageerror", error => system.errors.push(error.message));
  const script = system.segments.get("a")!;
  Object.assign(script, { title: bridgeTitle, story_id: story.id, story_version: 2, format: "two_host", sources: [report], reporting_sources: [report], turns: [{ host_id: "mara", text: "Inspectors found 17 worn bridge cables, according to the inspection report.", kind: "fact", source_ids: [report.id] }, { host_id: "jules", text: "The next survey will determine whether repairs are needed.", kind: "commentary", source_ids: [report.id] }] });
  const stations: Channel[] = [{ id: "ai-tech", name: "The AI Signal", description: "Fictional systems station.", hosts: script.hosts, labels: ["Research"], visibility: "public", category: "public", owned: true, can_edit: true, settings_version: 1 }, { id: "coastal", name: "Coastline", description: "Fictional coastal reporting station.", hosts: script.hosts, labels: ["Research"], visibility: "community", category: "community", owned: false, can_edit: false, settings_version: 1 }];
  const segmentDetail: NonNullable<PipelineNodeDetail["segment"]> = {
    script, format: "two_host", length: { depth: "standard", evidence_chars: 3400, word_ceiling: 450, words: 318, cap: "station", reason: lengthReason }, length_reason: lengthReason,
    stations: stations.map(value => ({ id: value.id, name: value.name, publications: [{ id: `publication-${value.id}-a`, at }], selection_reasons: [selectionReason] })),
    listening: { listeners: 12, completions: 19, listened_ms: 660000, legacy_completions: 2, note: "Counts reflect recorded activity, including unknown historical listening time." },
    models: [{ stage: "dialogue", provider: "gemini", model: "fixture-writer", attempts: 1, estimated_usd: .0042, unknown_cost_attempts: 0 }, { stage: "editorial_review", provider: "gemini", model: "fixture-checker", attempts: 1, estimated_usd: .003, unknown_cost_attempts: 0 }, { stage: "segment_audio", provider: "gemini", model: "fixture-voices", attempts: 2, estimated_usd: .007, unknown_cost_attempts: 1 }],
    cost: { estimated_usd: .0142, unknown_cost_attempts: 1, attempts: 4, note: "Recorded estimates; one attempt has unknown cost." }, recordings: [{ duration_seconds: 127, created_at: at }], selection_reasons: [selectionReason],
  };
  const details = new Map<string, PipelineNodeDetail>([
    [key("source", "harbor"), { kind: "source", id: "harbor", label: source.name, status: "active", source: { source, articles: [{ id: report.id, title: report.title, status: "grouped", at }] }, events: [] }],
    [key("article", report.id), { kind: "article", id: report.id, label: report.title, status: "grouped", article: { report, versions: [{ version: 1, report: { ...report, fuller_evidence: undefined } }, { version: 2, report }], sources: [source], topics: [], story_id: story.id, matching: { status: "matched", reason: "Both reports describe the same bridge inspection." }, evidence: { feed_summary: feedText, fuller_capture: report.fuller_evidence, used: "fuller_capture", text: captureText } }, events: [] }],
    [key("story", story.id), { kind: "story", id: story.id, label: story.title, status: "aired", story: { story, versions: [{ ...story, version: 1, development_version: 1, change_reason: "First report creates this story." }, story], articles: [report], matching: [{ article_id: report.id, reason: "Both reports describe the same bridge inspection.", status: "matched" }], judgments: [{ station_id: "ai-tech", state: "succeeded", judgment: { fit: true, weight: "segment", kind: "report", reason: "A concrete new finding with clear local consequences.", provider: "gemini", model: "fixture-judge" } }], segments: [{ id: "a", title: bridgeTitle, status: "aired", at }] }, events: [] }],
    [key("story", "story-ignored"), { kind: "story", id: "story-ignored", label: "Library evening opening", status: "ignored", story: { story: { ...story, id: "story-ignored", title: "Library evening opening", summary: "The library extends its evening hours." }, versions: [], articles: [], matching: [], judgments: [{ station_id: "ai-tech", state: "succeeded", judgment: { fit: false, weight: "skip", kind: "off_topic", reason: ignoredReason } }], segments: [] }, events: [] }],
    [key("segment", "a"), { kind: "segment", id: "a", label: bridgeTitle, status: "aired", segment: segmentDetail, events: [] }],
    [key("segment", "legacy"), { kind: "segment", id: "legacy", label: "Earlier bridge discussion", status: "aired", segment: { ...segmentDetail, script: { ...script, id: "legacy", title: "Earlier bridge discussion" }, length: null, length_reason: "Not recorded for stories written before October 15", listening: { listeners: null, completions: null, listened_ms: null, legacy_completions: 0, note: "Listener activity was not recorded for this segment." }, cost: { estimated_usd: null, attempts: 0, unknown_cost_attempts: 0, note: "Cost was not recorded." }, models: [], recordings: [] }, events: [] }],
    ...stations.map(value => [key("station", value.id), { kind: "station", id: value.id, label: value.name, status: "aired", station: { station: value, publications: [{ id: `publication-${value.id}-a`, segment_id: "a", story_id: story.id, at }] }, events: [] }] as [string, PipelineNodeDetail]),
  ]);
  const graphRequests: Record<string, string>[] = [], detailRequests: string[] = [], completedDetailRequests: string[] = [], developerRequests: string[] = [], externalRequests: string[] = [];
  const detailIDs = new Map<Request, string>();
  // StrictMode cancels its first mount read; keep raw attempts for no-fetch checks.
  page.on("requestfinished", request => {
    const id = detailIDs.get(request);
    if (id) completedDetailRequests.push(id);
  });
  const state = { dense: !!config.dense, showDetails: config.showDetails, graphFailure: false, detailFailure: false };
  await context.route("**/*", route => {
    const url = new URL(route.request().url());
    if (/^https?:$/.test(url.protocol) && url.origin !== e2eOrigin) { externalRequests.push(url.href); return route.abort(); }
    return route.fallback();
  });
  await routePipeline(page, "healthy");
  await page.route(/\/v1\/channels(\?.*)?$/, route => route.fulfill({ json: stations }));
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: { ...pipelineSnapshot("healthy"), sources: pipelineSnapshot("healthy").sources.map(value => value.id === "harbor" ? source : value) } }));
  await page.route(/\/v1\/admin\/settings\/developer(\?.*)?$/, route => {
    if (route.request().method() !== "GET") return route.fulfill({ status: 405, json: { error: "read_only" } });
    developerRequests.push(route.request().method());
    return route.fulfill({ json: state.showDetails === undefined ? {} : { show_story_details: state.showDetails } });
  });
  await page.route(/\/v1\/admin\/pipeline\/lineage(\?.*)?$/, route => {
    if (route.request().method() !== "GET") return route.fulfill({ status: 405, json: { error: "read_only" } });
    const query = new URL(route.request().url()).searchParams;
    graphRequests.push(Object.fromEntries(query));
    return route.fulfill({ status: state.graphFailure ? 503 : 200, json: state.graphFailure ? { error: "lineage_unavailable", message: "The map could not be loaded." } : graphFor(query, state.dense) });
  });
  await page.route(/\/v1\/admin\/pipeline\/nodes\/[^/]+\/[^/?]+(\?.*)?$/, route => {
    if (route.request().method() !== "GET") return route.fulfill({ status: 405, json: { error: "read_only" } });
    const parts = new URL(route.request().url()).pathname.split("/").slice(-2), id = key(parts[0] as LineageKind, decodeURIComponent(parts[1]));
    detailRequests.push(id);
    detailIDs.set(route.request(), id);
    const value = details.get(id);
    return route.fulfill({ status: state.detailFailure ? 503 : value ? 200 : 404, json: state.detailFailure ? { error: "node_unavailable", message: "These details could not be loaded." } : value || { error: "not_found" } });
  });
  return { ...system, graphRequests, detailRequests, completedDetailRequests, developerRequests, externalRequests, lineageState: state, details, expectedNodeCount: nodes.length };
}
