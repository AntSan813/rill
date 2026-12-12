import { expect, type Page } from "@playwright/test";
import { installRecordingSources, type RecordingSourcesProbe } from "./recording-sources";

export type StageProbe = RecordingSourcesProbe & {
  stageAudio: HTMLAudioElement[];
  stageMoves: { target: string; duration: number; easing: string; frames: Keyframe[] }[];
};

/** Native fixture bytes still load; the media clock follows Playwright's clock
 * so a boundary and its captions can be inspected at exact instants. */
export async function installStageClock(page: Page, capture = false) {
  await installRecordingSources(page);
  const time = new Date("2026-10-08T12:00:00Z");
  await page.clock.install({ time });
  await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await page.addInitScript(capture => {
    if (capture) {
      const origin = Date.now();
      Object.defineProperty(performance, "now", { configurable: true, value: () => Date.now() - origin });
      // The capture cadence starts at zero rather than the browser's launch
      // time; machine load cannot shift the renderer's frame grid.
      window.requestAnimationFrame = callback => window.setTimeout(() => callback(performance.now()), 16);
      window.cancelAnimationFrame = id => clearTimeout(id);
    }
    const probe = window as StageProbe;
    probe.stageAudio = []; probe.stageMoves = [];
    const getContext = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function(type, options) {
      return getContext.call(this, type, type === "webgl" ? { ...options, preserveDrawingBuffer: true } : options);
    };
    const animationTimes = new Map<Animation, number>();
    const animate = Element.prototype.animate;
    Element.prototype.animate = function(frames, options) {
      if (typeof options === "object") probe.stageMoves.push({ target: this.className, duration: Number(options.duration), easing: options.easing || "", frames: frames as Keyframe[] });
      const animation = animate.call(this, frames, options);
      if (capture) { animation.pause(); animationTimes.set(animation, performance.now()); }
      return animation;
    };
    if (capture) document.addEventListener("DOMContentLoaded", () => {
      const update = () => {
        const now = performance.now();
        document.getAnimations().forEach(animation => {
          // Advancing a paused CSS animation can revive it after CSS disables
          // it. Preserve native cancellation before assigning capture time.
          const effect = animation.effect as KeyframeEffect | null;
          if (animation instanceof CSSAnimation && effect?.target && getComputedStyle(effect.target, effect.pseudoElement).animationName === "none") {
            animation.cancel();
            return;
          }
          if (!animationTimes.has(animation)) { animation.pause(); animationTimes.set(animation, now); }
          animation.currentTime = now - animationTimes.get(animation)!;
        });
      };
      const tick = () => { update(); requestAnimationFrame(tick); };
      new MutationObserver(update).observe(document.documentElement, { childList: true, subtree: true, attributes: true });
      requestAnimationFrame(tick);
    }, { once: true });
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio {
      private offset = 0;
      private started = 0;
      private running = false;
      private timer = 0;
      constructor(src?: string) { super(src); probe.stageAudio.push(this); }
      override get duration() { const source = probe.recordingSource(this.src); return source.startsWith("blob:") ? probe.cueDurations[this.src] || 1 : source.includes("/transitions/") ? 3.5 : 60; }
      override get currentTime() { return Math.min(this.duration, this.offset + (this.running ? (performance.now() - this.started) / 1000 * this.playbackRate : 0)); }
      override set currentTime(value: number) { this.offset = value; this.started = performance.now(); this.dispatchEvent(new Event("timeupdate")); }
      override get paused() { return !this.running; }
      override get ended() { return this.currentTime >= this.duration; }
      override play() {
        this.started = performance.now(); this.running = true;
        this.dispatchEvent(new Event("playing"));
        clearInterval(this.timer);
        this.timer = window.setInterval(() => {
          this.dispatchEvent(new Event("timeupdate"));
          if (this.ended) { this.offset = this.duration; this.running = false; clearInterval(this.timer); this.dispatchEvent(new Event("ended")); }
        }, 20);
        return Promise.resolve();
      }
      override pause() {
        this.offset = this.currentTime; const playing = this.running;
        this.running = false; clearInterval(this.timer);
        if (playing) this.dispatchEvent(new Event("pause"));
      }
      override load() { this.offset = 0; this.running = false; clearInterval(this.timer); super.load(); }
    };
  }, capture);
}

export async function stagePosition(page: Page, seconds: number, id: string) {
  await expect.poll(() => page.evaluate(id => (window as StageProbe).stageAudio.some(audio =>
    ((window as StageProbe).recordingSource(audio.src)).includes(`/segments/${id}/audio`) && !audio.paused && !audio.ended,
  ), id), { message: `Story ${id} must actually play before changing media time` }).toBe(true);
  await page.evaluate(({ seconds, id }) => {
    const audio = (window as StageProbe).stageAudio.find(audio => ((window as StageProbe).recordingSource(audio.src)).includes(`/segments/${id}/audio`));
    if (!audio) throw new Error(`Story ${id} recording disappeared before its position changed`);
    audio.currentTime = seconds;
  }, { seconds, id });
  await page.clock.runFor(32);
}

export async function finishStageStory(page: Page, id: string) {
  await stagePosition(page, 60, id);
}

/** Boundary reads use real async responses while media time is frozen. Wait
 * for the actual cue to play before advancing its clock through `ended`. */
export async function finishStageBoundary(page: Page, id: string, nextID: string) {
  await finishStageStory(page, id);
  await advanceStageBoundary(page, nextID);
}

/** Finish a boundary after any held preparation/read has been released. */
export async function advanceStageBoundary(page: Page, nextID: string) {
  await expect.poll(() => page.evaluate(() => (window as StageProbe).stageAudio.some(audio =>
    !((window as StageProbe).recordingSources[audio.src]) && audio.src.startsWith("blob:") && !audio.paused && !audio.ended,
  )), { message: "The story boundary cue must start before advancing media time" }).toBe(true);
  await page.clock.runFor(1200);
  await expect.poll(() => page.evaluate(nextID => (window as StageProbe).stageAudio.some(audio =>
    ((window as StageProbe).recordingSource(audio.src)).includes(`/segments/${nextID}/audio`) && !audio.paused && !audio.ended,
  ), nextID), { message: `Story ${nextID} must actually play after the cue` }).toBe(true);
}
