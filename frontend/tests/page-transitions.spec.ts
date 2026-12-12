import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { fixture, noProduction } from "./fixtures/creator";
import { openSection, openStudio } from "./fixtures/navigation";

type Named = { name: string; tag: string; text: string; className: string; width: number; textWidth: number; padding: number };
type Transition = { before: Named[]; after: Named[]; ready: boolean; error: string; finished: boolean };
type MotionWindow = Window & { pageMotion: { pause: boolean; calls: Transition[] } };
const layouts = [
  { name: "desktop-dark", width: 1440, height: 900, theme: "dark" },
  { name: "desktop-light", width: 1440, height: 900, theme: "light" },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" },
  { name: "phone-light", width: 390, height: 844, theme: "light" },
] as const;

async function probe(page: Page) {
  await page.addInitScript(() => {
    const state = (window as MotionWindow).pageMotion = { pause: true, calls: [] };
    const start = document.startViewTransition;
    const names = () => Array.from(document.querySelectorAll<HTMLElement>("body *")).flatMap(element => {
      const style = getComputedStyle(element), name = style.viewTransitionName;
      const range = document.createRange(); range.selectNodeContents(element);
      return ["station-art", "station-title", "story-title"].includes(name)
        ? [{ name, tag: element.tagName, text: element.textContent || "", className: element.className, width: element.getBoundingClientRect().width, textWidth: range.getBoundingClientRect().width, padding: parseFloat(style.paddingLeft) + parseFloat(style.paddingRight) }] : [];
    });
    document.startViewTransition = function (options) {
      const call: Transition = { before: names(), after: [], ready: false, error: "", finished: false };
      state.calls.push(call);
      const transition = start.call(this, async () => {
        if (typeof options === "function") await options();
        else await options?.update?.();
        call.after = names();
      });
      void transition.ready.then(() => {
        if (state.pause) for (const animation of document.getAnimations()) {
          if (animation.effect instanceof KeyframeEffect && animation.effect.pseudoElement?.startsWith("::view-transition")) {
            animation.pause(); animation.currentTime = 0;
          }
        }
        call.ready = true;
      }, error => { call.error = String(error); });
      void transition.finished.then(() => { call.finished = true; }, error => { call.error = String(error); });
      return transition;
    };
  });
}

const calls = (page: Page) => page.evaluate(() => (window as MotionWindow).pageMotion.calls);
const names = (page: Page) => page.locator("body *").evaluateAll(elements => elements.map(element => getComputedStyle(element).viewTransitionName).filter(name => ["station-art", "station-title", "story-title"].includes(name)));

async function ready(page: Page, count: number) {
  await expect.poll(async () => (await calls(page)).length).toBe(count);
  await expect.poll(async () => (await calls(page)).at(-1)?.ready).toBe(true);
  const transition = (await calls(page)).at(-1)!;
  expect(transition.error).toBe("");
  return transition;
}

async function finish(page: Page) {
  await page.evaluate(() => {
    for (const animation of document.getAnimations()) {
      if (animation.effect instanceof KeyframeEffect && animation.effect.pseudoElement?.startsWith("::view-transition")) animation.finish();
    }
  });
  await expect.poll(async () => (await calls(page)).at(-1)?.finished).toBe(true);
  await expect.poll(() => names(page)).toEqual([]);
  await expect(page.locator("html")).not.toHaveAttribute("data-story-transition");
}

async function fixedDocument(page: Page) {
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
}

async function capture(page: Page, name: string) {
  await fixedDocument(page);
  if (!process.env.RILL_M6_CAPTURE_DIR) return;
  await mkdir(process.env.RILL_M6_CAPTURE_DIR, { recursive: true });
  await page.screenshot({ path: join(process.env.RILL_M6_CAPTURE_DIR, `${name}.png`) });
}

async function frames(page: Page, name: string) {
  await fixedDocument(page);
  if (!process.env.RILL_M6_CAPTURE_DIR) return;
  const directory = join(process.env.RILL_M6_CAPTURE_DIR, name);
  await mkdir(directory, { recursive: true });
  const duration = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--motion-gentle")));
  for (let step = 0; step <= 6; step++) {
    await page.evaluate(async time => {
      for (const animation of document.getAnimations()) {
        if (animation.effect instanceof KeyframeEffect && animation.effect.pseudoElement?.startsWith("::view-transition")) animation.currentTime = time;
      }
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    }, duration * step / 6);
    await capture(page, `${name}/frame-${step}`);
  }
}

