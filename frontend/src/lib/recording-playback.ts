import { transientRetryDelay, waitForRetry } from "@/lib/transient-retry";

type PlaybackCallbacks = {
  current: () => boolean;
  buffering: () => void;
  blocked: () => void;
  failed: (error: unknown) => void;
  report?: (kind: "media_error" | "autoplay_blocked" | "recording_retry_exhausted", error?: unknown, code?: string) => void;
};

// Reload only the exact server recording already selected. This never prepares
// speech, replaces an occurrence or retries decoding/unsupported-source errors.
export function recordingPlayback(audio: HTMLAudioElement, callbacks: PlaybackCallbacks) {
  let canceled = false, requested = false, restoring = false, retries = 0, playGeneration = 0;
  let retry: AbortController | null = null;
  let resumeAt: number | null = null;
  const current = () => !canceled && callbacks.current();
  const networkError = () => audio.error?.code === 2 && /^https?:/.test(audio.src);
  const unavailable = () => callbacks.failed(new Error("This recording could not be played. Please try again."));

  const recover = () => {
    if (!current() || !requested || !networkError()) return false;
    if (retry) return true;
    if (retries >= 3) { callbacks.report?.("recording_retry_exhausted", audio.error, "network"); return false; }
    resumeAt = Math.max(resumeAt || 0, Number.isFinite(audio.currentTime) ? audio.currentTime : 0);
    callbacks.buffering();
    const controller = new AbortController(); retry = controller;
    void waitForRetry(controller.signal, transientRetryDelay(retries++)).then(() => {
      if (!current() || !requested || retry !== controller) return;
      retry = null;
      // load clears MediaError and starts a fresh request for the same URL.
      // Metadata restores the position before playback becomes audible again.
      restoring = true;
      // Native load resets playbackRate to defaultPlaybackRate. Read the latest
      // listener choice here so speed changes during backoff also survive.
      const playbackRate = audio.playbackRate;
      audio.load();
      audio.playbackRate = playbackRate;
      void play();
    }).catch(error => { if (!controller.signal.aborted && current()) callbacks.failed(error); });
    return true;
  };
  const onError = () => {
    if (current() && requested) {
      callbacks.report?.("media_error", audio.error, String(audio.error?.code));
      if (!recover()) unavailable();
    }
  };
  const onMetadata = () => {
    if (!current() || !restoring || resumeAt === null) return;
    audio.currentTime = Math.min(resumeAt, Number.isFinite(audio.duration) ? audio.duration : resumeAt);
    resumeAt = null; restoring = false;
  };
  const play = async () => {
    if (!current()) return;
    requested = true;
    const generation = ++playGeneration;
    try { await audio.play(); }
    catch (error) {
      if (!current() || !requested || generation !== playGeneration || retry) return;
      if (recover()) return;
      if (error instanceof DOMException && error.name === "NotAllowedError") { callbacks.report?.("autoplay_blocked", error); requested = false; callbacks.blocked(); }
      else callbacks.failed(error);
    }
  };
  const pause = () => {
    requested = false; playGeneration++;
    retry?.abort(); retry = null;
    audio.pause();
  };
  audio.addEventListener("error", onError);
  audio.addEventListener("loadedmetadata", onMetadata);
  return {
    play,
    pause,
    seek: (seconds: number) => { if (resumeAt !== null) resumeAt = seconds; },
    cancel: (pauseMedia = true) => {
      canceled = true;
      if (pauseMedia) pause();
      else { requested = false; playGeneration++; retry?.abort(); retry = null; }
      audio.removeEventListener("error", onError);
      audio.removeEventListener("loadedmetadata", onMetadata);
    },
  };
}
