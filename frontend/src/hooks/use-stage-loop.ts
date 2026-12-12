import { useEffect, useRef, type RefObject } from "react";
import { motionProgress, readMotion, useReducedMotion } from "@/lib/motion";
import { useLighterVisuals } from "@/lib/player-styles";
import type { StageStory } from "@/lib/stage-story";
import { follow, type VoiceFrame } from "@/lib/voice-levels";
import { readPalette, type Renderer, type StagePhase } from "@/lib/voice-renderers";

/** What a stage draws from: React state that changes rarely, and readers for
 * what changes every frame. Listen reads the player; previews read a sample. */
export type StageFeed = {
  phase: StagePhase;
  story: StageStory | null;
  hosts: readonly [string, string];
  sample: () => VoiceFrame;
  position: () => number;
  /** The boundary between two stories, timed by the stage handoff. */
  boundary: (gentle: number) => { phase: string; merge: number; progress: number } | null;
};

// Phones target 30 frames a second; Lighter visuals halves the frame rate.
const phoneQuery = "(max-width: 700px), (pointer: coarse)";

/**
 * Drives one stage canvas: smooths the voices, advances the animation clock while
 * something moves, and draws only while the picture changes, the tab is visible and
 * the stage is on screen. Reduced motion redraws a still at most every 500 ms.
 * The stage root carries data-animating, data-phase, data-draws and data-speaking for checks.
 */
export function useStageLoop(canvas: RefObject<HTMLCanvasElement | null>, root: RefObject<HTMLElement | null>, create: ((canvas: HTMLCanvasElement) => Renderer | null) | null, feed: StageFeed, wake: unknown[], fps = 60) {
  const still = useReducedMotion(), lite = useLighterVisuals();
  const latest = useRef(feed);
  latest.current = feed;
  const waker = useRef(() => {});

  useEffect(() => {
    const element = canvas.current, host = root.current;
    const draw = element && create ? create(element) : null;
    if (!element || !host || !draw) return;
    const motion = readMotion(host), settle = motion.gentle / 1000, phone = matchMedia(phoneQuery);
    let palette = readPalette(host);
    let frame = 0, timer = 0, last = performance.now(), drawnAt = -Infinity, time = 0, onScreen = true, draws = 0, restingAt: number | null = null;
    const levels: [number, number] = [0, 0];
    const spacing = () => 1000 / Math.min(fps, phone.matches ? 30 : 60) * (lite ? 2 : 1);
    const tick = (now: number) => {
      frame = timer = 0;
      if (!onScreen || document.hidden) { host.dataset.animating = "false"; return; }
      // Skip display frames until the next drawing is due, within a frame's tolerance.
      if (!still && now - drawnAt < spacing() - 4) { frame = requestAnimationFrame(tick); return; }
      // Follow real time even on slow devices; only a long stall counts as a single frame.
      const elapsed = (now - last) / 1000, dt = elapsed > .25 ? 1 / 60 : elapsed;
      last = drawnAt = now;
      const input = latest.current, target = input.sample();
      follow(levels, target, dt);
      if (input.phase !== "caught-up") restingAt = null; else if (restingAt === null) restingAt = time;
      const restingFor = restingAt === null ? 0 : time - restingAt;
      const boundary = input.boundary(settle);
      if (!still) time += dt;
      const handoff = boundary ? {
        merge: boundary.phase === "starting" ? 1 - motionProgress(1 - boundary.merge, motion.easeOut) : motionProgress(boundary.merge, motion.easeOut),
        point: .12 + .76 * motionProgress(boundary.progress, motion.easeMove),
      } : undefined;
      const rest = input.phase === "caught-up" ? { amount: still ? 1 : motionProgress(restingFor / settle, motion.easeOut), breath: still ? 0 : Math.sin(Math.PI * restingFor / (settle * 16)) ** 2 } : undefined;
      const moving = draw.render({ phase: input.phase, levels, speaking: target.speaking, story: input.story, position: input.position(), time, dt, still, lite, palette, hosts: input.hosts, handoff, rest });
      host.dataset.draws = String(++draws);
      host.dataset.speaking = target.speaking === null ? "none" : String(target.speaking);
      host.dataset.phase = input.phase === "caught-up" ? "caught-up" : boundary?.phase || "story";
      if (still) { if (input.phase === "playing") timer = window.setTimeout(() => tick(performance.now()), 500); }
      else if (moving) frame = requestAnimationFrame(tick);
      host.dataset.animating = String(!!frame);
    };
    waker.current = () => {
      // Story-scoped tokens can change while this canvas keeps drawing.
      palette = readPalette(host);
      if (frame || timer || !onScreen || document.hidden) return;
      last = performance.now();
      frame = requestAnimationFrame(tick);
    };
    const suspend = () => { cancelAnimationFrame(frame); clearTimeout(timer); frame = timer = 0; host.dataset.animating = "false"; };
    const visibility = new IntersectionObserver(([entry]) => { onScreen = entry.isIntersecting; if (onScreen) waker.current(); else suspend(); });
    visibility.observe(element);
    const size = new ResizeObserver(() => waker.current());
    size.observe(element);
    const theme = new MutationObserver(() => waker.current());
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    const resume = () => { if (document.hidden) suspend(); else waker.current(); };
    document.addEventListener("visibilitychange", resume);
    waker.current();
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
      visibility.disconnect();
      size.disconnect();
      theme.disconnect();
      document.removeEventListener("visibilitychange", resume);
      waker.current = () => {};
      draw.dispose();
    };
  }, [create, still, lite, fps]);

  // A change of state wakes a stage that holds its picture; while it runs it reads the feed every frame.
  useEffect(() => { waker.current(); }, [feed.phase, feed.story, feed.hosts[0], feed.hosts[1], ...wake]);
  return { still, lite };
}
