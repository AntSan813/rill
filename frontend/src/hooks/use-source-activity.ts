import { useCallback, useEffect, useRef, useState } from "react";
import { api, type SourceActivity } from "@/lib/api";

// Source health changes slowly; one read a minute keeps the catalog inexpensive.
export const SOURCE_ACTIVITY_REFRESH_MS = 60_000;

export type SourceActivityFeed = {
  byId: ReadonlyMap<string, SourceActivity>;
  status: "loading" | "ready" | "unavailable";
  refresh: () => void;
};

export function useSourceActivity(enabled: boolean): SourceActivityFeed {
  const [byId, setById] = useState<ReadonlyMap<string, SourceActivity>>(() => new Map());
  const [status, setStatus] = useState<SourceActivityFeed["status"]>("loading");
  const [revision, setRevision] = useState(0);
  const generation = useRef(0);
  const refresh = useCallback(() => {
    // Fence pending reads immediately, before the effect can abort them.
    generation.current++;
    setById(new Map());
    setStatus("loading");
    setRevision(generation.current);
  }, []);

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const isCurrent = () => !controller.signal.aborted && generation.current === revision;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      if (!document.hidden) {
        try {
          const value = await api.sourceActivity(controller.signal);
          if (isCurrent()) {
            setById(new Map(value.sources.map(source => [source.source_id, source])));
            setStatus("ready");
          }
        } catch {
          // A missing endpoint during blue/green promotion is an ordinary outage.
          if (isCurrent()) setStatus("unavailable");
        }
      }
      if (isCurrent()) timer = setTimeout(() => void poll(), SOURCE_ACTIVITY_REFRESH_MS);
    };
    void poll();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [enabled, revision]);

  return { byId, status, refresh };
}
