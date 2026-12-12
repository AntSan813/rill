import { createHash } from "node:crypto";
import { deepStrictEqual, ok } from "node:assert";
import type { StationCoverage } from "../../src/lib/models";
import type { CompletionAssertion, CompletionReceipt, SelectionRequest, StationCandidate, StationSelection } from "../../src/lib/finite-api";
import { workflowRejected, workflowWaiting } from "../../src/lib/workflows";

export type FixtureSegment = {
  id: string; story_id: string; title: string; mode: string;
  story_version?: number; development_version?: number; origin?: StationCandidate["origin"];
  // Station lineage is explicit; factual/global versions never imply coverage.
  station_development?: number; treatment_epoch?: number; correction_epoch?: number;
};

const hash = (...parts: string[]) => createHash("sha256").update(parts.join("\0")).digest("hex").slice(0, 24);
const identifier = (value: string) => /^[A-Za-z0-9_-]{1,80}$/.test(value);

// This fixture emulates exact associations and accepted receipts. Editorial
// ordering and eligibility are verified by the backend's deterministic tests.
export class FiniteFixture {
  private heard = new Map<string, Set<string>>();
  private receipts = new Map<string, { assertion: CompletionAssertion; receipt: CompletionReceipt }>();

  constructor(readonly stamp: string) {}

  coverage(station: string, segment: FixtureSegment): StationCoverage {
    const coverage = { station_id: station, story_id: segment.story_id, development: segment.station_development ?? 1,
      treatment_epoch: segment.treatment_epoch ?? 0, correction_epoch: segment.correction_epoch ?? 0 };
    return {
      station_id: station, segment_id: segment.id,
      publication_id: hash("station-publication-v1", station, segment.id), coverage,
      coverage_id: hash("station-coverage-v1", hash(JSON.stringify(coverage))),
      provenance: "station_lineage_v1", first_eligible_at: this.stamp, associated_at: this.stamp,
      global_development: segment.development_version || segment.story_version || 1,
    };
  }

  candidate(station: string, segment: FixtureSegment, ready: { script?: boolean; audio?: boolean } = {}): StationCandidate {
    const association = this.coverage(station, segment), script = ready.script !== false;
    return {
      publication_id: script ? association.publication_id : undefined,
      segment_id: script ? segment.id : undefined,
      coverage: association.coverage, coverage_id: association.coverage_id,
      coverage_provenance: association.provenance, story_id: segment.story_id, title: segment.title,
      origin: segment.origin || "reported", mode: segment.mode as StationCandidate["mode"], breaking: false,
      first_eligible_at: association.first_eligible_at, script_ready: script, audio_ready: script && ready.audio === true,
      selection: { matched_topics: [], publishers: [], age_hours: 0, reasons: ["Fictional fixture coverage."],
        score: { importance: .5, relevance: 1, freshness: 1, coverage: 1, mode: 1, source_preference: 0, diversity_penalty: 0, total: 4.5 } },
    };
  }

  selection(listener: string, station: string, candidates: StationCandidate[], request: SelectionRequest, preparationDepth = 2): StationSelection {
    const heard = this.heard.get(`${listener}:${station}`) || new Set<string>();
    const completed = new Set(request.completed_coverage_ids || []), passed = new Set(request.passed_coverage_ids || []);
    const unheard = candidates.filter(candidate => (!request.active_publication_id || candidate.publication_id !== request.active_publication_id)
      && !heard.has(candidate.coverage_id) && !completed.has(candidate.coverage_id));
    let available = unheard.filter(candidate => !passed.has(candidate.coverage_id));
    const known = new Set(request.known_coverage_ids || []);
    const incoming = request.baseline_complete ? available.filter(candidate => !known.has(candidate.coverage_id)).map(candidate => candidate.coverage_id) : [];
    const pinned = new Set(request.prepared_coverage_ids || []);
    if (pinned.size) {
      const injected = available.filter(value => !pinned.has(value.coverage_id) && (incoming.includes(value.coverage_id) || value.breaking));
      available = [...injected, ...(request.prepared_coverage_ids || []).flatMap(id => available.filter(value => value.coverage_id === id)), ...available.filter(value => !pinned.has(value.coverage_id) && !injected.includes(value))];
    }
    const pending = available.filter(candidate => (!candidate.script_ready || !candidate.audio_ready) && !workflowRejected(candidate.preparation?.state, candidate.preparation?.code));
    const ready = available.filter(candidate => candidate.script_ready && candidate.audio_ready);
    const unavailable = available.filter(candidate => (!candidate.script_ready || !candidate.audio_ready) && workflowRejected(candidate.preparation?.state, candidate.preparation?.code));
    available = [...ready, ...pending, ...unavailable];
    candidates.forEach(candidate => known.add(candidate.coverage_id));
    return {
      station_id: station, at: this.stamp, policy_version: "station-unheard-v2-ready-arrivals-24h", preparation_depth: preparationDepth,
      state: available[0] ? available[0].script_ready && available[0].audio_ready ? "ready" : "preparing" : unheard.length ? "passed_for_now" : "caught_up",
      selected: available[0], upcoming: available.slice(1), incoming_count: incoming.length, incoming,
      production_targets: pending.filter(candidate => !workflowWaiting(candidate.preparation?.state)).slice(0, preparationDepth),
      known_coverage: [...known], baseline_complete: true, source_health: { state: "available", connections: [] },
    };
  }

  prepared<T extends { items: { segment_id: string }[] }>(station: string, segment: FixtureSegment, show: T, audioReady = true) {
    const item = show.items.find(value => value.segment_id === segment.id);
    ok(item, `Prepared fixture show has no exact segment ${segment.id}`);
    return {
      candidate: this.candidate(station, segment, { audio: audioReady }), segment,
      show: { ...show, items: [{ ...item, position: 0, coverage: this.coverage(station, segment) }] },
      ...(audioReady ? { audio: { key: `fixture-${segment.id}`, duration_seconds: 60, created_at: this.stamp } } : {}),
    };
  }

  complete(listener: string, value: CompletionAssertion, association: StationCoverage): { receipt: CompletionReceipt; first: boolean } {
    [listener, value.completion_id, value.station_id, value.publication_id, value.segment_id].forEach(id => ok(identifier(id), `Invalid fixture completion identity ${id}`));
    const receiptKey = `${listener}:${value.completion_id}`, previous = this.receipts.get(receiptKey);
    const assertion = { completion_id: value.completion_id, station_id: association.station_id, publication_id: association.publication_id, segment_id: association.segment_id, coverage: association.coverage };
    deepStrictEqual(value, assertion, "Completion must assert the exact immutable station publication");
    if (previous) {
      deepStrictEqual(value, previous.assertion, "A completed fixture occurrence cannot be rebound");
      return { receipt: previous.receipt, first: false };
    }
    const receipt: CompletionReceipt = { status: "recorded", completion: { ...assertion, coverage_id: association.coverage_id, coverage_provenance: association.provenance, completed_at: this.stamp } };
    this.receipts.set(receiptKey, { assertion, receipt });
    const heardKey = `${listener}:${association.station_id}`, heard = this.heard.get(heardKey) || new Set<string>();
    heard.add(association.coverage_id); this.heard.set(heardKey, heard);
    return { receipt, first: true };
  }
}
