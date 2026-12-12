import type { PlayerStyle } from "@/lib/models";
import type { Renderer } from "@/lib/voice-renderers";
import { linesRenderer } from "@/lib/renderers/lines";
import { neonRenderer } from "@/lib/renderers/neon";
import { traceRenderer } from "@/lib/renderers/trace";

/** The drawing for each player style. */
export const stageRenderers: Record<PlayerStyle, (canvas: HTMLCanvasElement) => Renderer | null> = {
  cover: canvas => traceRenderer(canvas, "square"),
  disc: canvas => traceRenderer(canvas, "circle"),
  neon: neonRenderer,
  lines: linesRenderer,
};
