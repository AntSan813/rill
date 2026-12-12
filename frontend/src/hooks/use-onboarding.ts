import { useCallback, useEffect, useRef, useState } from "react";
import { onboardingAPI, type Onboarding, type OnboardingChange, type OnboardingFlow } from "@/lib/onboarding-api";
import { authSnapshot, isCurrentAccount } from "@/lib/session";

const message = (error: unknown) => error instanceof Error ? error.message : "Your setup could not be saved. Please try again.";

export function useOnboarding() {
  const generation = useRef(authSnapshot().generation).current;
  const [data, setData] = useState<Onboarding | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState({ listening: false, creation: false });
  const [error, setError] = useState({ listening: "", creation: "" });
  const saved = useRef(data);
  const alive = useRef(true);
  const reads = useRef<AbortController | null>(null);
  const mutations = useRef<Record<OnboardingFlow, Promise<unknown>>>({ listening: Promise.resolve(), creation: Promise.resolve() });
  const pending = useRef({ listening: 0, creation: 0 });
  const controller = useRef(new AbortController());
  const current = () => alive.current && isCurrentAccount(generation);
  const accept = useCallback((value: Onboarding) => {
    if (!alive.current || !isCurrentAccount(generation)) return;
    const before = saved.current;
    const latestListening = !before || value.listening.revision >= before.listening.revision;
    const next = { ...value,
      listening: latestListening ? value.listening : before!.listening,
      creation: !before || value.creation.revision >= before.creation.revision ? value.creation : before.creation,
      stations: latestListening ? value.stations : before!.stations,
    };
    saved.current = next; setData(next);
  }, [generation]);
  const refresh = useCallback(async () => {
    reads.current?.abort(); const request = new AbortController(); reads.current = request;
    setLoading(true); setError({ listening: "", creation: "" });
    try { const value = await onboardingAPI.read(request.signal, generation); if (!request.signal.aborted) accept(value); return value; }
    catch (error) { if (!request.signal.aborted && alive.current && isCurrentAccount(generation)) setError({ listening: message(error), creation: message(error) }); return null; }
    finally { if (!request.signal.aborted && alive.current && isCurrentAccount(generation)) setLoading(false); }
  }, [accept, generation]);
  useEffect(() => {
    alive.current = true; controller.current = new AbortController(); void refresh();
    return () => { alive.current = false; reads.current?.abort(); controller.current.abort(); };
  }, [refresh]);
  const change = (flow: OnboardingFlow, value: OnboardingChange): Promise<Onboarding | null> => {
    if (!current()) return Promise.resolve(null);
    pending.current[flow]++; setSaving(state => ({ ...state, [flow]: true })); setError(state => ({ ...state, [flow]: "" }));
    const task = mutations.current[flow].catch(() => {}).then(async () => {
      if (!current()) return null;
      const before = saved.current;
      if (!before) throw new Error("Load your saved setup before continuing.");
      if (value.action === "start" && before[flow].status !== "not_started") return before;
      try {
        const result = await onboardingAPI.change(flow, before[flow].revision, value, controller.current.signal, generation);
        if (!current()) return null;
        accept(result); return result;
      } catch (error) { if (current()) setError(state => ({ ...state, [flow]: message(error) })); throw error; }
    }).finally(() => { if (current()) { pending.current[flow]--; setSaving(state => ({ ...state, [flow]: pending.current[flow] > 0 })); } });
    mutations.current[flow] = task;
    return task;
  };
  return { data, loading, saving, error, change, refresh };
}
export type OnboardingController = ReturnType<typeof useOnboarding>;
