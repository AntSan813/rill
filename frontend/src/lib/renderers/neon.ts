import { stageSpeakerAt } from "@/lib/stage-story";
import { fit, smoothstep, type Renderer, type Scene } from "@/lib/voice-renderers";

/* Neon faces: one front-facing neon sign per host, mounted on a wooden block.
 * The speaker's sign is on and its mouth tube follows their voice; the other dims.
 * The signs sit in their own dark window in both themes, so the glass reads as neon. */

type Tube = { d: (open: number) => Path2D; tone: 0 | 1 | 2 };
const ellipse = (cx: number, cy: number, rx: number, ry: number, from = 0, to = Math.PI * 2) => { const p = new Path2D(); p.ellipse(cx, cy, rx, ry, 0, from, to); return p; };
const fixed = (path: Path2D) => () => path;
const superellipse = (rx: number, ry: number, n: number) => {
  const p = new Path2D();
  for (let i = 0; i <= 96; i++) { const a = i / 96 * Math.PI * 2, c = Math.cos(a), s = Math.sin(a); const x = Math.sign(c) * Math.abs(c) ** (2 / n) * rx, y = Math.sign(s) * Math.abs(s) ** (2 / n) * ry; if (i) p.lineTo(x, y); else p.moveTo(x, y); }
  p.closePath(); return p;
};
const roundRect = (x: number, y: number, w: number, h: number, r: number) => { const p = new Path2D(); p.roundRect(x, y, w, h, r); return p; };
const closedMara = new Path2D("M-22 40 Q0 52 22 40"), closedJules = new Path2D("M-18 44 L18 44");

// The first host: an oval face with a bun and a hair arc, ring eyes, hoop earrings, a mouth that
// opens into an oval. The arc meets the face at the temples, the bun rests on the arc and the hoops
// touch the jaw, so every piece joins the next like one bent tube.
const FIRST: Tube[] = [
  { tone: 0, d: fixed(ellipse(0, 0, 68, 84)) },
  { tone: 0, d: fixed(new Path2D("M-67 -16 C-76 -22 -82 -30 -82 -44 C-82 -84 -46 -104 0 -104 C46 -104 82 -84 82 -44 C82 -30 76 -22 67 -16")) },
  { tone: 0, d: fixed(ellipse(0, -120, 18, 16)) },
  { tone: 1, d: fixed(ellipse(-26, -12, 8, 8)) },
  { tone: 1, d: fixed(ellipse(26, -12, 8, 8)) },
  { tone: 1, d: fixed(ellipse(-70, 32, 7, 9)) },
  { tone: 1, d: fixed(ellipse(70, 32, 7, 9)) },
  { tone: 2, d: open => open < .06 ? closedMara : ellipse(0, 44, 18, 2 + open * 14) },
];
// The second host: a broad squared face with a parted fringe, ears, rectangular glasses and brows, a mouth that opens into a slot.
const SECOND: Tube[] = [
  { tone: 0, d: fixed(superellipse(70, 86, 3.4)) },
  { tone: 0, d: fixed(new Path2D("M-68 -40 C-62 -64 -34 -72 -8 -64 C12 -80 44 -80 66 -52")) },
  { tone: 0, d: fixed(new Path2D("M-70 -14 C-86 -14 -86 18 -70 18")) },
  { tone: 0, d: fixed(new Path2D("M70 -14 C86 -14 86 18 70 18")) },
  { tone: 1, d: fixed(roundRect(-46, -26, 34, 26, 7)) },
  { tone: 1, d: fixed(roundRect(12, -26, 34, 26, 7)) },
  { tone: 1, d: fixed(new Path2D("M-12 -16 Q0 -22 12 -16")) },
  { tone: 1, d: fixed(new Path2D("M-46 -40 L-14 -42 M14 -42 L46 -40")) },
  { tone: 2, d: open => open < .06 ? closedJules : roundRect(-18, 44 - (1 + open * 12) / 2, 36, 1 + open * 12, 5) },
];
const FACES = [FIRST, SECOND];
/** One path per color, so a single stroke paints every join once and touching tubes read as one bent tube. */
const tubesByTone = (tubes: Tube[], open: number) => {
  const paths = new Map<0 | 1 | 2, Path2D>();
  tubes.forEach(tube => { const path = paths.get(tube.tone) ?? new Path2D(); path.addPath(tube.d(open)); paths.set(tube.tone, path); });
  return [...paths];
};
/** Each host's tubes, from their hue: outline, features, mouth. The window is dark in
 * both themes, so the tubes keep their dark-theme brightness (at least 9:1 on the glass). */
