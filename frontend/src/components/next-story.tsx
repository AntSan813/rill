import { useEffect, useRef, useState } from "react";
import type { Player } from "@/hooks/use-player";
import { nextStoryCard } from "@/lib/listen-stage";
import { reducedMotion } from "@/lib/motion";

export function useNextStory(player: Player) {
  const latest = useRef(player); latest.current = player;
  const [entry, setEntry] = useState(() => nextStoryCard(player));
  useEffect(() => {
    let frame = 0;
    const tick = () => {
      const player = latest.current;
      const next = nextStoryCard(player);
      setEntry(before => before === next ? before : next);
      if (player.phase === "playing" && player.audible || player.transition) frame = requestAnimationFrame(tick);
    };
    tick();
    return () => cancelAnimationFrame(frame);
  }, [player.phase, player.audible, player.entry, player.nextEntry, player.boundary, player.transition, player.adBreak, player.elapsed]);
  return entry;
}

export function NextStory({ entry, player }: { entry: NonNullable<Player["nextEntry"]>; player: Player }) {
  const meter = useRef<HTMLElement>(null);
  const latest = useRef(player); latest.current = player;
  useEffect(() => {
    let frame = 0;
    const tick = () => {
      const player = latest.current, gap = player.boundaryPosition();
      const visible = player.transition && !reducedMotion() && gap.duration > 0;
      meter.current!.parentElement!.hidden = !visible;
      meter.current!.style.transform = `scaleX(${visible ? Math.min(1, gap.seconds / gap.duration) : 0})`;
      if (player.transition) frame = requestAnimationFrame(tick);
    };
    tick();
    return () => cancelAnimationFrame(frame);
  }, [player.transition]);
  const sources = "segment" in entry ? entry.segment.reporting_sources ?? entry.segment.sources : null;
  const publishers = "segment" in entry ? [...new Set(sources!.map(source => source.publisher))].join(", ") : entry.selection.publishers.join(", ");
  return <div className="next-story-card" aria-label="Up next">
    <p>Up next</p>
    <h3>{"segment" in entry ? entry.segment.title : entry.title}</h3>
    <small>{publishers}{publishers && sources && " · "}{sources && `${sources.length} ${sources.length === 1 ? "source" : "sources"}`}</small>
    <div className="next-story-progress" aria-hidden="true" hidden><i ref={meter}/></div>
  </div>;
}
