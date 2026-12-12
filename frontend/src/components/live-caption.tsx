import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Player } from "@/hooks/use-player";
import { useSpokenWord } from "@/hooks/use-spoken-word";
import type { CaptionWord } from "@/lib/caption-timing";
import { hostSlot } from "@/lib/voice-levels";
import { readMotion, reducedMotion } from "@/lib/motion";

/** A small, silent window into the turn on air; the accessible transcript lives
 * in the story view. Only neighboring lines enter the caption's DOM. */
export function LiveCaption({ player }: { player: Player }) {
  const { segment, words, spoken } = useSpokenWord(player);
  const viewport = useRef<HTMLDivElement>(null), track = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const previous = useRef({ turn: -1, line: 0 });

  useLayoutEffect(() => {
    const element = viewport.current!;
    const resize = () => setWidth(element.clientWidth);
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    resize();
    return () => observer.disconnect();
  }, []);

  const turn = segment.turns[spoken.turn];
  const lines = useMemo(() => {
    const element = viewport.current, measure = document.createElement("canvas").getContext("2d");
    const result: CaptionWord[][] = [[]];
    if (!element || !measure) return result;
    measure.font = getComputedStyle(element).font;
    let used = 0;
    for (const word of words[spoken.turn] || []) {
      const size = measure.measureText(`${word.text} `).width;
      if (used + size > width && result.at(-1)!.length) { result.push([]); used = 0; }
      result.at(-1)!.push(word);
      used += size;
    }
    return result;
  }, [words, spoken.turn, width]);
  const active = words[spoken.turn]?.[spoken.word];
  const line = Math.max(0, lines.findIndex(row => active && row.includes(active)));
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = { turn: spoken.turn, line };
    if (!track.current || from.turn !== spoken.turn || line !== from.line + 1 || reducedMotion()) return;
    const motion = readMotion(track.current);
    const height = getComputedStyle(viewport.current!).lineHeight;
    const animation = track.current.animate([{ transform: "translateY(0)" }, { transform: `translateY(-${height})` }], { duration: motion.standard, easing: motion.easeMove });
    return () => animation.cancel();
  }, [spoken.turn, line]);

  const slot = hostSlot(segment.hosts.map(host => host.id), turn?.host_id);
  const speaker = segment.hosts.find(host => host.id === turn?.host_id)?.name || "";
  return <div className="live-caption" aria-hidden="true" data-host={slot ?? undefined} data-turn={spoken.turn} data-word={spoken.word}>
    <span className="caption-speaker">{speaker}</span>
    <div className="caption-viewport" ref={viewport}>
      <div className="caption-track" ref={track}>
        {[line - 1, line, line + 1, line + 2].map(row => <p key={row} className="caption-line">{(lines[row] || []).map(word => <span key={word.char} className={active && word.char <= active.char ? "caption-spoken" : undefined}>{word.text}{" "}</span>)}</p>)}
      </div>
    </div>
  </div>;
}
