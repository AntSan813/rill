import { expect, test, type Page } from "@playwright/test";

async function openCanvasFixture(page: Page) {
  await page.route("**/stage-continuity-fixture", route => route.fulfill({ contentType: "text/html", body: '<!doctype html><div id="root"></div>' }));
  await page.goto("/stage-continuity-fixture");
}

for (const lite of [false, true]) for (const update of ["speaker", "story"] as const) test(`Neon faces ${lite ? "Lighter visuals" : "normal"} keeps sign brightness continuous across a ${update} update`, async ({ page }) => {
  await openCanvasFixture(page);
  const pictures = await page.evaluate(async lite => {
    const { neonRenderer } = await import("/src/lib/renderers/neon.ts");
    const { readPalette } = await import("/src/lib/voice-renderers.ts");
    const canvas = document.createElement("canvas");
    canvas.style.width = "470px"; canvas.style.height = "360px";
    document.getElementById("root")!.append(canvas);
    const draw = neonRenderer(canvas)!;
    const story = { key: "first", duration: 60, turns: [], levels: null, frame: 0 };
    const scene = { phase: "playing" as const, levels: [0, 0] as const, speaking: 0 as 0 | 1, story, position: 0, time: 0, dt: 1 / 60, still: false, lite, palette: readPalette(canvas), hosts: ["Mara", "Jules"] as const };
    // The eyes contain only the fixed sign; mouths and host labels vary independently.
    const eyes = () => ([0, 1] as const).map(host => {
      const ratio = canvas.width / 470;
      const pixels = canvas.getContext("2d")!.getImageData(Math.round((host ? 295 : 59) * ratio), Math.round(113 * ratio), Math.round(116 * ratio), Math.round(65 * ratio)).data;
      let sum = 0;
      for (let index = 0; index < pixels.length; index += 4) sum += pixels[index] + pixels[index + 1] + pixels[index + 2];
      return sum / (pixels.length / 4);
    });
    draw.render(scene);
    const start = eyes();
    const changes = [0, .05, .10, .15, .20, .25, .30, .35, .40, .50].map(seconds => {
      draw.render({ ...scene, speaking: 1, time: 1 + seconds });
      return eyes();
    });
    // Updating the story with the same speaker must retain the current signs.
    const beforeStory = eyes();
    draw.render({ ...scene, speaking: 1, time: 2, story: { ...story, key: "second" } });
    const afterStory = eyes();
    // A new story/voice-map can arrive while the signs are trading brightness;
    // that React feed update must not restart or suddenly complete the handoff.
    const second = { ...scene, speaking: 0 as const, story: { ...story, key: "second" } };
    draw.render({ ...second, time: 3 });
    draw.render({ ...second, time: 3.075 });
    const duringHandoff = eyes();
    draw.render({ ...second, time: 3.075, story: { ...story, key: "third" } });
    const afterHandoffUpdate = eyes();
    draw.dispose();
    return { start, changes, beforeStory, afterStory, duringHandoff, afterHandoffUpdate };
  }, lite);
  if (update === "speaker") {
    // Brightness rises smoothly into the incoming turn: no neon "power-on" flash,
    // drop to black, or restart during that turn. The old face dims alongside it.
    for (let index = 1; index < pictures.changes.length; index++) {
      expect(pictures.changes[index][1], `incoming face at frame ${index}`).toBeGreaterThanOrEqual(pictures.changes[index - 1][1] - 1);
      expect(pictures.changes[index][0], `outgoing face at frame ${index}`).toBeLessThanOrEqual(pictures.changes[index - 1][0] + 1);
    }
    expect(pictures.changes.at(-1)![1]).toBeGreaterThan(pictures.start[1] + 5);
    expect(pictures.changes.at(-1)![0]).toBeLessThan(pictures.start[0] - 5);
  } else {
    expect(pictures.afterStory).toEqual(pictures.beforeStory);
    expect(pictures.afterHandoffUpdate).toEqual(pictures.duringHandoff);
  }
});

