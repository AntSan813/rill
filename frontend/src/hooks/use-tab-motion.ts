import { useLayoutEffect, useRef, type RefObject } from "react";
import { readMotion, reducedMotion as still } from "@/lib/motion";

// In-page tabs change without a page transition: the page header and tab bar
// hold still, and only the marker and the tab's content move. Both hooks act
// only when the same element changes tab; an element that just appeared is
// part of a page change and stays still. They check after every commit, since
// the element can be replaced while the active tab stays the same.

/**
 * Glides the active tab's marker (its ::after, with transform-origin 0 0) from
 * the tab that was active before. Tabs carry their id in data-tab.
 */
export function useSlidingMarker(bar: RefObject<HTMLElement | null>, active: string) {
  const previous = useRef<{ bar: HTMLElement | null; active: string }>({ bar: null, active });
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = { bar: bar.current, active };
    if (!bar.current || bar.current !== from.bar || from.active === active || still()) return;
    const tab = (id: string) => bar.current!.querySelector<HTMLElement>(`[data-tab="${id}"]`);
    const before = tab(from.active)?.getBoundingClientRect(), next = tab(active);
    if (!before || !next) return;
    const after = next.getBoundingClientRect();
    const motion = readMotion(next);
    next.animate(
      [{ transform: `translate(${before.left - after.left}px, ${before.top - after.top}px) scale(${before.width / after.width}, ${before.height / after.height})` }, { transform: "none" }],
      { duration: motion.standard, easing: motion.easeMove, pseudoElement: "::after" },
    );
  });
}

/**
 * When `panel` switches to another tab, brings the new content's top into view
 * and moves it in from the side of the chosen tab (by its order in the tab
 * bar), along the axis the tab bar runs.
 */
export function useTabContentMotion(panel: RefObject<HTMLElement | null>, scroller: RefObject<HTMLElement | null>, { tab, index, axis }: { tab: string; index: number; axis: "x" | "y" }) {
  const previous = useRef<{ panel: HTMLElement | null; tab: string; index: number }>({ panel: null, tab, index });
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = { panel: panel.current, tab, index };
    if (!panel.current || panel.current !== from.panel || from.tab === tab) return;
    if (scroller.current) {
      const hidden = scroller.current.getBoundingClientRect().top - panel.current.getBoundingClientRect().top;
      if (hidden > 0) scroller.current.scrollTop -= hidden + 16;
    }
    if (still()) return;
    const offset = `${(index > from.index ? 1 : -1) * (axis === "x" ? 20 : 12)}px`;
    const motion = readMotion(panel.current);
    panel.current.animate(
      [{ opacity: 0, transform: axis === "x" ? `translateX(${offset})` : `translateY(${offset})` }, { opacity: 1, transform: "none" }],
      { duration: motion.standard, easing: motion.easeOut },
    );
  });
}
