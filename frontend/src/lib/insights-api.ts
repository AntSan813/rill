import { request } from "@/lib/http";

// These types follow internal/insights. The catalog is also the capability list:
// an older overlapping server is never asked for a metric it does not advertise.
export type InsightDefinition = {
  id: string; name: string; definition: string; unit: string; counts: string;
  breakdowns: string[]; day_basis: string; records: string; series: string;
  series_reason: string; cohorted: boolean; breakdown_only?: boolean; small_sample_below?: number;
};
export type InsightSnapshot = {
  value: number | null; numerator: number; denominator: number; unknown: number;
  count: number; small_sample: boolean; median?: number; p90?: number; reason?: string;
};
export type InsightPoint = InsightSnapshot & { day: string };
export type InsightMetric = InsightSnapshot & {
  id: string; previous?: InsightSnapshot; series: InsightPoint[]; day_basis: string; time_zone: string;
};
export type InsightBreakdown = { key: string; label: string; numerator: number; denominator: number; unknown: number; count: number };
export type InsightRecord = {
  id: string; kind: string; at: string; story_id?: string; segment_id?: string;
  publication_id?: string; operation_id?: string; fetch_id?: number; report_id?: string;
  source_id?: string; station_id?: string; title?: string; publisher?: string;
  listener_label?: string; outcome?: string; code?: string; provider?: string; model?: string;
  stage?: string; format?: string; status?: string; category?: string; rating?: string;
  reasons?: string[]; fit?: boolean; weight?: string; matched?: boolean; published?: boolean;
  terminal?: boolean; value?: number | null; numerator: number; denominator: number; unknown: number;
  listened_ms?: number; wait_ms?: number; position_ms?: number; duration_ms?: number;
  play_id?: string; guest?: boolean; cohort?: string; client?: string; control?: string;
  player_style?: string; lighter_visuals?: boolean; timezone?: string; timezone_inferred?: boolean;
  local_hour?: number; first_audio_ms?: number | null; ended_at?: string; end_reason?: string;
  audible_ms?: number; covered_mask?: number; timeline?: boolean[]; fingerprint?: string;
  name?: string; frame?: string; build?: string; route?: string; retrieved_at?: string; published_at?: string;
  first_play_at?: string; recorded?: boolean | null;
};
export type InsightRecords = { kind: string; records: InsightRecord[]; next_cursor?: string };
export type InsightAnnotation = { id: string; at: string; kind: string; label: string; ref?: string };
export type InsightWindow = { from: string; to: string; station: string; cohort: "real" | "all" | "guests"; compare: boolean };
export type InsightRecordFilter = { metric: string; by?: string; key?: string; day?: string };

// Keep interactive reads within the server's four-query pool.
export const INSIGHT_READ_CONCURRENCY = 4;
// A page is short enough to inspect on a phone; more records use the server cursor.
export const INSIGHT_RECORDS_PAGE_SIZE = 50;
// Keep the inline coverage preview short; the paged records retain every play.
export const INSIGHT_TIMELINE_PREVIEW_SIZE = 4;
// The API accepts at most 400 days, including a custom selection.
export const INSIGHT_WINDOW_MAX_DAYS = 400;
export const INSIGHT_DAY_MS = 86_400_000;

function parameters(window: InsightWindow) {
  const params = new URLSearchParams({ from: window.from, to: window.to, cohort: window.cohort });
  if (window.station) params.set("station", window.station);
  return params;
}
export const insightsAPI = {
  catalog: (signal: AbortSignal) => request<InsightDefinition[]>("/v1/admin/insights/catalog", { signal }),
  metrics: (window: InsightWindow, ids: string[], signal: AbortSignal) => {
    const params = parameters(window); params.set("ids", ids.join(",")); params.set("compare", window.compare ? "previous" : "none");
    return request<InsightMetric[]>(`/v1/admin/insights/metrics?${params}`, { signal });
  },
  breakdown: (window: InsightWindow, id: string, by: string, signal: AbortSignal) => {
    const params = parameters(window); params.set("by", by);
    return request<InsightBreakdown[]>(`/v1/admin/insights/metrics/${encodeURIComponent(id)}/breakdown?${params}`, { signal });
  },
  records: (window: InsightWindow, filter: InsightRecordFilter, signal: AbortSignal, cursor?: string, limit = INSIGHT_RECORDS_PAGE_SIZE) => {
    const selected = { ...window };
    if (filter.day) {
      const start = Date.parse(`${filter.day}T00:00:00Z`);
      if (Number.isFinite(start)) {
        selected.from = new Date(Math.max(start, Date.parse(window.from))).toISOString();
        selected.to = new Date(Math.min(start + INSIGHT_DAY_MS, Date.parse(window.to))).toISOString();
      }
    }
    const params = parameters(selected); params.set("limit", String(limit));
    if (filter.by) { params.set("by", filter.by); params.set("key", filter.key ?? ""); }
    if (cursor) params.set("cursor", cursor);
    return request<InsightRecords>(`/v1/admin/insights/metrics/${encodeURIComponent(filter.metric)}/records?${params}`, { signal });
  },
  annotations: (window: InsightWindow, signal: AbortSignal) => request<{ annotations: InsightAnnotation[] }>(`/v1/admin/insights/annotations?${new URLSearchParams({ from: window.from, to: window.to })}`, { signal }),
};

export const insightCount = (value: number | null | undefined, maximumFractionDigits = 1) => value == null || !Number.isFinite(value) ? "Unknown" : value.toLocaleString(undefined, { maximumFractionDigits });
export const insightUSD = (value: number | null | undefined) => value == null || !Number.isFinite(value) ? "Unknown" : new Intl.NumberFormat(undefined, { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: value !== 0 && Math.abs(value) < .01 ? 4 : 2 }).format(value);
export const insightDuration = (ms: number | null | undefined) => ms == null || !Number.isFinite(ms) ? "Unknown" : ms >= 60_000 ? `${insightCount(ms / 60_000)} min` : `${insightCount(ms / 1000)} s`;
export const insightRatio = (n: number | null | undefined, d: number | null | undefined) => n == null || d == null || d <= 0 ? "Unknown" : `${insightCount(n)} of ${insightCount(d)} · ${insightCount(100 * n / d)}%`;
export const insightSmallSample = (definition: InsightDefinition | undefined, size: number) => definition?.small_sample_below != null && size < definition.small_sample_below;
export const insightLabel = (value: string) => ({ sponsor_spot: "Sponsor spots", "scope:sponsor_spots": "Sponsor spots", unknown: "Unknown", up: "Helpful", down: "Not helpful", duo: "Two-host", solo: "Solo reporter", host_critique: "Host and critique", quick_take: "Quick take", phone_browser: "Phone browser", desktop_browser: "Desktop browser", installed_app: "Installed app", screen: "On-screen controls", media_session: "Media controls", disc: "Disc ring", cover: "Cover ring", neon: "Neon faces", lines: "Lines", clear: "Clear explanation", clear_explanation: "Clear explanation", relevant: "Relevant story", relevant_story: "Relevant story", good_depth: "Good depth", good_length: "Good length", natural_voices: "Natural voices", too_long: "Too long", missing_context: "Missing context", voice_pronunciation: "Voice or pronunciation", audio_problem: "Audio problem", fact_wrong: "Fact seems wrong", repetitive_stale: "Repetitive or stale", not_relevant: "Not relevant to me", too_shallow: "Too shallow", hard_to_follow: "Hard to follow" } as Record<string, string>)[value] || value.replaceAll("_", " ");
