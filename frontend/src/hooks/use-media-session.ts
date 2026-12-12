import { useEffect, useRef } from "react";
import type { Player } from "@/hooks/use-player";
import { isListeningActive } from "@/lib/player-phase";
import { withTelemetryControl } from "@/lib/play-telemetry";

export function useMediaSession(player: Player) {
  const controls = useRef({ player }); controls.current = { player };
  useEffect(() => {
    if (!("mediaSession" in navigator)) return;
    const handlers: Partial<Record<MediaSessionAction, MediaSessionActionHandler>> = {
      play: () => controls.current.player.play(),
      pause: () => controls.current.player.pause(),
      nexttrack: () => controls.current.player.skip(),
      previoustrack: () => { const player = controls.current.player; player.jump(player.index - 1); },
      seekto: details => { if (details.seekTime !== undefined) controls.current.player.seek(details.seekTime); },
      seekbackward: details => { const player = controls.current.player; player.seek(player.position() - (details.seekOffset ?? 10)); },
      seekforward: details => { const player = controls.current.player; player.seek(player.position() + (details.seekOffset ?? 10)); },
      stop: () => controls.current.player.stop(),
    };
    const registered: MediaSessionAction[] = [];
    for (const [action, handler] of Object.entries(handlers)) {
      try {
        navigator.mediaSession.setActionHandler(action as MediaSessionAction, details => withTelemetryControl("lock_screen", () => handler!(details)));
        registered.push(action as MediaSessionAction);
      } catch { /* Browsers support different subsets of the system controls. */ }
    }
    return () => { for (const action of registered) navigator.mediaSession.setActionHandler(action, null); };
  }, []);
  useEffect(() => {
    if ("mediaSession" in navigator) navigator.mediaSession.playbackState = isListeningActive(player.phase) ? "playing" : player.phase === "paused" ? "paused" : "none";
  }, [player.phase]);
}
