import { useEffect, useState } from "react";
import { usePublicData } from "@/hooks/use-public-data";
import { publicRead, type PublicStation, type PublicStationDetail } from "@/lib/public-listening";

type Loaded = { details: ReadonlyMap<string, PublicStationDetail>; failed: ReadonlySet<string> };
const NOTHING: Loaded = { details: new Map(), failed: new Set() };
const UNAVAILABLE = "We couldn’t load the recordings. Please try again.";

/** Public stations that have recordings, in the server's order, with the recordings of the first `limit`.
 * Each station is read on its own, so one that can't be read is left out instead of hiding the rest;
 * raising the limit reads only the stations not read yet. */
export function usePublicStations(limit: number) {
  const stations = usePublicData<{ stations: PublicStation[] }>("/v1/public/stations");
  const [loaded, setLoaded] = useState<Loaded>(NOTHING);
  const recorded = stations.resource.state === "ready" ? stations.resource.value.stations.filter(station => station.recorded_count > 0) : [];
  const wanted = recorded.slice(0, limit);
  const unread = wanted.filter(station => !loaded.details.has(station.id) && !loaded.failed.has(station.id));
  const missing = unread.map(station => station.id).join("\n");
  useEffect(() => {
    if (!missing) return;
    const ids = missing.split("\n"), controller = new AbortController();
    void Promise.allSettled(ids.map(id => publicRead<PublicStationDetail>(`/v1/public/stations/${encodeURIComponent(id)}`, controller.signal))).then(results => {
      if (controller.signal.aborted) return;
      setLoaded(({ details, failed }) => {
        const nextDetails = new Map(details), nextFailed = new Set(failed);
        results.forEach((result, index) => { if (result.status === "fulfilled") nextDetails.set(ids[index], result.value); else nextFailed.add(ids[index]); });
        return { details: nextDetails, failed: nextFailed };
      });
    });
    return () => controller.abort();
  }, [missing]);
  const details = wanted.flatMap(station => loaded.details.get(station.id) ?? []);
  const state = stations.resource.state !== "ready" ? stations.resource
    : details.length === 0 && unread.length > 0 ? { state: "loading" as const }
    : details.length === 0 && wanted.length > 0 ? { state: "error" as const, message: UNAVAILABLE }
    : { state: "ready" as const };
  // Retrying reads the catalog again too, since a station that failed may have stopped being public.
  const retry = () => { setLoaded(NOTHING); stations.retry(); };
  return { details, state, retry, more: recorded.length > limit };
}
