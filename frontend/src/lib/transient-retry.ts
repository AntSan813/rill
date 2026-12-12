export const gatewayUnavailable = (status: number) => [502, 503, 504].includes(status);

// Match production's existing backoff; short deploy interruptions normally
// recover on the first retry, while recording reads remain bounded.
export const transientRetryDelay = (attempt: number) => Math.min(3000 * 2 ** attempt, 30_000);

export function retryAfterMillis(value: string | null): number {
  if (!value) return 0;
  const seconds = Number(value), delay = Number.isFinite(seconds) ? seconds * 1000 : Date.parse(value) - Date.now();
  return Number.isFinite(delay) ? Math.max(0, Math.min(delay, 300_000)) : 0;
}

export async function fetchWithTransientRetry(path: string, options: RequestInit & { signal: AbortSignal }): Promise<Response> {
  const safeRead = ["GET", "HEAD"].includes((options.method || "GET").toUpperCase());
  const { signal } = options;
  for (let retries = 0; ; retries++) {
    signal.throwIfAborted();
    const response = await fetch(path, options);
    if (!safeRead || !gatewayUnavailable(response.status) || retries >= 3) return response;
    void response.body?.cancel().catch(() => {});
    await waitForRetry(signal, Math.max(transientRetryDelay(retries), retryAfterMillis(response.headers.get("Retry-After"))));
  }
}

export function waitForRetry(signal: AbortSignal, delay: number): Promise<void> {
  signal.throwIfAborted();
  return new Promise<void>((resolve, reject) => {
    const cancel = () => { clearTimeout(timer); reject(new DOMException("Preparation canceled", "AbortError")); };
    const timer = window.setTimeout(() => { signal.removeEventListener("abort", cancel); resolve(); }, delay);
    signal.addEventListener("abort", cancel, { once: true });
    if (signal.aborted) cancel();
  });
}
