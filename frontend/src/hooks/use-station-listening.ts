import { useEffect, useRef, useState } from "react";
import { api, ApiError, type Entry, type StationCoverage } from "@/lib/api";
import { finiteAPI, stationPreparationCandidates, type SelectionRequest, type StationCandidate, type StationPreparationWindow, type StationSelection } from "@/lib/finite-api";
import { authSnapshot, isCurrentAccount } from "@/lib/session";
import { preparationWaitMessage, retryBusyProduction } from "@/lib/production-retry";
import { workflowRejected } from "@/lib/workflows";

const preparationCacheLimit = 40;
// Mirrors coverageIdentifier in internal/api/finite_listening.go.
const canonicalCoverageID = /^[a-f0-9]{24}$/;
const canonicalCoverageIDs = (ids: string[]) => [...new Set(ids.filter(id => typeof id === "string" && canonicalCoverageID.test(id)))];
const selectionChanged = (error: unknown) => error instanceof ApiError && error.code === "selection_changed";
const selectionProgress = (value: StationSelection) => {
  const candidate = (value?: StationCandidate) => value && { ...value, selection: undefined };
  // Observation time and continuously aging scores do not mean production or
  // the ordered selection changed.
  return JSON.stringify({ ...value, at: undefined, selected: candidate(value.selected), upcoming: value.upcoming.map(candidate),
    production_targets: value.production_targets?.map(candidate),
    source_health: { state: value.source_health.state, connections: value.source_health.connections.map(({ source_id, topic_id, state }) => ({ source_id, topic_id, state })) } });
};

export type StationNext = { entry?: Entry; state: StationSelection["state"]; message: string };
type PreparationSelection = { value: StationSelection; request: SelectionRequest; id: string; token: number };
type PreparedEntry = { entry: Entry; candidate: StationCandidate; selection: PreparationSelection };
export function stationMessage(value: StationSelection): string {
  if (value.state === "caught_up") return "You're caught up. New stories will play automatically.";
  if (value.state === "passed_for_now") return "You've passed the remaining stories for now. They are still unheard.";
  if (value.state === "reporting_unavailable") return "Reporting is temporarily unavailable. We can't confirm that you're caught up.";
  if (value.state === "production_blocked") return value.production_block?.message || "New recordings are currently unavailable.";
  if (value.state === "preparing") return value.selected?.preparation?.message || "The next story is being prepared.";
  return "Your next conversation is ready.";
}

