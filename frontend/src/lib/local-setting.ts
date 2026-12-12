import { useSyncExternalStore } from "react";

/** A choice remembered in this browser and shared by every component that reads it. */
export function localSetting<T extends string>(key: string, choices: readonly T[], fallback: T) {
  const subscribers = new Set<() => void>();
  let value = fallback;
  try {
    const saved = localStorage.getItem(key);
    if (choices.includes(saved as T)) value = saved as T;
  } catch { /* Local storage may be disabled. */ }
  const get = () => value;
  const subscribe = (subscriber: () => void) => {
    subscribers.add(subscriber);
    return () => { subscribers.delete(subscriber); };
  };
  return {
    get,
    subscribe,
    set(next: T) {
      value = next;
      try { localStorage.setItem(key, next); } catch { /* Keep the in-memory choice. */ }
      subscribers.forEach(subscriber => subscriber());
    },
    useValue: () => useSyncExternalStore(subscribe, get),
  };
}
