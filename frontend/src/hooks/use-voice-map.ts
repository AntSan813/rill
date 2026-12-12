import { useEffect, useState } from "react";
import { loadVoiceMap, voiceMapPath } from "@/lib/voice-map";
import type { VoiceMap } from "@/lib/voice-levels";

/** The measured voice map of the recording now loaded, once it arrives.
 * Recordings without one (device speech, transitions) stay null. */
export function useVoiceMap(recording: string): VoiceMap | null {
  const [loaded, setLoaded] = useState<{ recording: string; map: VoiceMap } | null>(null);
  useEffect(() => {
    const path = recording ? voiceMapPath(recording) : null;
    if (!path) return;
    let current = true;
    loadVoiceMap(path).then(map => { if (current) setLoaded({ recording, map }); }, () => {
      // Without a map, turns are estimated from the script.
    });
    return () => { current = false; };
  }, [recording]);
  return loaded?.recording === recording ? loaded.map : null;
}
