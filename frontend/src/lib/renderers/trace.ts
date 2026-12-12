import { stageSpeakerAt, traceBinCount, traceBins } from "@/lib/stage-story";
import { fit, hostColor, rgba, type Palette, type Renderer, type Rgb, type Scene } from "@/lib/voice-renderers";

/** Cover ring and Disc ring: the conversation traced clockwise from the top around
 * the art, one bar per half second, sized by loudness and colored by who spoke. */
type Shape = "square" | "circle";
type Point = { x: number; y: number; nx: number; ny: number };

/** The art's share of the stage box; CSS sizes the cover and the disc to match. */
export const traceArtScale: Record<Shape, number> = { square: .75, circle: .735 };
/** Bars swell with the voice only while they are this recent. */
const LIVE_SECONDS = 1.2;

/** A point and outward normal at fraction f along a rounded square, clockwise from top center. */
export function aroundSquare(f: number, half: number, radius: number): Point {
  const straight = 2 * (half - radius), arc = Math.PI * radius / 2, total = 4 * straight + 4 * arc;
  let distance = (((f % 1) + 1) % 1) * total + straight / 2;
  for (let side = 0; side < 4; side++) {
    const turn = side * Math.PI / 2, cos = Math.cos(turn), sin = Math.sin(turn);
    const rotate = (x: number, y: number) => [x * cos - y * sin, x * sin + y * cos] as const;
    if (distance < straight) { const [x, y] = rotate(-half + radius + distance, -half), [nx, ny] = rotate(0, -1); return { x, y, nx, ny }; }
    distance -= straight;
    if (distance < arc) {
      const angle = -Math.PI / 2 + distance / radius;
      const [x, y] = rotate(half - radius + Math.cos(angle) * radius, -half + radius + Math.sin(angle) * radius), [nx, ny] = rotate(Math.cos(angle), Math.sin(angle));
      return { x, y, nx, ny };
    }
    distance -= arc;
  }
  return { x: 0, y: -half, nx: 0, ny: -1 };
}

function geometry(shape: Shape, width: number, height: number) {
  const size = Math.min(width, height) * traceArtScale[shape];
  if (shape === "square") {
    const gap = size * .035, half = size / 2 + gap, radius = size * .078 + gap;
    return { size, reach: Math.min(width, height) / 2 - half - 4, at: (f: number, offset = 0) => aroundSquare(f, half + offset, radius + offset) };
  }
  const inner = size / 2 + size * .05;
  return {
    size, reach: Math.min(width, height) / 2 - inner - 4,
    at: (f: number, offset = 0): Point => { const angle = -Math.PI / 2 + f * Math.PI * 2, nx = Math.cos(angle), ny = Math.sin(angle); return { x: nx * (inner + offset), y: ny * (inner + offset), nx, ny }; },
  };
}

const IDLE_BINS = 240;

