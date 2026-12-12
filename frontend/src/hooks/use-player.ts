import { useEffect, useRef, useState } from "react";
import {
  cachedAudio,
  prepareAudio,
  ApiError,
  type Capabilities,
  type Entry,
  type Turn,
} from "@/lib/api";
import { abandonRecording, nextRecording, type NextRecording } from "@/lib/next-recording";
import { playHostTransition, playStoryTransition, unlockStoryAudio, type StoryTransition } from "@/lib/story-transition";
import type { LocalTransitionSound, TransitionSound } from "@/lib/models";
import { stationPreparationCandidates, type StationCandidate, type StationPreparationWindow, type StationSelection } from "@/lib/finite-api";
import type { StationNext } from "@/hooks/use-station-listening";
import { requestID } from "@/lib/request-id";
import { adBreakDue, type GoogleAdConfig, type ListenerAdPolicy } from "@/lib/advertising-api";
import { SponsorBuffer, SponsorPlay, type SponsorAdState } from "@/lib/sponsor-spots";
import { prepareGoogleAudio, type GoogleAudioAds, type NetworkAdState } from "@/lib/google-ads";
import { accountAuthority } from "@/lib/session";
import type { ListeningObservation } from "@/lib/editorial-observation";
import type { PlaybackWaitEvent } from "@/lib/playback-waits";
import { recordingPlayback } from "@/lib/recording-playback";
import { productionBlocked } from "@/lib/production-retry";
import type { PlayTelemetry, PlayEndReason } from "@/lib/play-telemetry";

type Phase = "idle" | "preparing" | "playing" | "paused" | "waiting" | "blocked" | "error";
export type FinitePlayback = {
  selection: StationSelection | null;
  next: (signal: AbortSignal, active: Entry | null, recordedOverride?: boolean) => Promise<StationNext>;
  prepareAhead: (signal: AbortSignal, active: Entry, recorded: boolean, accept: (entries: Entry[]) => void, window?: StationPreparationWindow) => Promise<void>;
  complete: (entry: Entry, occurrence: string) => void;
  pass: (entry: Entry) => void;
  stop: () => void;
  generatedSpeech?: boolean;
  refreshCapabilities?: (signal: AbortSignal) => Promise<Capabilities>;
  validateContinuation?: (signal: AbortSignal, entry: Entry) => Promise<void>;
  acceptContinuation?: (signal: AbortSignal, entry: Entry) => Promise<void>;
  observe?: (value: ListeningObservation) => void;
  editorialMillis?: () => number;
  telemetry?: PlayTelemetry;
};
type State = {
  phase: Phase;
  audible: boolean;
  entry: Entry | null;
  index: number;
  elapsed: number;
  duration: number;
  turn: number;
  speechChar: number | null;
  transition: boolean;
  boundary: { from: Entry; to: Entry } | null;
  nextEdition: boolean;
  error: string;
  rate: number;
  volume: number;
  waitState: StationSelection["state"] | null;
  waitMessage: string;
  adBreak: SponsorAdState | NetworkAdState | null;
  /** The recording URL now loaded for playback, or empty for device speech. */
  recording: string;
};
const initial: State = {
  phase: "idle",
  audible: false,
  entry: null,
  index: 0,
  elapsed: 0,
  duration: 0,
  turn: -1,
  speechChar: null,
  transition: false,
  boundary: null,
  nextEdition: false,
  error: "",
  rate: 1,
  volume: 0.8,
  waitState: null,
  waitMessage: "",
  adBreak: null,
  recording: "",
};

const recordingPath = (entry: Entry, transition = false) =>
  transition
    ? `/v1/shows/${entry.showId}/bridges/${entry.item!.position}/audio`
    : entry.audioURL || `/v1/segments/${entry.segment.id}/audio${entry.audioKey ? `?key=${encodeURIComponent(entry.audioKey)}` : ""}`;

// Optional local reads share a short deadline and never hold up station playback.
const optionalReadMillis = 1000;
async function optionalRead<T>(parent: AbortSignal, read: (signal: AbortSignal) => Promise<T>): Promise<T | null> {
  if (parent.aborted) return null;
  const controller = new AbortController();
  let end!: () => void;
  const deadline = new Promise<null>(resolve => { end = () => { controller.abort(); resolve(null); }; });
  const timer = window.setTimeout(end, optionalReadMillis);
  parent.addEventListener("abort", end, { once: true });
  try { return await Promise.race([read(controller.signal).catch(() => null), deadline]); }
  finally { clearTimeout(timer); parent.removeEventListener("abort", end); controller.abort(); }
}

const seguePath = (from: Entry, to: Entry, sequence: number) => {
  const station = (to.coverage || to.item?.coverage)?.station_id || (from.coverage || from.item?.coverage)?.station_id || to.segment.channel_id || from.segment.channel_id;
  if (!station || from.segment.id === to.segment.id) return null;
  return `/v1/channels/${encodeURIComponent(station)}/transitions/${encodeURIComponent(from.segment.id)}/${encodeURIComponent(to.segment.id)}/${sequence % 2}/audio`;
};

const selectedEntry = (entry: Entry, candidate: StationCandidate | undefined) => {
  const coverage = entry.coverage || entry.item?.coverage;
  return !!candidate && coverage?.coverage_id === candidate.coverage_id && entry.segment.story_id === candidate.story_id
    && (!candidate.publication_id || coverage.publication_id === candidate.publication_id)
    && (!candidate.segment_id || entry.segment.id === candidate.segment_id);
};
const continuationRejected = (error: unknown) => error instanceof ApiError
  && ([401, 403, 404, 410].includes(error.status) || error.code === "continuation_changed");

