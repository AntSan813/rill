import { useEffect, useMemo, useRef, useState } from "react";
import type { Player } from "@/hooks/use-player";
import { useVoiceMap } from "@/hooks/use-voice-map";
import { captionWordAt, captionWords } from "@/lib/caption-timing";
import { estimatedTurns, turnAt } from "@/lib/voice-levels";

/** The word being spoken in the story on air: measured word timing for a recording,
 * real word boundaries for device speech. Shared by the live caption and Wire. */
export function useSpokenWord(player: Player) {
  const map = useVoiceMap(player.recording);
  const segment = player.entry!.segment;
  const spans = useMemo(() => map?.turns || estimatedTurns(segment.turns, player.duration), [map, segment, player.duration]);
  const words = useMemo(() => segment.turns.map((turn, index) => {
    const span = spans[index];
    return span ? captionWords(turn.text, player.recorded ? span : { ...span, start: 0, end: (span.end - span.start) / player.rate }, player.recorded ? map : null) : [];
  }), [segment, spans, map, player.recorded, player.rate]);
  const latest = useRef({ player, words, spans });
  latest.current = { player, words, spans };
  const [spoken, setSpoken] = useState({ turn: -1, word: -1 });
  useEffect(() => {
    let frame = 0;
    const tick = () => {
      const { player, words, spans } = latest.current;
      const seconds = player.recorded ? player.position() : player.turnPosition();
      let turn = player.recorded ? turnAt(spans, seconds) : player.turn;
      if (player.recorded && turn < 0) spans.forEach((span, index) => { if (span.start <= seconds) turn = index; });
      const word = captionWordAt(words[turn] || [], seconds, player.recorded ? null : player.speechChar);
      setSpoken(before => before.turn === turn && before.word === word ? before : { turn, word });
      if (player.phase === "playing" && player.audible) frame = requestAnimationFrame(tick);
    };
    tick();
    return () => cancelAnimationFrame(frame);
  }, [words, player.phase, player.audible, player.elapsed, player.turn, player.speechChar]);
  return { segment, spans, words, spoken };
}
