import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { ArrowRight, Pause, Play } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { PageSection } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Stat, StatGroup } from "@/components/stat";
import { ApiError } from "@/lib/http";
import { feedbackAPI, type ProductionStatus, type WeeklyLimits, type WeeklyUsage } from "@/lib/feedback-api";
import { budgetInput, dollarBudget, resetsIn, timezoneChangeNote } from "@/lib/usage-limits";
import { formatMicroUSD } from "@/lib/usage-display";
import "@/components/production-controls.css";

type Draft = { version: number; timezone: string; defaultLimit: string; shared: string; stations: Record<string, string> };
const draftFrom = (version: number, value: WeeklyUsage): Draft => ({ version, timezone: value.pending_timezone ?? value.timezone, defaultLimit: budgetInput(value.default_station_microusd), shared: budgetInput(value.shared.limit_microusd), stations: Object.fromEntries(value.stations.map(row => [row.station_id, budgetInput(row.admin_microusd)])) });
const timezones = ["UTC", ...Intl.supportedValuesOf("timeZone")];
const message = (error: unknown) => error instanceof Error ? error.message : "Usage limits could not be loaded.";
export function ProductionControls({ summaryOnly = false }: { summaryOnly?: boolean }) {
  const [value, setValue] = useState<ProductionStatus | null>(null), [draft, setDraft] = useState<Draft | null>(null);
  const [loading, setLoading] = useState(true), [saving, setSaving] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [conflict, setConflict] = useState(false), [reload, setReload] = useState(0), [now, setNow] = useState(Date.now());
  const mutation = useRef<AbortController | null>(null);
  useEffect(() => () => mutation.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController(); let reading = false;
    const load = async () => {
      if (reading) return; reading = true;
      try {
        const next = await feedbackAPI.production(controller.signal);
        if (!controller.signal.aborted) { setValue(previous => !previous || previous.report.policy.version <= next.report.policy.version ? next : previous); setDraft(previous => previous || (next.report.usage_limits ? draftFrom(next.report.policy.version, next.report.usage_limits) : null)); }
      } catch (error) { if (!controller.signal.aborted) setError(message(error)); }
      finally { reading = false; if (!controller.signal.aborted) setLoading(false); }
    };
    void load(); const timer = window.setInterval(() => { setNow(Date.now()); if (!document.hidden) void load(); }, 15000);
    return () => { controller.abort(); clearInterval(timer); };
  }, [reload]);
  const policy = value?.report.policy, usage = value?.report.usage_limits;
  const stale = conflict || !!draft && draft.version !== policy?.version;
  const reloadSaved = () => { setDraft(null); setConflict(false); setError(""); setLoading(true); setReload(previous => previous + 1); };
  const save = async (scope: "all" | "settings" | "shared" | string) => {
    if (!policy || !usage || !draft || stale || saving) return;
    let weekly: WeeklyLimits;
    try {
      weekly = {
        timezone: scope === "all" || scope === "settings" ? draft.timezone.trim() : usage.pending_timezone ?? usage.timezone,
        default_station_microusd: scope === "all" || scope === "settings" ? dollarBudget(draft.defaultLimit, 0, "Default limit") : usage.default_station_microusd,
        shared_microusd: scope === "all" || scope === "shared" ? dollarBudget(draft.shared, 0, "Shared limit") : usage.shared.limit_microusd,
        stations: usage.stations.filter(row => row.station_id).map(row => ({ station_id: row.station_id, admin_microusd: scope === "all" || scope === row.station_id ? dollarBudget(draft.stations[row.station_id], 0, row.name) : row.admin_microusd })),
      };
      new Intl.DateTimeFormat("en", { timeZone: weekly.timezone }).format();
    } catch (error) { setError(message(error)); return; }
    const controller = new AbortController(); mutation.current?.abort(); mutation.current = controller;
    setSaving(true); setError(""); setNotice("");
    try {
      await feedbackAPI.saveWeeklyLimits(policy.version, weekly, controller.signal);
      const next = await feedbackAPI.production(controller.signal);
      if (!controller.signal.aborted) { setValue(next); setDraft(previous => {
        if (!next.report.usage_limits) return null;
        const saved = draftFrom(next.report.policy.version, next.report.usage_limits);
        if (!previous || scope === "all") return saved;
        return { ...saved, timezone: scope === "settings" ? saved.timezone : previous.timezone, defaultLimit: scope === "settings" ? saved.defaultLimit : previous.defaultLimit, shared: scope === "shared" ? saved.shared : previous.shared, stations: Object.fromEntries(Object.entries(saved.stations).map(([id, amount]) => [id, scope === id ? amount : previous.stations[id] ?? amount])) };
      }); setNotice("Usage limits saved."); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  const toggleStop = async () => {
    if (!policy || saving) return;
    const controller = new AbortController(); mutation.current?.abort(); mutation.current = controller;
    setSaving(true); setError(""); setNotice("");
    try {
      const next = await feedbackAPI.stopProduction(policy.version, !policy.stopped, controller.signal);
      if (!controller.signal.aborted) { setValue(previous => previous ? { ...previous, report: { ...previous.report, policy: next } } : previous); setDraft(previous => previous ? { ...previous, version: next.version } : previous); setNotice(next.stopped ? "AI work paused. Active requests may finish." : "AI work resumed."); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  const controlsDisabled = saving || loading || stale || !value?.controls_enabled;
  const stats = usage ? <StatGroup compact={summaryOnly}>
    <Stat label="Spent this week" value={`${formatMicroUSD(usage.spent_microusd)}${usage.unknown_charge ? "+" : ""}`} progress={{ value: usage.spent_microusd, max: usage.total_microusd }} detail={usage.unknown_charge ? "Some earlier costs are unknown." : "Includes requests still in progress."} />
    <Stat label="Weekly total" value={formatMicroUSD(usage.total_microusd)} detail="Stations + Shared" />
    <Stat label="Resets in" value={usage.configured ? resetsIn(usage.period_end, now) : "Not set"} detail={`Monday at midnight, ${usage.timezone}`} />
  </StatGroup> : <p className="usage-help">{loading ? "Loading usage limits…" : "Set weekly usage limits to see this summary."}</p>;
  if (summaryOnly) return <PageSection title="Usage limits" actions={<Button variant="ghost" asChild><Link to="/admin/usage-limits">Usage limits<ArrowRight /></Link></Button>}>{stats}{error && <p role="alert" className="usage-error">{error}<ReportProblemButton fromError /></p>}</PageSection>;
  return <section className="usage-limits" aria-label="Usage limits">
    {stats}
    {usage && !usage.configured && <div className="usage-migration"><div><strong>Set weekly limits</strong><p>Your saved limits keep working until you save. Review the amounts below.</p></div><Button disabled={controlsDisabled} onClick={() => void save("all")}>Set weekly limits</Button></div>}
    {usage && draft && <>
      <PageSection title="Stations">
        <div className="usage-stations" role="list">
          {usage.stations.map(row => <div className="usage-station" role="listitem" key={row.station_id}>
            <div className="usage-station-name"><strong>{row.name}</strong><span>{row.owner}</span></div>
            <div className="usage-station-spent"><span>{formatMicroUSD(row.spent_microusd)}{row.unknown_charge ? "+" : ""} spent</span><progress className="stat-progress" aria-label={`${row.name} weekly use`} value={Math.min(row.spent_microusd, Math.max(1, row.effective_microusd))} max={Math.max(1, row.effective_microusd)} /></div>
            <div className="usage-effective"><span>Effective limit</span><strong>{formatMicroUSD(row.effective_microusd)}</strong>{row.owner_microusd !== undefined && row.owner_microusd < row.admin_microusd && <small>Owner limit {formatMicroUSD(row.owner_microusd)}</small>}</div>
            {row.station_id && <div className="usage-inline-edit"><label>Admin limit (USD)<Input inputMode="decimal" aria-label={`${row.name} admin limit (USD)`} value={draft.stations[row.station_id] ?? ""} disabled={saving} onChange={event => setDraft({ ...draft, stations: { ...draft.stations, [row.station_id]: event.target.value } })} /></label>{usage.configured && <Button variant="outline" disabled={controlsDisabled || draft.stations[row.station_id] === budgetInput(row.admin_microusd)} onClick={() => void save(row.station_id)}>Save</Button>}</div>}
          </div>)}
        </div>
      </PageSection>
      <PageSection title="Shared" description="Story matching, judging and grouping.">
        <div className="usage-shared"><div><strong>{formatMicroUSD(usage.shared.spent_microusd)}{usage.shared.unknown_charge ? "+" : ""} spent this week</strong><progress className="stat-progress" aria-label="Shared weekly use" value={Math.min(usage.shared.spent_microusd, Math.max(1, usage.shared.limit_microusd))} max={Math.max(1, usage.shared.limit_microusd)} /></div><div className="usage-inline-edit"><label>Shared limit (USD)<Input inputMode="decimal" value={draft.shared} disabled={saving} onChange={event => setDraft({ ...draft, shared: event.target.value })} /></label>{usage.configured && <Button variant="outline" disabled={controlsDisabled || draft.shared === budgetInput(usage.shared.limit_microusd)} onClick={() => void save("shared")}>Save</Button>}</div></div>
      </PageSection>
      <PageSection title="AI work" actions={<Button variant={policy?.stopped ? "outline" : "destructive"} disabled={saving || stale || !value?.controls_enabled || !!policy?.stopped && !usage.configured && !policy.limits?.budget_microusd} onClick={() => void toggleStop()}>{saving ? <Loader /> : policy?.stopped ? <Play /> : <Pause />}{policy?.stopped ? "Resume" : "Pause all AI work"}</Button>}><p className="usage-help">{policy?.stopped ? "Paused. Existing recordings remain available." : usage.configured ? "New requests follow the usage limits above." : "Your saved limits apply until weekly limits are set."}</p></PageSection>
      <PageSection title="Settings"><div className="usage-settings"><label>Default limit for new stations (USD)<Input inputMode="decimal" value={draft.defaultLimit} disabled={saving} onChange={event => setDraft({ ...draft, defaultLimit: event.target.value })} /></label><label>Timezone<Select value={draft.timezone} disabled={saving} onValueChange={timezone => setDraft({ ...draft, timezone })}><SelectTrigger aria-label="Timezone"><SelectValue /></SelectTrigger><SelectContent>{Array.from(new Set([draft.timezone, ...timezones])).map(zone => <SelectItem key={zone} value={zone}>{zone}</SelectItem>)}</SelectContent></Select></label></div><p className="usage-help">Resets Monday at midnight, {usage.timezone}.</p>{usage.pending_timezone && usage.timezone_effective_at && <p className="usage-help">{timezoneChangeNote(usage.timezone_effective_at, usage.timezone)}</p>}{usage.configured && <Button className="usage-settings-save" variant="outline" disabled={controlsDisabled || draft.defaultLimit === budgetInput(usage.default_station_microusd) && draft.timezone === (usage.pending_timezone ?? usage.timezone)} onClick={() => void save("settings")}>Save settings</Button>}</PageSection>
    </>}
    {!value?.controls_enabled && value && <p className="usage-help">Usage limit enforcement is off in this local mode.</p>}
    {stale && <p role="alert" className="usage-error">Usage limits changed. Your edits are retained. <Button variant="outline" disabled={saving} onClick={reloadSaved}>Load saved limits</Button><ReportProblemButton fromError /></p>}
    {notice && <p role="status" className="usage-notice">{notice}</p>}
    {error && <p role="alert" className="usage-error">{error}<Button variant="ghost" disabled={saving} onClick={reloadSaved}>Reload limits</Button><ReportProblemButton fromError /></p>}
  </section>;
}
