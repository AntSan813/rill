import { useEffect, useRef, useState } from "react";
import { listenerApi, type ListeningHeartbeat, type ListeningSkip } from "@/lib/listener-api";
import { authSnapshot, isCurrentAccount, subscribeAuth } from "@/lib/session";
import { editorialAudible, type EditorialObservation, type ListeningObservation } from "@/lib/editorial-observation";
import { PlaybackWaitClock, ListeningWaitBuffer, maxListeningWaits, type PlaybackWaitEvent } from "@/lib/playback-waits";

const heartbeatInterval = 5000;
// A heartbeat accepts at most 50 skips; rotate before a session can exceed it.
const maxSessionSkips = 50;
const newID = () => typeof crypto.randomUUID === "function" ? crypto.randomUUID()
  : Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, "0")).join("");
type Session = {
  id: string;
  generation: number;
  canceled: boolean;
  target: string;
  stationId: string | null;
  segmentId: string;
  segments: Map<string, number>;
  skips: Map<string, ListeningSkip>;
  deliveredSkips: Set<string>;
  waits: ListeningWaitBuffer;
  audible: boolean;
  observedAt: number;
  createdAt: number;
  registered: boolean;
  initial: ListeningHeartbeat;
  queued: ListeningHeartbeat | null;
  sending: boolean;
  retry: number | null;
  failures: number;
};

function snapshot(session: Session, ended = false): ListeningHeartbeat {
  const segments = [...session.segments].map(([segment_id, ms]) => ({ segment_id, listened_ms: Math.floor(ms) }));
  const skips = [...session.skips.values()].filter(skip => !session.deliveredSkips.has(skip.segment_id));
  const waits = session.waits.pending(session.segments.keys());
  return { station_id: session.stationId, started_at: session.initial.started_at, segments, listened_ms: segments.reduce((total, segment) => total + segment.listened_ms, 0), ended, ...(skips.length ? { skips } : {}), ...(waits.length ? { waits } : {}) };
}

// A separate transport queue preserves zero registration and complete cumulative
// snapshots. Retrying or reordering later snapshots cannot add the same time twice.
function enqueue(session: Session, value: ListeningHeartbeat, onError: (error: string) => void, onEnded: (session: Session) => void) {
  if (session.canceled || !isCurrentAccount(session.generation)) return;
  if (value !== session.initial || session.registered) session.queued = value;
  if (session.sending || session.retry !== null) return;
  const send = async () => {
    session.sending = true;
    try {
      while (!session.canceled && isCurrentAccount(session.generation) && (!session.registered || session.queued)) {
        const value = { ...(session.registered ? session.queued! : session.initial) };
        if (session.registered) session.queued = null;
        // A queued cumulative snapshot may predate a successful skip receipt.
        // Retain unacknowledged events on errors; omit acknowledged ones.
        if (value.skips) {
          value.skips = value.skips.filter(skip => !session.deliveredSkips.has(skip.segment_id));
          if (!value.skips.length) delete value.skips;
        }
        // Waits must travel with their destination segment, even when a queued
        // snapshot predates its first audio or a previous receipt.
        const waits = session.waits.pending(value.segments.map(segment => segment.segment_id));
        if (waits.length) value.waits = waits;
        else delete value.waits;
        try {
          await listenerApi.heartbeat(session.id, value, true, session.generation);
          if (session.canceled || !isCurrentAccount(session.generation)) return;
          session.registered = true;
          value.skips?.forEach(skip => session.deliveredSkips.add(skip.segment_id));
          session.waits.acknowledge(value.waits || []);
          session.failures = 0;
          onError("");
          if (value.ended && !session.queued) onEnded(session);
        } catch (error) {
          // A newer cumulative payload already includes this failed payload.
          if (session.registered && !session.queued) session.queued = value;
          throw error;
        }
      }
    } catch (error) {
      if (session.canceled || !isCurrentAccount(session.generation)) return;
      session.failures++;
      onError(error instanceof Error ? error.message : "Listening activity could not be saved.");
      // Bounded retry leaves the interface usable during an outage. A subsequent
      // live heartbeat can retry again; nothing is inferred from media duration.
      if (session.failures < 8) session.retry = window.setTimeout(() => {
        session.retry = null;
        void send();
      }, Math.min(30000, 1000 * 2 ** session.failures));
    } finally { session.sending = false; }
  };
  // State/accounting stay synchronous; transport never precedes native handoff.
  session.sending = true;
  queueMicrotask(() => void send());
}

