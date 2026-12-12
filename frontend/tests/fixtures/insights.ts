import { readFileSync } from "node:fs";
import type { Page } from "@playwright/test";

// Deliberately fictional aggregates. Definitions come from the server catalog so
// new tests exercise the shipped counting contracts rather than mockup copy.
export const insightStamp = "2026-10-27T12:00:00Z";
export type InsightFixtureOptions = { empty?: boolean; unknown?: boolean; older?: boolean };
export const insightSmallSampleBelow = Number(readFileSync(new URL("../../../internal/insights/limits.go", import.meta.url), "utf8").match(/SmallSampleBelow\s*=\s*(\d+)/)?.[1]);
if (!Number.isFinite(insightSmallSampleBelow)) throw new Error("The fixture must use the server's SmallSampleBelow limit.");
export const insightCatalog = readFileSync(new URL("../../../internal/insights/catalog.go", import.meta.url), "utf8")
  .split("\n").filter(line => line.includes('{ID: "')).map(line => {
    const field = (name: string) => line.match(new RegExp(`\\b${name}: "([^"]*)"`))?.[1] || "";
    return { id: field("ID"), name: field("Name"), definition: field("Definition"), unit: field("Unit"), counts: field("Counts"), records: field("Records"), day_basis: field("DayBasis"), series: field("Series"), series_reason: field("SeriesReason"), small_sample_below: insightSmallSampleBelow, cohorted: /Cohorted: true/.test(line), breakdown_only: /BreakdownOnly: true/.test(line), breakdowns: [...(line.match(/Breakdowns: \[\]string\{([^}]*)\}/)?.[1] || "").matchAll(/"([^"]+)"/g)].map(match => match[1]) };
  });

type Snapshot = { value: number | null; numerator: number; denominator: number; unknown: number; count: number; small_sample: boolean; median?: number; p90?: number; reason?: string };
const snapshot = (value: number | null, numerator = value || 0, denominator = 0, count = Math.ceil(denominator || numerator), unknown = 0): Snapshot => ({ value, numerator, denominator, count, unknown, small_sample: (denominator || count) < insightSmallSampleBelow });
const fixtures: Record<string, Snapshot> = {
  listeners: snapshot(3), listening_minutes: snapshot(70, 70, 0, 22), listened_segments: snapshot(22), completions: snapshot(16),
  plays: snapshot(22), play_completion: snapshot(16 / 22, 16, 22), play_skip_rate: snapshot(4 / 22, 4, 22), skip_rate: snapshot(4 / 22, 4, 22),
  play_lighter_visuals: snapshot(7 / 22, 7, 22),
  first_audio_wait: { ...snapshot(2400, 0, 0, 22), median: 2400, p90: 5600 },
  time_to_publish: { ...snapshot(720000, 0, 0, 21), median: 720000, p90: 1800000 },
  session_length: { ...snapshot(null, 4200000, 0, 12), reason: "small_sample" },
  operations_failed: snapshot(3), operations_rejected: snapshot(2), provider_attempts: snapshot(72), client_errors: snapshot(2),
  spend_usd: snapshot(2.73, 2.73, 0, 72, 1), cost_per_listened_hour: snapshot(2.34, 2.73, 70 / 60, 72, 1), cost_per_prepared_story: snapshot(2.73 / 18, 2.73, 18, 72, 1),
  reports_filed: snapshot(1), listener_reports_filed: snapshot(3), ratings: snapshot(8), rating_helpful: snapshot(.75, 6, 8), rating_participation: snapshot(8 / 18, 8, 18),
  reports_imported: snapshot(770), reports_matched: snapshot(500 / 770, 500, 770), stories_new: snapshot(60), stories_judged: snapshot(48), stories_accepted: snapshot(30 / 48, 30, 48),
  scripts_started: snapshot(26), scripts_passed: snapshot(24 / 26, 24, 26), segments_published: snapshot(21), recorded_publications: snapshot(18, 18, 0, 21, 3), publication_unheard: snapshot(5 / 18, 5, 18, 21, 3), publication_played: snapshot(16 / 21, 16, 21), publication_completed: snapshot(12 / 21, 12, 21),
  time_to_first_play: { ...snapshot(1080000, 0, 0, 21), median: 1080000, p90: 2400000 },
  source_fetch_errors: snapshot(1 / 4, 1, 4), capture_rate: snapshot(3 / 5, 3, 5), listening_by_local_time: snapshot(70, 70, 0, 28), listening_coverage: { ...snapshot(null), reason: "breakdown_only" },
};