async function setup(page: Page, layout: typeof layouts[number] = layouts[0], path = "/stations") {
  await page.setViewportSize(layout);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await probe(page);
  const state = await fixture(page, { theme: layout.theme });
  await page.goto(path);
  await expect(page.getByRole("heading", { name: path === "/stations" ? "Stations" : "Stories", exact: true })).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  return state;
}

function stationPair(transition: Transition, opening: boolean) {
  expect(transition.before.map(element => element.name)).toEqual(["station-art", "station-title"]);
  expect(transition.after.map(element => element.name)).toEqual(["station-art", "station-title"]);
  expect(transition.before[1]).toMatchObject({ tag: opening ? "H2" : "H1", text: "Fixture Creator Desk" });
  expect(transition.after[1]).toMatchObject({ tag: opening ? "H1" : "H2", text: "Fixture Creator Desk" });
  for (const title of [transition.before[1], transition.after[1]]) expect(title.width).toBeLessThanOrEqual(title.textWidth + title.padding + 2);
}

function storyPair(transition: Transition, opening: boolean) {
  expect(transition.before).toHaveLength(1); expect(transition.after).toHaveLength(1);
  expect(transition.before[0]).toMatchObject({ name: "story-title", tag: opening ? "H3" : "H2", text: "Fictional saved reporting" });
  expect(transition.after[0]).toMatchObject({ name: "story-title", tag: opening ? "H2" : "H3", text: "Fictional saved reporting" });
  for (const title of [transition.before[0], transition.after[0]]) expect(title.width).toBeLessThanOrEqual(title.textWidth + title.padding + 2);
}

for (const layout of layouts) {
  test(`station card and header pair only the chosen art and title ${layout.name}`, async ({ page }) => {
    test.setTimeout(90_000);
    const state = await setup(page, layout);
    await capture(page, `station-directory-${layout.name}`);
    let count = 0;
    for (const entry of ["art", "action", "title"] as const) {
      const card = page.locator(".station-card").filter({ has: page.getByRole("heading", { name: "Fixture Creator Desk", exact: true }) });
      await card.locator(entry === "art" ? ".station-card-art" : entry === "title" ? ".station-card-title" : ".station-card-actions a").click();
      stationPair(await ready(page, ++count), true);
      expect(await names(page)).toEqual(["station-art", "station-title"]);
      if (entry === "art") await frames(page, `station-open-${layout.name}`);
      await finish(page);
      await expect(page.getByRole("heading", { name: "Fixture Creator Desk", exact: true })).toBeVisible();
      if (entry === "art") await capture(page, `station-header-${layout.name}`);
      await page.getByRole("link", { name: "All stations", exact: true }).click();
      stationPair(await ready(page, ++count), false);
      await expect(card.locator(".station-card-art")).toBeInViewport({ ratio: 1 });
      await expect(card.locator("h2")).toBeInViewport({ ratio: 1 });
      if (entry === "art") await frames(page, `station-close-${layout.name}`);
      await finish(page);
    }
    await fixedDocument(page); noProduction(state);
  });

  test(`story title and source count pair with the accessible dialog title ${layout.name}`, async ({ page }) => {
    test.setTimeout(90_000);
    const state = await setup(page, layout, "/stories");
    await expect(page.locator(".library-title")).toBeVisible();
    await capture(page, `story-library-${layout.name}`);
    let count = 0;
    for (const entry of ["title", "sources"] as const) {
      const trigger = page.locator(entry === "title" ? ".library-title" : ".library-source-link");
      await trigger.click();
      storyPair(await ready(page, ++count), true);
      expect(await names(page)).toEqual(["story-title"]);
      for (const chrome of [".app-header", ".persistent-player", ".mobile-nav", ".persistent-player .rill-mark"]) await expect(page.locator(chrome)).toHaveCSS("view-transition-name", "none");
      const dialog = page.getByRole("dialog", { name: "Fictional saved reporting", exact: true });
      await expect(dialog).toBeVisible();
      await expect(dialog.getByRole("tab", { name: "Sources 1", exact: true })).toBeFocused();
      if (entry === "title") await frames(page, `story-open-${layout.name}`);
      await finish(page);
      await expect(page.locator(".app-header")).toHaveCSS("view-transition-name", "app-header");
      await page.keyboard.press("Shift+Tab");
      expect(await dialog.evaluate(element => element.contains(document.activeElement))).toBe(true);
      await dialog.getByRole("button", { name: "Close", exact: true }).focus();
      await page.keyboard.press("Tab");
      await expect(dialog.getByRole("tab", { name: "Sources 1", exact: true })).toBeFocused();
      if (entry === "title") await capture(page, `story-dialog-${layout.name}`);
      await page.keyboard.press("Escape");
      storyPair(await ready(page, ++count), false);
      if (entry === "title") await frames(page, `story-close-${layout.name}`);
      await finish(page);
      await expect(dialog).toHaveCount(0);
      await expect(trigger).toBeFocused();
    }
    await fixedDocument(page); noProduction(state);
  });
}

