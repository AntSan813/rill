import type { BrowserContext } from "@playwright/test";
import type { WeeklyLimits, WeeklyUsage } from "../../src/lib/feedback-api";
import { systemFixture } from "./system-settings";

export async function usageLimitsFixture(context: BrowserContext, options: { theme?: "light" | "dark"; legacy?: boolean; owner?: boolean; reset?: string } = {}) {
  const base = await systemFixture(context, { theme: options.theme, admin: !options.owner, tier: "creator" });
  const end = options.reset ?? new Date(Date.now() + 3 * 86400000 + 5 * 3600000).toISOString();
  let pendingTimezone: string | undefined;
  let version = 22, stopped = false, configured = !options.legacy;
  const state = { failSave: false, conflict: false };
  const writes: { path: string; body: Record<string, unknown> }[] = [];
  let weekly: WeeklyLimits = { timezone: "Europe/Lisbon", default_station_microusd: 3_000_000, shared_microusd: 2_000_000, stations: [{ station_id: "ai-tech", admin_microusd: 6_000_000 }, { station_id: "makers", admin_microusd: 4_000_000, owner_microusd: 2_500_000 }] };
  const usage = (): WeeklyUsage => ({ configured, timezone: weekly.timezone, pending_timezone: pendingTimezone, timezone_effective_at: pendingTimezone ? end : undefined, period_start: "2026-10-12T00:00:00Z", period_end: end, default_station_microusd: weekly.default_station_microusd, total_microusd: weekly.shared_microusd + weekly.stations.reduce((sum,row) => sum + Math.min(row.admin_microusd, row.owner_microusd ?? row.admin_microusd),0), spent_microusd: 1_750_000, unknown_charge: 0, stations: weekly.stations.map((row,index) => ({ ...row, name: index ? "Makers at work" : "The AI Signal", owner: index ? "PaperMoon" : "Rill", effective_microusd: Math.min(row.admin_microusd,row.owner_microusd ?? row.admin_microusd), spent_microusd: index ? 300_000 : 1_200_000, unknown_charge: 0 })), shared: { limit_microusd: weekly.shared_microusd, spent_microusd: 250_000, unknown_charge: 0 } });
  const policy = () => ({ version,stopped,weekly_configured:configured,limits:{period_start:"2026-10-09T19:39:15Z",period_end:"2026-10-16T19:39:15Z",budget_microusd:12_000_000,concurrent_attempts:2,concurrent_jobs:2,payers:[{payer_id:"platform",budget_microusd:12_000_000,concurrent_attempts:2,concurrent_jobs:2}]}});
  await context.route("**/v1/admin/production", async route => {
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON(); writes.push({path:"admin",body});
      if (state.failSave) return route.fulfill({status:503,json:{error:"unavailable",message:"Could not save usage limits."}});
      if (state.conflict || body.version !== version) return route.fulfill({status:409,json:{error:"production_policy_changed",message:"Usage limits changed."}});
      if (body.weekly) {
        pendingTimezone = configured && body.weekly.timezone !== weekly.timezone ? body.weekly.timezone : undefined;
        weekly = {...body.weekly, timezone: configured ? weekly.timezone : body.weekly.timezone, stations:body.weekly.stations.map((row:WeeklyLimits["stations"][number])=>({...row,owner_microusd:weekly.stations.find(old=>old.station_id===row.station_id)?.owner_microusd}))}; configured=true;
      }
      if (body.stopped !== undefined) stopped = body.stopped;
      version++; return route.fulfill({json:policy()});
    }
    return route.fulfill({json:{controls_enabled:true,admission_unit:"estimated_usd",report:{policy:policy(),usage_limits:usage(),totals:{charged:3,charged_microusd:1_750_000,unknown_charge:0},remaining_microusd:7_750_000},in_flight:{jobs:0,attempts:0}}});
  });
  const budget = () => ({ version, stopped, weekly:true, timezone:weekly.timezone, pending_timezone:pendingTimezone, timezone_effective_at:pendingTimezone ? end : undefined, controls_enabled:true, period_start:"2026-10-12T00:00:00Z",period_end:end,administrator_allowance_microusd:weekly.stations[0].admin_microusd,parent_cap_microusd:weekly.stations[0].admin_microusd,budget_microusd:weekly.stations[0].owner_microusd ?? null,effective_cap_microusd:Math.min(weekly.stations[0].admin_microusd,weekly.stations[0].owner_microusd ?? Infinity),charged_microusd:1_200_000,remaining_microusd:4_800_000,unknown_charge:0,state:"ready",hard_dollar_limit_supported:false });
  await context.route("**/v1/channels/ai-tech/production",route=>route.fulfill({json:{budget:budget()}}));
  await context.route("**/v1/channels/ai-tech/production-budget", async route=>{
    const body=route.request().postDataJSON(); writes.push({path:"owner",body});
    if (state.conflict) return route.fulfill({status:409,json:{error:"production_policy_changed",message:"Usage limits changed."}});
    if (state.failSave) return route.fulfill({status:503,json:{error:"unavailable",message:"Could not save usage limit."}});
    if (body.budget_microusd>weekly.stations[0].admin_microusd) return route.fulfill({status:400,json:{error:"invalid_production_budget",message:"Above administrator limit."}});
    weekly.stations[0].owner_microusd=body.budget_microusd ?? undefined; version++; return route.fulfill({json:{budget:budget()}});
  });
  return {...base,state,writes,usage,policy};
}