export function insightSnapshot(id: string, options: InsightFixtureOptions = {}): Snapshot {
  const base = fixtures[id] || snapshot(0);
  if (options.unknown) return { ...base, value: null, median: undefined, p90: undefined, unknown: Math.max(base.count, 1), reason: "unknown_attribution" };
  if (options.empty) {
    const ratio = !!base.denominator || ["first_audio_wait", "time_to_publish", "session_length", "listening_coverage"].includes(id);
    return { ...snapshot(ratio ? null : 0), reason: ratio ? "no_denominator" : undefined };
  }
  return { ...base };
}

const row = (key: string, label: string, numerator: number, denominator = 0, count = Math.ceil(denominator || numerator), unknown = 0) => ({ key, label, numerator, denominator, count, unknown });
export function insightBreakdown(id: string, by: string, options: InsightFixtureOptions = {}) {
  if (options.empty) return [];
  const count = id === "ratings" ? 8 : id === "listening_minutes" ? 70 : 22;
  let rows;
  if (by === "station") rows = [row("ai-tech", "The AI Signal", Math.round(count * 2 / 3)), row("politics", "The Politics Desk", Math.round(count / 3))];
  else if (by === "format") rows = [row("duo", "Two-host", 11), row("solo", "Solo reporter", 6), row("host_critique", "Host and critique", 3), row("quick_take", "Quick take", 2)];
  else if (by === "source") rows = [row("fixture-feed", "Fictional research feed", 490), row("fixture-press", "Fictional technology press", 280)];
  else if (by === "band") rows = Array.from({ length: 20 }, (_, band) => row(String(band), `${band * 5}–${(band + 1) * 5}%`, 22 - Math.floor(band / 3), 22));
  else if (by === "local_band") rows = [row("0", "Midnight–6 am", 0), row("1", "6 am–noon", 42), row("2", "Noon–6 pm", 18), row("3", "6 pm–midnight", 10)];
  else if (by === "length_band") rows = [row("under_2", "Under 2 minutes", 3), row("2_to_5", "2–5 minutes", 4), row("5_to_15", "5–15 minutes", 3), row("15_to_30", "15–30 minutes", 2), row("30_plus", "30 minutes or more", 0)];
  else if (by === "player_style") rows = [row("disc", "Disc ring", 12), row("cover", "Cover ring", 5), row("neon", "Neon faces", 3), row("lines", "Lines", 2)];
  else if (by === "client") rows = [row("phone_browser", "Phone browser", 14), row("desktop_browser", "Desktop browser", 6), row("installed_app", "Installed app", 2)];
  else if (by === "rating") rows = [row("up", "up", 6), row("down", "down", 2)];
  else if (by === "reason") rows = [row("clear_explanation", "Clear explanation", 4), row("relevant_story", "Relevant story", 3), row("natural_voices", "Natural voices", 2), row("too_long", "Too long", 2), row("missing_context", "Missing context", 1)];
  else if (by === "station_reason") rows = [row('["ai-tech","clear_explanation"]', "The AI Signal · clear_explanation", 3), row('["politics","clear_explanation"]', "The Politics Desk · clear_explanation", 1), row('["ai-tech","too_long"]', "The AI Signal · too_long", 2)];
  else if (by === "format_reason") rows = [row('["duo","clear_explanation"]', "duo · clear_explanation", 2), row('["solo","clear_explanation"]', "solo · clear_explanation", 2), row('["duo","too_long"]', "duo · too_long", 2)];
  else if (by === "stage") rows = [row("speech", "Recording", 2.1, 0, 31, 1), row("dialogue", "Writing", .42, 0, 30), row("review", "Review", .21, 0, 11)];
  else if (by === "model") rows = [row("fixture-speech", "Fixture voice model", 2.1, 0, 31, 1), row("fixture-text", "Fixture text model", .63, 0, 41)];
  else if (by === "kind") rows = [row("problem", "Problem", 2), row("idea", "Idea", 1)];
  else if (by === "end_reason") rows = [row("completed", "Completed", 16), row("skipped", "Skipped", 4), row("paused", "Paused", 2)];
  else if (by === "control") rows = [row("screen", "On-screen", 15), row("unknown", "Unknown", 7)];
  else rows = [row("unknown", "Unknown", count)];
  const ratio = id === "play_completion" || id === "play_skip_rate" || id === "play_lighter_visuals" || id === "rating_helpful" || id === "rating_participation" || id === "reports_matched";
  if (ratio) rows = rows.map(item => {
    const denominator = Math.round(item.numerator), fraction = id === "play_completion" ? .73 : id === "play_skip_rate" ? .18 : id === "play_lighter_visuals" ? .32 : id === "rating_helpful" ? .75 : id === "rating_participation" ? .44 : .65;
    return { ...item, numerator: Math.round(denominator * fraction), denominator, count: denominator };
  });
  if (id === "reports_matched" && by === "source") rows = [row("fixture-feed", "Fictional research feed", 335, 490), row("fixture-press", "Fictional technology press", 165, 280)];
  if (by === "station" && ["stories_judged", "scripts_started", "segments_published", "recorded_publications", "plays", "completions"].includes(id)) {
    const total = fixtures[id], first = Math.round(total.numerator * 2 / 3), firstCount = Math.round(total.count * 2 / 3), firstUnknown = Math.round(total.unknown * 2 / 3);
    rows = [row("ai-tech", "The AI Signal", first, 0, firstCount, firstUnknown), row("politics", "The Politics Desk", total.numerator - first, 0, total.count - firstCount, total.unknown - firstUnknown)];
  }
  if (id === "stories_accepted" && by === "station") rows = [row("ai-tech", "The AI Signal", 20, 32), row("politics", "The Politics Desk", 10, 16)];
  if (id === "scripts_passed" && by === "station") rows = [row("ai-tech", "The AI Signal", 16, 17), row("politics", "The Politics Desk", 8, 9)];
  if (id === "publication_played" && by === "station") rows = [row("ai-tech", "The AI Signal", 11, 14), row("politics", "The Politics Desk", 5, 7)];
  if (id === "publication_completed" && by === "station") rows = [row("ai-tech", "The AI Signal", 8, 14), row("politics", "The Politics Desk", 4, 7)];
  if (id === "segments_published" && by === "source") rows = [row("fixture-feed", "Fictional research feed", 14), row("fixture-press", "Fictional technology press", 9)];
  if (id === "recorded_publications" && by === "source") rows = [row("fixture-feed", "Fictional research feed", 12, 0, 14, 2), row("fixture-press", "Fictional technology press", 8, 0, 9, 1)];
  if (id === "publication_played" && by === "source") rows = [row("fixture-feed", "Fictional research feed", 11, 14), row("fixture-press", "Fictional technology press", 7, 9)];
  if (id === "publication_completed" && by === "source") rows = [row("fixture-feed", "Fictional research feed", 9, 14), row("fixture-press", "Fictional technology press", 5, 9)];
  if (id === "rating_helpful" && by === "station") rows = [row("ai-tech", "The AI Signal", 4, 6), row("politics", "The Politics Desk", 2, 2)];
  if (id === "rating_helpful" && by === "format") rows = [row("duo", "Two-host", 3, 5), row("solo", "Solo reporter", 2, 2), row("host_critique", "Host and critique", 1, 1), row("quick_take", "Quick take", 0, 0)];
  if (id === "rating_participation" && by === "station") rows = [row("ai-tech", "The AI Signal", 6, 12), row("politics", "The Politics Desk", 2, 6)];
  if (id === "rating_participation" && by === "format") rows = [row("duo", "Two-host", 5, 9), row("solo", "Solo reporter", 2, 5), row("host_critique", "Host and critique", 1, 2), row("quick_take", "Quick take", 0, 2)];
  if (id === "play_completion" && by === "format") rows = [row("duo", "Two-host", 8, 11), row("solo", "Solo reporter", 5, 6), row("host_critique", "Host and critique", 2, 3), row("quick_take", "Quick take", 1, 2)];
  if (id === "play_skip_rate" && by === "format") rows = [row("duo", "Two-host", 2, 11), row("solo", "Solo reporter", 1, 6), row("host_critique", "Host and critique", 0, 3), row("quick_take", "Quick take", 1, 2)];
  if (id === "play_lighter_visuals" && by === "player_style") rows = [row("disc", "Disc ring", 3, 12), row("cover", "Cover ring", 1, 5), row("neon", "Neon faces", 2, 3), row("lines", "Lines", 1, 2)];
  if (id === "spend_usd" && by === "station") rows = [row("ai-tech", "The AI Signal", 1.86, 0, 48, 1), row("politics", "The Politics Desk", .87, 0, 24)];
  if (id === "cost_per_listened_hour" && by === "station") rows = [row("ai-tech", "The AI Signal", 1.86, .8, 48, 1), row("politics", "The Politics Desk", .87, 22 / 60, 24)];
  return options.unknown ? rows.map(item => ({ ...item, numerator: 0, denominator: 0, unknown: Math.max(item.count, 1) })) : rows;
}

