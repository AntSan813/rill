import { ApiError, listenerID, request } from "@/lib/http";
import { accountAuthority, isCurrentAccount } from "@/lib/session";
import { retryBusyProduction, waitForProduction } from "@/lib/production-retry";
import { workflowRejected, workflowRetryable, workflowWaiting } from "@/lib/workflows";
import { composeAbortSignals } from "@/lib/abort-signals";
import type { CoverageKey, Segment, Selection, Show, StationCoverage } from "@/lib/models";

export type SelectionRequest = {
  active_publication_id?: string;
  prepared_coverage_ids?: string[];
  passed_coverage_ids?: string[];
  completed_coverage_ids?: string[];
  known_coverage_ids?: string[];
  baseline_complete?: boolean;
};
export type StationCandidate = {
  publication_id?: string; segment_id?: string;
  preparation_id?: string; explanation_kind?: "full" | "follow_up"; coverage: CoverageKey; coverage_id: string; coverage_provenance: string;
  story_id: string; title: string; origin: NonNullable<Segment["origin"]>;
  mode: Segment["mode"]; breaking: boolean; first_eligible_at: string; older?: boolean;
  script_ready: boolean; audio_ready: boolean; selection: Selection;
  preparation_needed?: boolean;
  preparation?: PreparationStatus;
};
export type PreparationStatus = { id: string; state: string; stage: string; code?: string; message: string; retry_at?: string; generation?: number };
type PreparationPending = { preparation: PreparationStatus & { status_url: string; retry_after_seconds?: number } };
export type StationSelection = {
  station_id: string; at: string; policy_version: string; preparation_depth: number;
  state: "ready" | "preparing" | "caught_up" | "passed_for_now" | "reporting_unavailable" | "production_blocked";
  selected?: StationCandidate; upcoming: StationCandidate[]; production_targets?: StationCandidate[];
  incoming_count: number | null; incoming: string[];
  known_coverage: string[]; baseline_complete: boolean; count_unavailable_reason?: string;
  source_health: { state: string; connections: { source_id: string; topic_id: string; state?: string; last_attempt?: string; last_success?: string; next_due?: string }[] };
  production_block?: { code: string; message: string };
};

// Production has its own bounded window. Cached playback reads can warm the
// next ready stories while fresher recordings are being prepared outside it.
export type StationPreparationWindow = { requested: string[] };
// Disabling paid lookahead must still warm one already cached successor.
const minimumCachedSuccessors = 1;
export function stationPreparationCandidates(value: StationSelection, activeCoverageID?: string, window?: StationPreparationWindow): StationCandidate[] {
  const playback = [value.selected, ...value.upcoming].filter((candidate): candidate is StationCandidate => !!candidate && candidate.coverage_id !== activeCoverageID);
  let production = value.production_block ? [] : (value.production_targets ?? playback.filter(candidate => !candidate.script_ready || !candidate.audio_ready)).filter(candidate => candidate.coverage_id !== activeCoverageID && !workflowRejected(candidate.preparation?.state, candidate.preparation?.code) && !workflowWaiting(candidate.preparation?.state)).slice(0, value.preparation_depth);
  if (window) {
    // A completed/failed request still occupies this occurrence's allowance.
    // New arrivals may displace it, but ordinary readiness polls cannot keep
    // consuming the pending queue while the same recording plays.
    window.requested = window.requested.slice(0, value.preparation_depth);
    const incoming = new Set(value.incoming);
    for (const candidate of production) {
      if (window.requested.includes(candidate.coverage_id)) continue;
      if (window.requested.length < value.preparation_depth) window.requested.push(candidate.coverage_id);
      else if (incoming.has(candidate.coverage_id) || candidate.breaking) window.requested = [candidate.coverage_id, ...window.requested].slice(0, value.preparation_depth);
    }
    production = production.filter(candidate => window.requested.includes(candidate.coverage_id));
  }
  const ready = playback.filter(candidate => candidate.script_ready && candidate.audio_ready).slice(0, Math.max(minimumCachedSuccessors, value.preparation_depth));
  const seen = new Set<string>();
  return [...production, ...ready].filter(candidate => {
    if (seen.has(candidate.coverage_id)) return false;
    seen.add(candidate.coverage_id); return true;
  });
}
export type StationPrepared = {
  candidate: StationCandidate; show: Show; segment: Segment;
  audio?: { key: string; duration_seconds: number; created_at: string };
  audio_url?: string;
  preparation_error?: { code: string; message: string; retry_after_seconds?: number };
};
export type CompletionAssertion = {
  completion_id: string; station_id: string; publication_id: string; segment_id: string; coverage: CoverageKey;
};
export type ExactCompletion = CompletionAssertion & {
  coverage_id: string; coverage_provenance: string; completed_at: string;
};
export type CompletionReceipt = { status: "recorded"; completion: ExactCompletion };

