import { useEffect, useRef, useState } from "react";
import { api, ApiError, type NewsStatus, type Show, type Story } from "@/lib/api";

export function useStationFeed(
  channelID: string | undefined,
  receive: (stories: Story[], show: Show | null, signal: AbortSignal, stationID:string) => Promise<void>,
) {
  const [status, setStatus] = useState<NewsStatus | null>(null);
  const [error, setError] = useState("");
  const receiveRef = useRef(receive);
  receiveRef.current = receive;
  useEffect(() => {
    setStatus(null);
    setError("");
    if (!channelID) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let running = false;
    const poll = async () => {
      if (running || controller.signal.aborted) return;
      clearTimeout(timer);
      running = true;
      try {
        if (document.visibilityState === "hidden") return;
        const [nextStatus, stories, show] = await Promise.all([
          api.newsStatus(controller.signal, channelID),
          api.stories(controller.signal, channelID),
          api.latest(channelID, controller.signal).catch((error) => {
            if (error instanceof ApiError && error.status === 404) return null;
            throw error;
          }),
        ]);
        if (controller.signal.aborted) return;
        setStatus(nextStatus);
        await receiveRef.current(stories, show, controller.signal, channelID);
        if (!controller.signal.aborted) setError("");
      } catch (error) {
        if (!controller.signal.aborted)
          setError(error instanceof Error ? error.message : "Station updates are temporarily unavailable.");
      } finally {
        running = false;
        if (!controller.signal.aborted) timer = setTimeout(() => void poll(), 15_000);
      }
    };
    const onVisible = () => { if (document.visibilityState === "visible") void poll(); };
    void poll();
    window.addEventListener("focus", onVisible);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      controller.abort();
      clearTimeout(timer);
      window.removeEventListener("focus", onVisible);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [channelID]);
  return { status, error };
}
