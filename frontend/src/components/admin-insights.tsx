import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { PageHeader } from "@/components/page-header";
import { ReportProblemButton } from "@/components/listener-reporter";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useInsightCatalog, useInsights, type InsightsView } from "@/hooks/use-insights";
import { InsightRecordsView, type RecordsLink } from "@/components/insights-parts";
import { InsightsCost, InsightsFeedback, InsightsListening, InsightsOverview, InsightsPipeline } from "@/components/insights-views";
import { INSIGHT_DAY_MS, INSIGHT_WINDOW_MAX_DAYS, type InsightDefinition, type InsightWindow } from "@/lib/insights-api";
import "@/components/insights.css";

const views: { id: InsightsView; label: string }[] = [{ id: "overview", label: "Overview" }, { id: "listening", label: "Listening" }, { id: "pipeline", label: "Pipeline" }, { id: "cost", label: "Cost" }, { id: "feedback", label: "Feedback" }];
const ranges = [{ value: "24h", label: "24 hours" }, { value: "7", label: "7 days" }, { value: "28", label: "28 days" }, { value: "90", label: "90 days" }, { value: "custom", label: "Custom" }];
const date = (instant: number) => new Date(instant).toISOString().slice(0, 10);
function customWindow(from: string, to: string, now: number): { from: string; to: string } | null {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(from) || !/^\d{4}-\d{2}-\d{2}$/.test(to)) return null;
  const start = Date.parse(`${from}T00:00:00Z`), toDay = Date.parse(`${to}T00:00:00Z`), end = Math.min(now, toDay + INSIGHT_DAY_MS);
  if (!Number.isFinite(start) || !Number.isFinite(toDay) || date(start) !== from || date(toDay) !== to || end <= start || toDay > now || end - start > INSIGHT_WINDOW_MAX_DAYS * INSIGHT_DAY_MS) return null;
  return { from: new Date(start).toISOString(), to: new Date(end).toISOString() };
}

