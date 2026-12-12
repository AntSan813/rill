import { request } from "@/lib/http";
import type { OwnerInsights } from "@/lib/feedback-api";
import type { UsageTotals } from "@/lib/api";

export type AnalyticsPeriod = 7 | 30 | 90;
export type AnalyticsUsageTotals = UsageTotals & { admission_charges: number; unresolved_attempts: number; unadmitted_requests: number };
export type AudienceTotals = { listeners: number; returning_listeners: number; listened_ms: number; listening_minutes: number };
export type AnalyticsDay = AudienceTotals & { day: string };
export type Performance = {
  title?: string; publication_id?: string; segment_id?: string; coverage_id: string; story_id: string;
  development: number; treatment_epoch: number; correction_epoch: number; published_at: string;
  listeners: number; listened_ms: number; listening_minutes: number; completed_occurrences: number; feedback_reports: number;
};
export type FeedbackTotals = { reports: number; open: number; resolved: number; categories: Record<string, number>; scope: string };
// Earlier owner-total responses have no trends. Missing values remain unknown.
export type OwnerAnalytics = OwnerInsights & {
  as_of?: string; time_zone?: string; returning_listeners?: number; returning_definition?: string;
  daily?: AnalyticsDay[]; coverage?: Performance[]; publications?: Performance[];
  coverage_total?: number; publications_total?: number; performance_limit?: number; unmapped_listened_ms?: number;
  feedback?: FeedbackTotals; performance_definition?: string;
};
export type SystemAnalytics = {
  days: AnalyticsPeriod; from: string; to: string; as_of: string; time_zone: string;
  audience: { real: AudienceTotals; synthetic_qa: AudienceTotals; owner_self: AudienceTotals; unknown_listened_ms: number; total_measured_ms: number; attribution_complete: boolean; daily: AnalyticsDay[] };
  returning_definition: string;
  accounts: { total: number; active: number; pending: number; suspended: number; synthetic_qa_current: number; invitation_activations: number; invitations_issued: number; active_grants: number; expired_grants: number; revoked_grants: number; grants_assigned: number; grants_extended: number; grants_revoked: number };
  onboarding: { flow: "listening" | "creation"; starts: number; completions: number; synthetic_qa_starts: number; synthetic_qa_completions: number; unknown_starts: number; unknown_completions: number }[];
  onboarding_definition: string;
  publications: { published_treatments: number | null; publication_lineage_complete: boolean; publishers: number | null; repeat_publishers: number | null; unattributed_stations: number | null; attribution: string };
  feedback: FeedbackTotals;
  usage: { total: AnalyticsUsageTotals; models: (AnalyticsUsageTotals & { provider: string; model: string; namespace: string })[]; stages: (AnalyticsUsageTotals & { stage: string })[] };
  daily_usage: (AnalyticsUsageTotals & { day: string })[]; usage_tracking_started_at: string; usage_definition: string;
  unknown_historical_completions: number;
  operational: { counts: Record<string, number>; source_fetches: number; failed_fetches: number; unfinished_fetches: number; superseded_fetches: number; connections_with_errors: number; open_feedback: number; stations_producing: number; stations_with_failures: number; in_flight_jobs: number; in_flight_attempts: number; controls_enabled: boolean; production_stopped?: boolean; usage_recording_failures: number; recent_failures: { event_id: number; at: string; code: string }[]; concurrency_scope: string };
  references: Record<string, string>;
};

export const analyticsAPI = {
  owner: (id: string, days: AnalyticsPeriod, signal?: AbortSignal) => request<OwnerAnalytics>(`/v1/channels/${encodeURIComponent(id)}/owner-insights?days=${days}`, { signal }),
  system: (days: AnalyticsPeriod, signal?: AbortSignal) => request<SystemAnalytics>(`/v1/admin/insights?days=${days}`, { signal }),
};
