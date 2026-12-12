import { Dithering, PulsingBorder, SmokeRing } from "@paper-design/shaders-react";
import type { ComponentProps, Ref } from "react";

/** The public site's three shader layers, loaded on demand so the signed-in app never downloads them.
 * Each draws behind its tile's content and starts still; the tile's own loop moves it through `paperShaderMount`. */
export type ShaderColors = { back: string; ink: string; accents: string[]; glow: number };
/** The element a shader mounts on; its `paperShaderMount` takes uniform and speed changes without a React render. */
export type ShaderElement = NonNullable<ComponentProps<typeof SmokeRing>["ref"]> extends Ref<infer Element> ? Element : never;
export type ShaderLayerProps = { colors: ShaderColors; ref: Ref<ShaderElement> };
const TRANSPARENT = "#00000000";
/** Small canvases: the tiles never need more pixels than this, which keeps phones cool. */
const PIXELS = 640 * 480;

/** A smoke ring around the mark, its thickness set by the story's voices. */
export function VoiceRingLayer({ colors, ref }: ShaderLayerProps) {
  return <SmokeRing ref={ref} className="signature-layer" colorBack={TRANSPARENT} colors={colors.accents} radius={.3} thickness={.3} innerShape={.6} noiseScale={2.2} speed={0} maxPixelCount={PIXELS} />;
}

/** Newsprint over the transcript; the tile sweeps it away. */
export function NewsprintLayer({ colors, ref }: ShaderLayerProps) {
  return <Dithering ref={ref} className="signature-layer signature-newsprint" colorBack={colors.back} colorFront={colors.ink} shape="warp" type="8x8" size={2} speed={0} maxPixelCount={PIXELS} />;
}

/** A glowing border that pulses while stories play, then settles for good. */
export function SettlingBorderLayer({ colors, ref }: ShaderLayerProps) {
  return <PulsingBorder ref={ref} className="signature-layer" colorBack={TRANSPARENT} colors={colors.accents} roundness={.25} thickness={.06} softness={.6} intensity={.12} bloom={colors.glow} spots={4} spotSize={.4} pulse={0} smoke={0} speed={0} aspectRatio="auto" scale={1} margin={.06} maxPixelCount={PIXELS} />;
}
