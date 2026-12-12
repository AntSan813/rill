import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { readMotion, useReducedMotion } from "@/lib/motion";

/** Success is an occurrence, so a second copy or save can draw the check again. */
export function SuccessIcon({ success, children }: { success: number; children?: ReactNode }) {
  const [visible, setVisible] = useState(0);
  const icon = useRef<SVGSVGElement>(null);
  const previous = useRef(success);
  const still = useReducedMotion();
  useLayoutEffect(() => {
    if (!success || success === previous.current) return;
    previous.current = success;
    setVisible(success);
    const motion = readMotion();
    const timer = window.setTimeout(() => setVisible(0), motion.standard + motion.gentle);
    return () => clearTimeout(timer);
  }, [success]);
  useLayoutEffect(() => {
    if (!icon.current || visible !== success || still) return;
    const motion = readMotion(icon.current);
    const animation = icon.current.querySelector("path")!.animate([{ strokeDashoffset: 1 }, { strokeDashoffset: 0 }], { duration: motion.standard, easing: motion.easeOut });
    animation.id = "success-check";
    return () => animation.cancel();
  }, [visible, success, still]);
  return visible ? <svg ref={icon} className="success-check" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m5 12 4 4 10-10" pathLength="1" strokeDasharray="1" /></svg> : children;
}
