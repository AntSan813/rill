import type { BrowserContext } from "@playwright/test";
import type { GoogleAdConfig } from "../../src/lib/advertising-api";

// Entire Google SDK and creatives are fictional local fixtures. No Google request is sent.
export const placement: GoogleAdConfig = { audio_enabled: true, display_enabled: true, audio_tag_url: "https://pubads.g.doubleclick.net/gampad/ads?iu=/0/fictional_fixture&ad_type=audio&env=instream&vpmute=0&gdfp_req=1&output=vast", display_client: "ca-pub-0000000000000000", display_slot: "0000000000" };
export type Probe = Window & { fictionalAds: { initialized: number; requests: string[]; display: number; destroyed: number; outcome: string; manager?: { emit(name: string): void }; emitLoaded?: () => void; emitError?: (code: number) => void } };
export async function googleFixture(context: BrowserContext, outcome = "fill") {
 let scripts = 0;
 await context.addInitScript(outcome => { (window as Probe).fictionalAds = { initialized: 0, requests: [], display: 0, destroyed: 0, outcome }; }, outcome);
 await context.route("https://imasdk.googleapis.com/**", async route => {
  scripts++;
  await route.fulfill({ contentType: "application/javascript", body: `// Fictional SDK for regression tests; never advertiser inventory.
  (() => {
    const probe = window.fictionalAds;
    class Events { constructor(){this.listeners={};} addEventListener(name, fn){(this.listeners[name] ||= []).push(fn);} emit(name, event={}){for(const fn of this.listeners[name] || []) fn({type:name,...event});} }
    class Manager extends Events { init(){} setVolume(){} getAdSkippableState(){return true;} destroy(){probe.destroyed++;} start(){this.emit('loaded',{getAd:()=>({getContentType:()=> 'audio/mp3'})});this.emit('started');} skip(){this.emit('skipped');} }
    class Loader extends Events { requestAds(request, context){probe.requests.push(request.adTagUrl);const loaded=()=>{const manager=new Manager();probe.manager=manager;this.emit('manager',{getUserRequestContext:()=>context,getAdsManager:()=>manager});};probe.emitLoaded=loaded;probe.emitError=code=>this.emit('error',{getUserRequestContext:()=>context,getError:()=>({getErrorCode:()=>code})});if(probe.outcome==='fill') loaded();else if(probe.outcome==='no_fill')probe.emitError(303);else if(probe.outcome==='error')probe.emitError(400);} destroy(){} }
    window.google={ima:{AdDisplayContainer:class{initialize(){probe.initialized++;}destroy(){}},AdsLoader:Loader,AdsRequest:class{setAdWillAutoPlay(){}setAdWillPlayMuted(){}},AdsManagerLoadedEvent:{Type:{ADS_MANAGER_LOADED:'manager'}},AdErrorEvent:{Type:{AD_ERROR:'error'}},AdEvent:{Type:{LOADED:'loaded',STARTED:'started',SKIPPED:'skipped',CONTENT_RESUME_REQUESTED:'resume',ALL_ADS_COMPLETED:'all',AD_PROGRESS:'progress',SKIPPABLE_STATE_CHANGED:'skippable'}},ViewMode:{NORMAL:'normal'}}};
  })();` });
 });
 await context.route("https://pagead2.googlesyndication.com/**", route => route.fulfill({ contentType: "application/javascript", body: "// Fictional display SDK. window.adsbygoogle is fixture-only.\nwindow.adsbygoogle={push(){window.fictionalAds.display++;}};" }));
 return { scripts: () => scripts };
}
