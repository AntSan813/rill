import { useEffect, useRef } from "react";
import { drawTurnTrack, type TrackModel } from "@/lib/renderers/turn-track";
import { fit, readPalette } from "@/lib/voice-renderers";
import "./player-stage.css";

/** Studio's script turns, drawn once and again on resize or theme change. */
export function TurnTrack({ model, hosts, label, compact }: { model: TrackModel; hosts: readonly [string, string]; label: string; compact?: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const element = canvas.current, context = element?.getContext("2d");
    if (!element || !context) return;
    const draw = () => { const { width, height } = fit(element, context); drawTurnTrack(context, width, height, readPalette(element), hosts, model); };
    draw();
    const size = new ResizeObserver(draw), theme = new MutationObserver(draw);
    size.observe(element);
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => { size.disconnect(); theme.disconnect(); };
  }, [model, hosts[0], hosts[1]]);
  return <figure className="turn-track is-script" data-compact={compact || undefined} role="img" aria-label={label}><canvas ref={canvas} aria-hidden="true" /></figure>;
}
