import { useLayoutEffect, useRef, type RefObject } from "react";
import { readMotion, useReducedMotion } from "@/lib/motion";

/** A story keeps its arrival identity as it moves from upcoming to current to played. */
export function useStoryArrivals(list: RefObject<HTMLElement | null>, scope: string | undefined, ids: string[], marker?: RefObject<Animation | null>, reveal?: number, loaded = true) {
  const still = useReducedMotion();
  const previous = useRef<{ scope?: string; seen: Set<string> | null; reveal?: number }>({ scope, seen: null, reveal });
  const pending = useRef(new Set<string>());
  const animations = useRef(new Map<HTMLElement, Animation>());
  const waiting = useRef<Animation | null>(null);
  const cancel = () => {
    pending.current.clear(); waiting.current = null;
    animations.current.forEach(animation => animation.cancel()); animations.current.clear();
  };
  useLayoutEffect(() => cancel, []);
  useLayoutEffect(() => {
    const before = previous.current;
    if (!loaded) { cancel(); previous.current = { scope, seen: null, reveal }; return; }
    const baseline = before.scope !== scope || !before.seen;
    const seen = baseline ? new Set<string>() : before.seen!;
    if (baseline || still) cancel();
    for (const id of ids) {
      if (!baseline && !still && !seen.has(id) && (reveal === undefined || reveal !== before.reveal)) pending.current.add(id);
      seen.add(id);
    }
    previous.current = { scope, seen, reveal };
    const visible = new Set(ids);
    pending.current.forEach(id => { if (!visible.has(id)) pending.current.delete(id); });
    animations.current.forEach((animation, row) => { if (!row.isConnected) { animation.cancel(); animations.current.delete(row); } });
    const flush = () => {
      if (previous.current.scope !== scope || still) return;
      const slide = marker?.current;
      if (slide && ["running", "paused"].includes(slide.playState)) {
        animations.current.forEach(animation => animation.pause());
        if (waiting.current !== slide) {
          waiting.current = slide;
          void slide.finished.catch(() => {}).then(() => { if (waiting.current === slide) { waiting.current = null; flush(); } });
        }
        return;
      }
      animations.current.forEach(animation => { if (animation.playState === "paused") animation.play(); });
      list.current?.querySelectorAll<HTMLElement>("[data-arrival-id]").forEach(row => {
        if (!pending.current.delete(row.dataset.arrivalId!)) return;
        const motion = readMotion(row);
        const animation = row.animate([
          { transform: "translateY(10px)", opacity: .35, boxShadow: "inset 0 0 0 1px var(--story-arrival-glow), inset 0 0 28px var(--story-arrival-glow)" },
          { transform: "none", opacity: 1, boxShadow: "none" },
        ], { duration: motion.gentle, easing: motion.easeOut });
        animation.id = "story-arrival";
        animations.current.set(row, animation);
        void animation.finished.catch(() => {}).then(() => { if (animations.current.get(row) === animation) animations.current.delete(row); });
      });
      pending.current.clear();
    };
    flush();
  });
}
