import { useEffect, useMemo, useRef, useState } from "react";
import { useGuestAdBreaks } from "@/hooks/use-guest-ad-breaks";
import type { StageFeed } from "@/hooks/use-stage-loop";
import { useVoiceMap } from "@/hooks/use-voice-map";
import type { ListenerAdPolicy } from "@/lib/advertising-api";
import type { NetworkAdState } from "@/lib/google-ads";
import { SponsorBuffer, SponsorPlay, type SponsorAdState } from "@/lib/sponsor-spots";
import type { PublicRecording, PublicStation } from "@/lib/public-listening";
import { stageStory } from "@/lib/stage-story";
import { mappedVoices, silence } from "@/lib/voice-levels";
import { usePlayTelemetry } from "@/hooks/use-play-telemetry";
import { resolvePlayerStyle, useLighterVisuals } from "@/lib/player-styles";
import type { PlayerStyle } from "@/lib/models";

/** A recording a guest can play, with its station's play order so playback can continue. */
export type GuestEntry = { recording: PublicRecording; station: PublicStation; queue: PublicRecording[] };
export type GuestStatus = "idle" | "waiting" | "playing" | "paused" | "failed" | "advertising";
const NO_NAMES = ["", ""] as const;
const guestMetadata = (title: string, artist: string) => {
  if ("mediaSession" in navigator && typeof MediaMetadata !== "undefined") navigator.mediaSession.metadata = new MediaMetadata({ title, artist, album: "Rill" });
};