export function useStationListening(stationId: string | undefined, recorded: boolean, completedCoverage: (station: string) => string[]) {
  const generation = useRef(authSnapshot().generation).current;
  const [selection, setSelection] = useState<StationSelection | null>(null), [preview, setPreview] = useState<Entry | null>(null), [error, setError] = useState(""), [started, setStarted] = useState(false);
  const known = useRef<string[]>([]), completeBaseline = useRef<boolean | undefined>(undefined), passed = useRef(new Set<string>());
  const activeEntry = useRef<Entry | null>(null), activeRun = useRef(false), station = useRef(stationId), revision = useRef(0);
  const prepared = useRef(new Map<string, PreparedEntry>()), order = useRef<string[]>([]);
  const selectionObservers = useRef(new Set<(value: StationSelection) => void>());
  const completionRef = useRef(completedCoverage); completionRef.current = completedCoverage;
  const recordedRef = useRef(recorded); recordedRef.current = recorded;
  const current = (id: string, token: number, signal: AbortSignal) => !signal.aborted && isCurrentAccount(generation) && station.current === id && revision.current === token;
  const options = (id: string, active?: Entry | null): SelectionRequest => {
    const completions = canonicalCoverageIDs(completionRef.current(id)), passes = canonicalCoverageIDs([...passed.current]);
    if (completions.length > 1000 || passes.length > 1000) throw new Error("Your listening history is waiting to sync. Retry saving it before continuing this station.");
    // A blocked transcript has not been accepted for playback. Keep its
    // arrival visible until a recording can actually start.
    const pinned = active?.preparationError ? undefined : active?.coverage || active?.item?.coverage;
    return { active_publication_id: pinned?.station_id === id ? pinned.publication_id : undefined,
      passed_coverage_ids: passes, completed_coverage_ids: completions,
      known_coverage_ids: canonicalCoverageIDs(known.current), baseline_complete: completeBaseline.current, prepared_coverage_ids: canonicalCoverageIDs(order.current) };
  };
  const association = (candidate: StationCandidate): StationCoverage => ({ station_id: candidate.coverage.station_id, segment_id: candidate.segment_id!, publication_id: candidate.publication_id!, coverage: { ...candidate.coverage }, coverage_id: candidate.coverage_id, provenance: candidate.coverage_provenance, first_eligible_at: candidate.first_eligible_at });
  const entryFor = async (candidate: StationCandidate, signal: AbortSignal): Promise<Entry> => {
    const segment = await retryBusyProduction(signal, () => api.segment(candidate.segment_id!, signal));
    return { segment, audioReady: candidate.audio_ready, older: candidate.older, coverage: candidate.publication_id ? association(candidate) : undefined,
      item: { position: 0, segment_id: segment.id, story_id: candidate.story_id, title: candidate.title, mode: candidate.mode, breaking: candidate.breaking, bridge_after: [], selection: candidate.selection } };
  };
  const acceptBaseline = (value: StationSelection, acceptedCoverageID?: string) => {
    const incoming = new Set(value.incoming);
    // Playing an older ready story must not acknowledge pending arrivals.
    // Each arrival leaves the count only when that exact story is accepted.
    known.current = value.known_coverage.filter(id => !incoming.has(id) || id === acceptedCoverageID);
    completeBaseline.current = value.baseline_complete;
  };
  const read = async (signal: AbortSignal, active: Entry | null = activeEntry.current) => {
    const id = station.current;
    if (!id) throw new Error("The station is not connected yet.");
    const token = revision.current, request = options(id, active);
    const value = await finiteAPI.selection(id, request, signal, generation);
    if (!current(id, token, signal)) throw new DOMException("Station changed", "AbortError");
    if (value.station_id !== id) throw new Error("The station selection did not match this station.");
    setSelection(value); setError("");
    if (completeBaseline.current === undefined) acceptBaseline(value);
    for (const observe of selectionObservers.current) observe(value);
    return { value, request, id, token };
  };
  const refresh = async (signal: AbortSignal) => {
    const result = await read(signal);
    if (!activeRun.current && result.value.selected?.script_ready && result.value.selected.segment_id) {
      const entry = await entryFor(result.value.selected, signal);
      if (current(result.id, result.token, signal) && !activeRun.current) setPreview(entry);
    } else if (!activeRun.current) setPreview(null);
    return result.value;
  };
  const prepare = async (candidate: StationCandidate, result: Awaited<ReturnType<typeof read>>, signal: AbortSignal, wantsRecorded: boolean, ahead: boolean): Promise<Entry> => {
    const { request, id, token } = result, cached = prepared.current.get(candidate.preparation_id || candidate.coverage_id);
    let entry: Entry;
    // Ready fallback successors are cache reads. Only accepting one as the
    // current story requests its replacement, preserving the production window.
    if (cached && cached.entry.coverage?.publication_id === candidate.publication_id && !cached.entry.preparationError && (!candidate.preparation_needed || ahead)) {
      entry = { ...cached.entry, older: candidate.older };
    } else if ((!candidate.preparation_needed || ahead) && candidate.script_ready && candidate.segment_id && candidate.publication_id && (candidate.audio_ready || !wantsRecorded)) {
      entry = await entryFor(candidate, signal);
    } else {
      const ready = await retryBusyProduction(signal, async () => {
        const value = await finiteAPI.prepare(id, candidate.coverage_id, request, signal, generation, ahead);
        const failure = value.preparation_error;
        if (failure && ["generation_busy", "recording_delayed", "provider_busy", "request_timeout"].includes(failure.code)) throw new ApiError(503, failure.code, failure.message, undefined, (failure.retry_after_seconds || 0) * 1000);
        return value;
      });
      if (!current(id, token, signal)) throw new DOMException("Playback canceled", "AbortError");
      if (ready.candidate.coverage_id !== candidate.coverage_id || !ready.candidate.publication_id || ready.segment.id !== ready.candidate.segment_id) throw new Error("The prepared conversation did not match the selected story.");
      const coverage = ready.show.items[0]?.coverage || association(ready.candidate);
      entry = { segment: ready.segment, item: ready.show.items[0], showId: ready.show.id, coverage, older: ready.candidate.older, audioReady: ready.candidate.audio_ready, audioKey: ready.audio?.key, audioURL: ready.audio_url,
        preparationError: !ready.candidate.audio_ready && (wantsRecorded || ready.segment.review !== "source-excerpt-preview") ? ready.preparation_error || { code: "recording_delayed", message: preparationWaitMessage } : undefined };
    }
    if (!current(id, token, signal)) throw new DOMException("Playback canceled", "AbortError");
    prepared.current.set(candidate.preparation_id || candidate.coverage_id, { entry, candidate, selection: result });
    // Retain displaced preparations through arrivals and pause; server caches
    // preserve their scripts/recordings beyond this bounded browser cache.
    while (prepared.current.size > preparationCacheLimit) prepared.current.delete(prepared.current.keys().next().value!);
    return entry;
  };
  const retainOrder = (value: StationSelection, requested: StationCandidate[] = []) => {
    const candidates = [value.selected, ...value.upcoming].filter((candidate): candidate is StationCandidate => !!candidate);
    const injected = requested.filter(candidate => value.incoming.includes(candidate.coverage_id) || candidate.breaking);
    const retained = [...injected, ...candidates.filter(candidate => !injected.some(value => value.coverage_id === candidate.coverage_id))];
    const retain = new Set([...order.current, ...requested.map(candidate => candidate.coverage_id)]), visible = new Set(candidates.map(candidate => candidate.coverage_id));
    const active = (activeEntry.current?.coverage || activeEntry.current?.item?.coverage)?.coverage_id;
    // A selection batch can hide displaced work. Retain its order until the
    // server can select it again; current eligibility still controls playback.
    order.current = [...new Set([...retained.filter(candidate => retain.has(candidate.coverage_id)).map(candidate => candidate.coverage_id), ...order.current.filter(id => !visible.has(id))])]
      .filter(id => id !== active).slice(0, preparationCacheLimit);
  };
  const next = async (signal: AbortSignal, active: Entry | null = null, recordedOverride?: boolean): Promise<StationNext> => {
    for (;;) {
      const result = await retryBusyProduction(signal, () => read(signal, active)), { value } = result, candidate = value.selected;
      const wantsRecorded = recordedOverride ?? recordedRef.current;
      if (candidate && !candidate.audio_ready && workflowRejected(candidate.preparation?.state, candidate.preparation?.code)) {
        return { state: "production_blocked", message: candidate.preparation!.message || "This story could not finish preparation. Other ready stories can still play." };
      }
      if (!candidate || value.state === "production_blocked" && !candidate.audio_ready && wantsRecorded) {
        if (["caught_up", "passed_for_now"].includes(value.state)) acceptBaseline(value);
        return { state: value.state, message: stationMessage(value) };
      }
      retainOrder(value, [candidate]);
      const controller = new AbortController(), cancel = () => controller.abort();
      signal.addEventListener("abort", cancel, { once: true });
      if (signal.aborted) cancel();
      try {
        const preparation = prepare(candidate, result, controller.signal, wantsRecorded, false);
        // A listener can move on while the admitted story keeps its server-side
        // workflow. Selection reads never restart or cancel that production.
        const reconsider = () => new Promise<undefined>((resolve, reject) => {
          let timer: number, delay = 2000, progress = selectionProgress(value), finished = false, polling = false;
          const finish = (error?: unknown) => {
            if (finished) return;
            finished = true; clearTimeout(timer); selectionObservers.current.delete(observe); controller.signal.removeEventListener("abort", canceled);
            if (error) reject(error); else resolve(undefined);
          };
          const canceled = () => finish(new DOMException("Preparation canceled", "AbortError"));
          const schedule = () => { clearTimeout(timer); if (!polling) timer = window.setTimeout(() => void poll(), delay); };
          const observe = (selection: StationSelection) => {
            const replacement = selection.selected;
            // Another listener can finish a current-settings publication of
            // the same coverage while this exact receipt is obsolete.
            if (replacement?.script_ready && replacement.segment_id && replacement.publication_id && (replacement.audio_ready || !wantsRecorded)) { finish(); return; }
            const nextProgress = selectionProgress(selection);
            if (progress !== nextProgress) { progress = nextProgress; delay = 2000; schedule(); }
          };
          const poll = async () => {
            const previous = progress; polling = true;
            try { await read(controller.signal, active); }
            catch (error) { if (controller.signal.aborted) { finish(error); return; } }
            finally { polling = false; }
            if (finished) return;
            if (progress === previous) delay = Math.min(delay * 2, 10_000);
            schedule();
          };
          selectionObservers.current.add(observe); controller.signal.addEventListener("abort", canceled, { once: true });
          if (controller.signal.aborted) canceled(); else schedule();
        });
        const entry = candidate.script_ready && (candidate.audio_ready || !wantsRecorded) ? await preparation : await Promise.race([preparation, reconsider()]);
        if (!entry) continue;
        if (!entry.preparationError) acceptBaseline(value, candidate.coverage_id);
        return { entry, state: entry.preparationError ? "production_blocked" : "ready", message: entry.preparationError?.message || "" };
      } catch (error) {
        if (!selectionChanged(error)) throw error;
      } finally {
        signal.removeEventListener("abort", cancel); cancel();
      }
    }
  };
  const prepareAhead = async (signal: AbortSignal, active: Entry, wantsRecorded: boolean, accept: (entries: Entry[]) => void, window?: StationPreparationWindow) => {
    for (;;) {
      const result = await read(signal, active), { value } = result;
      if (value.state === "production_blocked" && !value.selected?.audio_ready && wantsRecorded) return;
      const candidates = stationPreparationCandidates(value, (active.coverage || active.item?.coverage)?.coverage_id, window);
      retainOrder(value, candidates.filter(candidate => !candidate.script_ready || !candidate.audio_ready));
      const entries = new Map<string, Entry>();
      let latest = value;
      const publish = () => {
        const playback = [latest.selected, ...latest.upcoming].filter((candidate): candidate is StationCandidate => !!candidate);
        // Cached playback keeps the server's ready order. A production target
        // outside this visible batch is retained for a later selection.
        const ordered = [...playback, ...candidates.filter(candidate => !playback.some(value => value.coverage_id === candidate.coverage_id))];
        accept(ordered.flatMap(value => entries.has(value.coverage_id) ? [entries.get(value.coverage_id)!] : []));
      };
      const controller = new AbortController(), cancel = () => controller.abort();
      signal.addEventListener("abort", cancel, { once: true });
      if (signal.aborted) cancel();
      let changed = false;
      let reconsider!: () => void;
      const replaced = new Promise<void>(resolve => { reconsider = resolve; });
      try {
        const pending = Promise.all(candidates.map(async candidate => {
          try {
            const entry = await prepare(candidate, result, controller.signal, wantsRecorded, true);
            if (!current(result.id, result.token, controller.signal) || entry.preparationError) return;
            entries.set(candidate.coverage_id, entry);
            // The already selected exact result can warm immediately, even if
            // the optional ranking refresh is offline or suspended.
            publish();
            if ((!candidate.audio_ready && entry.audioReady) || !candidate.script_ready) {
              // Becoming ready can promote a prepared arrival above an older
              // cached fallback. Refresh here, during playback, rather than
              // relying on the former boundary read or a later display poll.
              latest = (await read(controller.signal, active)).value;
              if (!current(result.id, result.token, controller.signal)) return;
              publish();
            }
          } catch (error) {
            if (selectionChanged(error)) {
              // The server explicitly invalidated this exact request; its
              // replacement can use the same slot without a display poll.
              if (window) window.requested = window.requested.filter(id => id !== candidate.coverage_id);
              changed = true; reconsider();
            }
          }
        }));
        await Promise.race([pending, replaced]);
      } finally {
        signal.removeEventListener("abort", cancel); cancel();
      }
      // Grouping or an arrival can replace a preparation target. Hidden-phone
      // display polls and a slow second preparation cannot refill that window.
      if (!changed || !current(result.id, result.token, signal)) return;
    }
  };
  const controls = useRef({ refresh }); controls.current = { refresh };
  useEffect(() => {
    if (station.current !== stationId || !activeRun.current) {
      station.current = stationId; revision.current++; activeRun.current = false; activeEntry.current = null;
      known.current = []; completeBaseline.current = undefined; passed.current.clear(); prepared.current.clear(); order.current = [];
      setSelection(null); setPreview(null); setError(""); setStarted(false);
    }
    if (!stationId) return;
    const controller = new AbortController(); let timer: ReturnType<typeof setTimeout>, running = false;
    const poll = async () => {
      if (running || controller.signal.aborted || !isCurrentAccount(generation)) return;
      running = true; clearTimeout(timer);
      // With no confirmed successor, restart still needs asynchronous reads and
      // native play permission. Keep display polling visible-only; a hidden
      // network-wait restart is not an established iPhone continuation path.
      try { if (!document.hidden) await controls.current.refresh(controller.signal); }
      catch (error) { if (!controller.signal.aborted && isCurrentAccount(generation) && !(error instanceof DOMException && error.name === "AbortError")) setError(error instanceof Error ? error.message : "Station selection is temporarily unavailable."); }
      finally { running = false; if (!controller.signal.aborted) timer = setTimeout(() => void poll(), 15_000); }
    };
    const visible = () => { if (!document.hidden) void poll(); };
    void poll(); window.addEventListener("focus", visible); document.addEventListener("visibilitychange", visible);
    return () => { controller.abort(); clearTimeout(timer); if (station.current === stationId) revision.current++; window.removeEventListener("focus", visible); document.removeEventListener("visibilitychange", visible); };
  }, [stationId, generation]);
  return {
    selection, preview, error, started, isStarted: () => activeRun.current, next, refresh, prepareAhead,
    inspect: async (signal: AbortSignal, active: Entry | null) => (await read(signal, active)).value,
    validateContinuation: async (signal: AbortSignal, entry: Entry) => {
      const coverage = entry.coverage || entry.item?.coverage;
      if (!coverage) return;
      const exact = await finiteAPI.coverage(coverage.station_id, entry.segment.id, signal, generation, true);
      // Older binaries return the ordinary exact-access mapping. Only an
      // explicit eligibility rejection invalidates the confirmed snapshot.
      if (exact.continuation_eligible === false || exact.publication_id !== coverage.publication_id || exact.segment_id !== entry.segment.id || exact.coverage_id !== coverage.coverage_id) {
        throw new ApiError(409, "continuation_changed", "This publication is no longer available. Choose another story.");
      }
    },
    acceptContinuation: async (signal: AbortSignal, entry: Entry) => {
      const coverage = entry.coverage || entry.item?.coverage;
      if (!coverage) return;
      const cached = [...prepared.current.values()].find(value => value.candidate.coverage_id === coverage.coverage_id
        && value.entry.coverage?.publication_id === coverage.publication_id && value.entry.segment.id === entry.segment.id);
      if (!cached || !current(cached.selection.id, cached.selection.token, signal)) return;
      // Ordinary prepared stories already own their exact receipt. Only a
      // policy fallback needs another admission when it becomes current.
      if (cached.candidate.preparation_needed) {
        // Keep the admitting selection: a new read would exclude active entry.
        const accepted = await prepare(cached.candidate, cached.selection, signal, recordedRef.current, false);
        if (accepted.preparationError) return;
      }
      acceptBaseline(cached.selection.value, cached.candidate.coverage_id);
    },
    begin: (id?: string) => { if (id) station.current = id; activeRun.current = true; setStarted(true); setSelection(null); setError(""); setPreview(null); revision.current++; known.current = []; completeBaseline.current = undefined; passed.current.clear(); prepared.current.clear(); order.current = []; activeEntry.current = null; },
    stop: () => { activeRun.current = false; setStarted(false); revision.current++; },
    pin: (entry: Entry | null) => { activeEntry.current = entry; },
    pass: (entry: Entry) => { const coverage = entry.coverage || entry.item?.coverage; if (coverage && coverage.station_id === station.current) passed.current.add(coverage.coverage_id); },
    selectionChanged,
  };
}
