import { useEffect, useState } from "react";
import { publicRead } from "@/lib/public-listening";

export type Resource<T> = { state: "loading" } | { state: "ready"; value: T } | { state: "error"; message: string };

/** One anonymous read. A null path waits; retry refetches the same path. */
export function usePublicData<T>(path: string | null) {
  const [resource, setResource] = useState<Resource<T>>({ state: "loading" });
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    setResource({ state: "loading" });
    if (!path) return;
    const controller = new AbortController();
    void publicRead<T>(path, controller.signal).then(value => {
      if (!controller.signal.aborted) setResource({ state: "ready", value });
    }).catch(error => {
      if (!controller.signal.aborted) setResource({ state: "error", message: error instanceof Error ? error.message : "We couldn’t load the recordings. Please try again." });
    });
    return () => controller.abort();
  }, [path, revision]);
  return { resource, retry: () => setRevision(value => value + 1) };
}
