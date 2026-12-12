import { useEffect, useRef, useSyncExternalStore } from "react";
import { listenerApi, type ListenerPreferencePatch, type ListenerPreferences } from "@/lib/listener-api";
import { authSnapshot, isCurrentAccount, subscribeAuth } from "@/lib/session";

type Snapshot = { preferences: ListenerPreferences | null; loading: boolean; saving: boolean; error: string };
let snapshot: Snapshot = { preferences: null, loading: true, saving: false, error: "" };
let generation = authSnapshot().generation;
let loading: Promise<void> | null = null;
let mutation: Promise<void> = Promise.resolve();
let pending = 0;
const subscribers = new Set<() => void>();
const message = (error: unknown) => error instanceof Error ? error.message : "Your listening preferences could not be saved.";
const emit = (value: Partial<Snapshot>) => {
  snapshot = { ...snapshot, ...value };
  subscribers.forEach(subscriber => subscriber());
};
const subscribe = (subscriber: () => void) => {
  subscribers.add(subscriber);
  return () => { subscribers.delete(subscriber); };
};
const current = (expected: number) => expected === generation && isCurrentAccount(expected);
const accept = (preferences: ListenerPreferences) => {
  if (!snapshot.preferences || preferences.version >= snapshot.preferences.version) emit({ preferences });
};
subscribeAuth(() => {
  if (generation === authSnapshot().generation) return;
  generation = authSnapshot().generation;
  loading = null;
  mutation = Promise.resolve();
  pending = 0;
  emit({ preferences: null, loading: true, saving: false, error: "" });
});

export function refreshListenerPreferences(expected = generation): Promise<void> {
  if (!current(expected)) return Promise.resolve();
  if (loading) return loading;
  emit({ loading: !snapshot.preferences, error: "" });
  const task = listenerApi.preferences(undefined, expected).then(preferences => { if (current(expected)) accept(preferences); })
    .catch(error => { if (current(expected)) emit({ error: message(error) }); })
    .finally(() => { if (current(expected) && loading === task) { loading = null; emit({ loading: false }); } });
  loading = task;
  return task;
}

function save(patch: ListenerPreferencePatch | ((preferences: ListenerPreferences) => ListenerPreferencePatch), expected: number): Promise<ListenerPreferences | null> {
  if (!current(expected)) return Promise.resolve(null);
  pending++;
  emit({ saving: true, error: "" });
  let result: ListenerPreferences | null = null;
  const task = mutation.then(async () => {
    if (!current(expected)) return;
    if (!snapshot.preferences) await refreshListenerPreferences(expected);
    if (!current(expected) || !snapshot.preferences) return;
    const value = typeof patch === "function" ? patch(snapshot.preferences) : patch;
    try {
      const preferences = await listenerApi.updatePreferences(value, undefined, expected);
      if (!current(expected)) return;
      result = preferences;
      accept(preferences);
      emit({ error: "" });
    } catch (error) { if (current(expected)) emit({ error: message(error) }); }
  }).finally(() => {
    if (!current(expected)) return;
    pending--;
    emit({ saving: pending > 0 });
  });
  mutation = task;
  return task.then(() => current(expected) ? result : null);
}

export function useListenerPreferences() {
  const expected = useRef(authSnapshot().generation).current;
  const state = useSyncExternalStore(subscribe, () => snapshot, () => snapshot);
  useEffect(() => { if (!snapshot.preferences && !loading) void refreshListenerPreferences(expected); }, [expected]);
  return {
    ...state,
    update: (patch: ListenerPreferencePatch) => save(patch, expected),
    refresh: () => refreshListenerPreferences(expected),
    toggleFavorite: (stationId: string) => save(preferences => ({
      favorite_station_ids: preferences.favorite_station_ids.includes(stationId)
        ? preferences.favorite_station_ids.filter(id => id !== stationId)
        : [...preferences.favorite_station_ids, stationId],
    }), expected),
  };
}
