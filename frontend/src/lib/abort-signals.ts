/** Keep account and caller cancellation authoritative until the operation,
 * including any response body, finishes. Always dispose in its finally block. */
export function composeAbortSignals(signals: AbortSignal[]): { signal: AbortSignal; dispose: () => void } {
  if (signals.length === 1) return { signal: signals[0], dispose: () => {} };
  if (typeof AbortSignal.any === "function") return { signal: AbortSignal.any(signals), dispose: () => {} };
  const controller = new AbortController();
  const listeners = new Map<AbortSignal, () => void>();
  const dispose = () => {
    for (const [signal, listener] of listeners) signal.removeEventListener("abort", listener);
    listeners.clear();
  };
  const abort = (parent: AbortSignal) => {
    dispose();
    controller.abort(parent.reason);
  };
  for (const signal of new Set(signals)) {
    if (signal.aborted) { abort(signal); break; }
    const listener = () => abort(signal);
    listeners.set(signal, listener);
    signal.addEventListener("abort", listener, { once: true });
  }
  return { signal: controller.signal, dispose };
}