function metricSeries(id: string, url: URL, options: InsightFixtureOptions) {
  const from = new Date(url.searchParams.get("from") || "2026-10-21T00:00:00Z"), to = new Date(url.searchParams.get("to") || insightStamp);
  const first = new Date(from); first.setUTCHours(0, 0, 0, 0);
  const length = Math.min(100, Math.max(1, Math.ceil((to.getTime() - first.getTime()) / 86400000)));
  return Array.from({ length }, (_, index) => {
    const at = new Date(first.getTime() + index * 86400000), base = insightSnapshot(id, options);
    const value = id === "listening_minutes" ? [8, 10, 7, 15, 12, 11, 7][index % 7] : id === "listeners" ? [2, 2, 1, 3, 2, 2, 2][index % 7] : base.value;
    return { day: at.toISOString().slice(0, 10), ...base, value: options.empty ? base.value : options.unknown ? null : value };
  });
}

export function insightRecords(id: string, options: InsightFixtureOptions = {}) {
  if (options.empty) return { kind: id === "plays" ? "plays" : "records", records: [] };
  if (id.includes("report") && id !== "reports_imported" && id !== "reports_matched") return { kind: "listener_reports", records: [{ id: "fixture-listener-report", kind: "problem", report_id: "fixture-listener-report", at: insightStamp, station_id: "ai-tech", segment_id: "a", category: "playback", status: "new", numerator: 1, denominator: 0, unknown: 0 }] };
  if (id === "reports_imported" || id === "reports_matched") return { kind: "reports", records: [{ id: "report-bridge", kind: "report", report_id: "report-bridge", story_id: "story-bridge", source_id: "fixture-feed", title: "Fictional bridge inspection", at: insightStamp, numerator: 1, denominator: 1, unknown: 0, matched: true }] };
  if (id.startsWith("operations_") || id.startsWith("scripts_")) return { kind: "operations", records: [{ id: "fixture-operation", kind: "dialogue", operation_id: "fixture-operation", story_id: "story-bridge", station_id: "ai-tech", at: insightStamp, outcome: "failed", code: "invalid_answer", numerator: 1, denominator: 0, unknown: 0 }] };
  if (id.includes("spend") || id.startsWith("cost_")) return { kind: "attempts", records: [{ id: "fixture-attempt", kind: "attempt", operation_id: "fixture-operation", story_id: "story-bridge", station_id: "ai-tech", stage: "speech", provider: "fixture", model: "fixture-voice", at: insightStamp, value: .07, numerator: .07, denominator: 0, unknown: 0 }] };
  if (["segments_published", "recorded_publications", "publication_unheard", "publication_played", "publication_completed", "time_to_publish", "time_to_first_play"].includes(id)) return { kind: "publications", records: [{ id: "fixture-publication", kind: "publication", publication_id: "fixture-publication", segment_id: "a", story_id: "story-bridge", station_id: "ai-tech", at: insightStamp, format: "duo", retrieved_at: "2026-10-27T11:42:00Z", published_at: "2026-10-27T11:54:00Z", numerator: 1, denominator: 1, unknown: 0 }] };
  if (["ratings", "rating_helpful", "rating_participation"].includes(id)) return { kind: "ratings", records: [{ id: "rating:fixture-1", kind: "rating", at: insightStamp, listener_label: "Listener 1", station_id: "ai-tech", segment_id: "a", publication_id: "fixture-publication", rating: "up", reasons: ["clear_explanation"], format: "duo", numerator: 1, denominator: 1, unknown: 0 }] };
  if (id === "session_length") return { kind: "sessions", records: [{ id: "session:fixture-1", kind: "session", at: insightStamp, listener_label: "Listener 1", station_id: "ai-tech", listened_ms: 300000, value: 300000, numerator: 300000, denominator: 0, unknown: 0 }] };
  return { kind: "plays", records: ["completed", "skipped", "paused", "skipped"].map((reason, index) => ({
    id: `play:fixture-${index + 1}`, kind: "play", play_id: `fixture-play-${index + 1}`, station_id: "ai-tech", segment_id: "a", publication_id: "fixture-publication", story_id: "story-bridge", at: new Date(Date.parse(insightStamp) - index * 3600000).toISOString(), listener_label: `Listener ${index % 3 + 1}`, format: "two_host", client: "phone_browser", control: "screen", player_style: "disc", lighter_visuals: index === 1, timezone: "America/New_York", end_reason: reason, ended_at: insightStamp, audible_ms: 60000, position_ms: index === 0 ? 120000 : 120000 * (.7 - index * .1), duration_ms: 120000, first_audio_ms: 2400, timeline: Array.from({ length: 20 }, (_, band) => band < (index === 0 ? 20 : 15 - index * 3)), numerator: 1, denominator: 0, unknown: 0,
  })) };
}

