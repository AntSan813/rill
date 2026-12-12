import { request } from "@/lib/http";

export type ProductionBudget = {
  weekly?: boolean; timezone?: string; pending_timezone?: string; timezone_effective_at?: string; version: number; stopped: boolean; controls_enabled: boolean;
  period_start?: string; period_end?: string;
  administrator_allowance_microusd: number | null; parent_cap_microusd: number | null;
  budget_microusd: number | null; effective_cap_microusd: number | null;
  charged_microusd: number; remaining_microusd: number | null; unknown_charge: number;
  state: string; reason?: string; message?: string; hard_dollar_limit_supported: boolean;
};
type StationBudgetResponse = { budget?: ProductionBudget | null };
const station = (id: string) => `/v1/channels/${encodeURIComponent(id)}`;
const body = (version: number, budget: number | null) => JSON.stringify({ version, budget_microusd: budget });
const stationBudget = (value: StationBudgetResponse) => {
  if (!value.budget) throw new Error("This station’s usage limit is unavailable. Reload or check your access.");
  return value.budget;
};
export const productionBudgetAPI = {
  station: async (id: string, signal?: AbortSignal) => stationBudget(await request<StationBudgetResponse>(`${station(id)}/production`, { signal })),
  saveStation: async (id: string, version: number, budget: number | null, signal?: AbortSignal) => stationBudget(await request<StationBudgetResponse>(`${station(id)}/production-budget`, { method: "PATCH", body: body(version, budget), signal })),
};
