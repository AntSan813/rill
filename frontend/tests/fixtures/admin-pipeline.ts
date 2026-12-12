import type { Page } from "@playwright/test";
import type { PipelineFlow } from "../../src/lib/models";

// Fictional pipeline records for the administrator Pipeline page. Feed names,
// stories and errors are invented layout content, never real reporting.
const minutes = (value: number) => new Date(Date.now() - value * 60_000).toISOString();
const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
const source = (id: string, name: string, enabled = true) => ({ id, version: 1, name, kind: "rss", url: `https://${id}.example/feed.xml`, categories: ["Fixture"], access: "public", enabled });
const sources = [source("bayline", "Bayline Post"), source("harbor", "Harbor Ledger"), source("signal", "Signal Desk"), source("northwind", "Northwind Wire")];
const topics = [{ id: "topic-research", version: 1, name: "Research", description: "", keywords: ["research"], enabled: true }];
const report = (id: string, title: string, publisher = "Harbor Ledger") => ({ id: `report-${id}`, publisher, title, url: `https://${id}.example/report`, excerpt: "Fictional article text for a layout fixture.", labels: ["Research"], published_at: minutes(90), retrieved_at: minutes(80) });
const story = (id: string, title: string) => ({ id: `story-${id}`, title, summary: "Fictional reporting summary.", version: 2, development_version: 2, labels: ["Research"], sources: [report(id, title), report(`${id}-2`, `${title}: follow-up`, "Signal Desk")], latest_published_at: minutes(60), updated_at: minutes(55), importance: .5, breaking: false, change_kind: "development", change_reason: "A second outlet adds a new figure" });
export const pipelineStories = [story("bridge", "Harbor bridge inspection finds worn cables"), story("tidal", "Tidal power pilot doubles its output"), story("library", "City library opens a night reading room")];
const segment = (id: string, title: string) => ({ id: `segment-${id}`, channel_id: "ai-tech", story_id: `story-${id}`, story_version: 2, title, hosts, mode: "new", turns: [{ host_id: "mara", text: `${title}, in brief.`, kind: "fact", source_ids: [`report-${id}`] }, { host_id: "jules", text: "What changes next?", kind: "question", source_ids: [] }], sources: [report(id, title)], created_at: minutes(50), estimated_seconds: 60, writer: "fixture", review: "model-reviewed", memories: [{ story_id: "story-context", title: "Earlier coastal energy trial", summary: "Fictional dated background for the browser fixture.", as_of: minutes(1440), reason: "Related reporting", sources: [] }] });
const edition = { id: "show-1", channel_id: "ai-tech", hosts, writer: "fixture", created_at: minutes(48), items: pipelineStories.slice(1).map((value, position) => ({ position, segment_id: `segment-${value.id.slice(6)}`, story_id: value.id, title: value.title, mode: "new", breaking: false, bridge_after: [], selection: { matched_topics: ["Research"], publishers: ["Harbor Ledger", "Signal Desk"], age_hours: 1, reasons: ["First coverage on this station"], score: { importance: 2, relevance: .5, freshness: 2.94, coverage: .6, mode: 2, source_preference: 0, diversity_penalty: 0, total: 8.04 } } })) };

export type PipelineScenario = "healthy" | "problems" | "paused";

