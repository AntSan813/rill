import { useRef } from "react";
import type { Player } from "@/hooks/use-player";
import { useVoiceMap } from "@/hooks/use-voice-map";
import type { Host } from "@/lib/api";
import { estimatedTurns, hostSlot, mappedVoices, rhythmVoices, silence, speakerAt, type VoiceFrame } from "@/lib/voice-levels";

/** Reads who is speaking and how loudly, fresh for every animation frame.
 * Recorded stories follow their measured voice map; device speech,
 * transitions and a map still loading get a speech-like rhythm on the host
 * whose turn it is. */
export function useVoiceSampler(player: Player, hosts: Host[]): () => VoiceFrame {
  const map = useVoiceMap(player.recording);
  const latest = useRef({ player, hosts, map });
  latest.current = { player, hosts, map };
  const sample = useRef(() => {
    const { player, hosts, map } = latest.current;
    if (player.transition && player.boundary) {
      const gap = player.boundaryPosition();
      return rhythmVoices(gap.variant === null ? null : gap.variant % hosts.length as 0 | 1, gap.seconds);
    }
    if (player.phase !== "playing" || !player.audible || player.adBreak) return silence;
    const ids = hosts.map(host => host.id), seconds = player.position();
    if (map) return mappedVoices(map, ids, seconds);
    const turns = player.transition ? player.entry?.item?.bridge_after || [] : player.entry?.segment.turns || [];
    // Device speech knows its turn exactly; a recording without a map estimates it.
    const speaking = player.turn >= 0
      ? hostSlot(ids, turns[player.turn]?.host_id)
      : speakerAt(estimatedTurns(turns, player.duration), ids, seconds);
    return rhythmVoices(speaking, seconds);
  });
  return sample.current;
}
