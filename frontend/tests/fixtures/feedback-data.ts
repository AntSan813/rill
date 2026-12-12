import type { FeedbackReport } from "../../src/lib/feedback-api";

export const feedbackStamp = "2026-10-04T12:00:00Z";
export const feedbackTotals = { requests: 3, retries: 1, failed_requests: 1, unknown_usage: 2, unpriced_requests: 2, estimated_usd: .01, input_tokens: 0, output_tokens: 0, cached_input_tokens: 0, thinking_tokens: 0 };
export const feedbackReportSeed: FeedbackReport = { id: "report-fixture", station_id: "fixture-station", segment_id: "first-segment", publication_id: "first-publication", script_revision: 4, story_id: "fixture-story", story_version: 2, development: 1, category: "audio", text: "The fictional second speaker was too quiet.", created_at: feedbackStamp, revision: 1, status: "open" };