export function pipelineSnapshot(scenario: PipelineScenario) {
  const failing = scenario === "problems";
  const connections = sources.map(value => ({ source_id: value.id, topic_id: "topic-research", version: 1, interval_minutes: 15, enabled: true, last_attempt: minutes(4), last_success: failing && value.id === "bayline" ? minutes(250) : minutes(4), next_due: minutes(-11), ...(failing && value.id === "bayline" ? { error: "HTTP 404 from the feed URL" } : {}) }));
  const fetches = sources.map((value, index) => ({ id: index + 1, source_id: value.id, source_name: value.name, source_version: 1, source_snapshot: value, connection_snapshots: [], topic_ids: ["topic-research"], started_at: minutes(4 + index), finished_at: minutes(4 + index), status: failing && value.id === "bayline" ? "error" : "success", reports: failing && value.id === "bayline" ? 0 : 3 + index, ...(failing && value.id === "bayline" ? { error: "HTTP 404 from the feed URL" } : {}) }));
  const events = [
    ...(failing ? [{ id: 9, at: minutes(4), kind: "source_error", message: "Bayline Post fetch error; HTTP 404 from the feed URL", source_id: "bayline", fetch_id: 1 }] : []),
    { id: 8, at: minutes(5), kind: "source_success", message: "Harbor Ledger fetch success", source_id: "harbor", fetch_id: 2 },
    { id: 7, at: minutes(48), kind: "edition_published", message: "Edition queued with 2 linked segments", show_id: "show-1" },
    { id: 6, at: minutes(50), kind: "segment_ready", message: "new conversation published; model-reviewed", story_id: "story-tidal", segment_id: "segment-tidal", show_id: "show-1" },
    { id: 5, at: minutes(52), kind: "segment_writing", message: "Hosts drafting a new conversation", story_id: "story-tidal" },
    { id: 4, at: minutes(55), kind: "story_development", message: "A second outlet adds a new figure", story_id: "story-bridge" },
    { id: 3, at: minutes(70), kind: "story_created", message: "First report creates this story", story_id: "story-library" },
  ];
  return {
    at: minutes(0), sources, topics, connections, fetches, events,
    counts: { sources: sources.length, topics: 1, articles: 128, stories: 41, segments: 17, shows: 9 },
    production_stopped: scenario === "paused",
    news: { enabled: true, refreshing: false, producing: false, interval_seconds: 120, next_check: minutes(-11), last_success: minutes(4), feed_errors: [] },
    editions: [edition], active_show_id: edition.id, current_edition: edition,
  };
}

export function pipelineFlow(scenario: PipelineScenario): PipelineFlow {
  const failing = scenario === "problems";
  return {
    from: minutes(24 * 60), to: minutes(0),
    sources_checked: failing ? 3 : 4, sources_total: 4, reports: failing ? 22 : 37, stories_updated: failing ? 4 : 6,
    segments_made: failing ? 2 : 3, segments_unfinished: failing ? 1 : 0, segments_in_progress: failing ? 1 : 0,
    unfinished_segments: failing ? [{ story_id: "story-bridge", title: pipelineStories[0].title, started_at: minutes(38) }] : [],
  };
}

/** Serves the Pipeline page's records over whatever app fixture is installed. */
export async function routePipeline(page: Page, scenario: PipelineScenario | (() => PipelineScenario)) {
  const current = () => typeof scenario === "function" ? scenario() : scenario;
  await page.route(/\/v1\/admin\/pipeline(\?.*)?$/, route => route.fulfill({ json: pipelineSnapshot(current()) }));
  await page.route(/\/v1\/admin\/pipeline\/flow(\?.*)?$/, route => route.fulfill({ json: pipelineFlow(current()) }));
  await page.route(/\/v1\/stories(\?.*)?$/, route => route.fulfill({ json: pipelineStories }));
  await page.route(/\/v1\/stories\/story-[a-z]+$/, route => {
    const value = pipelineStories.find(item => route.request().url().endsWith(item.id))!;
    const id = value.id.slice(6);
    return route.fulfill({ json: { story: value, versions: [{ ...value, version: 1, development_version: 1, updated_at: minutes(80), change_kind: "development", change_reason: "First report creates this story", sources: value.sources.slice(0, 1) }, value], segments: id === "bridge" ? [] : [segment(id, value.title)] } });
  });
  await page.route(/\/v1\/admin\/fetches\/\d+$/, route => {
    const snapshot = pipelineSnapshot(current());
    const run = snapshot.fetches.find(value => value.id === Number(new URL(route.request().url()).pathname.split("/").at(-1)))!;
    return route.fulfill({ json: { run, reports: [{ report: pipelineStories[0].sources[0], version: 1, story_id: pipelineStories[0].id }] } });
  });
  await page.route(/\/v1\/admin\/reports\/report-[\w-]+$/, route => {
    const article = pipelineStories.flatMap(story => story.sources).find(value => route.request().url().endsWith(value.id))!;
    const parent = pipelineStories.find(story => story.sources.includes(article))!;
    return route.fulfill({ json: { report: article, versions: [{ version: 1, report: { ...article, fuller_evidence: { status: "not_permitted" } } }], sources: [sources[1]], topics, story_id: parent.id } });
  });
  await page.route(/\/v1\/shows\/show-1$/, route => route.fulfill({ json: edition }));
}