// Keep playback mounted across views. Each run has an identity so canceled audio,
// old network responses and device-speech callbacks cannot advance a newer queue.
export function usePlayer(
  recorded: boolean,
  finite: FinitePlayback,
  transitionStyle: TransitionSound = "chime",
  fallbackSound: LocalTransitionSound = "chime",
) {
  const [state, setState] = useState<State>(initial);
  const [queue, setQueue] = useState<Entry[]>([]);
  const [played, setPlayed] = useState<{entry: Entry; key: number}[]>([]);
  const playedSequence = useRef(0);
  const cue = useRef<StoryTransition | null>(null);
  const cueSequence = useRef(0);
  const hostAhead = useRef<NextRecording | null>(null);
  const transitionStyleRef = useRef(transitionStyle);
  transitionStyleRef.current = transitionStyle;
  const fallbackSoundRef = useRef(fallbackSound); fallbackSoundRef.current = fallbackSound;
  const stateRef = useRef(state);
  const queueRef = useRef<Entry[]>([]);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const recordedPlayback = useRef<ReturnType<typeof recordingPlayback> | null>(null);
  const resumeRequested = useRef(false);
  const currentRecording = useRef<NextRecording | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const ahead = useRef<NextRecording | null>(null);
  const resolvedSuccessor = useRef<Entry | null>(null);
  const finiteAhead = useRef<{ controller: AbortController; key: string } | null>(null);
  const finiteRef = useRef(finite); finiteRef.current = finite;
  const occurrence = useRef<{ id: string; completed: boolean; preparationKey?: string; preparationWindow?: StationPreparationWindow; capabilitiesChecked?: boolean } | null>(null);
  const boundaryRef = useRef<(withCue?: boolean, allowBreak?: boolean, playPressedAt?: number) => Promise<void>>(async () => {});
  const warmRef = useRef<() => void>(() => {});
  const run = useRef(0);
  const continuous = useRef(false);
  const recordedRef = useRef(recorded);
  recordedRef.current = recorded;
  const activeRecorded = useRef(recorded);
  const generatedSpeech = useRef(finite.generatedSpeech ?? recorded);
  generatedSpeech.current = finite.generatedSpeech ?? recorded;
  const breakProgress = useRef({ completed: 0, baseline: 0 });
  const adPolicy = useRef<ListenerAdPolicy | null>(null);
  const googleAds = useRef<{ session: GoogleAudioAds; config: string } | null>(null);
  const googleSetup = useRef<AbortController | null>(null);
  const sponsorBuffer = useRef(new SponsorBuffer());
  const sponsor = useRef<{ play: SponsorPlay; buffered: NonNullable<ReturnType<SponsorBuffer["ready"]>>; token: number } | null>(null);
  const sponsorResume = useRef<(() => void) | null>(null);
  const activeTurns = useRef<Turn[]>([]);
  const speechPos = useRef({ turn: 0, char: 0 });
  const speechTime = useRef({ accumulated: 0, started: 0 });
  const speechTurnStart = useRef(0);
  const speechRestart = useRef(false);
  const speechWatchdog = useRef<number | null>(null);
  const startRef = useRef<
    (index: number, transition?: boolean, withCue?: boolean, freshOccurrence?: boolean, availabilityFresh?: boolean, playPressedAt?: number) => void
  >(() => {});
  const finishRef = useRef<(token: number) => void>(() => {});

  // Device speech has only a display estimate, not a measured media duration.
  const measuredDuration = () => activeRecorded.current && audioRef.current && Number.isFinite(audioRef.current.duration) ? audioRef.current.duration : 0;
  const patch = (values: Partial<State>, wait?: PlaybackWaitEvent) => {
    stateRef.current = { ...stateRef.current, ...values };
    finiteRef.current.observe?.({ ...stateRef.current, station: continuous.current, wait });
    finiteRef.current.telemetry?.observe({ ...stateRef.current, duration: measuredDuration(), station: continuous.current, wait });
    setState(stateRef.current);
  };
  const refreshCapabilities = async (signal: AbortSignal) => {
    const read = finiteRef.current.refreshCapabilities;
    const value = read ? await optionalRead(signal, read) : null;
    if (value && !signal.aborted) {
      recordedRef.current = value.recorded_audio;
      generatedSpeech.current = value.speech_generation_available ?? value.recorded_audio;
    }
  };
  const clearWarm = () => {
    resolvedSuccessor.current = null;
    abandonRecording(ahead.current); ahead.current = null;
    abandonRecording(hostAhead.current); hostAhead.current = null;
    finiteAhead.current?.controller.abort(); finiteAhead.current = null;
    if (occurrence.current) occurrence.current.preparationKey = undefined;
  };
  const prepareNext = (entry: Entry) => {
    // The sponsor owns the confirmed recording/host pair until native handoff.
    if (sponsor.current) return;
    resolvedSuccessor.current = entry;
    const path = recordingPath(entry);
    if (ahead.current?.path !== path) {
      abandonRecording(ahead.current);
      ahead.current = nextRecording(path);
    }
    const from = stateRef.current.entry;
    const segue = transitionStyleRef.current === "host" && from ? seguePath(from, entry, cueSequence.current) : null;
    if (hostAhead.current?.path === segue) return;
    abandonRecording(hostAhead.current);
    hostAhead.current = segue ? nextRecording(segue, from ? seguePath(from, entry, cueSequence.current + 1) || undefined : undefined) : null;
  };
  warmRef.current = () => {
    if (sponsor.current || !continuous.current || stateRef.current.phase !== "playing") return;
    const active = occurrence.current, entry = stateRef.current.entry;
    if (!active || !entry) return;
    const signal = abortRef.current?.signal;
    if (signal && !active.capabilitiesChecked) {
      active.capabilitiesChecked = true;
      void refreshCapabilities(signal);
    }
    const projection = finiteRef.current.selection, selected = projection?.selected;
    // Display selection is also the continuation selection: a visible arrival,
    // replacement or withdrawal invalidates the held exact successor now.
    if (resolvedSuccessor.current && !selectedEntry(resolvedSuccessor.current, selected)) {
      resolvedSuccessor.current = null;
      abandonRecording(ahead.current); ahead.current = null;
      abandonRecording(hostAhead.current); hostAhead.current = null;
    }
    const retained = queueRef.current.find(value => value !== entry && selectedEntry(value, selected));
    if (retained && !retained.preparationError && (retained.audioReady || generatedSpeech.current)) prepareNext(retained);
    if (!generatedSpeech.current && !selected?.audio_ready && activeRecorded.current) return;
    if (!activeRecorded.current && !selected?.script_ready) return;
    if (projection?.state === "production_blocked" && !selected?.audio_ready) return;
    const coverage = entry.coverage || entry.item?.coverage;
    const window = active.preparationWindow ||= { requested: [] };
    const candidates = projection ? stationPreparationCandidates(projection, coverage?.coverage_id, window) : [];
    const key = candidates.map(value => [value.preparation_id || value.coverage_id, value.publication_id, value.segment_id, value.audio_ready].join(":")).join("|");
    if (finiteAhead.current?.key === key) return;
    const publicationChanged = candidates.some(candidate => {
      const saved = queueRef.current.find(value => (value.coverage || value.item?.coverage)?.coverage_id === candidate.coverage_id);
      return saved && (saved.coverage || saved.item?.coverage)?.publication_id !== candidate.publication_id;
    });
    if (active.preparationKey === key && !publicationChanged) return;
    finiteAhead.current?.controller.abort();
    const controller = new AbortController(), token = run.current;
    active.preparationKey = key;
    let preparedCount = 0;
    const ready = finiteRef.current.prepareAhead(controller.signal, entry, generatedSpeech.current, entries => {
      if (!sponsor.current && !controller.signal.aborted && token === run.current && occurrence.current === active && stateRef.current.phase === "playing") {
        preparedCount = entries.length;
        queueRef.current = [entry, ...entries]; setQueue(queueRef.current);
        const first = entries.find(value => selectedEntry(value, finiteRef.current.selection?.selected));
        if (first && (first.audioReady || generatedSpeech.current)) prepareNext(first);
      }
    }, window).catch(error => {
      // A fresh station-access denial also applies to the active occurrence.
      // Optional production/transport failures leave confirmed playback intact.
      if (!controller.signal.aborted && token === run.current && continuationRejected(error)) fail(token, error);
    });
    const pending = { controller, key }; finiteAhead.current = pending;
    void ready.finally(() => {
      if (finiteAhead.current === pending) {
        if (preparedCount < candidates.length) active.preparationKey = undefined;
        finiteAhead.current = null;
      }
    });
  };
  const cancel = (preserveMedia = false, keepalive = false) => {
    run.current++;
    resumeRequested.current = false;
    sponsorResume.current = null;
    const abandonedSponsor = sponsor.current;
    if (abandonedSponsor && audioRef.current) abandonedSponsor.play.observe(audioRef.current);
    sponsor.current = null;
    cue.current?.cancel();cue.current = null;
    clearWarm();
    abortRef.current?.abort();
    abortRef.current = null;
    if (speechWatchdog.current !== null) {
      clearTimeout(speechWatchdog.current);
      speechWatchdog.current = null;
    }
    speechRestart.current = false;
    recordedPlayback.current?.cancel(!preserveMedia); recordedPlayback.current = null;
    const audio = audioRef.current;
    if (audio) {
      audio.onended = null;
      audio.onpause = null;
      audio.onplay = null;
      audio.onplaying = null;
      audio.onwaiting = null;
      audio.onstalled = null;
      audio.onseeking = null;
      audio.onseeked = null;
      audio.onerror = null;
      audio.ontimeupdate = null;
      audio.onloadedmetadata = null;
      audio.pause();
      if (!preserveMedia) {
        audio.removeAttribute("src");
        audio.load();
        if ("mediaSession" in navigator) navigator.mediaSession.metadata = null;
      }
    }
    if (!preserveMedia) { abandonRecording(currentRecording.current); currentRecording.current = null; }
    const receipt = abandonedSponsor?.play.finish(false, keepalive);
    if (abandonedSponsor) {
      sponsorBuffer.current.played(abandonedSponsor.buffered.spot);
    }
    if ("speechSynthesis" in window) window.speechSynthesis.cancel();
    return receipt;
  };
  const fail = (token: number, error: unknown) => {
    if (token !== run.current) return;
    finiteRef.current.telemetry?.failed(error);
    cancel();
    patch({
      phase: productionBlocked(error) ? "blocked" : "error",
      audible: false,
      transition: false,
      boundary: null,
      adBreak: null,
      error:
        error instanceof Error
          ? error.message
          : "Playback could not start. Please try again.",
    });
  };

  const endPlay = (reason: PlayEndReason) => {
    const current = stateRef.current, audio = audioRef.current;
    if (current.adBreak) return;
    const position = activeRecorded.current ? audio?.currentTime ?? current.elapsed
      : speechTime.current.accumulated + (speechTime.current.started ? (performance.now() - speechTime.current.started) / 1000 : 0);
    finiteRef.current.telemetry?.end(reason, position, measuredDuration());
  };

  const stop = () => {
    endPlay("stopped");
    finiteRef.current.stop();
    const receipt = cancel(false, true);
    patch({
      phase: "idle", audible: false, elapsed: 0, turn: -1, speechChar: null,
      transition: false, boundary: null, nextEdition: false,
      waitState: null, waitMessage: "", adBreak: null,
    });
    return receipt;
  };

  const sponsorEntries = () => {
    const policy = adPolicy.current;
    return policy?.enabled && !policy.ad_free && ["free", "creator"].includes(policy.effective_tier || "") ? policy.sponsor_spots || [] : [];
  };
  const syncSponsorBuffer = () => {
    // Keep the playing object URL pinned through policy polls and pauses.
    if (!sponsor.current) sponsorBuffer.current.update(sponsorEntries(), continuous.current && ["playing", "preparing"].includes(stateRef.current.phase));
  };
  const mediaTitle = (title: string, artist: string) => {
    if ("mediaSession" in navigator && typeof MediaMetadata !== "undefined") {
      navigator.mediaSession.metadata = new MediaMetadata({ title, artist, album: "Rill" });
    }
  };
  const playSponsor = (buffered: NonNullable<ReturnType<SponsorBuffer["ready"]>>, continuation: () => void) => {
    const audio = audioRef.current;
    if (!audio) return false;
    const token = run.current, play = new SponsorPlay(buffered.spot);
    const active = { play, buffered, token }; sponsor.current = active;
    const current = () => sponsor.current === active && token === run.current;
    const finish = (completed: boolean) => {
      if (!current()) return;
      play.observe(audio);
      const paused = stateRef.current.phase === "paused" && !resumeRequested.current;
      sponsor.current = null;
      if (completed) breakProgress.current = { completed: 0, baseline: finiteRef.current.editorialMillis?.() || 0 };
      patch({ adBreak: null, phase: paused ? "paused" : "preparing", audible: false });
      if (paused) {
        // Release the failed spot, retaining its exact successor until Play.
        sponsorResume.current = continuation;
        recordedPlayback.current?.cancel(false); recordedPlayback.current = null;
        audio.removeAttribute("src"); audio.load();
      } else {
        // No await or cleanup before the held successor's native play call.
        continuation();
      }
      play.finish(completed);
      sponsorBuffer.current.played(buffered.spot);
      syncSponsorBuffer();
    };
    patch({ phase: "playing", audible: false, nextEdition: true, transition: false, boundary: null,
      elapsed: 0, duration: buffered.spot.duration_seconds,
      adBreak: { kind: "sponsor", label: "Advertisement", sponsor: buffered.spot.sponsor, started: true, skippable: false } });
    audio.onended = () => finish(true);
    audio.onerror = () => finish(false);
    audio.onloadedmetadata = null;
    audio.ontimeupdate = () => {
      if (current()) { play.observe(audio); patch({ elapsed: audio.currentTime }); }
    };
    audio.onplaying = () => { if (current() && !audio.paused) { play.observe(audio); resumeRequested.current = false; patch({ phase: "playing", audible: true }); } };
    audio.onpause = () => {
      if (current() && audio.paused && !audio.ended) { play.observe(audio); resumeRequested.current = false; patch({ phase: "paused", audible: false }); }
    };
    audio.onwaiting = audio.onstalled = () => { if (current()) { play.observe(audio); patch({ audible: false }); } };
    audio.onseeking = audio.onseeked = null;
    mediaTitle("Advertisement", buffered.spot.sponsor);
    audio.src = buffered.objectURL;
    audio.load();
    audio.playbackRate = 1;
    audio.volume = stateRef.current.volume;
    // Native play is synchronous even when its returned promise settles later.
    void audio.play().catch(() => {
      if (current() && audio.paused) { resumeRequested.current = false; patch({ phase: "paused", audible: false }); }
    });
    play.start();
    return true;
  };

  boundaryRef.current = async (withCue = false, allowBreak = false, playPressedAt?: number) => {
    if (!continuous.current) return;
    const previous = stateRef.current.entry;
    const held = resolvedSuccessor.current;
    const confirmed = held && selectedEntry(held, finiteRef.current.selection?.selected)
      && ahead.current?.path === recordingPath(held) && !!ahead.current.url && !ahead.current.controller.signal.aborted;
    const selected = finiteRef.current.selection?.selected;
    const ready = confirmed || selected?.coverage_id !== (previous?.coverage || previous?.item?.coverage)?.coverage_id
      && selected?.script_ready && (selected.audio_ready || !generatedSpeech.current);
    const policy = allowBreak && ready && adPolicy.current
      && adBreakDue(adPolicy.current, (finiteRef.current.editorialMillis?.() || 0) - breakProgress.current.baseline, breakProgress.current.completed)
      ? adPolicy.current : null;
    // IMA owns separate media and asynchronous callbacks, so stays foreground-only.
    const googleReady = !document.hidden && policy?.google?.audio_enabled && googleAds.current?.session.ready()
      && googleAds.current.config === JSON.stringify(policy.google);
    const bufferedSponsor = policy && sponsorBuffer.current.ready();
    if (confirmed && !googleReady) {
      // Continuation contract: the selected exact publication and recording are
      // resolved by lookahead while the preceding story plays. Sponsor bytes
      // are also buffered then. Native story ended -> sponsor/cue/story play,
      // sponsor ended -> cue/story play, and cue ended -> story play MUST stay
      // in the same call stack, including while the screen is off. Never add an
      // await, fetch, deadline or teardown before these play calls. Last-confirmed
      // bytes may start before a new access check; explicit denial stops them,
      // transport failure alone does not. Validation runs alongside playback.
      const continueHeld = () => {
        queueRef.current = [held]; setQueue(queueRef.current);
        startRef.current(0, false, withCue, true, true);
      };
      if (bufferedSponsor && playSponsor(bufferedSponsor, continueHeld)) return;
      continueHeld();
      return;
    }
    const buffered = ahead.current, host = hostAhead.current;
    ahead.current = null; hostAhead.current = null;
    cancel();
    ahead.current = buffered; hostAhead.current = host;
    const token = run.current, controller = new AbortController(); abortRef.current = controller;
    patch({ phase: "preparing", audible: false, transition: false, boundary: null, adBreak: null, nextEdition: true, waitState: null, waitMessage: "", error: "" },
      { kind: playPressedAt === undefined ? "boundary" : "play", at: playPressedAt ?? performance.now() });
    if (googleReady && policy?.google) {
      const ads = googleAds.current!;
      patch({ adBreak: { kind: "network", label: "Advertisement", started: false, skippable: false } });
      const result = await ads.session.play(policy.google.audio_tag_url, stateRef.current.volume, controller.signal, adBreak => {
        if (!controller.signal.aborted && token === run.current) patch({ adBreak });
      });
      if (controller.signal.aborted || token !== run.current) return;
      if (["completed", "skipped"].includes(result)) breakProgress.current = { completed: 0, baseline: finiteRef.current.editorialMillis?.() || 0 };
      patch({ adBreak: null });
      // Locking during IMA cannot grant a new native background handoff. Keep
      // its existing continuation and cadence; sponsor fallback is visible-only.
      const fallback = !document.hidden && ["no_fill", "error", "timeout"].includes(result) && sponsorBuffer.current.ready();
      if (fallback && confirmed) {
        playSponsor(fallback, () => {
          queueRef.current = [held]; setQueue(queueRef.current);
          startRef.current(0, false, withCue, true, true);
        });
        return;
      }
    }
    await refreshCapabilities(controller.signal);
    if (controller.signal.aborted || token !== run.current) return;
    return finiteRef.current.next(controller.signal, previous, generatedSpeech.current).then(value => {
      if (controller.signal.aborted || token !== run.current) return;
      if (!value.entry) {
        clearWarm();
        queueRef.current = []; setQueue([]);
        patch({ phase: value.state === "production_blocked" ? "blocked" : "waiting", audible: false, nextEdition: true, waitState: value.state, waitMessage: value.message });
        return;
      }
      queueRef.current = [value.entry]; setQueue(queueRef.current);
      startRef.current(0, false, withCue, true, true);
    }).catch(error => {
      if (!controller.signal.aborted && token === run.current) fail(token, error);
    });
  };

  const speakTurn = (token: number, turnIndex: number, offset = 0) => {
    if (token !== run.current) return;
    const turns = activeTurns.current;
    if (turnIndex >= turns.length) {
      finishRef.current(token);
      return;
    }
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) {
      fail(
        token,
        new Error(
          "Device speech is unavailable in this browser. Recorded speech is not configured for this station yet.",
        ),
      );
      return;
    }
    const turn = turns[turnIndex];
    if (turnIndex !== speechPos.current.turn || offset === 0) speechTurnStart.current = speechTime.current.accumulated;
    speechPos.current = { turn: turnIndex, char: offset };
    const utterance = new SpeechSynthesisUtterance(turn.text.slice(offset));
    const voices = window.speechSynthesis
      .getVoices()
      .filter((v) => v.lang.startsWith("en"));
    const hosts = stateRef.current.entry?.segment.hosts || [];
    const hostIndex = Math.max(
      0,
      hosts.findIndex((host) => host.id === turn.host_id),
    );
    if (voices.length) utterance.voice = voices[hostIndex % voices.length];
    utterance.rate = stateRef.current.rate;
    utterance.volume = stateRef.current.volume;
    utterance.lang = "en-US";
    utterance.onstart = () => {
      if (token === run.current) {
        if (speechWatchdog.current !== null)
          clearTimeout(speechWatchdog.current);
        speechWatchdog.current = null;
        speechTime.current.started = performance.now();
        patch({ phase: "playing", audible: true, turn: turnIndex, speechChar: null });
        warmRef.current();
      }
    };
    utterance.onboundary = (event) => {
      if (token === run.current) {
        speechPos.current.char = offset + event.charIndex;
        if (!event.name || event.name === "word") patch({ speechChar: speechPos.current.char });
      }
    };
    utterance.onend = () => {
      if (token !== run.current) return;
      if (speechTime.current.started)
        speechTime.current.accumulated +=
          (performance.now() - speechTime.current.started) / 1000;
      speechTime.current.started = 0;
      patch({audible:false});
      speakTurn(token, turnIndex + 1);
    };
    utterance.onerror = (event) => {
      if (event.error !== "canceled" && event.error !== "interrupted")
        fail(
          token,
          new Error(
            "Your browser could not start device speech. Try a browser with speech support.",
          ),
        );
    };
    if (window.speechSynthesis.paused) window.speechSynthesis.resume();
    speechWatchdog.current = window.setTimeout(
      () =>
        fail(
          token,
          new Error(
            "Device speech did not start in this browser. Try a browser with speech support.",
          ),
        ),
      10000,
    );
    window.speechSynthesis.speak(utterance);
  };

  const betweenStories = (token: number, continuePlayback: () => void) => {
    patch({transition:true});
    const audio = audioRef.current!;
    const host = hostAhead.current;
    hostAhead.current = null;
    const sequence = cueSequence.current++;
    const localSound = transitionStyleRef.current === "host" ? fallbackSoundRef.current : transitionStyleRef.current;
    const finish = () => {
      if (token !== run.current) return;
      cue.current = null;
      patch({transition:false});
      continuePlayback();
    };
    try {
      const buffered = transitionStyleRef.current === "host" && host && host.audio.readyState >= 3 && Number.isFinite(host.audio.duration) && host.audio.duration > 0 && host.audio.duration <= 12;
      if (!buffered) abandonRecording(host);
      cue.current = buffered
        ? playHostTransition(audio, host.audio, host.url, stateRef.current.volume, stateRef.current.rate, () => abandonRecording(host), result => {
          if (token !== run.current) return;
          if (result === "failed") cue.current = playStoryTransition(audio, sequence, stateRef.current.volume, localSound, finish);
          else finish();
        })
        : playStoryTransition(audio, sequence, stateRef.current.volume, localSound, finish);
    } catch {
      abandonRecording(host);
      finish();
    }
  };

  const start = async (index: number, transition = false, withCue = false, freshOccurrence = true, availabilityFresh = false, playPressedAt?: number) => {
    const entry = queueRef.current[index];
    if (!entry) return;
    const prepared = ahead.current?.path === recordingPath(entry, transition) ? ahead.current : null;
    const from = stateRef.current.entry;
    // An initially empty station can auto-continue into its very first story.
    // That is not a story pair and has no boundary punctuation.
    withCue = withCue && !!from;
    const expectedSegue = withCue && from ? seguePath(from, entry, cueSequence.current) : null;
    const preparedSegue = hostAhead.current?.path === expectedSegue ? hostAhead.current : null;
    if (prepared) ahead.current = null;
    if (preparedSegue) hostAhead.current = null;
    cancel(true);
    hostAhead.current = preparedSegue;
    const previousRecording = currentRecording.current;
    // Keep pending bytes owned through cue playback so Stop can release them.
    ahead.current = prepared;
    const controller = new AbortController();
    abortRef.current = controller;
    const newOccurrence = freshOccurrence || !occurrence.current || occurrence.current.completed;
    if (!transition) {
      if (newOccurrence) occurrence.current = { id: requestID(), completed: false };
    }
    const token = run.current;
    const turns = transition
      ? entry.item?.bridge_after || []
      : entry.segment.turns;
    activeTurns.current = turns;
    speechTime.current = { accumulated: 0, started: 0 };
    patch({
      entry,
      index,
      transition,
      boundary: withCue && from ? { from, to: entry } : null,
      nextEdition: false,
      phase: "preparing",
      audible: false,
      elapsed: 0,
      turn: -1,
      speechChar: null,
      duration: transition
        ? Math.max(
            2,
            turns.reduce((sum, t) => sum + t.text.split(/\s+/).length, 0) / 2.5,
          )
        : entry.segment.estimated_seconds,
      error: "",
      waitState: null,
      waitMessage: "",
      adBreak: null,
      recording: "",
    }, playPressedAt !== undefined ? { kind: "play", at: playPressedAt }
      : newOccurrence ? { kind: "boundary", at: performance.now() } : undefined);
    try {
      if (newOccurrence && !availabilityFresh) await refreshCapabilities(controller.signal);
      if (controller.signal.aborted || token !== run.current) return;
      let cached: string | null = null;
      if (newOccurrence) {
        const preview = entry.segment.review === "source-excerpt-preview" && !generatedSpeech.current;
        if (preview && !entry.audioReady && !prepared && recordedRef.current) cached = await cachedAudio(recordingPath(entry, transition), controller.signal);
        if (controller.signal.aborted || token !== run.current) return;
        activeRecorded.current = !!prepared || !!cached || entry.audioReady === true || !preview;
        patch({});
      }
      if (entry.preparationError && activeRecorded.current) {
        patch({ phase: "blocked", audible: false, error: entry.preparationError.message, waitState: "production_blocked", waitMessage: entry.preparationError.message });
        return;
      }
      if (!activeRecorded.current) {
        if (withCue) betweenStories(token, () => speakTurn(token, 0));
        else {
          audioRef.current?.removeAttribute("src"); audioRef.current?.load();
          speakTurn(token, 0);
        }
        abandonRecording(previousRecording);
        return;
      }
      const startRecording = (url: string) => {
        if (controller.signal.aborted || token !== run.current) return;
        const audio = audioRef.current!;
        const objectURL = prepared?.objectURL;
        // Confirmed identity is sufficient to stream when bytes are still in
        // flight. No byte-body promise is part of native continuation.
        if (prepared && !objectURL) { ahead.current = null; abandonRecording(prepared); }
        patch({ recording: url });
        mediaTitle(entry.segment.title, entry.segment.hosts.map(host => host.name).join(" & "));
        const play = () => {
          if (token !== run.current) return;
          // Assignment precedes load and release. Never empty this persistent
          // element between a native ending event and its next source.
          audio.src = objectURL || url;
          audio.load();
          ahead.current = null;
          currentRecording.current = prepared && objectURL ? prepared : null;
          abandonRecording(previousRecording);
          if (prepared && objectURL) {
            prepared.audio.removeAttribute("src"); prepared.audio.load();
          }
          audio.playbackRate = stateRef.current.rate;
          audio.volume = stateRef.current.volume;
          audio.onloadedmetadata = () => {
            if (token === run.current) patch({ duration: Number.isFinite(audio.duration) ? audio.duration : stateRef.current.duration });
          };
          audio.ontimeupdate = () => {
            if (token === run.current) {
              finiteRef.current.telemetry?.timeupdate(audio.currentTime, audio.duration, !audio.seeking && !audio.paused);
              patch({ elapsed: audio.currentTime });
            }
          };
          audio.onplaying = () => {
            if (token === run.current && !audio.paused) { resumeRequested.current = false; patch({ phase: "playing", audible: true, error: "" }); warmRef.current(); }
          };
          audio.onwaiting = audio.onseeking = () => { if (token === run.current) patch({audible:false}); };
          audio.onstalled = () => { if (token === run.current && audio.readyState < 3) patch({audible:false}); };
          audio.onseeked = () => { if (token === run.current) patch({audible:!audio.paused && !audio.ended && audio.readyState >= 3}); };
          audio.onpause = () => {
            if (token === run.current && !audio.ended) {
              resumeRequested.current = false;
              // Native pause can arrive without a recent timeupdate in iOS.
              patch({ phase: "paused", audible:false, elapsed: audio.currentTime });
              clearWarm();
            }
          };
          audio.onended = () => finishRef.current(token);
          const playback = recordingPlayback(audio, {
            current: () => token === run.current && !sponsor.current,
            buffering: () => { if (token === run.current) patch({ audible: false }); },
            blocked: () => {
              if (token === run.current) { resumeRequested.current = false; patch({ phase: "paused", audible: false, error: "Recording ready. Press play to listen." }); clearWarm(); }
            },
            failed: error => fail(token, error),
            report: (kind, error, code) => finiteRef.current.telemetry?.failure(kind, error, code),
          });
          recordedPlayback.current = playback;
          if (Number.isFinite(audio.duration)) patch({duration:audio.duration});
          // play() calls the native method immediately; its settlement never
          // gates the source change or schedules the next story.
          void playback.play();
          if ((withCue || prepared && availabilityFresh) && continuous.current) {
            const rejected = (error: unknown) => {
              if (controller.signal.aborted || token !== run.current) return;
              if (continuationRejected(error)) fail(token, error);
              // A transport outage is not an explicit rejection of confirmed bytes.
            };
            void finiteRef.current.validateContinuation?.(controller.signal, entry).catch(rejected);
            // Current-story admission shares recording/validation ownership:
            // Pause retains its retries; replacement or Stop cancels them.
            // Only speculative successor preparation belongs to clearWarm().
            void finiteRef.current.acceptContinuation?.(controller.signal, entry).catch(rejected);
            // onplaying already refreshes selection through prepareAhead; do
            // not fork another selection read alongside that existing path.
          }
        };
        if (withCue) betweenStories(token, play);
        else play();
      };
      if (prepared?.url && !prepared.controller.signal.aborted) {
        startRecording(prepared.url);
      } else {
        const result = prepared ? await prepared.serverReady : { url: cached || await prepareAudio(recordingPath(entry, transition), controller.signal) };
        if ("error" in result && result.error !== undefined) throw result.error;
        startRecording(result.url!);
      }
    } catch (error) {
      fail(token, error);
    }
  };
  startRef.current = start;
  finishRef.current = (token) => {
    if (token !== run.current) return;
    if (occurrence.current?.completed) return;
    endPlay("completed");
    patch({audible:false, ...(activeRecorded.current && audioRef.current ? { elapsed: audioRef.current.currentTime } : {})});
    const current = stateRef.current;
    if (!current.transition && current.entry) {
      if (occurrence.current) occurrence.current.completed = true;
      if (continuous.current) {
        const entry = current.entry;
        const key = playedSequence.current++;
        setPlayed(previous => [...previous, {entry, key}].slice(-40));
        breakProgress.current.completed++;
      }
      if (occurrence.current) finiteRef.current.complete(current.entry, occurrence.current.id);
    }
    if (continuous.current) { void boundaryRef.current(true, !current.transition); return; }
    // A standalone library story stops after its own recording.
    patch({ phase: "idle", audible:false, elapsed: current.duration, transition: false });
  };

  useEffect(() => {
    audioRef.current = new Audio();
    audioRef.current.preload = "metadata";
    const timer = window.setInterval(() => {
      if (
        activeRecorded.current ||
        stateRef.current.phase !== "playing" ||
        !speechTime.current.started
      )
        return;
      patch({
        elapsed:
          speechTime.current.accumulated +
          (performance.now() - speechTime.current.started) / 1000,
      });
      finiteRef.current.telemetry?.timeupdate(stateRef.current.elapsed, 0);
    }, 350);
    // Warm browser voice discovery; availability is confirmed when playback begins.
    if ("speechSynthesis" in window) window.speechSynthesis.getVoices();
    return () => {
      window.clearInterval(timer);
      cancel();
      sponsorBuffer.current.dispose();
      googleSetup.current?.abort(); googleAds.current?.session.destroy();
      audioRef.current = null;
    };
  }, []);
  useEffect(() => { warmRef.current(); }, [finite.selection]);
  useEffect(() => { syncSponsorBuffer(); }, [state.phase, state.adBreak]);
  useEffect(() => {
    const pagehide = () => {
      if (sponsor.current) {
        if (audioRef.current) sponsor.current.play.observe(audioRef.current);
        sponsor.current.play.finish(false, true);
        stop();
      }
    };
    window.addEventListener("pagehide", pagehide);
    return () => window.removeEventListener("pagehide", pagehide);
  }, []);
  useEffect(() => {
    if (sponsor.current) return;
    if (transitionStyle !== "host") { abandonRecording(hostAhead.current); hostAhead.current = null; }
    warmRef.current();
  }, [transitionStyle]);

  const load = (
    entries: Entry[],
    autoplay = false,
    index = 0,
    linked = true,
    preservePlayed = false,
    playPressedAt?: number,
  ) => {
    const next = entries[index], previous = stateRef.current.entry;
    const stationID = (value: Entry | null | undefined) => (value?.coverage || value?.item?.coverage)?.station_id || value?.segment.channel_id;
    endPlay(!next || stationID(next) !== stationID(previous) ? "station_changed" : "unknown");
    cancel();
    if (!preservePlayed) { setPlayed([]); breakProgress.current = { completed: 0, baseline: finiteRef.current.editorialMillis?.() || 0 }; }
    queueRef.current = entries;
    setQueue(entries);
    continuous.current = linked;
    occurrence.current = null;
    const entry = entries[index] || null;
    patch({
      entry,
      index,
      phase: "idle",
      audible:false,
      elapsed: 0,
      duration: entry?.segment.estimated_seconds || 0,
      transition: false,
      boundary: null,
      nextEdition: false,
      turn: -1,
      speechChar: null,
      error: "",
      waitState: null,
      waitMessage: "",
      adBreak: null,
      recording: "",
    });
    if (autoplay && entry) void start(index, false, false, true, false, playPressedAt ?? performance.now());
  };
  const initializeAds = () => { try { googleAds.current?.session.initialize(); } catch { googleAds.current?.session.destroy(); googleAds.current = null; } };
  const initializePlayback = (telemetryPressedAt?: number) => {
    const pressedAt = performance.now();
    finiteRef.current.telemetry?.request(telemetryPressedAt ?? pressedAt);
    initializeAds();
    if (audioRef.current) unlockStoryAudio(audioRef.current);
    return pressedAt;
  };
  const configureAds = async (config: GoogleAdConfig | null) => {
    const key = config?.audio_enabled ? JSON.stringify(config) : "";
    if (key && googleAds.current?.config === key) return;
    googleSetup.current?.abort(); googleAds.current?.session.destroy(); googleAds.current = null;
    if (!key) return;
    const controller = new AbortController(); googleSetup.current = controller;
    const authority = accountAuthority();
    const abort = () => { controller.abort(); googleAds.current?.session.destroy(); googleAds.current = null; };
    authority.signal.addEventListener("abort", abort, { once: true });
    controller.signal.addEventListener("abort", () => authority.signal.removeEventListener("abort", abort), { once: true });
    try { const session = await prepareGoogleAudio(controller.signal); if (controller.signal.aborted) session.destroy(); else googleAds.current = { session, config: key }; } catch { /* Missing SDK never interrupts editorial playback. */ }
  };
  const toggle = () => {
    initializeAds();
    const current = stateRef.current;
    if (sponsor.current && audioRef.current) {
      const audio = audioRef.current, active = sponsor.current;
      if (current.phase === "playing" || resumeRequested.current) {
        active.play.observe(audio);
        audio.pause();
        resumeRequested.current = false;
        patch({ phase: "paused", audible: false });
      } else {
        resumeRequested.current = true;
        void audio.play().catch(() => {
          if (sponsor.current === active && audio.paused) { resumeRequested.current = false; patch({ phase: "paused", audible: false }); }
        });
      }
      return;
    }
    if (sponsorResume.current) {
      const continuation = sponsorResume.current; sponsorResume.current = null;
      initializePlayback(); continuation();
      return;
    }
    // Native play may still be pending after the active recording is installed.
    // Pause retains that story's media and admission, just as after playing.
    const pendingRecording = current.phase === "preparing" && !!recordedPlayback.current;
    if (!pendingRecording && (current.phase === "preparing" || current.phase === "waiting")) {
      endPlay("paused");
      cancel();
      patch({ phase: "paused", audible:false, transition:false, boundary:null, adBreak: null });
      return;
    }
    if (current.phase === "playing" || resumeRequested.current || pendingRecording) {
      endPlay("paused");
      resumeRequested.current = false;
      // The persistent element can still own a cue during device preview.
      audioRef.current?.pause();
      if (activeRecorded.current) {
        recordedPlayback.current?.pause();
        audioRef.current?.pause();
        patch({ phase: "paused", audible: false }); clearWarm();
      }
      else {
        window.speechSynthesis.pause();
        if (speechTime.current.started)
          speechTime.current.accumulated +=
            (performance.now() - speechTime.current.started) / 1000;
        speechTime.current.started = 0;
        patch({ phase: "paused", audible:false });
        clearWarm();
      }
      return;
    }
    finiteRef.current.observe?.({ ...current, station: continuous.current, wait: { kind: "play", at: performance.now() } });
    finiteRef.current.telemetry?.request();
    if (current.phase === "paused") {
      if (continuous.current && current.nextEdition) { initializePlayback(); void boundaryRef.current(); return; }
      if (activeRecorded.current && !audioRef.current?.src) { initializePlayback(); void start(current.index, current.transition, false, false); return; }
      if (activeRecorded.current) {
        // Reserve resume separately from preparation: Pause must retain this
        // recording and position while native play/playing is still pending.
        resumeRequested.current = true;
        void recordedPlayback.current?.play();
      } else {
        initializePlayback();
        if (speechRestart.current) {
          speechRestart.current = false;
          speakTurn(
            run.current,
            speechPos.current.turn,
            speechPos.current.char,
          );
        } else {
          speechTime.current.started = performance.now();
          window.speechSynthesis.resume();
          patch({ phase: "playing", audible:true, error: "" });
        }
      }
      return;
    }
    if (current.phase === "blocked" && current.entry?.preparationError) {
      current.entry.preparationError = undefined;
    }
    initializePlayback();
    if (continuous.current && current.nextEdition) void boundaryRef.current();
    else void start(current.index, current.transition, false, false);
  };
  // System actions are commands against live state, independent of React's
  // last render. A repeated pause/play must never invert the requested state.
  const pause = () => {
    if (resumeRequested.current || ["playing", "preparing", "waiting"].includes(stateRef.current.phase)) toggle();
  };
  const play = () => {
    if (!resumeRequested.current && !["playing", "preparing", "waiting"].includes(stateRef.current.phase)) {
      toggle();
    }
  };
  const passCurrent = () => {
    if (continuous.current && stateRef.current.entry && !occurrence.current?.completed) finiteRef.current.pass(stateRef.current.entry);
  };
  const jump = (index: number) => {
    if (stateRef.current.adBreak) return;
    if (index >= 0 && index < queueRef.current.length) { endPlay("unknown"); passCurrent(); void start(index); }
  };
  const replay = (entry: Entry) => {
    if (stateRef.current.adBreak) return;
    endPlay("unknown");
    passCurrent();
    const next = queueRef.current.slice(stateRef.current.index + (stateRef.current.nextEdition ? 1 : 0));
    if (next[0]?.segment.id === entry.segment.id) next.shift();
    queueRef.current = [entry, ...next];
    setQueue(queueRef.current);
    void start(0);
  };
  const seek = (seconds: number) => {
    const audio = audioRef.current;
    if (activeRecorded.current && !stateRef.current.transition && !stateRef.current.adBreak && audio?.src && Number.isFinite(audio.duration)) {
      audio.currentTime = Math.max(0, Math.min(seconds, audio.duration));
      recordedPlayback.current?.seek(audio.currentTime);
      patch({ elapsed: audio.currentTime });
    }
  };
  const setting = (key: "rate" | "volume", value: number) => {
    patch({ [key]: value });
    if (key === "volume") { cue.current?.setVolume(value); googleAds.current?.session.setVolume(value); }
    if (key === "rate") cue.current?.setRate(value);
    if (sponsor.current) {
      if (audioRef.current) { audioRef.current.playbackRate = 1; audioRef.current.volume = stateRef.current.volume; }
      return;
    }
    if (stateRef.current.transition) return;
    if (activeRecorded.current) {
      if (audioRef.current) {
        audioRef.current.playbackRate = stateRef.current.rate;
        audioRef.current.volume = stateRef.current.volume;
      }
      return;
    }
    if (stateRef.current.adBreak || stateRef.current.nextEdition) return;
    if (stateRef.current.phase === "paused") {
      run.current++;
      window.speechSynthesis.cancel();
      speechRestart.current = true;
      return;
    }
    if (stateRef.current.phase === "playing") {
      run.current++;
      window.speechSynthesis.cancel();
      if (speechTime.current.started)
        speechTime.current.accumulated +=
          (performance.now() - speechTime.current.started) / 1000;
      speechTime.current.started = 0;
      patch({audible:false});
      speakTurn(run.current, speechPos.current.turn, speechPos.current.char);
    }
  };
  const successor = queue[state.index + 1], selected = finite.selection?.selected;
  const retainedSuccessor = continuous.current && selected && successor?.coverage?.coverage_id === selected.coverage_id
    && successor?.coverage?.publication_id === selected.publication_id && successor?.segment.id === selected.segment_id;
  // A successful prepare can precede the next selection poll. Reconcile only
  // the unpublished projection for display. Confirmed continuation uses that
  // exact snapshot; access is revalidated alongside the continued playback.
  const completedPreparation = continuous.current && selected && !selected.script_ready && !selected.publication_id && !selected.segment_id
    && successor?.coverage?.coverage_id === selected.coverage_id && successor?.segment.story_id === selected.story_id
    && successor?.coverage?.publication_id && !successor.preparationError;
  const displayedSelection = completedPreparation ? { ...selected, script_ready: true, audio_ready: successor.audioReady === true } : selected;
  const pendingSuccessor = continuous.current && selected && finite.selection?.state !== "production_blocked"
    && selected.coverage_id !== (state.entry?.coverage || state.entry?.item?.coverage)?.coverage_id
    && (state.nextEdition && state.phase === "preparing" || !retainedSuccessor && state.phase === "playing");
  return {
    ...state,
    queue,
    played,
    load,
    toggle,
    play,
    pause,
    jump,
    replay,
    seek,
    setRate: (value: number) => setting("rate", value),
    setVolume: (value: number) => setting("volume", value),
    recorded: occurrence.current ? activeRecorded.current : recorded,
    // A display poll can replace the prepared successor or its publication.
    // Only preview the retained entry while it is still the actual selection.
    nextEntry: retainedSuccessor ? successor : pendingSuccessor ? displayedSelection : null,
    boundaryPosition: () => cue.current?.position() || { seconds: 0, duration: 0, variant: null },
    turnPosition: () => speechTime.current.accumulated - speechTurnStart.current + (speechTime.current.started ? (performance.now() - speechTime.current.started) / 1000 : 0),
    /** Seconds into the current recording or spoken script, read fresh for each animation frame. */
    position: () => activeRecorded.current
      ? audioRef.current?.currentTime ?? 0
      : speechTime.current.accumulated + (speechTime.current.started ? (performance.now() - speechTime.current.started) / 1000 : 0),
    station: continuous.current,
    startStation: (playPressedAt?: number) => { const pressedAt = initializePlayback(playPressedAt); return boundaryRef.current(false, false, playPressedAt ?? pressedAt); },
    configureAds, initializePlayback,
    setAdPolicy: (value: ListenerAdPolicy | null) => { adPolicy.current = value; syncSponsorBuffer(); },
    continueAd: () => { if (stateRef.current.adBreak?.kind === "network") googleAds.current?.session.skip(); },
    continue: () => { if (stateRef.current.phase === "waiting" && continuous.current) boundaryRef.current(true); },
    skip: () => {
      if (!continuous.current || stateRef.current.adBreak) return;
      endPlay("skipped");
      const current = stateRef.current, audio = audioRef.current;
      if (current.entry && !current.transition && !current.adBreak && !current.nextEdition && !occurrence.current?.completed) {
        const position = activeRecorded.current ? audio?.currentTime || 0
          : speechTime.current.accumulated + (speechTime.current.started ? (performance.now() - speechTime.current.started) / 1000 : 0);
        const duration = activeRecorded.current && audio && Number.isFinite(audio.duration) && audio.duration > 0
          ? audio.duration : Math.max(current.entry.segment.estimated_seconds, position);
        // Capture before boundary cancellation unloads the current recording.
        finiteRef.current.observe?.({ ...current, station: true, skip: {
          segment_id: current.entry.segment.id,
          position_ms: Math.floor(Math.max(0, position) * 1000),
          duration_ms: Math.floor(Math.max(0, duration) * 1000),
        } });
      }
      passCurrent();
      void boundaryRef.current();
    },
    stop: () => stop(),
  };
}

export type Player = ReturnType<typeof usePlayer>;
