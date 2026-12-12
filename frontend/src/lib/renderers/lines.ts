import { stageSpeakerAt } from "@/lib/stage-story";
import { levelHistory } from "@/lib/renderers/history";
import { fit, hostColor, rgba, smoothstep, type Renderer, type Scene } from "@/lib/voice-renderers";

/* Lines: each host's line draws that host's own loudness over the last six seconds,
 * scrolling toward a lit head at "now", so the shape on screen is their voice.
 * The speaker's line is thicker, glows and carries their name in bold. */
const WINDOW = 6;
/** Loudness is lifted perceptually so quiet speech still reads. */
const LIFT = .65;
/** A handoff between hosts runs a light from the old speaker's head to the new one. */
const HANDOFF = .5;

export function linesRenderer(canvas: HTMLCanvasElement): Renderer | null {
  const c = canvas.getContext("2d");
  if (!c) return null;
  const history = levelHistory(WINDOW + .5);
  let story = "", last: 0 | 1 | null = null, handoff = { from: 0 as 0 | 1, to: 1 as 0 | 1, at: -10 };
  return {
    render(scene: Scene) {
      const { width: w, height: h } = fit(canvas, c), { palette, phase, still, lite } = scene;
      history.record(scene);
      const key = scene.story?.key || "";
      if (key !== story) { story = key; last = null; handoff.at = -10; }
      const glow = !palette.light && !lite;
      const active = (phase === "playing" || phase === "paused") && !!scene.story;
      const speaker = !active ? null : phase === "paused" ? stageSpeakerAt(scene.story!, scene.position) : scene.speaking;
      if (phase === "playing" && speaker !== null && last !== null && speaker !== last && !scene.handoff) handoff = { from: last, to: speaker, at: scene.time };
      if (speaker !== null) last = speaker;
      // A quiet dot grid, so the lines carry the stage.
      c.fillStyle = rgba(palette.muted, palette.light ? .22 : .16);
      for (let x = 12; x < w; x += 22) for (let y = 12; y < h; y += 22) c.fillRect(x, y, 1.2, 1.2);
      const narrow = w < 420, left = narrow ? 58 : 70, right = w - (narrow ? 20 : 36), base = [h * .38, h * .66], amp = h * .2;
      const now = history.now(scene), merge = still ? 0 : scene.handoff?.merge || 0, mergeX = w * (scene.handoff?.point || 0), mergeY = h * .51;
      const loud = (host: 0 | 1, ago: number) => Math.pow(history.at(scene, host, ago, .24), LIFT);
      ([0, 1] as const).forEach(host => {
        const color = hostColor(palette, host), speaking = speaker === host;
        // The carrier gives the line texture; the envelope is the host's voice at that moment.
        const height = (when: number) => {
          const ago = Math.max(0, now - when), u = 1 - ago / WINDOW;
          const envelope = still ? (speaking ? .35 * Math.sin(u * Math.PI) : 0) : phase === "playing" || phase === "paused" ? loud(host, ago) : 0;
          const carrier = Math.sin(when * 38 + host) * .7 + Math.sin(when * 71) * .3;
          const breath = phase === "caught-up" && !still ? .04 * Math.sin(scene.time * .8 + u * 3) * (scene.rest?.breath ?? 1) : 0;
          return base[host] - envelope * carrier * amp - breath * amp;
        };
        // Samples sit on a fixed time grid that scrolls left, so each keeps its height as it moves.
        // Sampling at "now minus a fixed offset" instead re-sampled the fast carrier at a new phase
        // every frame, and on small stages the line shimmered instead of scrolling.
        // Points are 2 pixels apart; a stage too narrow for any span still draws its head.
        const span = right - left, step = span > 0 ? WINDOW * 2 / span : WINDOW, grid = Math.floor(now / step) * step, frac = (now - grid) / step;
        const placed: [number, number][] = [[right, height(grid) + (height(grid + step) - height(grid)) * frac]];
        for (let k = 0; ; k++) {
          const x = right - (frac + k) * 2;
          if (x < left) break;
          placed.push([x, height(grid - k * step)]);
        }
        const points = placed.reverse().map(([x, y]): [number, number] => [x * (1 - merge) + mergeX * merge, y * (1 - merge) + mergeY * merge]);
        const line = new Path2D();
        points.forEach(([x, y], index) => { if (index) line.lineTo(x, y); else line.moveTo(x, y); });
        const strength = !active ? phase === "caught-up" || phase === "idle" ? .35 : .5 : speaking ? 1 : .42;
        const tint = phase === "caught-up" || phase === "idle" ? palette.muted : color;
        if (glow && speaking && phase === "playing") { c.save(); c.shadowColor = rgba(color); c.shadowBlur = 18; c.strokeStyle = rgba(color, .35 * (1 - merge)); c.lineWidth = 7; c.stroke(line); c.restore(); }
        // Between stories the lines fade as they gather, leaving one traveling point.
        c.globalAlpha = 1 - merge;
        c.strokeStyle = rgba(tint, strength); c.lineWidth = speaking ? 2.6 : 1.3; c.lineJoin = "round"; c.stroke(line);
        // The head: where now lands on each line, sized by the voice.
        const head = points[points.length - 1], level = phase === "playing" && !still ? loud(host, 0) : speaking ? .5 : 0;
        c.fillStyle = rgba(tint, speaking ? 1 : .5);
        c.beginPath(); c.arc(head[0], head[1], speaking ? 4 + level * 5 : 2.5, 0, Math.PI * 2); c.fill();
        c.font = `${speaking ? 700 : 500} 13px ${palette.font}`; c.textAlign = "left"; c.fillStyle = rgba(speaking ? color : palette.muted);
        c.fillText(scene.hosts[host], narrow ? 10 : 16, base[host] + 4);
        c.globalAlpha = 1;
      });
      if (merge > 0) {
        // Between stories both lines gather into one point that travels with the handoff.
        const color = hostColor(palette, scene.speaking), radius = 14 + (scene.levels[0] + scene.levels[1]) * 8;
        const light = c.createRadialGradient(mergeX, mergeY, 0, mergeX, mergeY, radius);
        light.addColorStop(0, rgba(color, .7)); light.addColorStop(.3, rgba(color, .2)); light.addColorStop(1, rgba(color, 0));
        c.globalAlpha = merge; c.fillStyle = light; c.beginPath(); c.arc(mergeX, mergeY, radius, 0, Math.PI * 2); c.fill();
        c.fillStyle = rgba(color); c.beginPath(); c.arc(mergeX, mergeY, 2.4, 0, Math.PI * 2); c.fill(); c.globalAlpha = 1;
      }
      const since = scene.time - handoff.at;
      if (phase === "playing" && !still && !scene.handoff && since >= 0 && since < HANDOFF) {
        const eased = smoothstep(since / HANDOFF), color = hostColor(palette, handoff.to);
        const x = right + Math.sin(eased * Math.PI) * 26, y = base[handoff.from] + (base[handoff.to] - base[handoff.from]) * eased;
        if (glow) { c.shadowColor = rgba(color); c.shadowBlur = 16; }
        c.fillStyle = rgba(color); c.beginPath(); c.arc(x, y, 5, 0, Math.PI * 2); c.fill(); c.shadowBlur = 0;
      }
      if (phase === "waiting") {
        // One point travels the upper line while the next story is prepared.
        const x = left + (still ? .5 : scene.time * .18 % 1) * (right - left);
        c.fillStyle = rgba(palette.first); c.beginPath(); c.arc(x, base[0], 4, 0, Math.PI * 2); c.fill();
      }
      return !still && (phase === "playing" || phase === "waiting" || phase === "caught-up");
    },
    dispose() {},
  };
}
