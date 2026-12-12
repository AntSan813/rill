/** The contract between the player and every drawn player style: the scene a
 * style draws each frame, and the renderer that draws it on one canvas. */
import type { StageStory } from "@/lib/stage-story";

export type Rgb = readonly [number, number, number];
/** The theme's colors now applied to the stage, read from its CSS tokens. */
export type Palette = { first: Rgb; second: Rgb; text: Rgb; muted: Rgb; line: Rgb; alert: Rgb; light: boolean; font: string };

/** Playing (a host speaking or between turns), paused (frozen where it was),
 * waiting (the next story is being prepared), caught up, or idle (nothing on air). */
export type StagePhase = "playing" | "paused" | "waiting" | "caught-up" | "idle";

export type Scene = {
  phase: StagePhase;
  /** Each host's smoothed loudness, 0–1, in cast order. */
  levels: readonly [number, number];
  speaking: 0 | 1 | null;
  /** The story on air, or null while waiting and at rest. */
  story: StageStory | null;
  /** Seconds into the story. */
  position: number;
  /** Seconds of animation, which only advance while something moves. */
  time: number;
  dt: number;
  /** Reduced motion: a meaningful still of the current state. */
  still: boolean;
  /** Lighter visuals: no glow or blur. */
  lite: boolean;
  palette: Palette;
  /** The hosts' names in cast order; names label the hosts in every style. */
  hosts: readonly [string, string];
  /** The boundary between two stories, as the stage handoff times it. */
  handoff?: { merge: number; point: number };
  /** Caught up: how far the rest has settled and a slow breath. */
  rest?: { amount: number; breath: number };
};

/** A renderer draws one scene and says whether its picture still changes over
 * time, so the player can stop drawing a picture that holds. */
export type Renderer = { render(scene: Scene): boolean; dispose(): void };

// Created on first use, so pure modules that import these types load anywhere.
let canvasProbe: CanvasRenderingContext2D | null | undefined;

/** Any CSS color as RGB, normalized by the canvas itself. */
export function rgb(color: string): Rgb {
  const probe = canvasProbe === undefined ? canvasProbe = document.createElement("canvas").getContext("2d") : canvasProbe;
  if (!probe) return [128, 128, 128];
  probe.fillStyle = "#808080";
  probe.fillStyle = color.trim() || "#808080";
  const value = String(probe.fillStyle);
  if (value.startsWith("#")) return [1, 3, 5].map(i => parseInt(value.slice(i, i + 2), 16)) as unknown as Rgb;
  const [r = 128, g = 128, b = 128] = value.match(/[\d.]+/g)?.map(Number) || [];
  return [r, g, b];
}

/** A color with opacity, for canvas fills and strokes. */
export const rgba = ([r, g, b]: Rgb, alpha = 1) => `rgba(${r}, ${g}, ${b}, ${Math.max(0, Math.min(1, alpha)).toFixed(3)})`;

/** The host colors and text roles of the theme now applied to the element. */
export function readPalette(element: HTMLElement): Palette {
  const style = getComputedStyle(element);
  const token = (name: string) => rgb(style.getPropertyValue(name));
  return {
    first: token("--host-first"),
    second: token("--host-second"),
    text: token("--foreground"),
    muted: token("--muted-foreground"),
    line: token("--border"),
    alert: token("--destructive"),
    light: document.documentElement.classList.contains("light"),
    font: style.getPropertyValue("--font-sans").trim() || style.fontFamily,
  };
}

export const hostColor = (palette: Palette, slot: 0 | 1 | null) => slot === 1 ? palette.second : slot === 0 ? palette.first : palette.muted;

/** Sizes the backing store to the element at the screen's density, capped at 2×,
 * and draws in CSS pixels from then on. */
export function fit(canvas: HTMLCanvasElement, context: CanvasRenderingContext2D) {
  const ratio = Math.min(2, window.devicePixelRatio || 1);
  const cssWidth = Math.max(1, canvas.clientWidth), cssHeight = Math.max(1, canvas.clientHeight);
  const width = Math.round(cssWidth * ratio), height = Math.round(cssHeight * ratio);
  if (canvas.width !== width || canvas.height !== height) { canvas.width = width; canvas.height = height; }
  context.setTransform(ratio, 0, 0, ratio, 0, 0);
  context.clearRect(0, 0, cssWidth, cssHeight);
  return { width: cssWidth, height: cssHeight, ratio };
}

export const smoothstep = (value: number) => { const x = Math.max(0, Math.min(1, value)); return x * x * (3 - 2 * x); };