for (const lite of [false, true]) test(`Neon faces ${lite ? "Lighter visuals" : "normal"} caches the dimmed sign after each brightness handoff`, async ({ page }) => {
  await openCanvasFixture(page);
  const costs = await page.evaluate(async lite => {
    const { neonRenderer } = await import("/src/lib/renderers/neon.ts");
    const { readPalette } = await import("/src/lib/voice-renderers.ts");
    const canvas = document.createElement("canvas");
    canvas.style.width = "470px"; canvas.style.height = "360px";
    document.getElementById("root")!.append(canvas);
    const draw = neonRenderer(canvas)!;
    const story = { key: "first", duration: 60, turns: [], levels: null, frame: 0 };
    const scene = { phase: "playing" as const, levels: [.5, .5] as const, speaking: 0 as 0 | 1, story, position: 0, time: 0, dt: 1 / 60, still: false, lite, palette: readPalette(canvas), hosts: ["Mara", "Jules"] as const };
    const counts = { draws: 0, strokes: 0 };
    // Include cached canvases: rebuilding the dimmed sign every frame would
    // otherwise hide the same cost behind an apparently cheap visible canvas.
    const prototype = CanvasRenderingContext2D.prototype;
    const drawImage = prototype.drawImage, stroke = prototype.stroke;
    prototype.drawImage = function (...args: unknown[]) { counts.draws++; Reflect.apply(drawImage, this, args); };
    prototype.stroke = function (...args: unknown[]) { counts.strokes++; Reflect.apply(stroke, this, args); };
    const frame = (time: number, speaking: 0 | 1, key = "first") => {
      counts.draws = counts.strokes = 0;
      draw.render({ ...scene, time, speaking, story: { ...story, key } });
      return { ...counts };
    };
    try {
      frame(0, 0); // Initial sprites and background may be built once.
      const first = [frame(.05, 0), frame(.10, 0)];
      frame(1, 1);
      const fading = frame(1.09, 1);
      frame(1.25, 1); // Finish the 180 ms handoff and build its settled layer.
      const second = [frame(1.30, 1), frame(1.40, 1), frame(1.40, 1, "second")];
      frame(2, 0, "second");
      frame(2.25, 0, "second");
      const third = [frame(2.30, 0, "second"), frame(2.40, 0, "third")];
      return { first, fading, second, third };
    } finally {
      prototype.drawImage = drawImage; prototype.stroke = stroke; draw.dispose();
    }
  }, lite);
  const strokes = lite ? 2 : 3;
  // Only the moving mouth and lit face remain live after the fade. The other
  // sign is part of the background, including after either host/story changes.
  for (const cost of [...costs.first, ...costs.second, ...costs.third]) {
    expect(cost).toEqual({ draws: 2, strokes });
  }
  expect(costs.fading).toEqual({ draws: 3, strokes: strokes * 2 });
});

for (const style of ["cover", "neon", "disc", "lines"] as const) test(`the shared ${style} stage retains its canvas and renderer across speaker and story updates`, async ({ page }) => {
  await openCanvasFixture(page);
  const probe = await page.evaluate(async style => {
    const refresh = (await import("/@react-refresh")).default;
    refresh.injectIntoGlobalHook(window);
    window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type;
    window.__vite_plugin_react_preamble_installed__ = true;
    // Use the transformed module's React URL so the fixture and hooks share one React.
    const source = await (await fetch("/src/components/player-stage.tsx")).text();
    const reactURL = source.match(/from "([^"]*\/react\.js[^"]*)"/)![1];
    const clientSource = await (await fetch("/tests/fixtures/feedback-app.tsx")).text();
    const clientURL = clientSource.match(/from "([^"]*\/react-dom_client\.js[^"]*)"/)![1];
    const { default: React } = await import(reactURL);
    const { default: { createRoot } } = await import(clientURL);
    const { stageRenderers } = await import("/src/lib/renderers/index.ts");
    const factory = stageRenderers[style];
    let creates = 0, disposals = 0, speaker = 0 as 0 | 1;
    stageRenderers[style] = canvas => {
      creates++;
      const renderer = factory(canvas)!;
      return { ...renderer, dispose() { disposals++; renderer.dispose(); } };
    };
    const { PlayerStage } = await import("/src/components/player-stage.tsx");
    const root = createRoot(document.getElementById("root")!);
    const story = { key: "first", duration: 60, turns: [{ slot: 0, start: 0, end: 30 }, { slot: 1, start: 30, end: 60 }], levels: null, frame: 0 };
    let feed = { phase: "playing" as const, story, hosts: ["Mara", "Jules"] as const, sample: () => ({ speaking: speaker, levels: speaker ? [0, .5] as const : [.5, 0] as const }), position: () => speaker ? 31 : 1, boundary: () => null };
    const render = () => root.render(React.createElement("div", { style: { width: 470, height: 470 } }, React.createElement(PlayerStage, { style, feed, wake: [speaker] })));
    const picture = () => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
    render(); await picture(); await picture();
    const canvas = document.querySelector<HTMLCanvasElement>(".player-stage canvas")!;
    let resizes = 0;
    const dimensions = ["width", "height"] as const;
    const setters = dimensions.map(name => Object.getOwnPropertyDescriptor(HTMLCanvasElement.prototype, name)!);
    dimensions.forEach((name, index) => Object.defineProperty(canvas, name, {
      configurable: true, get() { return setters[index].get!.call(canvas); },
      set(value: number) { resizes++; setters[index].set!.call(canvas, value); },
    }));
    const opening = { creates, disposals, draws: Number(canvas.parentElement!.dataset.draws) };
    speaker = 1; render(); await picture(); await picture();
    const afterSpeaker = { creates, disposals, sameCanvas: canvas === document.querySelector(".player-stage canvas"), draws: Number(canvas.parentElement!.dataset.draws) };
    feed = { ...feed, story: { ...story, key: "second" } }; render(); await picture(); await picture();
    const afterStory = { creates, disposals, sameCanvas: canvas === document.querySelector(".player-stage canvas"), draws: Number(canvas.parentElement!.dataset.draws) };
    root.unmount();
    return { opening, afterSpeaker, afterStory, resizes, finalDisposals: disposals };
  }, style);
  expect(probe.opening.creates).toBe(1);
  expect(probe.opening.disposals).toBe(0);
  for (const update of [probe.afterSpeaker, probe.afterStory]) {
    expect(update.creates).toBe(1);
    expect(update.disposals).toBe(0);
    expect(update.sameCanvas).toBe(true);
    expect(update.draws).toBeGreaterThan(probe.opening.draws);
  }
  expect(probe.resizes).toBe(0);
  expect(probe.finalDisposals).toBe(1);
});
