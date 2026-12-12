import { useEffect, useRef, useState } from "react";
import { ApiError } from "@/lib/http";
import { finiteAPI } from "@/lib/finite-api";
import { completionOwner, completionStoragePrefix, readCompletions, removeCompletion, sameCompletion, validReceipt, writeCompletion, type PendingCompletion } from "@/lib/completion-storage";
import { isCurrentAccount, subscribeAuth } from "@/lib/session";
import type { Entry } from "@/lib/models";

const message = (error: unknown) => error instanceof Error ? error.message : "Listening history could not be saved.";

export function useCompletionOutbox() {
  const [owner] = useState(completionOwner);
  const [initial] = useState(() => {
    try { return { items: readCompletions(owner), storageError: "", loaded: true }; }
    catch (error) { return { items: [] as PendingCompletion[], storageError: message(error), loaded: false }; }
  });
  const items = useRef(initial.items), loaded = useRef(initial.loaded), storageError = useRef(initial.storageError), transportError = useRef("");
  const dirty = useRef(new Set<string>()), acknowledged = useRef(new Map<string, PendingCompletion>());
  const disposed = useRef(false), sending = useRef(false), retryTimer = useRef<number | null>(null), failures = useRef(0);
  const controller = useRef<AbortController | null>(null);
  const [status, setStatus] = useState({ pending: initial.items.length, error: initial.storageError, reconciliation: false });
  const active = () => !disposed.current && isCurrentAccount(owner.generation);
  const publish = () => {
    if (!active()) return;
    const rejected = items.current.find(item => item.error);
    setStatus({ pending: items.current.length, error: storageError.current || rejected?.error || transportError.current, reconciliation: !!rejected });
  };
  const persist = () => {
    if (!active()) return;
    storageError.current = "";
    try {
      if (!loaded.current) {
        const saved = readCompletions(owner);
        for (const item of saved) {
          if (acknowledged.current.has(item.value.completion_id)) continue;
          const current = items.current.find(value => value.value.completion_id === item.value.completion_id);
          if (current && !sameCompletion(current.value, item.value)) throw new Error("Saved listening history contains a conflicting completion. It has been kept for recovery.");
          if (!current) items.current.push(item);
        }
        loaded.current = true;
      }
    } catch (error) {
      storageError.current = `This browser could not store your listening history. ${message(error)} Completed stories remain in memory while this page is open.`;
    }
    for (const id of dirty.current) {
      const item = items.current.find(value => value.value.completion_id === id);
      if (!item) { dirty.current.delete(id); continue; }
      try { writeCompletion(owner, item); dirty.current.delete(id); }
      catch (error) { storageError.current = `This browser could not store your listening history. ${message(error)} Completed stories remain in memory while this page is open.`; }
    }
    for (const [id, item] of acknowledged.current) {
      try { removeCompletion(owner, item); acknowledged.current.delete(id); }
      catch (error) { storageError.current = `Your completion reached the server, but its browser record could not be cleared. ${message(error)}`; }
    }
    publish();
  };
  const flush = async () => {
    if (!active() || sending.current) return;
    if (retryTimer.current !== null) { clearTimeout(retryTimer.current); retryTimer.current = null; }
    sending.current = true;
    const pending = new AbortController(); controller.current = pending;
    try {
      while (active() && !pending.signal.aborted) {
        const item = items.current.find(value => !value.error);
        if (!item) break;
        try {
          const receipt = await finiteAPI.completed(owner.listener, item.value, pending.signal, owner.generation);
          if (!active()) return;
          if (!validReceipt(item, receipt)) throw new ApiError(409, "completion_receipt_mismatch", "The server receipt did not match the saved segment. Your completion is retained for reconciliation.");
          items.current = items.current.filter(value => value.value.completion_id !== item.value.completion_id);
          dirty.current.delete(item.value.completion_id);
          acknowledged.current.set(item.value.completion_id, item);
          failures.current = 0; transportError.current = "";
          persist();
        } catch (error) {
          if (!active() || pending.signal.aborted) return;
          if (error instanceof ApiError && error.status >= 400 && error.status < 500 && ![408, 429].includes(error.status)) {
            const current = items.current.find(value => value.value.completion_id === item.value.completion_id);
            if (!current) continue;
            if (!sameCompletion(current.value, item.value)) { transportError.current = "A saved completion changed while its response was pending. The original records are retained."; publish(); return; }
            current.error = `This saved completion could not be matched or authorized. ${message(error)} The exact completion is retained.`;
            dirty.current.add(current.value.completion_id);
            persist();
            continue;
          }
          failures.current++;
          transportError.current = `Your completed stories are waiting to sync. ${message(error)}`;
          publish();
          if (failures.current < 8) retryTimer.current = window.setTimeout(() => { retryTimer.current = null; void flush(); }, Math.min(30_000, 1000 * 2 ** (failures.current - 1)));
          return;
        }
      }
    } finally {
      sending.current = false;
      if (controller.current === pending) controller.current = null;
      if (pending.signal.aborted && active()) queueMicrotask(() => void flush());
    }
    publish();
  };
  const enqueue = (entry: Entry, id: string) => {
    if (!active()) return;
    const coverage = entry.coverage || entry.item?.coverage;
    if (!coverage || coverage.segment_id !== entry.segment.id) {
      transportError.current = "This completed segment has no exact station association. Listening history could not be reconciled.";
      publish();
      return;
    }
    const item: PendingCompletion = {
      coverage_id: coverage.coverage_id,
      value: { completion_id: id, station_id: coverage.station_id, publication_id: coverage.publication_id, segment_id: coverage.segment_id, coverage: { ...coverage.coverage } },
    };
    const previous = items.current.find(value => value.value.completion_id === id);
    if (previous && !sameCompletion(previous.value, item.value)) {
      transportError.current = "A completion ID conflicted with another saved segment. The original completion is retained.";
      publish(); return;
    }
    if (!previous) { items.current.push(item); dirty.current.add(id); }
    persist();
    // Persist/exclude synchronously; receipt transport follows native handoff.
    queueMicrotask(() => void flush());
  };
  const retry = () => {
    if (!active()) return;
    failures.current = 0;
    for (const item of items.current) { if (item.error) dirty.current.add(item.value.completion_id); delete item.error; }
    persist(); void flush();
  };
  const sync = () => {
    if (!active()) return;
    try {
      const saved = readCompletions(owner).filter(item => !acknowledged.current.has(item.value.completion_id));
      for (const item of items.current) {
        if (!dirty.current.has(item.value.completion_id)) continue;
        const stored = saved.find(value => value.value.completion_id === item.value.completion_id);
        if (stored && !sameCompletion(stored.value, item.value)) throw new Error("A saved completion conflicts with this page. The original records are retained.");
        if (!stored) saved.push(item);
      }
      items.current = saved; loaded.current = true;
    } catch (error) { loaded.current = false; storageError.current = message(error); }
    publish();
  };
  const controls = useRef({ flush, persist, sync }); controls.current = { flush, persist, sync };
  useEffect(() => {
    disposed.current = false;
    void controls.current.flush();
    const wake = () => {
      if (document.visibilityState !== "hidden" && active()) { failures.current = 0; controls.current.persist(); void controls.current.flush(); }
    };
    const cancel = () => {
      disposed.current = true;
      controller.current?.abort();
      if (retryTimer.current !== null) { clearTimeout(retryTimer.current); retryTimer.current = null; }
    };
    const unsubscribe = subscribeAuth(() => { if (!isCurrentAccount(owner.generation)) cancel(); });
    const storage = (event: StorageEvent) => {
      if (event.key?.startsWith(completionStoragePrefix(owner))) { controls.current.sync(); void controls.current.flush(); }
    };
    window.addEventListener("online", wake); window.addEventListener("focus", wake); document.addEventListener("visibilitychange", wake);
    window.addEventListener("storage", storage);
    return () => { cancel(); unsubscribe(); window.removeEventListener("online", wake); window.removeEventListener("focus", wake); document.removeEventListener("visibilitychange", wake); window.removeEventListener("storage", storage); };
  }, [owner]);
  return { ...status, enqueue, retry, coverageIDs: (station: string) => [...new Set(items.current.filter(item => item.value.station_id === station).map(item => item.coverage_id))] };
}
