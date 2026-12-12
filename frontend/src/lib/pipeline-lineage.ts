import { request } from "@/lib/http";
import type { Article, Channel, FullerEvidence, PipelineEvent, ReportDetail, Segment, SourceConfig, Story, StoryJudgment } from "@/lib/models";

export type LineageKind = "source" | "article" | "story" | "segment" | "station";
export type LineageQuery = { from?: string; to?: string; station_id?: string; source_id?: string; status?: string; offset?: number };
export type LineageNode = { id: string; kind: LineageKind; label: string; status: string; at?: string; counts: Record<string, number>; reason?: string; collapsed?: boolean; expand?: LineageQuery };
export type LineageEdge = { from: string; to: string; kind: "pulled" | "grouped" | "ignored" | "written" | "aired" };
export type LineageGraph = { from: string; to: string; nodes: LineageNode[]; edges: LineageEdge[]; limit: number; total_nodes: number; collapsed_count: number; next_offset?: number };
export const lengthNotRecorded = "Not recorded for stories written before October 15";
export type LengthRecord = { depth: "auto" | "brief" | "standard" | "deep"; weight?: "mention" | "segment" | "deep"; long_form?: "not_permitted" | "permitted" | "preferred"; evidence?: "thin" | "normal" | "rich"; evidence_chars: number; word_ceiling: number; words: number; cap: "evidence" | "safety" | "developer" | "station" | "mention" | "long_form"; reason: string };
export type LineageRecord = { id: string; title: string; status: string; at?: string };

export type PipelineNodeDetail = {
  kind: LineageKind; id: string; label: string; status: string; events?: PipelineEvent[];
  source?: { source: SourceConfig; articles: LineageRecord[] };
  article?: ReportDetail & { reason?: string; evidence: { feed_summary: string; fuller_capture?: FullerEvidence; used: "feed_summary" | "fuller_capture"; text: string; note?: string } };
  story?: { story: Story; versions: Story[]; articles: Article[]; matching: { article_id?: string; reason: string; status: string }[]; judgments: { station_id: string; station_name?: string; state: string; judgment: StoryJudgment }[]; segments: LineageRecord[] };
  segment?: { script: Segment; format: string; length: LengthRecord | null; length_reason: string; stations: { id: string; name: string; publications: { id: string; at: string }[]; selection_reasons: string[] }[]; listening: { listeners: number | null; completions: number | null; listened_ms: number | null; legacy_completions: number; note: string }; models: { scope?: "segment" | "story"; stage: string; provider: string; model: string; attempts: number; estimated_usd: number | null; unknown_cost_attempts: number }[]; cost: { estimated_usd: number | null; unknown_cost_attempts: number; attempts: number; note: string }; recordings: { duration_seconds: number; created_at?: string }[]; selection_reasons: string[] };
  station?: { station: Channel; publications: { id: string; segment_id: string; story_id: string; at: string }[] };
};

export const lineageAPI = {
  graph: (query: LineageQuery, signal?: AbortSignal) => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) if (value !== undefined && value !== "") params.set(key, String(value));
    return request<LineageGraph>(`/v1/admin/pipeline/lineage?${params}`, { signal });
  },
  detail: (kind: LineageKind, id: string, signal?: AbortSignal) => request<PipelineNodeDetail>(`/v1/admin/pipeline/nodes/${kind}/${encodeURIComponent(id)}`, { signal }),
};
