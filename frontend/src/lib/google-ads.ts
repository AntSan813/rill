// Google IMA is used only for an operator-configured audio placement.
// The SDK owns VAST tracking; Rill does not fabricate impressions or revenue.
export const imaSDKURL = "https://imasdk.googleapis.com/js/sdkloader/ima3.js";
type Listener = (event: ImaEvent) => void;
type ImaEvent = { type: string; getUserRequestContext?: () => object; getAdsManager?: (audio: HTMLAudioElement) => AdsManager; getAd?: () => { getContentType(): string }; getError?: () => { getErrorCode(): number } };
type EventTarget = { addEventListener(type: string, listener: Listener, capture?: boolean): void };
type AdsManager = EventTarget & { init(width: number, height: number, mode: string): void; start(): void; destroy(): void; setVolume(volume: number): void; getAdSkippableState(): boolean; skip(): void };
type AdsLoader = EventTarget & { requestAds(request: AdsRequest, context: object): void; destroy(): void };
type AdsRequest = { adTagUrl: string; linearAdSlotWidth: number; linearAdSlotHeight: number; nonLinearAdSlotWidth: number; nonLinearAdSlotHeight: number; setAdWillAutoPlay(value: boolean): void; setAdWillPlayMuted(value: boolean): void };
type Ima = { AdDisplayContainer: new (container: HTMLElement, audio: HTMLAudioElement) => { initialize(): void; destroy(): void }; AdsLoader: new (container: object) => AdsLoader; AdsRequest: new () => AdsRequest; AdsManagerLoadedEvent: { Type: { ADS_MANAGER_LOADED: string } }; AdErrorEvent: { Type: { AD_ERROR: string } }; AdEvent: { Type: Record<string, string> }; ViewMode: { NORMAL: string } };
type AdWindow = Window & { google?: { ima?: Ima }; adsbygoogle?: object[] };
const adWindow = () => window as AdWindow;

