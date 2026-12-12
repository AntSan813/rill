import { useSyncExternalStore } from "react";

/** CSS owns the timings and curves for both stylesheet and script animations. */
export function readMotion(element: Element = document.documentElement) {
  const style = getComputedStyle(element);
  const duration = (name: string) => {
    const value = style.getPropertyValue(`--motion-${name}`).trim();
    return parseFloat(value) * (value.endsWith("ms") ? 1 : 1000);
  };
  return {
    quick: duration("quick"),
    standard: duration("standard"),
    gentle: duration("gentle"),
    easeOut: style.getPropertyValue("--motion-ease-out").trim(),
    easeMove: style.getPropertyValue("--motion-ease-move").trim(),
  };
}

const reducedMotionQuery = "(prefers-reduced-motion: reduce)";

/** The listener asked for less motion; animations are skipped, not shortened. */
export const reducedMotion = () => matchMedia(reducedMotionQuery).matches;

const subscribeMotion = (change: () => void) => {
  const preference = matchMedia(reducedMotionQuery);
  preference.addEventListener("change", change);
  return () => preference.removeEventListener("change", change);
};

export const useReducedMotion = () => useSyncExternalStore(subscribeMotion, reducedMotion);

/** Canvas motion follows the same CSS cubic curve as moving DOM elements. */
export function motionProgress(value: number, curve: string): number {
  const progress = Math.max(0, Math.min(1, value));
  const [x1, y1, x2, y2] = curve.match(/[\d.]+/g)!.map(Number);
  const at = (t: number, first: number, second: number) => 3 * (1 - t) ** 2 * t * first + 3 * (1 - t) * t ** 2 * second + t ** 3;
  let low = 0, high = 1;
  for (let step = 0; step < 16; step++) {
    const middle = (low + high) / 2;
    if (at(middle, x1, x2) < progress) low = middle; else high = middle;
  }
  return progress === 0 || progress === 1 ? progress : at((low + high) / 2, y1, y2);
}
