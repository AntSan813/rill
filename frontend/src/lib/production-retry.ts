import { ApiError, NetworkUnavailableError } from "@/lib/http";
import { workflowRejected } from "@/lib/workflows";
import { gatewayUnavailable, waitForRetry as waitForProduction } from "@/lib/transient-retry";

export { waitForRetry as waitForProduction } from "@/lib/transient-retry";

export const preparationWaitMessage = "Getting this story ready. It starts on its own when the recording is done.";

// These existing player states require a settings/allowance change or a new
// user action. A structured application refusal is distinct from a gateway's
// temporary 503 and must retain the player's blocked state.
export function productionBlocked(error: unknown): error is ApiError {
  return error instanceof ApiError && ["production_unconfigured", "production_period_inactive", "production_stopped", "payer_unavailable", "payer_not_allowed", "allowance_exhausted", "owner_budget_exhausted", "station_budget_exhausted", "shared_budget_exhausted", "model_unpriced", "platform_cap", "speech_unavailable"].includes(error.code);
}

// Durable receipt polling keeps temporary provider failures on the same read;
// editorial rejection and expired receipts require a deliberate new action.
export async function retryBusyProduction<T>(signal: AbortSignal, prepare: () => Promise<T>, retryProviderDelays = true, timing?: { initialDelay: number; maxDelay: number }): Promise<T> {
  let delay = timing?.initialDelay ?? 3000;
  for (;;) {
    signal.throwIfAborted();
    let advice = 0;
    try { return await prepare(); }
    catch (error) {
      if (productionBlocked(error)) throw error;
      if (error instanceof ApiError && workflowRejected("failed", error.code)) throw error;
      const busy = error instanceof ApiError && error.code === "generation_busy";
      const temporary = error instanceof NetworkUnavailableError || error instanceof ApiError && (gatewayUnavailable(error.status) || ["provider_busy", "recording_delayed", "request_timeout"].includes(error.code));
      if (!busy && !(retryProviderDelays && temporary)) throw error;
      advice = error instanceof ApiError ? error.retryAfterMs : 0;
    }
    await waitForProduction(signal, Math.min(timing?.maxDelay ?? Infinity, Math.max(delay, advice)));
    delay = Math.min(delay * 2, timing?.maxDelay ?? 30_000);
  }
}
