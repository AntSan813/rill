import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Stat, StatGroup } from "@/components/stat";
import { ApiError } from "@/lib/http";
import { budgetInput, dollarBudget, resetsIn, timezoneChangeNote } from "@/lib/usage-limits";
import { formatMicroUSD } from "@/lib/usage-display";
import { productionBudgetAPI, type ProductionBudget } from "@/lib/production-budget-api";
import "@/components/production-budget.css";

const message = (error: unknown) => error instanceof Error ? error.message : "The usage limit could not be loaded.";
export function ProductionBudgetControl({ stationId }: { stationId: string }) {
  return <StationUsageLimit key={stationId} stationId={stationId} />;
}
function StationUsageLimit({ stationId }: { stationId: string }) {
  const [value, setValue] = useState<ProductionBudget | null>(null), [input, setInput] = useState("");
  const [loading, setLoading] = useState(true), [saving, setSaving] = useState(false), [retry, setRetry] = useState(0);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [conflict, setConflict] = useState(false);
  const mutation = useRef<AbortController | null>(null);
  useEffect(() => () => mutation.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController(); setLoading(true);
    void productionBudgetAPI.station(stationId, controller.signal).then(next => {
      if (!controller.signal.aborted) { setValue(next); setInput(budgetInput(next.budget_microusd ?? next.administrator_allowance_microusd ?? undefined)); setConflict(false); setError(""); setNotice(""); }
    }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [stationId, retry]);
  const save = async (event: FormEvent) => {
    event.preventDefault(); if (!value || saving || loading || conflict) return;
    let limit: number | null;
    try {
      limit = input.trim() ? dollarBudget(input.trim(), 0, "Your weekly limit") : null;
      if (limit !== null && value.administrator_allowance_microusd !== null && limit > value.administrator_allowance_microusd) throw new Error(`The maximum is ${formatMicroUSD(value.administrator_allowance_microusd)}.`);
    } catch (error) { setError(message(error)); return; }
    const controller = new AbortController(); mutation.current?.abort(); mutation.current = controller;
    setSaving(true); setError(""); setNotice("");
    try {
      const next = await productionBudgetAPI.saveStation(stationId, value.version, limit, controller.signal);
      if (!controller.signal.aborted) { setValue(next); setNotice("Usage limit saved."); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  return <section className="station-usage-limit" aria-label="Station usage limit">
    <SectionHeading title="Usage limit" />
    {loading && !value && <p role="status" className="usage-help"><Loader />Loading usage limit…</p>}
    {value && <>
      <StatGroup>
        <Stat label={value.weekly ? "Spent this week" : "Spent in current period"} value={`${formatMicroUSD(value.charged_microusd)}${value.unknown_charge ? "+" : ""}`} progress={{ value: value.charged_microusd, max: value.effective_cap_microusd ?? 0 }} />
        <Stat label={value.weekly ? "Weekly limit" : "Current limit"} value={value.effective_cap_microusd === null ? "Not set" : formatMicroUSD(value.effective_cap_microusd)} />
        <Stat label="Resets in" value={value.weekly ? resetsIn(value.period_end) : "—"} />
      </StatGroup>
      {value.weekly ? <>
        <p className="usage-help">Resets Monday at midnight, {value.timezone}.</p>
        {value.pending_timezone && value.timezone_effective_at && <p className="usage-help">Timezone will change to {value.pending_timezone}. {timezoneChangeNote(value.timezone_effective_at, value.timezone ?? "UTC")}</p>}
        <form className="station-usage-form" aria-label="Station usage limit" onSubmit={event => void save(event)} noValidate>
          <label>Your weekly limit (USD)<Input inputMode="decimal" value={input} disabled={saving} onChange={event => { setInput(event.target.value); setNotice(""); }} /></label>
          <p className="usage-help">Maximum {value.administrator_allowance_microusd === null ? "not set" : formatMicroUSD(value.administrator_allowance_microusd)}. Leave blank to use the maximum.</p>
          <Button type="submit" disabled={saving || loading || conflict || !value.controls_enabled}>{saving && <Loader />}Save limit</Button>
        </form>
      </> : <p className="usage-help">An administrator needs to set weekly usage limits first.</p>}
      {value.state === "blocked" && <p className="usage-help">{value.message}</p>}
    </>}
    {conflict && <p role="alert" className="usage-error">The saved limits changed. Your input is retained. <Button variant="outline" disabled={loading || saving} onClick={() => setRetry(previous => previous + 1)}>Load saved limit</Button><ReportProblemButton fromError /></p>}
    {notice && <p role="status" className="usage-notice">{notice}</p>}
    {error && <p role="alert" className="usage-error">{error}{!value && <Button variant="ghost" onClick={() => setRetry(previous => previous + 1)}>Retry</Button>}<ReportProblemButton fromError /></p>}
  </section>;
}
