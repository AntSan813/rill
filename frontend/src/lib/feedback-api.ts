import { request } from "@/lib/http";
import type { UsageTotals } from "@/lib/models";

export type FeedbackCategory = "content" | "audio" | "playback" | "other";
export type FeedbackInput = { request_id: string; segment_id: string; category: FeedbackCategory; text?: string };
export type FeedbackReceipt = { id: string; station_id: string; segment_id: string; received_at: string };
export type FeedbackReport = {
  id: string; station_id: string; segment_id: string; story_id: string;
  story_version: number; development: number; publication_id?: string; script_revision?: number;
  category: FeedbackCategory; text?: string; created_at: string; revision: number;
  status: "open" | "resolved"; resolved_at?: string;
};
export type FeedbackDetail = { report: FeedbackReport; context: {
  observed_at: string; usage_from: string; usage_to: string; usage_scope: string;
  station_usage: { total: UsageTotals }; segment_usage: { total: UsageTotals }; usage_recording_failures: number;
  production: { controls_enabled: boolean; state: string; block?: string; stopped?: boolean;
    producing: boolean; failure_code?: string; retry_at?: string; in_flight_jobs: number;
    in_flight_attempts: number; concurrency_scope: string };
} };
export type OwnerInsights = {
  station_id: string; days: number; from: string; to: string;
  authenticated_listeners: number; listened_ms: number; listening_minutes: number;
  published_treatments: number | null; audience_attribution_complete: boolean;
  publication_lineage_complete: boolean; publication_incomplete_reason?: string;
};
export type PayerAllowance = { payer_id: string; budget_microusd?: number; attempts?: number; concurrent_attempts: number; concurrent_jobs: number };
export type ProductionLimits = {
  period_start: string; period_end: string; budget_microusd?: number; attempts?: number; concurrent_attempts: number; concurrent_jobs: number;
  payers: PayerAllowance[];
};
export type WeeklyStationLimit = { station_id: string; admin_microusd: number; owner_microusd?: number };
export type WeeklyLimits = { timezone: string; default_station_microusd: number; shared_microusd: number; stations: WeeklyStationLimit[] };
export type WeeklyUsageStation = WeeklyStationLimit & { name: string; owner: string; effective_microusd: number; spent_microusd: number; unknown_charge: number };
export type WeeklyUsage = { configured: boolean; timezone: string; pending_timezone?: string; timezone_effective_at?: string; period_start: string; period_end: string; total_microusd: number; spent_microusd: number; unknown_charge: number; default_station_microusd: number; stations: WeeklyUsageStation[]; shared: { limit_microusd: number; spent_microusd: number; unknown_charge: number } };
export type ProductionPolicy = { version: number; stopped: boolean; limits?: ProductionLimits | null; ai_story_judge?: boolean; weekly_configured?: boolean };
export type AttemptTotals = {
  charged: number; settled: number; unresolved: number; unknown_usage: number; unknown_cost: number; estimated_usd: number; charged_microusd: number; unknown_charge: number;
};
export type StationProduction = { station_id?: string; payer_id?: string; name: string; totals: AttemptTotals; stages: Record<string, number> };
export type ProductionStatus = {
  controls_enabled: boolean; admission_unit: string; concurrency_scope: string; hard_dollar_limit_supported: boolean;
  report: { usage_limits?: WeeklyUsage; policy: ProductionPolicy; remaining_microusd: number; totals: AttemptTotals;
    payers?: { payer_id: string; allowance: PayerAllowance | null; totals: AttemptTotals; remaining_microusd: number }[];
    stations?: StationProduction[];
  };
  in_flight: { attempts: number; jobs: number };
};

const station = (id: string) => `/v1/channels/${encodeURIComponent(id)}`;
const report = (id: string) => `/v1/admin/feedback/${encodeURIComponent(id)}`;
export const feedbackAPI = {
  submit: (stationId: string, value: FeedbackInput, signal?: AbortSignal) => request<FeedbackReceipt>(`${station(stationId)}/feedback`, { method: "POST", body: JSON.stringify(value), signal }),
  ownerInsights: (stationId: string, signal?: AbortSignal) => request<OwnerInsights>(`${station(stationId)}/owner-insights`, { signal }),
  reports: (status: "open" | "resolved" | "all", signal?: AbortSignal) => request<FeedbackReport[]>(`/v1/admin/feedback?status=${status}`, { signal }),
  report: (id: string, signal?: AbortSignal) => request<FeedbackDetail>(report(id), { signal }),
  triage: (id: string, revision: number, status: "open" | "resolved", signal?: AbortSignal) => request<FeedbackReport>(report(id), { method: "PATCH", body: JSON.stringify({ revision, status }), signal }),
  production: (signal?: AbortSignal) => request<ProductionStatus>("/v1/admin/production", { signal }),
  stopProduction: (version: number, stopped: boolean, signal?: AbortSignal) => request<ProductionPolicy>("/v1/admin/production", { method: "PATCH", body: JSON.stringify({ version, stopped }), signal }),
  storyJudge: (version: number, ai_story_judge: boolean, signal?: AbortSignal) => request<ProductionPolicy>("/v1/admin/production", { method: "PATCH", body: JSON.stringify({ version, ai_story_judge }), signal }),
  saveWeeklyLimits: (version: number, weekly: WeeklyLimits, signal?: AbortSignal) => request<ProductionPolicy>("/v1/admin/production", { method: "PATCH", body: JSON.stringify({ version, weekly }), signal }),
};
