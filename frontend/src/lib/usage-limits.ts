import type { ProductionLimits } from "@/lib/feedback-api";

export const hasDollarBudgets = (limits?: ProductionLimits | null) => !!limits && Number.isSafeInteger(limits.budget_microusd) && limits.budget_microusd! > 0 && limits.payers.length > 0 && limits.payers.every(payer => Number.isSafeInteger(payer.budget_microusd) && payer.budget_microusd! >= 0);
export function budgetInput(value?: number): string {
  if (value === undefined) return "";
  const amount = BigInt(value), fraction = String(amount % 1_000_000n).padStart(6, "0").replace(/0{1,4}$/, "");
  return `${amount / 1_000_000n}.${fraction}`;
}
export function dollarBudget(value: string, minimum: number, label: string): number {
  if (!/^\d+(?:\.\d{1,6})?$/.test(value)) throw new Error(`${label} must be dollars with up to six decimal places.`);
  const [whole, fraction = ""] = value.split(".");
  const amount = BigInt(whole) * 1_000_000n + BigInt(fraction.padEnd(6, "0"));
  if (amount < BigInt(minimum) || amount > BigInt(Number.MAX_SAFE_INTEGER)) throw new Error(`${label} must be ${minimum ? "greater than zero and " : ""}within the supported dollar range.`);
  return Number(amount);
}

export function resetsIn(end?: string, now = Date.now()): string {
  if (!end) return "—";
  const hours = Math.max(0, Math.ceil((Date.parse(end) - now) / 3600000));
  return hours >= 24 ? `${Math.floor(hours / 24)}d ${hours % 24}h` : `${hours}h`;
}

export function timezoneChangeNote(effectiveAt: string, timezone: string): string {
  const reset = new Intl.DateTimeFormat("en", { timeZone: timezone, dateStyle: "medium", timeStyle: "short" }).format(new Date(effectiveAt));
  return `Takes effect after the reset on ${reset} (${timezone}).`;
}