function stationPath(station: string, generation?: number) {
  if (generation !== undefined && !isCurrentAccount(generation)) throw new DOMException("The listener account changed.", "AbortError");
  return `/v1/listeners/${encodeURIComponent(listenerID())}/stations/${encodeURIComponent(station)}`;
}

async function prepareStation(station: string, expected: string, selection: SelectionRequest, signal: AbortSignal, accountGeneration?: number, ahead = false): Promise<StationPrepared> {
  const path = stationPath(station, accountGeneration), authority = accountAuthority();
  const generation = accountGeneration ?? authority.generation;
  const { signal: waitSignal, dispose } = composeAbortSignals([signal, authority.signal]);
  try {
    waitSignal.throwIfAborted();
    let value = await request<StationPrepared | PreparationPending>(`${path}/prepare`, { method: "POST", body: JSON.stringify({ expected_coverage_id: expected, selection, ahead }), signal: waitSignal, accountGeneration: generation });
    let operationID: string | undefined, previousStatus: string | undefined, delay = 2000;
    for (;;) {
      waitSignal.throwIfAborted();
      if ("candidate" in value) return value;
      const pending = value.preparation;
      // Poll only this account/station's exact receipt. A returned URL cannot
      // redirect credentials or turn a status read into another mutation.
      if (!pending || !/^[a-f0-9]{24}$/.test(pending.id) || operationID && pending.id !== operationID || pending.status_url !== `${path}/preparations/${pending.id}`) {
        throw new ApiError(502, "invalid_preparation_status", "The station returned an invalid preparation status. Try again shortly.");
      }
      operationID = pending.id;
      if (workflowRejected(pending.state, pending.code)) {
        throw new ApiError(422, pending.code || "editorial_review_rejected", pending.message || "This story did not pass editorial review.");
      }
      if (workflowRetryable(pending.state, pending.code)) {
        throw new ApiError(409, "preparation_expired", pending.message || "Preparation expired. Play to try again.");
      }
      const progress = JSON.stringify({ id: pending.id, state: pending.state, stage: pending.stage, code: pending.code, message: pending.message, retry_at: pending.retry_at, generation: pending.generation });
      delay = previousStatus === progress ? Math.min(delay * 2, 10_000) : 2000; previousStatus = progress;
      const advice = Number.isFinite(pending.retry_after_seconds) ? pending.retry_after_seconds! * 1000 : 2000;
      await waitForProduction(waitSignal, Math.max(delay, Math.min(10_000, advice)));
      // Once admitted, temporary connection failures retry this read. They never
      // repeat the start request or allocate another production operation.
      value = await retryBusyProduction(waitSignal, () => request<StationPrepared | PreparationPending>(pending.status_url, { signal: waitSignal, accountGeneration: generation }), true, { initialDelay: 2000, maxDelay: 10_000 });
    }
  } finally { dispose(); }
}
export const finiteAPI = {
  selection: (station: string, value: SelectionRequest, signal?: AbortSignal, accountGeneration?: number) => request<StationSelection>(`${stationPath(station, accountGeneration)}/selection`, { method: "POST", body: JSON.stringify(value), signal, accountGeneration }),
  prepare: prepareStation,
  coverage: (station: string, segment: string, signal: AbortSignal, accountGeneration?: number, continuation = false) => request<StationCoverage & { continuation_eligible?: boolean }>(`${stationPath(station, accountGeneration)}/segments/${encodeURIComponent(segment)}/coverage${continuation ? "?continuation=1" : ""}`, { signal, accountGeneration }),
  completed: (listener: string, value: CompletionAssertion, signal: AbortSignal, accountGeneration: number) => request<CompletionReceipt>(`/v1/listeners/${encodeURIComponent(listener)}/completed`, { method: "POST", body: JSON.stringify(value), signal, accountGeneration }),
};