/** One element plays public stories and sponsor reads. Only existing cached audio is requested. */
export function useGuestPlayer(adPolicy: ListenerAdPolicy | null, onAdvance?: (next: GuestEntry) => void, playerStyle?: (entry: GuestEntry) => PlayerStyle) {
  const audio = useRef<HTMLAudioElement>(null);
  const loaded = useRef("");
  const [entry, setEntry] = useState<GuestEntry | null>(null);
  const [status, setStatus] = useState<GuestStatus>("idle");
  const [ad, setAd] = useState<NetworkAdState | SponsorAdState | null>(null);
  const [time, setTime] = useState(0), [duration, setDuration] = useState(0);
  const attempt = useRef(0), adBreak = useRef<AbortController | null>(null), clock = useRef(0);
  const listening = useRef(false), currentEntry = useRef<GuestEntry | null>(null);
  const buffer = useRef(new SponsorBuffer(true));
  const sponsor = useRef<{ play: SponsorPlay; next: GuestEntry } | null>(null);
  const latestPolicy = useRef(adPolicy); latestPolicy.current = adPolicy;
  const lighterVisuals = useLighterVisuals();
  const telemetry = usePlayTelemetry(() => ({ session_id: "", player_style: resolvePlayerStyle(currentEntry.current && playerStyle ? playerStyle(currentEntry.current) : null, null), lighter_visuals: lighterVisuals }), true);
  const observeTelemetry = (audible: boolean) => {
    if (sponsor.current) return;
    const current = currentEntry.current, element = audio.current;
    telemetry.observe({ phase: audible ? "playing" : "waiting", audible, transition: false, station: true,
      entry: current ? { segment: { id: current.recording.id, channel_id: current.station.id } } : null,
      elapsed: element?.currentTime || 0, duration: Number.isFinite(element?.duration) ? element!.duration : current?.recording.duration_seconds || 0 });
  };
  const ads = useGuestAdBreaks(adPolicy);
  const updateBuffer = () => {
    // A playing (or paused) spot owns this URL until the main element detaches it.
    if (!sponsor.current) buffer.current.update(latestPolicy.current?.sponsor_spots ?? [], listening.current && !!latestPolicy.current?.enabled && !latestPolicy.current.ad_free);
  };
  const finishSponsor = (completed: boolean, keepalive = false) => {
    const current = sponsor.current;
    if (!current) return;
    sponsor.current = null; current.play.finish(completed, keepalive);
    buffer.current.played(current.play.spot);
    if (completed) ads.completed();
  };
  const failedPlayback = (current: number, error?: unknown) => {
    if (attempt.current === current) {
      if (error instanceof DOMException && error.name === "NotAllowedError") telemetry.failure("autoplay_blocked", error);
      telemetry.failed(error); setStatus("failed");
    }
  };
  const interrupt = () => { attempt.current++; adBreak.current?.abort(); adBreak.current = null; setAd(null); };
  const start = (next: GuestEntry, sponsorCompleted = false) => {
    const element = audio.current;
    if (!element) return;
    const previousTime = element.currentTime, previousDuration = element.duration;
    // Continuation contract: a story's ended starts its buffered sponsor, and the sponsor's ended
    // starts the held story, in this same call stack. No network, await or teardown may precede play().
    const changed = loaded.current !== next.recording.audio_url || !!element.error || !!sponsor.current;
    if (changed) element.src = next.recording.audio_url;
    const playing = element.play();
    guestMetadata(next.recording.title, next.station.name);
    if (sponsor.current) finishSponsor(sponsorCompleted);
    else if (currentEntry.current) telemetry.end(currentEntry.current.station.id !== next.station.id ? "station_changed" : "unknown", previousTime, previousDuration);
    loaded.current = next.recording.audio_url;
    telemetry.request(); currentEntry.current = next;
    interrupt(); listening.current = true;
    const current = attempt.current;
    if (changed) { clock.current = 0; setTime(0); setDuration(next.recording.duration_seconds); }
    setEntry(next); setStatus("waiting"); observeTelemetry(false); updateBuffer();
    void playing.catch(error => failedPlayback(current, error));
  };
  const startSponsor = (next: GuestEntry) => {
    const ready = buffer.current.ready(), element = audio.current;
    if (!ready || !element) return false;
    const play = new SponsorPlay(ready.spot, undefined, true);
    sponsor.current = { play, next };
    element.playbackRate = 1; element.src = ready.objectURL;
    const playing = element.play();
    guestMetadata("Advertisement", ready.spot.sponsor);
    interrupt(); loaded.current = ready.objectURL;
    const current = attempt.current;
    setEntry(next); setTime(0); setDuration(ready.spot.duration_seconds); setStatus("advertising");
    setAd({ kind: "sponsor", label: "Advertisement", sponsor: ready.spot.sponsor, started: true, skippable: false });
    play.start();
    void playing.catch(() => {
      // Pause can reject an unsettled native play. Retain this spot rather
      // than treating that interruption as permission to skip it.
      if (attempt.current === current && sponsor.current?.play === play && element.paused) {
        listening.current = false; setStatus("paused");
      }
    });
    return true;
  };
  const advance = (next: GuestEntry) => {
    if (!ads.due()) { start(next); onAdvance?.(next); return; }
    if (!ads.googleReady()) {
      if (!startSponsor(next)) { start(next); onAdvance?.(next); }
      return;
    }
    interrupt(); listening.current = true;
    const current = attempt.current, controller = new AbortController(); adBreak.current = controller;
    currentEntry.current = next;
    setEntry(next); setTime(0); setDuration(next.recording.duration_seconds); setStatus("advertising");
    setAd({ kind: "network", label: "Advertisement", started: false, skippable: false });
    void ads.play(audio.current?.volume ?? 1, controller.signal, value => { if (attempt.current === current) setAd(value); }).then(result => {
      if (attempt.current !== current) return;
      adBreak.current = null;
      // A phone locked during Google cannot start a fresh asynchronous sponsor
      // handoff. Continue through the existing Google path and retain cadence.
      if (!document.hidden && ["no_fill", "error", "timeout"].includes(result) && startSponsor(next)) return;
      start(next); onAdvance?.(next);
    });
  };
  const toggle = (next: GuestEntry) => {
    ads.initialize();
    const element = audio.current;
    if (sponsor.current && element) {
      // Story choices cannot skip a sponsor. A station replacement ends the occurrence.
      if (sponsor.current.next.station.id !== next.station.id) { start(next); return; }
      if (sponsor.current.next.recording.id !== next.recording.id) return;
      if (element.paused) {
        listening.current = true; setStatus("advertising");
        const active = sponsor.current;
        void element.play().catch(() => {
          if (sponsor.current === active && element.paused) { listening.current = false; setStatus("paused"); }
        });
      } else {
        listening.current = false; element.pause(); sponsor.current.play.observe(element); setStatus("paused");
      }
      return;
    }
    if (currentEntry.current?.recording.id === next.recording.id && (adBreak.current || element && !element.paused)) {
      telemetry.end("paused", element?.currentTime, element?.duration);
      interrupt(); listening.current = false; element?.pause(); setStatus("paused"); updateBuffer(); return;
    }
    start(next);
  };
  const seek = (seconds: number) => {
    const element = audio.current;
    if (!element || sponsor.current || adBreak.current) return;
    element.currentTime = seconds; clock.current = seconds; setTime(seconds);
  };
  const stop = (keepalive = false, element = audio.current) => {
    if (sponsor.current && element) sponsor.current.play.observe(element);
    else telemetry.end("stopped", element?.currentTime, element?.duration);
    attempt.current++; listening.current = false; adBreak.current?.abort(); adBreak.current = null;
    element?.pause(); element?.removeAttribute("src"); element?.load();
    finishSponsor(false, keepalive); buffer.current.dispose(); loaded.current = "";
    setAd(null); setStatus("idle"); setTime(0);
    if ("mediaSession" in navigator) navigator.mediaSession.metadata = null;
  };
  useEffect(updateBuffer, [adPolicy, status]);
  useEffect(() => {
    // React clears the ref before passive unmount cleanup. Retain the owned
    // native element so account/route departure still pauses and detaches it.
    const ownedAudio = audio.current;
    const pagehide = () => stop(true, ownedAudio);
    window.addEventListener("pagehide", pagehide);
    return () => { window.removeEventListener("pagehide", pagehide); stop(true, ownedAudio); };
  }, []);
  useEffect(() => {
    if (!("mediaSession" in navigator)) return;
    const session = navigator.mediaSession;
    if (status === "idle" || status === "failed") session.metadata = null;
    else if (entry) guestMetadata(ad?.kind === "sponsor" ? "Advertisement" : entry.recording.title, ad?.kind === "sponsor" ? ad.sponsor : entry.station.name);
    session.playbackState = status === "idle" || status === "failed" ? "none" : status === "paused" ? "paused" : "playing";
    const handlers: Partial<Record<MediaSessionAction, MediaSessionActionHandler>> = {
      play: () => { const live = sponsor.current?.next ?? currentEntry.current; if (live && audio.current?.paused) toggle(live); },
      pause: () => { const live = sponsor.current?.next ?? currentEntry.current; if (live && audio.current && (adBreak.current || !audio.current.paused)) toggle(live); },
      nexttrack: () => { /* Guests choose a story on screen; sponsor reads cannot be skipped. */ },
      seekto: event => { if (event.seekTime !== undefined) seek(event.seekTime); },
      seekforward: event => seek((audio.current?.currentTime ?? 0) + (event.seekOffset ?? 10)),
      seekbackward: event => seek((audio.current?.currentTime ?? 0) - (event.seekOffset ?? 10)),
      stop: () => stop(),
    };
    for (const [action, handler] of Object.entries(handlers)) try { session.setActionHandler(action as MediaSessionAction, handler!); } catch { /* Optional platform action. */ }
    return () => { for (const action of Object.keys(handlers)) try { session.setActionHandler(action as MediaSessionAction, null); } catch { /* Optional platform action. */ } };
  }, [entry, ad, status]);
  const element = <audio ref={audio} preload="none"
    onPlaying={event => { if (!listening.current || event.currentTarget.paused) return; if (sponsor.current) { sponsor.current.play.observe(event.currentTarget); setStatus("advertising"); } else if (!adBreak.current) { observeTelemetry(true); setStatus("playing"); } }}
    onPause={event => {
      if (!listening.current) return;
      if (sponsor.current) {
        sponsor.current.play.observe(event.currentTarget);
        if (event.currentTarget.paused && !event.currentTarget.ended) { listening.current = false; setStatus("paused"); }
        return;
      }
      if (event.currentTarget.paused && !event.currentTarget.ended && !event.currentTarget.error && !adBreak.current) { telemetry.end("paused", event.currentTarget.currentTime, event.currentTarget.duration); setStatus("paused"); }
    }}
    onWaiting={event => { if (!listening.current) return; if (sponsor.current) sponsor.current.play.observe(event.currentTarget); else if (!adBreak.current) { observeTelemetry(false); setStatus("waiting"); } }}
    onSeeking={event => { if (sponsor.current) sponsor.current.play.observe(event.currentTarget); else observeTelemetry(false); }}
    onSeeked={event => { if (sponsor.current) sponsor.current.play.observe(event.currentTarget); else observeTelemetry(!event.currentTarget.paused && !event.currentTarget.ended && event.currentTarget.readyState >= 3); }}
    onError={event => {
      if (!listening.current && !sponsor.current) return;
      const current = sponsor.current;
      if (current) {
        if (listening.current) { start(current.next); onAdvance?.(current.next); }
        else {
          event.currentTarget.removeAttribute("src"); event.currentTarget.load(); loaded.current = "";
          finishSponsor(false); currentEntry.current = current.next;
          clock.current = 0; setTime(0); setDuration(current.next.recording.duration_seconds);
          setAd(null); setStatus("paused");
        }
        return;
      }
      if (adBreak.current) return;
      telemetry.failure("media_error", event.currentTarget.error, String(event.currentTarget.error?.code)); failedPlayback(attempt.current, event.currentTarget.error);
    }}
    onLoadedMetadata={event => { if (Number.isFinite(event.currentTarget.duration)) setDuration(event.currentTarget.duration); }}
    onTimeUpdate={event => {
      const { currentTime } = event.currentTarget;
      if (sponsor.current) { sponsor.current.play.observe(event.currentTarget); setTime(currentTime); return; }
      if (adBreak.current) return;
      telemetry.timeupdate(currentTime, event.currentTarget.duration, !event.currentTarget.seeking && !event.currentTarget.paused);
      const step = currentTime - clock.current; clock.current = currentTime;
      if (!event.currentTarget.paused && !event.currentTarget.seeking && step > 0 && step < 1.5) ads.listened(step * 1000);
      setTime(currentTime);
    }}
    onEnded={() => {
      const current = sponsor.current;
      if (current) {
        if (listening.current) { start(current.next, true); onAdvance?.(current.next); }
        return;
      }
      if (adBreak.current) return;
      telemetry.end("completed", audio.current?.currentTime, audio.current?.duration);
      if (!listening.current) return;
      ads.finished();
      const selected = currentEntry.current, queue = selected?.queue ?? [], index = queue.findIndex(item => item.id === selected?.recording.id);
      const following = index >= 0 ? queue[index + 1] : undefined;
      if (selected && following) advance({ ...selected, recording: following });
      else { listening.current = false; setStatus("idle"); updateBuffer(); }
    }} />;
  const position = () => audio.current?.currentTime ?? 0;
  const progress = duration > 0 ? Math.min(1, time / duration) : 0;
  const busy = status === "playing" || status === "waiting" || status === "advertising";
  return { element, entry, status, busy, ad, time, duration, progress, toggle, seek, stop, skipAd: ads.skip, position };
}

/** The stage of the recording on air: its measured turns and loudness at the audio's own clock.
 * Until its voice map arrives, or when it has none, the stage keeps the sample rhythm. */
export function useRecordingFeed(recording: PublicRecording | undefined, audible: boolean, position: () => number): StageFeed | undefined {
  const map = useVoiceMap(recording?.audio_url ?? "");
  const story = useMemo(() => recording && map?.levels.length
    ? stageStory({ id: recording.id, turns: recording.transcript }, recording.hosts.map(host => host.id), map, recording.duration_seconds)
    : null, [recording, map]);
  if (!recording || !map || !story) return undefined;
  const hosts = recording.hosts.map(host => host.id);
  return { phase: "playing", story, hosts: NO_NAMES, position, sample: () => audible ? mappedVoices(map, hosts, position()) : silence, boundary: () => null };
}