export function insightsResponse(url: URL, options: InsightFixtureOptions = {}): unknown | undefined {
  const prefix = "/v1/admin/insights/";
  if (!url.pathname.startsWith(prefix)) return undefined;
  if (url.pathname === `${prefix}catalog`) return options.older ? insightCatalog.filter(metric => !["session_length", "play_skip_rate", "play_lighter_visuals", "recorded_publications", "publication_unheard", "publication_played", "publication_completed", "time_to_first_play", "cost_per_prepared_story", "rating_helpful"].includes(metric.id)).map(({ small_sample_below: _threshold, ...metric }) => metric) : insightCatalog;
  if (url.pathname === `${prefix}metrics`) return (url.searchParams.get("ids")?.split(",") || insightCatalog.map(metric => metric.id)).map(id => {
    const definition = insightCatalog.find(metric => metric.id === id);
    const current = insightSnapshot(id, options), previous = { ...current };
    if (!options.empty && !options.unknown && current.value !== null) {
      previous.numerator = current.denominator ? Math.round(current.numerator * .75) : definition?.unit === "count" ? Math.round(current.numerator * .75) : current.numerator * .75;
      previous.value = current.denominator ? previous.numerator / current.denominator : definition?.unit === "count" ? Math.round(current.value * .75) : current.value * .75;
    }
    return { id, ...current, ...(url.searchParams.get("compare") === "none" ? {} : { previous }), day_basis: definition?.day_basis || "utc", time_zone: definition?.day_basis === "utc" ? "UTC" : "America/New_York", series: metricSeries(id, url, options) };
  });
  const metric = url.pathname.match(/\/metrics\/([^/]+)\/(breakdown|records)$/);
  if (metric) return metric[2] === "breakdown" ? insightBreakdown(metric[1], url.searchParams.get("by") || "", options) : insightRecords(metric[1], options);
  if (url.pathname === `${prefix}annotations`) return { annotations: options.empty ? [] : [{ id: "fixture-deploy", kind: "deploy", label: "Fixture deploy", at: new Date(Date.parse(url.searchParams.get("from") || insightStamp) + 2 * 86400000).toISOString(), ref: "fixture-release" }] };
  return undefined;
}

export async function routeInsights(page: Page, options: InsightFixtureOptions = {}) {
  const calls: { path: string; query: string; method: string }[] = [];
  await page.route("**/v1/admin/insights/**", route => {
    const request = route.request(), url = new URL(request.url());
    calls.push({ path: url.pathname, query: url.search, method: request.method() });
    const body = insightsResponse(url, options);
    return route.fulfill({ status: body === undefined ? 500 : 200, json: body ?? { error: "unexpected_insight_fixture_route" } });
  });
  return { calls, options };
}