test("shared element durations and curves follow changed motion tokens", async ({ page }) => {
  const state = await setup(page);
  await page.evaluate(() => {
    document.documentElement.style.setProperty("--motion-gentle", "675ms");
    document.documentElement.style.setProperty("--motion-ease-move", "cubic-bezier(.3, 0, .7, 1)");
    document.documentElement.style.setProperty("--motion-quick", ".18s");
    document.documentElement.style.setProperty("--motion-standard", "315ms");
    document.documentElement.style.setProperty("--motion-ease-out", "cubic-bezier(.1, .7, .2, 1)");
  });
  await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click();
  stationPair(await ready(page, 1), true);
  const timings = () => page.evaluate(() => document.getAnimations().flatMap(animation => {
    const effect = animation.effect;
    return effect instanceof KeyframeEffect && ["::view-transition-group(station-art)", "::view-transition-group(station-title)", "::view-transition-group(story-title)"].includes(effect.pseudoElement || "")
      ? [{ duration: effect.getTiming().duration, easing: getComputedStyle(document.documentElement, effect.pseudoElement!).animationTimingFunction }] : [];
  }));
  expect(await timings()).toEqual(Array(2).fill({ duration: 675, easing: "cubic-bezier(0.3, 0, 0.7, 1)" }));
  const fades = (name: string) => page.evaluate(name => ["old", "new"].map(side => {
    const style = getComputedStyle(document.documentElement, `::view-transition-${side}(${name})`);
    const duration = style.animationDuration;
    return { duration: parseFloat(duration) * (duration.endsWith("ms") ? 1 : 1000), easing: style.animationTimingFunction };
  }), name);
  for (const name of ["station-art", "station-title"]) expect(await fades(name)).toEqual([{ duration: 180, easing: "cubic-bezier(0.1, 0.7, 0.2, 1)" }, { duration: 315, easing: "cubic-bezier(0.1, 0.7, 0.2, 1)" }]);
  await finish(page);
  await openSection(page, "Stories"); await ready(page, 2); await finish(page);
  await page.locator(".library-title").click(); storyPair(await ready(page, 3), true);
  expect(await timings()).toEqual([{ duration: 675, easing: "cubic-bezier(0.3, 0, 0.7, 1)" }]);
  expect(await fades("story-title")).toEqual([{ duration: 180, easing: "cubic-bezier(0.1, 0.7, 0.2, 1)" }, { duration: 315, easing: "cubic-bezier(0.1, 0.7, 0.2, 1)" }]);
  await finish(page); noProduction(state);
});

test("changing to reduced motion starts no route or dialog transitions", async ({ page }) => {
  test.setTimeout(90_000);
  const state = await setup(page);
  await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click(); stationPair(await ready(page, 1), true); await finish(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.getByRole("link", { name: "All stations", exact: true }).click();
  for (const entry of [".station-card-art", ".station-card-title", ".station-card-actions a"]) {
    await page.locator(".station-card").filter({ has: page.getByRole("heading", { name: "Fixture Creator Desk", exact: true }) }).locator(entry).click();
    await expect(page.locator(".station-detail-heading h1")).toHaveText("Fixture Creator Desk");
    await page.getByRole("link", { name: "All stations", exact: true }).click();
  }
  await openSection(page, "Stories");
  for (const entry of [".library-title", ".library-source-link"]) {
    const trigger = page.locator(entry);
    await trigger.click(); await expect(page.getByRole("dialog", { name: "Fictional saved reporting", exact: true })).toBeVisible();
    await page.keyboard.press("Escape"); await expect(page.getByRole("dialog")).toHaveCount(0); await expect(trigger).toBeFocused();
  }
  expect(await calls(page)).toHaveLength(1); expect(await names(page)).toEqual([]);
  expect(await page.evaluate(() => document.getAnimations().length)).toBe(0);
  noProduction(state);
});

test("station and Studio tabs start no page transition", async ({ page }) => {
  const state = await setup(page);
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices: [], auditions_available: false } }));
  await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click(); stationPair(await ready(page, 1), true); await finish(page);
  const navigation = page.getByRole("navigation", { name: "Station sections", exact: true });
  await navigation.getByRole("link", { name: "Stories", exact: true }).click();
  await expect(page.getByText("No segments have been published here yet.", { exact: true })).toBeVisible();
  expect(await calls(page)).toHaveLength(1);
  await openStudio(page, "Hosts & voices"); await expect(page.getByRole("heading", { name: "Hosts", exact: true })).toBeVisible();
  expect(await calls(page)).toHaveLength(1);
  await openStudio(page, "Details"); await expect(page.getByLabel("Station name", { exact: true })).toBeVisible();
  expect(await calls(page)).toHaveLength(1);
  await navigation.getByRole("link", { name: "About", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Reporting from", exact: true })).toBeVisible();
  expect(await calls(page)).toHaveLength(1); expect(await names(page)).toEqual([]); noProduction(state);
});

