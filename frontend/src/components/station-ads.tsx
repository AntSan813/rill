import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { Player } from "@/hooks/use-player";
import { type GoogleAdConfig } from "@/lib/advertising-api";
import { loadAdScript, requestGoogleDisplay, type NetworkAdState } from "@/lib/google-ads";
import type { SponsorAdState } from "@/lib/sponsor-spots";
import "@/components/station-ads.css";
import "@/components/audio-advertisement.css";

/** Display inventory stays exclusively in the station listening view. */
export function StationAds({ player, config }: { player: Player; config: GoogleAdConfig | null }) {
  const active = player.station && (player.phase === "playing" && player.audible || player.adBreak?.kind === "network" && player.adBreak.started);
  return config?.display_enabled && player.station && player.phase !== "idle"
    ? <StationDisplayAd key={`${config.display_client}:${config.display_slot}`} config={config} active={active} /> : null;
}
export function StationDisplayAd({ config, active, className }: { config: GoogleAdConfig; active: boolean; className?: string }) {
  const [loaded, setLoaded] = useState(false);
  const requested = useRef(false);
  const slot = useRef<HTMLModElement | null>(null);
  const [unfilled, setUnfilled] = useState(false);
  useEffect(() => { const element = slot.current; if (!element) return; const observer = new MutationObserver(() => setUnfilled(element.dataset.adStatus === "unfilled")); observer.observe(element, { attributes: true, attributeFilter: ["data-ad-status"] }); return () => observer.disconnect(); }, []);
  useEffect(() => {
    if (!active || requested.current) return;
    const controller = new AbortController();
    void loadAdScript(`https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js?client=${config.display_client}`, controller.signal).then(() => {
      if (controller.signal.aborted || requested.current) return;
      try { requested.current = true; requestGoogleDisplay(); setLoaded(true); } catch { /* No fill never blocks listening. */ }
    }).catch(() => {});
    return () => controller.abort();
  }, [active, config.display_client]);
  return <aside className={className ? `station-ad-slot ${className}` : "station-ad-slot"} aria-label="Advertisement" hidden={!active || unfilled} data-loaded={loaded}>
    <span>Advertisement</span>
    <ins ref={slot} className="adsbygoogle" style={{ display: "block", width: "100%", height: "90px" }} data-ad-client={config.display_client} data-ad-slot={config.display_slot} data-ad-format="horizontal" data-full-width-responsive="false" />
  </aside>;
}
export const audioAdTitle = (ad: NetworkAdState | SponsorAdState) => ad.kind === "sponsor" ? ad.sponsor : ad.started ? "A word from our sponsor" : "Checking for an advertisement";
export function AudioAdvertisement({ ad, player }: { ad: NetworkAdState | SponsorAdState; player: Player }) {
  return <div className="audio-advertisement" role="region" aria-label="Audio advertisement" aria-live="polite">
    <span className="section-kicker">Advertisement</span>
    <h2>{audioAdTitle(ad)}</h2>
    {ad.kind === "sponsor" && <progress aria-label="Advertisement progress" max={player.duration || 1} value={player.elapsed} />}
    <div className="audio-advertisement-actions">
      {ad.skippable && <Button onClick={player.continueAd}>Skip ad</Button>}
      <Button variant="outline" onClick={player.toggle}>{player.phase === "paused" ? "Play advertisement" : "Pause listening"}</Button>
      <Button variant="ghost" onClick={player.stop}>Stop listening</Button>
    </div>
  </div>;
}
