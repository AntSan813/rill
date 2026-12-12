import type { StationCandidate } from "../../src/lib/finite-api";

// Reduced from an actual SelectListening result: ready-first display truncation
// can hide a pending production target even when that coverage is pinned.
const candidate = (story: string, coverageID: string): StationCandidate => ({
  coverage: { station_id: "ai-tech", story_id: story, development: 1, treatment_epoch: 0, correction_epoch: 0 },
  coverage_id: coverageID, coverage_provenance: "station_lineage_v1", story_id: story, title: story,
  origin: "reported", mode: "recap", breaking: false, first_eligible_at: "2026-10-26T12:00:00Z",
  script_ready: false, audio_ready: false,
  selection: { matched_topics: [], publishers: [], age_hours: 4, reasons: [],
    score: { importance: 1, relevance: 0, freshness: 3.385926899562456, coverage: 0, mode: 0, source_preference: 0, diversity_penalty: 0, total: 4.385926899562456 } },
});

export const hiddenSelection = {
  preparation_depth: 1,
  selected: { ...candidate("ready-a", "4775de5b80f71f223fc49a91"),
    publication_id: "4fe5f237574a7fa8953f171a", segment_id: "edc971dc552c244a333a3859", script_ready: true, audio_ready: true },
  upcoming: [{ ...candidate("ready-b", "630a4cfd290ada54e79d8286"),
    publication_id: "7619ac6724ffd2d237ed4876", segment_id: "981e19a21574237a332ac867", script_ready: true, audio_ready: true }],
  production_targets: [candidate("new-pending-arrival", "394aacdd07f415c8ccc11e9e")],
};
