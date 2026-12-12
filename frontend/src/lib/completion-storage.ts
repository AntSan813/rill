import { listenerID } from "@/lib/http";
import { accountAuthority } from "@/lib/session";
import type { CompletionAssertion, CompletionReceipt } from "@/lib/finite-api";

export type CompletionOwner = { key: string; listener: string; generation: number };
export type PendingCompletion = { value: CompletionAssertion; coverage_id: string; error?: string };
export function completionOwner(): CompletionOwner {
  const { session, generation } = accountAuthority();
  const listener = listenerID();
  return { key: session.mode === "invited" ? `account:${session.principal.account_id}:${listener}` : `local:${listener}`, listener, generation };
}
export const completionStoragePrefix = (owner: CompletionOwner) => `finalfm.completions.v1:${owner.key}:`;
const storageKey = (owner: CompletionOwner, id: string) => `${completionStoragePrefix(owner)}${id}`;
const identifier = (value: unknown): value is string => typeof value === "string" && /^[a-zA-Z0-9_-]{1,80}$/.test(value);
function validPending(value: unknown): value is PendingCompletion {
  if (!value || typeof value !== "object") return false;
  const item = value as PendingCompletion, body = item.value, key = body?.coverage;
  return !!body && !!key && [body.completion_id, body.station_id, body.publication_id, body.segment_id, item.coverage_id, key.story_id].every(identifier)
    && key.station_id === body.station_id && Number.isInteger(key.development) && key.development > 0
    && [key.treatment_epoch, key.correction_epoch].every(value => Number.isInteger(value) && value >= 0)
    && (item.error === undefined || typeof item.error === "string");
}
export function readCompletions(owner: CompletionOwner): PendingCompletion[] {
  const prefix = completionStoragePrefix(owner), items: PendingCompletion[] = [];
  const keys = Array.from({ length: localStorage.length }, (_, index) => localStorage.key(index)).filter((key): key is string => !!key?.startsWith(prefix));
  for (const key of keys) {
    const raw = localStorage.getItem(key);
    if (raw === null) continue;
    const value = JSON.parse(raw) as { version?: number; owner?: string; item?: unknown };
    if (value.version !== 1 || value.owner !== owner.key || !validPending(value.item) || key !== storageKey(owner, value.item.value.completion_id)) throw new Error("A saved completion could not be read. It has been kept for recovery.");
    items.push(value.item);
  }
  return items;
}
export function writeCompletion(owner: CompletionOwner, item: PendingCompletion) {
  const key = storageKey(owner, item.value.completion_id), raw = localStorage.getItem(key);
  if (raw !== null) {
    const saved = JSON.parse(raw) as { version?: number; owner?: string; item?: unknown };
    if (saved.version !== 1 || saved.owner !== owner.key || !validPending(saved.item) || !sameCompletion(saved.item.value, item.value)) throw new Error("This completion conflicts with a saved record. The saved record has been kept for recovery.");
  }
  localStorage.setItem(key, JSON.stringify({ version: 1, owner: owner.key, item }));
}
export function removeCompletion(owner: CompletionOwner, item: PendingCompletion) {
  const key = storageKey(owner, item.value.completion_id), raw = localStorage.getItem(key);
  if (raw === null) return;
  const saved = JSON.parse(raw) as { version?: number; owner?: string; item?: unknown };
  if (saved.version !== 1 || saved.owner !== owner.key || !validPending(saved.item) || !sameCompletion(saved.item.value, item.value)) throw new Error("The stored completion changed before acknowledgment. It has been kept for recovery.");
  localStorage.removeItem(key);
}
export function sameCompletion(a: CompletionAssertion, b: CompletionAssertion) {
  if (!a?.coverage || !b?.coverage) return false;
  return a.completion_id === b.completion_id && a.station_id === b.station_id && a.publication_id === b.publication_id && a.segment_id === b.segment_id
    && a.coverage.station_id === b.coverage.station_id && a.coverage.story_id === b.coverage.story_id && a.coverage.development === b.coverage.development
    && a.coverage.treatment_epoch === b.coverage.treatment_epoch && a.coverage.correction_epoch === b.coverage.correction_epoch;
}
export function validReceipt(item: PendingCompletion, receipt: CompletionReceipt) {
  return receipt?.status === "recorded" && !!receipt.completion && sameCompletion(item.value, receipt.completion)
    && receipt.completion.coverage_id === item.coverage_id && Number.isFinite(Date.parse(receipt.completion.completed_at));
}
