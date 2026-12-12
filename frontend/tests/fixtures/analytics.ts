import type { AnalyticsDay, AnalyticsPeriod, AnalyticsUsageTotals, AudienceTotals, FeedbackTotals, OwnerAnalytics, SystemAnalytics } from "../../src/lib/analytics-api";

export const analyticsStamp = "2026-10-05T12:00:00Z";
const zeroAudience = (): AudienceTotals => ({ listeners: 0, returning_listeners: 0, listened_ms: 0, listening_minutes: 0 });
const window = (days: AnalyticsPeriod) => {
  const from = new Date(analyticsStamp); from.setUTCHours(0, 0, 0, 0); from.setUTCDate(from.getUTCDate() - days + 1);
  return { days, from: from.toISOString(), to: analyticsStamp, as_of: analyticsStamp, time_zone: "UTC" };
};
const daily = (days: AnalyticsPeriod, empty: boolean): AnalyticsDay[] => {
  const from = new Date(window(days).from);
  return Array.from({ length: days }, (_, index) => {
    const at = new Date(from); at.setUTCDate(at.getUTCDate() + index);
    const active = !empty && index >= days - 2;
    return { day: at.toISOString().slice(0, 10), ...zeroAudience(), listeners: active ? index === days - 1 ? 3 : 2 : 0, listened_ms: active ? index === days - 1 ? 90000 : 60000 : 0, listening_minutes: active ? index === days - 1 ? 1.5 : 1 : 0 };
  });
};
const feedback = (empty: boolean): FeedbackTotals => ({ reports: empty ? 0 : 2, open: empty ? 0 : 1, resolved: empty ? 0 : 1, categories: { content: empty ? 0 : 1, audio: empty ? 0 : 1, playback: 0, other: 0 }, scope: "all_reporters; historical_feedback_cohort_unknown" });
export const analyticsUsageSeed = (empty = false): AnalyticsUsageTotals => ({ requests: empty ? 0 : 3, retries: empty ? 0 : 1, failed_requests: empty ? 0 : 1, admission_charges: empty ? 0 : 3, unresolved_attempts: empty ? 0 : 1, unadmitted_requests: 0, unknown_usage: empty ? 0 : 2, unpriced_requests: empty ? 0 : 2, estimated_usd: empty ? 0 : .01, input_tokens: empty ? 0 : 100, output_tokens: empty ? 0 : 80, cached_input_tokens: 0, thinking_tokens: 0 });
const returning = "Authenticated accounts with positive audible time on at least two distinct UTC dates in this period.";
type Options = { empty?: boolean; unknown?: boolean };

export function analyticsOwnerSeed(days: AnalyticsPeriod = 30, options: Options = {}): OwnerAnalytics {
  const empty = !!options.empty, unknown = !!options.unknown;
  const performance = empty ? [] : [
    { title: "Fictional architecture update", publication_id: "fixture-publication-one", segment_id: "fixture-segment-one", coverage_id: "fixture-coverage-one", story_id: "fixture-story-one", development: 1, treatment_epoch: 0, correction_epoch: 0, published_at: "2026-10-03T12:00:00Z", listeners: 3, listened_ms: 120000, listening_minutes: 2, completed_occurrences: 3, feedback_reports: 1 },
    { title: "Fictional tooling perspective", publication_id: "fixture-publication-two", segment_id: "fixture-segment-two", coverage_id: "fixture-coverage-two", story_id: "fixture-story-two", development: 1, treatment_epoch: 0, correction_epoch: 0, published_at: "2026-10-04T12:00:00Z", listeners: 1, listened_ms: 30000, listening_minutes: .5, completed_occurrences: 1, feedback_reports: 1 },
  ];
  return { station_id: "fixture-station", ...window(days), authenticated_listeners: empty ? 0 : 3, returning_listeners: empty ? 0 : 2, listened_ms: empty ? 0 : 150000, listening_minutes: empty ? 0 : 2.5, published_treatments: unknown ? null : empty ? 0 : 2, audience_attribution_complete: !unknown, publication_lineage_complete: !unknown, publication_incomplete_reason: unknown ? "legacy_automatic_lineage_unknown" : undefined, returning_definition: returning, daily: daily(days, empty), coverage: performance.map(({ publication_id: _publication, segment_id: _segment, ...coverage }) => coverage), publications: performance, coverage_total: performance.length, publications_total: performance.length, performance_limit: 20, unmapped_listened_ms: unknown ? 1000 : 0, feedback: feedback(empty), performance_definition: "Positive audible time excludes owner and pinned QA sessions. Completed occurrences use exact accepted receipts. Historical feedback includes all reporters." };
}