export function AdminInsights({ stations = [] }: { stations?: { id: string; name: string }[]; onOpen?: (tab: "producer" | "feedback" | "system") => void }) {
  const [params, setParams] = useSearchParams(), now = useRef(Date.now()).current;
  const range = ranges.some(r => r.value === params.get("range")) ? params.get("range")! : "7";
  const view = views.find(v => v.id === params.get("view"))?.id || "overview";
  const [customFrom, setCustomFrom] = useState(params.get("from") || date(now - 6 * INSIGHT_DAY_MS)), [customTo, setCustomTo] = useState(params.get("to") || date(now)), [rangeError, setRangeError] = useState("");
  const committedFrom = params.get("from"), committedTo = params.get("to");
  useEffect(() => { setCustomFrom(committedFrom || date(now - 6 * INSIGHT_DAY_MS)); setCustomTo(committedTo || date(now)); setRangeError(""); }, [committedFrom, committedTo, now]);
  const [retry, setRetry] = useState(0), [definition, setDefinition] = useState<InsightDefinition | null>(null);
  const cohort = params.get("cohort") === "all" ? "all" : "real", compare = params.get("compare") !== "none", station = params.get("station") || "";
  const applied = range === "custom" ? customWindow(params.get("from") || "", params.get("to") || "", now) : null;
  const window: InsightWindow = { from: applied?.from || new Date(now - (range === "24h" ? 1 : Number(range) || 7) * INSIGHT_DAY_MS).toISOString(), to: applied?.to || new Date(now).toISOString(), station, cohort, compare };
  const catalog = useInsightCatalog(retry), definitions = useMemo(() => new Map(catalog.definitions.map(d => [d.id, d])), [catalog.definitions]);
  const { data, loading } = useInsights(view, window, catalog.definitions, retry);
  const selectedMetric = params.get("metric");
  const update = (values: Record<string, string | null>) => setParams(current => {
    const next = new URLSearchParams(current);
    ["metric", "by", "key", "day"].forEach(key => next.delete(key));
    Object.entries(values).forEach(([key, value]) => value === null ? next.delete(key) : next.set(key, value));
    return next;
  }, { flushSync: true, preventScrollReset: true });
  const records: RecordsLink = (metric, by, key, day) => {
    const next = new URLSearchParams(params);
    ["metric", "by", "key", "day"].forEach(key => next.delete(key)); next.set("metric", metric);
    if (by) { next.set("by", by); next.set("key", key ?? ""); }
    if (day) next.set("day", day);
    return `?${next}`;
  };
  const back = new URLSearchParams(params); ["metric", "by", "key", "day"].forEach(key => back.delete(key));
  const zone = Object.values(data.metrics).find(m => m.day_basis !== "utc")?.time_zone || Object.values(data.metrics).find(m => m.time_zone)?.time_zone;
  const formatDate = (instant: string) => new Date(instant).toLocaleString(undefined, { timeZone: "UTC", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
  const historical = !!applied && Date.parse(applied.to) < now;
  const dateEdits = !!applied && (customFrom !== committedFrom || customTo !== committedTo);
  const props = { data, definitions, window, records, navigate: (next: InsightsView) => update({ view: next }), inspect: setDefinition };
  const content = view === "overview" ? <InsightsOverview {...props} /> : view === "listening" ? <InsightsListening {...props} /> : view === "pipeline" ? <InsightsPipeline {...props} follow={params.get("pipeline") === "cohort"} setFollow={follow => update({ pipeline: follow ? "cohort" : "throughput" })} /> : view === "cost" ? <InsightsCost {...props} /> : <InsightsFeedback {...props} />;
  return <section className="insights-dashboard" aria-label="System analytics">
    <PageHeader title="Insights" status="A clear view of listening, production and what to improve." />
    <div className="insights-controls" role="group" aria-label="Insights filters">
      <label className="insights-control">Range<select aria-label="Range" value={range} onChange={e => { setRangeError(""); update({ range: e.target.value, from: null, to: null }); }}>{ranges.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select></label>
      <label className="insights-control">Station<select aria-label="Station" value={station} onChange={e => update({ station: e.target.value || null })}><option value="">All stations</option>{stations.map(station => <option key={station.id} value={station.id}>{station.name}</option>)}{station && !stations.some(s => s.id === station) && <option value={station}>Unavailable station</option>}</select></label>
      <label className="insights-control">Cohort<select aria-label="Cohort" value={cohort} onChange={e => update({ cohort: e.target.value })}><option value="real">Real listeners</option><option value="all">Include owner and QA</option></select></label>
      <label className="insights-compare"><Switch aria-label="Compare with previous period" checked={compare} onCheckedChange={checked => update({ compare: checked ? "previous" : "none" })} /><span>Compare with previous period</span></label>
      <div className="insights-period"><span>{formatDate(window.from)} – {formatDate(window.to)} UTC</span><small>Times in {zone || "Unknown"}{zone && zone !== "UTC" ? " · audience days use UTC" : ""}</small><small>{historical ? "Historical period" : "Current period is incomplete"}</small></div>
    </div>
    {range === "custom" && <form className="insights-custom-range" onSubmit={event => { event.preventDefault(); if (!customWindow(customFrom, customTo, now)) { setRangeError(`Choose increasing dates within ${INSIGHT_WINDOW_MAX_DAYS} days, ending no later than today.`); return; } setRangeError(""); update({ from: customFrom, to: customTo }); }}><label>From<input type="date" aria-label="From" max={date(now)} required value={customFrom} onChange={e => setCustomFrom(e.target.value)} /></label><label>To<input type="date" aria-label="To" max={date(now)} required value={customTo} onChange={e => setCustomTo(e.target.value)} /></label><Button type="submit" variant="outline">Apply range</Button><span className="insights-footnote">Dates use UTC; To includes that date.{!applied && " Custom range not applied; showing the last 7 days."}{dateEdits && " Unapplied date edits; charts still show the applied period above."}</span>{rangeError && <p className="insights-error" role="alert">{rangeError}</p>}</form>}
    {cohort === "all" && <p className="insights-footnote insights-cohort-note">Includes owner, QA, guest and unattributed activity where supported. Authenticated audience totals do not include guest accounts. Production and cost always include all attempts.</p>}
    <Tabs value={view} onValueChange={value => update({ view: value })} className="insights-view-tabs"><div className="insights-tab-scroll"><TabsList variant="line" aria-label="Insights views">{views.map(tab => <TabsTrigger key={tab.id} value={tab.id}>{tab.label}</TabsTrigger>)}</TabsList></div><TabsContent value={view}>
      {catalog.loading && <p className="insights-loading" role="status"><Loader />Loading metric definitions…</p>}
      {catalog.error && <div className="insights-error" role="alert">Insights could not be loaded. <Button variant="outline" onClick={() => setRetry(v => v + 1)}>Retry insights</Button><ReportProblemButton fromError /></div>}
      {!catalog.loading && !catalog.error && selectedMetric ? <InsightRecordsView definition={definitions.get(selectedMetric)} window={window} filter={{ metric: selectedMetric, by: params.get("by") || undefined, key: params.has("key") ? params.get("key")! : undefined, day: params.get("day") || undefined }} back={`?${back}`} backLabel={views.find(v => v.id === view)!.label} /> : !catalog.loading && !catalog.error && <>
        {loading ? <p className="insights-loading" role="status"><Loader />Loading insights…</p> : <>
          {!!data.failed.length && <div className="insights-error" role="alert">Some insights could not be loaded. Missing measurements remain unknown. <Button variant="outline" onClick={() => setRetry(v => v + 1)}>Retry insights</Button><ReportProblemButton fromError /></div>}
          {content}
        </>}
      </>}
    </TabsContent></Tabs>
    <footer className="insights-page-footer"><span>{historical ? "Historical period" : "Current period is incomplete"} · Counts describe this period; small samples need more listening</span><span>Read-only metrics · Private stations remain protected</span></footer>
    <Dialog open={!!definition} onOpenChange={open => { if (!open) setDefinition(null); }}><DialogContent className="insights-definition-dialog"><DialogHeader><DialogTitle>{definition?.name}</DialogTitle><DialogDescription>{definition?.definition}</DialogDescription></DialogHeader><p className="insights-muted">Counts {definition?.counts.replaceAll("_", " ")} · Unit: {definition?.unit} · {definition?.day_basis === "utc" ? "UTC days" : "Production time zone"}</p><p className="insights-footnote">{definition?.series_reason}</p><Button onClick={() => setDefinition(null)}>Back to Insights</Button></DialogContent></Dialog>
  </section>;
}