const TONES = [["#FF94A8", "#FFD2A6", "#FF5C8D"], ["#B9A6FF", "#8FDCFF", "#E79BFF"]];
const WINDOW = "#140E19", WALL = "#2A1F33", NAME = "#B7A8BA";
/** Both signs trade brightness together, without a power-on flash. */
const LIGHT_HANDOFF = .18;
const hex = (value: number) => Math.round(Math.max(0, Math.min(1, value)) * 255).toString(16).padStart(2, "0");
/** A tube's hot core: its own color lifted toward white, so a lit sign keeps its hue instead of burning white. */
const core = (color: string) => `#${[1, 3, 5].map(i => Math.round(parseInt(color.slice(i, i + 2), 16) * .6 + 255 * .4).toString(16).padStart(2, "0")).join("")}`;
const CORES = TONES.map(tones => tones.map(core));

export function neonRenderer(canvas: HTMLCanvasElement): Renderer | null {
  const c = canvas.getContext("2d");
  if (!c) return null;
  const layer = document.createElement("canvas"), back = layer.getContext("2d");
  let layerKey = "", lit: 0 | 1 | null = null, litAt = -Infinity;
  const lights: [number, number] = [0, 0], from: [number, number] = [0, 0];
  // Each host's lit face without its mouth, drawn once per size; frames fade it and redraw only the mouth.
  const faces = new Map<string, HTMLCanvasElement>();
  const litFace = (host: 0 | 1, width: number, height: number, ratio: number, lite: boolean) => {
    const key = [host, width, height, ratio, lite].join("|");
    let sprite = faces.get(key);
    if (!sprite) {
      if (faces.size > 3) faces.clear();
      sprite = document.createElement("canvas");
      sprite.width = Math.round(width * ratio); sprite.height = Math.round(height * ratio);
      const g = sprite.getContext("2d")!;
      g.setTransform(ratio, 0, 0, ratio, 0, 0);
      drawSign(g, width, height, host, 1, 0, lite, "face");
      faces.set(key, sprite);
    }
    return sprite;
  };

  const layout = (width: number, height: number) => {
    const s = Math.min(width / 470, height / 360), faceY = height * .44;
    return { s, faceY, center: (host: number) => width / 2 + (host ? 1 : -1) * 118 * s, blockY: faceY + 128 * s, bw: 150 * s, bh: 28 * s, top: 8 * s };
  };
  /** The window, the wooden blocks with their supports and the unlit glass: what never changes while a sign is on. */
  const drawBack = (context: CanvasRenderingContext2D, width: number, height: number) => {
    context.fillStyle = WINDOW; context.beginPath(); context.roundRect(0, 0, width, height, 28); context.fill();
    const wall = context.createRadialGradient(width / 2, height * .42, 10, width / 2, height * .42, width * .7);
    wall.addColorStop(0, WALL); wall.addColorStop(1, WINDOW); context.fillStyle = wall; context.beginPath(); context.roundRect(0, 0, width, height, 28); context.fill();
    const { s, faceY, center, blockY, bw, bh, top } = layout(width, height);
    [0, 1].forEach(host => {
      const cx = center(host), left = cx - bw / 2;
      // A soft contact shadow, then a block seen straight on from just above: its top face recedes evenly on both sides.
      const shadow = context.createRadialGradient(cx, blockY + bh, 0, cx, blockY + bh, bw * .62);
      shadow.addColorStop(0, "rgba(0, 0, 0, .45)"); shadow.addColorStop(1, "rgba(0, 0, 0, 0)");
      context.fillStyle = shadow; context.beginPath(); context.ellipse(cx, blockY + bh + 2 * s, bw * .62, 9 * s, 0, 0, Math.PI * 2); context.fill();
      const lid = context.createLinearGradient(0, blockY - top, 0, blockY); lid.addColorStop(0, "#C08A60"); lid.addColorStop(1, "#A8754E");
      context.fillStyle = lid; context.beginPath(); context.moveTo(left, blockY); context.lineTo(left + top, blockY - top); context.lineTo(left + bw - top, blockY - top); context.lineTo(left + bw, blockY); context.closePath(); context.fill();
      const wood = context.createLinearGradient(0, blockY, 0, blockY + bh); wood.addColorStop(0, "#8E5F3E"); wood.addColorStop(1, "#5A3922");
      context.fillStyle = wood; context.beginPath(); context.roundRect(left, blockY, bw, bh, [0, 0, 3 * s, 3 * s]); context.fill();
      context.strokeStyle = "rgba(40, 22, 12, .28)"; context.lineWidth = Math.max(.75, s);
      [.3, .55, .8].forEach((row, g) => { const y = blockY + row * bh; context.beginPath(); context.moveTo(left + 4 * s, y); context.bezierCurveTo(cx - (24 - g * 14) * s, y + 2.5 * s, cx + (16 + g * 10) * s, y - 2.5 * s, left + bw - 4 * s, y); context.stroke(); });
      context.fillStyle = "rgba(255, 236, 214, .16)"; context.fillRect(left + top, blockY - top, bw - 2 * top, Math.max(1, s));
      // Two thin metal standoffs from the sign's lower edge into the block.
      [-34, 34].forEach(x => {
        const rod = context.createLinearGradient(cx + (x - 2.5) * s, 0, cx + (x + 2.5) * s, 0);
        rod.addColorStop(0, "#2A2230"); rod.addColorStop(.45, "#6B5E6E"); rod.addColorStop(1, "#231B28");
        context.fillStyle = rod; context.fillRect(cx + (x - 2.5) * s, faceY + 76 * s, 5 * s, blockY - top * .5 - faceY - 76 * s);
        context.fillStyle = "#1C1520"; context.beginPath(); context.ellipse(cx + x * s, blockY - top * .5, 5 * s, 2 * s, 0, 0, Math.PI * 2); context.fill();
      });
      context.save(); context.translate(cx, faceY); context.scale(s, s); context.lineCap = "round"; context.lineJoin = "round";
      const glass = tubesByTone(FACES[host], 0);
      context.strokeStyle = "rgba(255, 255, 255, .08)"; context.lineWidth = 6; glass.forEach(([, path]) => context.stroke(path));
      context.lineWidth = 2; glass.forEach(([tone, path]) => { context.strokeStyle = TONES[host][tone] + "3A"; context.stroke(path); });
      context.restore();
    });
  };
  /** One sign's lit tubes, drawn a layer at a time (glow, then glass, then the hot core) so a core
   * never sits under another tube's glow and every join is seamless. Lighter visuals keeps each
   * tube's color without bloom or a core. */
  const drawSign = (context: CanvasRenderingContext2D, width: number, height: number, host: 0 | 1, on: number, open: number, lite: boolean, part: "face" | "mouth") => {
    if (on <= 0) return;
    const { s, faceY, center } = layout(width, height);
    const tubes = tubesByTone(FACES[host].filter(tube => (tube.tone === 2) === (part === "mouth")), open);
    context.save(); context.translate(center(host), faceY); context.scale(s, s); context.lineCap = "round"; context.lineJoin = "round";
    // The face is a cached sprite added onto the wall later; the moving mouth adds its light directly.
    context.globalCompositeOperation = lite || part === "face" ? "source-over" : "lighter";
    tubes.forEach(([tone, path]) => {
      const color = TONES[host][tone];
      if (!lite) { context.shadowColor = color; context.shadowBlur = 20 * on * s; }
      context.strokeStyle = color + hex(on * (lite ? .27 : .42)); context.lineWidth = lite ? 7 : 10; context.stroke(path);
    });
    context.shadowBlur = 0; context.lineWidth = 4;
    tubes.forEach(([tone, path]) => { context.strokeStyle = TONES[host][tone] + hex(on); context.stroke(path); });
    if (!lite) { context.lineWidth = 1.4; tubes.forEach(([tone, path]) => { context.strokeStyle = CORES[host][tone] + hex(on * .9); context.stroke(path); }); }
    context.restore();
  };
  /** A lit sign tints the wall behind it and the top of its block. Fills only, so it adds no tube strokes. */
  const spill = (context: CanvasRenderingContext2D, width: number, height: number, host: 0 | 1, on: number) => {
    const { s, faceY, center, blockY, bw, top } = layout(width, height), cx = center(host), color = TONES[host][0];
    const wall = context.createRadialGradient(cx, faceY, 0, cx, faceY, 150 * s);
    wall.addColorStop(0, color + hex(on * .16)); wall.addColorStop(1, color + "00");
    context.fillStyle = wall; context.fillRect(cx - 150 * s, faceY - 150 * s, 300 * s, 300 * s);
    const lid = context.createLinearGradient(0, blockY - top, 0, blockY);
    lid.addColorStop(0, color + hex(on * .34)); lid.addColorStop(1, color + hex(on * .12));
    context.fillStyle = lid; context.beginPath(); context.moveTo(cx - bw / 2, blockY); context.lineTo(cx - bw / 2 + top, blockY - top); context.lineTo(cx + bw / 2 - top, blockY - top); context.lineTo(cx + bw / 2, blockY); context.closePath(); context.fill();
  };
  // Cache and live drawing use the same face sprite and mouth composition so
  // settling a handoff changes its cost without changing the sign's brightness.
  const drawHost = (context: CanvasRenderingContext2D, width: number, height: number, ratio: number, host: 0 | 1, on: number, open: number, lite: boolean) => {
    if (!lite) spill(context, width, height, host, on);
    context.globalCompositeOperation = lite ? "source-over" : "lighter"; context.globalAlpha = on;
    context.drawImage(litFace(host, width, height, ratio, lite), 0, 0, width, height);
    context.globalCompositeOperation = "source-over"; context.globalAlpha = 1;
    drawSign(context, width, height, host, on, open, lite, "mouth");
  };

  return {
    render(scene: Scene) {
      const { width, height, ratio } = fit(canvas, c), { phase, still, lite } = scene;
      const active = phase === "playing" || phase === "paused";
      // Between turns and stories the signs retain their brightness. A new
      // speaker brightens while the previous speaker dims, including at a boundary.
      const now = !active ? null : phase === "paused" && scene.story ? stageSpeakerAt(scene.story, scene.position) : scene.speaking;
      if (now !== null && now !== lit) {
        from[0] = lights[0]; from[1] = lights[1];
        litAt = lit !== null && phase === "playing" && !still ? scene.time : -Infinity;
        lit = now;
      }
      if (!active) lit = null;
      if (still || phase !== "playing") litAt = -Infinity;
      const progress = smoothstep((scene.time - litAt) / LIGHT_HANDOFF);
      ([0, 1] as const).forEach(host => {
        const target = phase === "waiting" ? still ? .3 : .28 + .18 * Math.sin(scene.time * 1.3 + host * 1.7)
          : !active ? 0 : host !== lit ? .1 : phase === "paused" ? .7 : 1;
        lights[host] = active ? from[host] + (target - from[host]) * progress : target;
      });
      // Both signs are live during the fade. Once settled, the dim sign no
      // longer moves and joins the background until the next speaker change.
      const cachedDim: 0 | 1 | null = back && active && lit !== null && progress === 1 ? lit === 0 ? 1 : 0 : null;
      const wanted = [width, height, ratio, lite, cachedDim].join("|");
      if (back && wanted !== layerKey) {
        layer.width = Math.round(width * ratio); layer.height = Math.round(height * ratio);
        back.setTransform(ratio, 0, 0, ratio, 0, 0);
        drawBack(back, width, height);
        if (cachedDim !== null) drawHost(back, width, height, ratio, cachedDim, lights[cachedDim], 0, lite);
        layerKey = wanted;
      }
      if (back) c.drawImage(layer, 0, 0, width, height); else drawBack(c, width, height);
      ([0, 1] as const).forEach(host => {
        if (host === cachedDim || lights[host] <= 0) return;
        drawHost(c, width, height, ratio, host, lights[host], phase === "playing" && !still && host === lit ? Math.min(1, scene.levels[host] * 1.2) : 0, lite);
      });
      const { s, center, blockY, bh } = layout(width, height);
      c.font = `600 ${Math.max(12, 14 * s)}px ${scene.palette.font}`; c.textAlign = "center";
      ([0, 1] as const).forEach(host => { c.fillStyle = lights[host] >= .7 ? TONES[host][0] : NAME; c.fillText(scene.hosts[host], center(host), blockY + bh + 22 * s); });
      return !still && (phase === "waiting" || phase === "playing");
    },
    dispose() { layer.width = layer.height = 0; faces.clear(); },
  };
}
