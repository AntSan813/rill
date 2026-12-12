import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { Player } from "@/hooks/use-player";
import { advertisingAPI, eligibleGoogleAds, type ListenerAdPolicy } from "@/lib/advertising-api";
import { accountAuthority, authSnapshot, subscribeAuth } from "@/lib/session";

/** Boundary policy follows station playback; Google setup stays route-scoped. */
export function useStationAdvertising(player: Player, enabled: boolean) {
  const account = useSyncExternalStore(subscribeAuth, authSnapshot);
  const tier = account.session?.authenticated ? account.session.access.effective_tier : null;
  const [policy, setPolicy] = useState<ListenerAdPolicy | null>(null);
  const policyEnabled = enabled || player.station && player.phase !== "idle";
  const playerRef = useRef(player); playerRef.current = player;
  useEffect(() => {
    if (!policyEnabled || tier === "studio") { setPolicy(null); playerRef.current.setAdPolicy(null); void playerRef.current.configureAds(null); return; }
    const controller = new AbortController();
    const authority = accountAuthority();
    const abort = () => { controller.abort(); playerRef.current.setAdPolicy(null); void playerRef.current.configureAds(null); setPolicy(null); };
    authority.signal.addEventListener("abort", abort, { once: true });
    const read = async () => {
      try {
        const policy = await advertisingAPI.policy(controller.signal);
        if (controller.signal.aborted) return;
        setPolicy(policy); playerRef.current.setAdPolicy(policy);
      } catch { if (!controller.signal.aborted) { setPolicy(null); playerRef.current.setAdPolicy(null); void playerRef.current.configureAds(null); } }
    };
    const visible = () => { if (!document.hidden) void read(); };
    void read(); const timer = window.setInterval(() => void read(), 60_000);
    window.addEventListener("focus", visible); document.addEventListener("visibilitychange", visible);
    return () => { clearInterval(timer); controller.abort(); authority.signal.removeEventListener("abort", abort); window.removeEventListener("focus", visible); document.removeEventListener("visibilitychange", visible); void playerRef.current.configureAds(null); };
  }, [policyEnabled, tier, account.generation]);
  const config = enabled ? eligibleGoogleAds(policy) : null;
  useEffect(() => { void playerRef.current.configureAds(config); }, [config, account.generation]);
  return config;
}
