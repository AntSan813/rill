import { useLayoutEffect, useRef } from "react";
import { Heart } from "@phosphor-icons/react";
import { readMotion, reducedMotion } from "@/lib/motion";

/**
 * A station's heart: the icon alone, without button chrome. It pops when the
 * listener makes the station a favorite, not when a saved favorite loads.
 */
export function FavoriteToggle({ name, favorite, onToggle }: { name: string; favorite: boolean; onToggle: () => void }) {
  const icon = useRef<SVGSVGElement>(null), chosen = useRef(false);
  useLayoutEffect(() => {
    if (!favorite || !chosen.current) return;
    chosen.current = false;
    if (!reducedMotion() && icon.current) {
      const motion = readMotion(icon.current);
      icon.current.animate([{ transform: "scale(1)" }, { transform: "scale(1.3)" }, { transform: "scale(1)" }], { duration: motion.quick, easing: motion.easeOut });
    }
  }, [favorite]);
  return (
    <button type="button" className="favorite-toggle" aria-label={`${favorite ? "Unfavorite" : "Favorite"} ${name}`} aria-pressed={favorite} onClick={() => { chosen.current = !favorite; onToggle(); }}>
      <Heart ref={icon} weight={favorite ? "fill" : "regular"} />
    </button>
  );
}