export function loadAdScript(src: string, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.reject(new DOMException("Canceled", "AbortError"));
  const existing = Array.from(document.scripts).find(script => script.src === src && script.dataset.rillLoaded === "true");
  if (existing) return Promise.resolve();
  return new Promise((resolve, reject) => {
    const script = document.createElement("script"); script.src = src; script.async = true; script.crossOrigin = "anonymous"; script.referrerPolicy = "origin";
    const finish = (error?: Error) => { clearTimeout(timer); signal.removeEventListener("abort", abort); script.onload = null; script.onerror = null; if (error) { script.remove(); reject(error); } else { script.dataset.rillLoaded = "true"; resolve(); } };
    const abort = () => finish(new DOMException("Canceled", "AbortError"));
    const timer = window.setTimeout(() => finish(new Error("Ad SDK unavailable")), 3000);
    script.onload = () => finish(); script.onerror = () => finish(new Error("Ad SDK unavailable")); signal.addEventListener("abort", abort, { once: true }); document.head.append(script);
  });
}
export type NetworkAdState = { kind: "network"; label: "Advertisement"; started: boolean; skippable: boolean };
export type AdResult = "completed" | "skipped" | "no_fill" | "error" | "timeout" | "canceled";
export class GoogleAudioAds {
  private readonly audio = new Audio();
  private readonly node = document.createElement("div");
  private readonly container;
  private readonly loader: AdsLoader;
  private manager: AdsManager | null = null;
  private pending: { loaded: Listener; error: Listener } | null = null;
  private cancelBreak: (() => void) | null = null;
  private initialized = false;
  private destroyed = false;
  constructor(private readonly ima: Ima) {
    this.node.hidden = true; this.node.dataset.rillAudioAd = "true"; document.body.append(this.node);
    this.container = new ima.AdDisplayContainer(this.node, this.audio);
    this.loader = new ima.AdsLoader(this.container);
    this.loader.addEventListener(ima.AdsManagerLoadedEvent.Type.ADS_MANAGER_LOADED, event => this.pending?.loaded(event), false);
    this.loader.addEventListener(ima.AdErrorEvent.Type.AD_ERROR, event => this.pending?.error(event), false);
  }
  // Must be called synchronously by the ordinary Play/Start listening gesture.
  initialize() { if (!this.destroyed && !this.initialized) { this.container.initialize(); this.initialized = true; } }
  ready() { return this.initialized && !this.destroyed; }
  setVolume(value: number) { this.manager?.setVolume(value); }
  skip() { if (this.manager?.getAdSkippableState()) this.manager.skip(); }
  destroy() { if (this.destroyed) return; this.destroyed = true; this.cancelBreak?.(); this.loader.destroy(); this.container.destroy(); this.audio.pause(); this.audio.removeAttribute("src"); this.audio.load(); this.node.remove(); }
  play(tag: string, volume: number, signal: AbortSignal, update: (value: NetworkAdState) => void): Promise<AdResult> {
    if (!this.ready() || signal.aborted || volume <= 0) return Promise.resolve("canceled");
    return new Promise(resolve => {
      const context = {};
      let ended = false, started = false;
      let timer: number;
      const finish = (result: AdResult) => { if (ended) return; ended = true; clearTimeout(timer); signal.removeEventListener("abort", cancel); this.pending = null; this.cancelBreak = null; this.manager?.destroy(); this.manager = null; this.audio.pause(); resolve(!started && (result === "completed" || result === "skipped") ? "no_fill" : result); };
      const cancel = () => finish("canceled"); this.cancelBreak = cancel;
      timer = window.setTimeout(() => finish("timeout"), 3000);
      signal.addEventListener("abort", cancel, { once: true });
      const refresh = () => { if (!ended) update({ kind: "network", label: "Advertisement", started, skippable: this.manager?.getAdSkippableState() || false }); };
      this.pending = {
        error: event => { if (event.getUserRequestContext?.() === context) finish(event.getError?.().getErrorCode() === 303 ? "no_fill" : "error"); },
        loaded: event => {
          if (event.getUserRequestContext?.() !== context || ended || signal.aborted) { event.getAdsManager?.(this.audio).destroy(); return; }
          try {
            this.manager = event.getAdsManager!(this.audio);
            this.manager.addEventListener(this.ima.AdErrorEvent.Type.AD_ERROR, () => finish("error"), false);
            const types = this.ima.AdEvent.Type;
            this.manager.addEventListener(types.LOADED, ad => { const contentType = ad.getAd?.()?.getContentType(); if (!contentType?.startsWith("audio/")) finish("error"); }, false);
            this.manager.addEventListener(types.STARTED, () => { if (ended) return; if (!started) { started = true; clearTimeout(timer); timer = window.setTimeout(() => finish("timeout"), 90_000); } refresh(); }, false);
            for (const name of ["AD_PROGRESS", "SKIPPABLE_STATE_CHANGED"]) this.manager.addEventListener(types[name], refresh, false);
            this.manager.addEventListener(types.SKIPPED, () => finish("skipped"), false);
            this.manager.addEventListener(types.CONTENT_RESUME_REQUESTED, () => finish("completed"), false);
            this.manager.addEventListener(types.ALL_ADS_COMPLETED, () => finish("completed"), false);
            this.manager.setVolume(volume); this.manager.init(1, 1, this.ima.ViewMode.NORMAL); this.manager.start();
          } catch { finish("error"); }
        },
      };
      try {
        const request = new this.ima.AdsRequest();
        const url = new URL(tag); url.searchParams.set("url", `${location.origin}/`); // Never private route/query or content identifiers.
        request.adTagUrl = url.toString(); request.linearAdSlotWidth = 1; request.linearAdSlotHeight = 1; request.nonLinearAdSlotWidth = 1; request.nonLinearAdSlotHeight = 1;
        request.setAdWillAutoPlay(true); request.setAdWillPlayMuted(false); this.loader.requestAds(request, context);
      } catch { finish("error"); }
    });
  }
}
export async function prepareGoogleAudio(signal: AbortSignal) { await loadAdScript(imaSDKURL, signal); if (signal.aborted || !adWindow().google?.ima) throw new Error("Ad SDK unavailable"); return new GoogleAudioAds(adWindow().google!.ima!); }
export function requestGoogleDisplay() { (adWindow().adsbygoogle ||= []).push({}); }