test("All stations reverses the header from Stories and Studio without animating tabs", async ({ page }) => {
  const state = await setup(page, layouts[2]);
  let count = 0;
  for (const section of ["Stories", "Studio"]) {
    await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click();
    stationPair(await ready(page, ++count), true); await finish(page);
    await page.getByRole("navigation", { name: "Station sections", exact: true }).getByRole("link", { name: section, exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/stations/creator-desk/${section.toLowerCase()}$`));
    expect(await calls(page)).toHaveLength(count); expect(await names(page)).toEqual([]);
    await page.getByRole("link", { name: "All stations", exact: true }).click();
    stationPair(await ready(page, ++count), false);
    const card = page.locator(".station-card").filter({ has: page.getByRole("heading", { name: "Fixture Creator Desk", exact: true }) });
    await expect(card.locator(".station-card-art")).toBeInViewport({ ratio: 1 });
    await expect(card.locator("h2")).toBeInViewport({ ratio: 1 });
    await finish(page);
  }
  await fixedDocument(page); noProduction(state);
});

test("an unsupported browser opens and closes the story instantly with focus preserved", async ({ page }) => {
  const state = await setup(page, layouts[0], "/stories");
  const trigger = page.locator(".library-title");
  await trigger.click(); storyPair(await ready(page, 1), true); await finish(page);
  await page.evaluate(() => Object.defineProperty(document, "startViewTransition", { value: undefined, configurable: true }));
  await page.keyboard.press("Escape"); await expect(trigger).toBeFocused();
  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "Fictional saved reporting", exact: true });
  await expect(dialog).toBeVisible(); await expect(dialog.getByRole("tab", { name: "Sources 1", exact: true })).toBeFocused();
  expect(await dialog.evaluate(element => element.getAnimations().length)).toBe(0);
  await dialog.getByRole("button", { name: "Close", exact: true }).click(); await expect(dialog).toHaveCount(0); await expect(trigger).toBeFocused();
  expect(await calls(page)).toHaveLength(1); expect(await names(page)).toEqual([]); noProduction(state);
});

for (const absent of ["off screen", "removed"] as const) test(`closing a story skips the reverse transition when its row is ${absent}`, async ({ page }) => {
  const state = await setup(page, layouts[0], "/stories");
  await page.locator(".library-title").click(); storyPair(await ready(page, 1), true); await finish(page);
  await page.locator(".story-library").evaluate((element, absent) => {
    if (absent === "removed") element.querySelector(".library-story")!.remove();
    else { (element as HTMLElement).style.paddingBottom = "1600px"; element.scrollTop = 800; }
  }, absent);
  await page.keyboard.press("Escape"); await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await calls(page)).toHaveLength(1); expect(await names(page)).toEqual([]); noProduction(state);
});

test("closing during the opening transition replaces it and clears both title names", async ({ page }) => {
  const state = await setup(page, layouts[0], "/stories");
  const trigger = page.locator(".library-title");
  await trigger.click(); storyPair(await ready(page, 1), true);
  await page.keyboard.press("Escape"); storyPair(await ready(page, 2), false); await finish(page);
  await expect(page.getByRole("dialog")).toHaveCount(0); await expect(trigger).toBeFocused();
  expect((await calls(page))[0].finished).toBe(true); noProduction(state);
});