export function analyticsSystemSeed(days: AnalyticsPeriod = 30, options: Options = {}): SystemAnalytics {
  const empty = !!options.empty, unknown = !!options.unknown, owner = analyticsOwnerSeed(days, options), usage = analyticsUsageSeed(empty);
  return { ...window(days),
    audience: { real: { listeners: owner.authenticated_listeners, returning_listeners: owner.returning_listeners!, listened_ms: owner.listened_ms, listening_minutes: owner.listening_minutes }, synthetic_qa: empty ? zeroAudience() : { listeners: 1, returning_listeners: 0, listened_ms: 60000, listening_minutes: 1 }, owner_self: empty ? zeroAudience() : { listeners: 1, returning_listeners: 0, listened_ms: 30000, listening_minutes: .5 }, unknown_listened_ms: unknown ? 12000 : 0, total_measured_ms: empty ? 0 : 240000 + (unknown ? 12000 : 0), attribution_complete: !unknown, daily: owner.daily! },
    returning_definition: returning,
    accounts: { total: empty ? 1 : 8, active: empty ? 1 : 5, pending: empty ? 0 : 2, suspended: empty ? 0 : 1, synthetic_qa_current: empty ? 0 : 1, invitation_activations: empty ? 0 : 4, invitations_issued: empty ? 0 : 6, active_grants: empty ? 0 : 4, expired_grants: empty ? 0 : 1, revoked_grants: 0, grants_assigned: empty ? 0 : 1, grants_extended: empty ? 0 : 2, grants_revoked: 0 },
    onboarding: [{ flow: "listening", starts: empty ? 0 : 3, completions: empty ? 0 : 4, synthetic_qa_starts: empty ? 0 : 1, synthetic_qa_completions: empty ? 0 : 1, unknown_starts: 0, unknown_completions: 0 }, { flow: "creation", starts: empty ? 0 : 1, completions: empty ? 0 : 1, synthetic_qa_starts: 0, synthetic_qa_completions: 0, unknown_starts: unknown ? 1 : 0, unknown_completions: 0 }],
    onboarding_definition: "First starts and first completions are counted independently for each flow in this period. Completions need not be a subset of this period's starts; these counts are not a conversion rate.",
    publications: { published_treatments: unknown ? null : empty ? 0 : 2, publication_lineage_complete: !unknown, publishers: unknown ? null : empty ? 0 : 1, repeat_publishers: unknown ? null : empty ? 0 : 1, unattributed_stations: unknown ? null : 0, attribution: "Current persisted station-owner accounts, including all publishers. Introduction-derived counts remain unknown when legacy lineage is incomplete." },
    feedback: owner.feedback!,
    usage: { total: usage, models: empty ? [] : [{ ...usage, provider: "fixture-provider", model: "fictional-model", namespace: "local-fixture" }], stages: empty ? [] : [{ ...usage, stage: "dialogue" }] },
    daily_usage: daily(days, true).map((row, index) => ({ day: row.day, ...analyticsUsageSeed(empty || index !== days - 1) })), usage_tracking_started_at: "2026-09-01T00:00:00Z", usage_definition: "All recorded provider attempts include synthetic QA, retries, canceled calls and unresolved reservations. Known estimates exclude unpriced attempts; this is not an invoice or spending ceiling.",
    unknown_historical_completions: unknown ? 2 : 0,
    operational: { counts: { channels: empty ? 0 : 3, sources: empty ? 0 : 4, topics: empty ? 0 : 3, articles: empty ? 0 : 20, stories: empty ? 0 : 8, segments: empty ? 0 : 12, shows: empty ? 0 : 3, station_publications: empty ? 0 : 2 }, source_fetches: empty ? 0 : 4, failed_fetches: empty ? 0 : 1, unfinished_fetches: 0, superseded_fetches: 0, connections_with_errors: empty ? 0 : 1, open_feedback: empty ? 0 : 1, stations_producing: 0, stations_with_failures: empty ? 0 : 1, in_flight_jobs: 0, in_flight_attempts: 0, controls_enabled: true, production_stopped: false, usage_recording_failures: 0, recent_failures: empty ? [] : [{ event_id: 101, at: analyticsStamp, code: "edition_failed" }], concurrency_scope: "single_service_process" },
    references: { pipeline: "/v1/admin/pipeline", feedback: "/v1/admin/feedback?status=all", usage: "/v1/usage?days=30" },
  };
}