// Audible time uses guarded player audibility, never media position or duration.
// Skip positions stay separate; station preparation keeps the clock stopped.
export function useListeningTracker(player: EditorialObservation, stationId: string | null | undefined) {
  const playerRef = useRef<EditorialObservation>(player);
  playerRef.current = player;
  const stationRef = useRef(stationId);
  stationRef.current = stationId;
  const active = useRef<Session | null>(null);
  const generation = useRef(authSnapshot().generation).current;
  const sessions = useRef(new Set<Session>());
  const mounted = useRef(true);
  const [error, setError] = useState("");
  const editorialMillis = useRef(0);
  const waitClock = useRef(new PlaybackWaitClock());
  const onError = (value: string) => { if (mounted.current) setError(value); };
  const onEnded = (session: Session) => { sessions.current.delete(session); };

  const settle = (now: number) => {
    const session = active.current;
    if (!session) return;
    if (session.audible) {
      const delta = Math.max(0, now - session.observedAt);
      session.segments.set(session.segmentId, (session.segments.get(session.segmentId) || 0) + delta);
      if (session.target.startsWith("station:")) editorialMillis.current += delta;
    }
    session.observedAt = now;
  };
  const end = () => {
    const session = active.current;
    if (!session) return;
    settle(performance.now());
    session.audible = false;
    enqueue(session, snapshot(session, true), onError, onEnded);
    active.current = null;
  };
  const reconcile = (skip?: ListeningSkip, waitEvent?: PlaybackWaitEvent) => {
    if (!isCurrentAccount(generation)) return;
    const now = performance.now();
    settle(now);
    const current = playerRef.current;
    const wait = waitClock.current.observe(current, now, waitEvent);
    const segment = current.entry?.segment.id;
    const association = current.entry?.coverage || current.entry?.item?.coverage;
    const station = association?.station_id || (current.station ? stationRef.current || null : current.entry?.segment.channel_id || null);
    const target = current.station ? `station:${station || "unknown"}` : `story:${station || "unknown"}:${segment || ""}`;
    const audible = editorialAudible(current);
    if (active.current && (active.current.target !== target || ["idle", "paused", "error"].includes(current.phase) || !segment || now - active.current.createdAt >= 47 * 60 * 60 * 1000 || active.current.segments.size >= 190 || active.current.skips.size >= maxSessionSkips || active.current.waits.size >= maxListeningWaits)) end();
    if (!segment) return;
    if (!active.current && (audible || skip)) {
      // A paused skip must leave with registration even if the page unloads
      // before its receipt; retain it as pending until that receipt succeeds.
      const initialSkips = skip?.segment_id === segment ? [skip] : [];
      const waits = new ListeningWaitBuffer();
      if (wait) waits.add(wait);
      const initialWaits = waits.pending([segment]);
      const initial: ListeningHeartbeat = { station_id: station, started_at: new Date().toISOString(), listened_ms: 0, segments: [{ segment_id: segment, listened_ms: 0 }], ended: false, ...(initialSkips.length ? { skips: initialSkips } : {}), ...(initialWaits.length ? { waits: initialWaits } : {}) };
      const session: Session = { id: newID(), generation, canceled: false, target, stationId: station, segmentId: segment, segments: new Map([[segment, 0]]), skips: new Map(initialSkips.map(skip => [skip.segment_id, skip])), deliveredSkips: new Set(), waits, audible, observedAt: now, createdAt: now, registered: false, initial, queued: null, sending: false, retry: null, failures: 0 };
      sessions.current.add(session);
      active.current = session;
      enqueue(session, initial, onError, onEnded);
    }
    if (active.current) {
      active.current.segmentId = segment;
      if (!active.current.segments.has(segment)) active.current.segments.set(segment, 0);
      active.current.audible = audible;
      active.current.observedAt = now;
      if (wait) {
        active.current.waits.add(wait);
        enqueue(active.current, snapshot(active.current), onError, onEnded);
      }
      if (skip && skip.segment_id === segment) {
        if (!active.current.skips.has(segment)) active.current.skips.set(segment, skip);
        enqueue(active.current, snapshot(active.current), onError, onEnded);
        if (!audible) end();
      }
    }
  };

  useEffect(() => { reconcile(); }, [player.phase, player.audible, player.transition, player.adBreak, player.entry?.segment.id, player.station, stationId]);
  useEffect(() => {
    mounted.current = true;
    const cancelAccountSessions = () => {
      if (isCurrentAccount(generation)) return;
      sessions.current.forEach(session => {
        session.canceled = true;
        session.queued = null;
        if (session.retry !== null) { clearTimeout(session.retry); session.retry = null; }
      });
      sessions.current.clear();
      active.current = null;
      waitClock.current = new PlaybackWaitClock();
    };
    const unsubscribe = subscribeAuth(cancelAccountSessions);
    const timer = window.setInterval(() => {
      reconcile();
      const session = active.current;
      if (session) enqueue(session, snapshot(session), onError, onEnded);
    }, heartbeatInterval);
    const leaving = () => {
      settle(performance.now());
      // keepalive sends the final snapshot even if an older heartbeat is in
      // flight or Stop/Pause has ended a session with pending skips or waits.
      // The server accepts each cumulative counter and first event only once.
      sessions.current.forEach(session => {
        if (session.registered && isCurrentAccount(session.generation)) void listenerApi.heartbeat(session.id, snapshot(session, true), true, session.generation).catch(() => {});
      });
      end();
    };
    window.addEventListener("pagehide", leaving);
    return () => {
      leaving();
      mounted.current = false;
      clearInterval(timer);
      window.removeEventListener("pagehide", leaving);
      unsubscribe();
      cancelAccountSessions();
    };
  }, [generation]);
  return {
    error,
    sessionID: () => active.current?.id || null,
    // Media events settle the same clock immediately, before asynchronous
    // boundary reads or a house card can contribute editorial listening time.
    observe: (value: ListeningObservation) => { playerRef.current = value; reconcile(value.skip, value.wait); },
    editorialMillis: () => { settle(performance.now()); return editorialMillis.current; },
  };
}