export function traceRenderer(canvas: HTMLCanvasElement, shape: Shape): Renderer | null {
  const c = canvas.getContext("2d");
  if (!c) return null;
  // The settled trace only changes at its head, so it is kept on a second canvas
  // and only the newest bars are drawn each frame.
  const layer = document.createElement("canvas"), cache = layer.getContext("2d");
  let cacheKey = "", settled = 0;
  const bar = (context: CanvasRenderingContext2D, point: Point, cx: number, cy: number, length: number) => {
    context.beginPath(); context.moveTo(cx + point.x, cy + point.y); context.lineTo(cx + point.x + point.nx * length, cy + point.y + point.ny * length); context.stroke();
  };
  const colorKey = (palette: Palette) => [palette.first, palette.second, palette.muted].flat().join(",");
  const halos = new Map<string, HTMLCanvasElement>();
  const halo = (color: Rgb, light: boolean, size: number, ratio: number) => {
    const key = [color.join(","), light, Math.round(size), ratio].join("|");
    let sprite = halos.get(key);
    if (!sprite) {
      if (halos.size > 4) halos.clear();
      const blur = size * .16, extent = size + blur * 4;
      sprite = document.createElement("canvas");
      sprite.width = sprite.height = Math.ceil(extent * ratio);
      const g = sprite.getContext("2d")!;
      g.setTransform(ratio, 0, 0, ratio, 0, 0);
      g.shadowColor = rgba(color, light ? .5 : .75); g.shadowBlur = blur * ratio; g.fillStyle = rgba(color, .9);
      g.beginPath();
      if (shape === "square") g.roundRect(extent / 2 - size / 2 + 6, extent / 2 - size / 2 + 6, size - 12, size - 12, size * .078); else g.arc(extent / 2, extent / 2, size / 2 - 4, 0, Math.PI * 2);
      g.fill();
      halos.set(key, sprite);
    }
    return sprite;
  };
  return {
    render(scene: Scene) {
      const { width, height, ratio } = fit(canvas, c), { palette, story, phase, still } = scene;
      const cx = width / 2, cy = height / 2, shapeOf = geometry(shape, width, height);
      const active = (phase === "playing" || phase === "paused") && !!story;
      const speaker = active ? phase === "paused" ? stageSpeakerAt(story, scene.position) : scene.speaking : null;
      const live = speaker === null || phase !== "playing" || still ? 0 : scene.levels[speaker];
      if (!scene.lite && speaker !== null) {
        // The speaker's color breathes behind the art with their voice; steady when paused or still.
        // The blurred glow is drawn once per speaker and size, then only faded and scaled.
        const sprite = halo(hostColor(palette, speaker), palette.light, shapeOf.size, ratio);
        c.globalAlpha = .6 + live * .4;
        c.drawImage(sprite, cx - sprite.width / ratio / 2, cy - sprite.height / ratio / 2, sprite.width / ratio, sprite.height / ratio);
        c.globalAlpha = 1;
      }
      const count = active ? traceBinCount(story) : IDLE_BINS, bins = active ? traceBins(story, count) : null;
      const binSeconds = active ? story.duration / count : 0, head = active ? Math.max(0, Math.min(1, scene.position / story.duration)) : 0;
      const settledBefore = active ? Math.max(0, Math.floor((scene.position - (still ? 0 : LIVE_SECONDS)) / binSeconds)) : 0;
      // The layer holds the empty edge and every bar too old to swell.
      const key = [shape, width, height, ratio, count, colorKey(palette), story?.key || "", active].join("|");
      if (cache && (key !== cacheKey || settledBefore < settled)) {
        layer.width = Math.round(width * ratio); layer.height = Math.round(height * ratio);
        cache.setTransform(ratio, 0, 0, ratio, 0, 0); cache.lineCap = "round"; cache.strokeStyle = rgba(shape === "circle" && story ? palette.first : palette.muted, .4); cache.lineWidth = 1.5;
        for (let index = 0; index < count; index++) bar(cache, shapeOf.at(index / count), cx, cy, 1);
        cacheKey = key; settled = 0;
      }
      if (cache && bins) {
        cache.lineWidth = 2;
        for (; settled < Math.min(settledBefore, count); settled++) {
          const bin = bins[settled];
          cache.strokeStyle = rgba(hostColor(palette, bin.slot), .6 + bin.amount * .4);
          bar(cache, shapeOf.at(settled / count), cx, cy, 2 + bin.amount * shapeOf.reach * .75);
        }
      }
      if (cache) c.drawImage(layer, 0, 0, width, height);
      c.lineCap = "round";
      if (bins) {
        c.lineWidth = 2;
        for (let index = settled; index < count && index * binSeconds <= scene.position; index++) {
          const bin = bins[index], recent = !still && scene.position - index * binSeconds < LIVE_SECONDS;
          c.strokeStyle = rgba(hostColor(palette, bin.slot), .6 + bin.amount * .4);
          bar(c, shapeOf.at(index / count), cx, cy, 2 + bin.amount * shapeOf.reach * (recent ? .75 + live * .35 : .75));
        }
        // A point of light marks now.
        const now = shapeOf.at(head, shape === "circle" ? -7 : 0);
        c.fillStyle = rgba(palette.text); c.beginPath(); c.arc(cx + now.x, cy + now.y, 4, 0, Math.PI * 2); c.fill();
      }
      if (phase === "waiting") {
        // One point travels the empty edge until the recording is ready.
        const point = shapeOf.at(still ? 0 : shape === "circle" ? (scene.time * .4 / (Math.PI * 2)) % 1 : (scene.time * .07) % 1, 6);
        c.fillStyle = rgba(palette.first); c.beginPath(); c.arc(cx + point.x, cy + point.y, 4.5, 0, Math.PI * 2); c.fill();
      }
      return !still && (phase === "playing" || phase === "waiting");
    },
    dispose() { layer.width = layer.height = 0; halos.clear(); },
  };
}
