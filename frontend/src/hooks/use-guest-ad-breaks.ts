import { useEffect, useRef } from "react";
import { adBreakDue, eligibleGoogleAds, type ListenerAdPolicy } from "@/lib/advertising-api";
import { prepareGoogleAudio, type AdResult, type GoogleAudioAds, type NetworkAdState } from "@/lib/google-ads";

const audioTag = (policy: ListenerAdPolicy | null) => {
  const google = eligibleGoogleAds(policy);
  return google?.audio_enabled ? google.audio_tag_url : "";
};

/** Shared sponsor/Google cadence between a guest's stories, at their policy's interval.
 * The SDK loads only while audio ads are enabled, and its container initializes on the guest's own Play gesture. */
export function useGuestAdBreaks(policy: ListenerAdPolicy | null) {
  const latest = useRef(policy);
  latest.current = policy;
  const session = useRef<GoogleAudioAds | null>(null);
  // Listening since the last break that actually played; unavailable inventory keeps the progress.
  const heard = useRef({ millis: 0, stories: 0 });
  const enabled = !!audioTag(policy);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void prepareGoogleAudio(controller.signal).then(
      value => { if (controller.signal.aborted) value.destroy(); else session.current = value; },
      () => { /* A missing SDK never interrupts listening. */ });
    return () => { controller.abort(); session.current?.destroy(); session.current = null; };
  }, [enabled]);
  return {
    /** Call synchronously from the guest's Play gesture. */
    initialize: () => session.current?.initialize(),
    listened: (millis: number) => { heard.current.millis += millis; },
    finished: () => { heard.current.stories++; },
    due: () => !!latest.current && adBreakDue(latest.current, heard.current.millis, heard.current.stories),
    googleReady: () => !document.hidden && !!audioTag(latest.current) && !!session.current?.ready(),
    completed: () => { heard.current = { millis: 0, stories: 0 }; },
    play: async (volume: number, signal: AbortSignal, update: (value: NetworkAdState) => void): Promise<AdResult> => {
      const ads = session.current, tag = audioTag(latest.current);
      if (!ads || !tag) return "canceled";
      const result = await ads.play(tag, volume, signal, update);
      if (result === "completed" || result === "skipped") heard.current = { millis: 0, stories: 0 };
      return result;
    },
    skip: () => session.current?.skip(),
  };
}
