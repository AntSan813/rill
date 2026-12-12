import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useState } from "react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { analyticsAPI, type AnalyticsPeriod, type OwnerAnalytics as Insights } from "@/lib/analytics-api";
import { AnalyticsPeriodPicker, AudienceTrend, FeedbackSummary } from "./analytics-parts";
import "@/components/feedback.css";

const count = (value: number) => new Intl.NumberFormat("en-US", { maximumFractionDigits: 1 }).format(value);
const utcDate = (value: string) => new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" }).format(new Date(value));
const message = (error: unknown) => error instanceof Error ? error.message : "Owner totals could not be loaded.";

export function OwnerInsights({ stationId, refresh = 0 }: { stationId: string; refresh?: number }) {
  const [value, setValue] = useState<Insights | null>(null), [loading, setLoading] = useState(true), [error, setError] = useState(""), [retry, setRetry] = useState(0);
  const [days, setDays] = useState<AnalyticsPeriod>(30), [group, setGroup] = useState<"coverage" | "publications">("coverage");
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setValue(null); setError("");
    void analyticsAPI.owner(stationId, days, controller.signal).then(value => { if (!controller.signal.aborted) setValue(value); }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [stationId, refresh, retry, days]);
  const rows = value?.[group] || [];
  return <section className="owner-insights feedback-panel analytics-panel" aria-label="Owner audience totals">
    <SectionHeading title="Audience" description={value && `${utcDate(value.from)} – ${utcDate(value.to)} · UTC`} actions={<div className="station-form audience-filter"><AnalyticsPeriodPicker value={days} onChange={setDays} label="Owner analytics period" /></div>} />
    {loading && <p className="feedback-help" role="status"><Loader />Loading owner totals…</p>}
    {error && <p className="feedback-error" role="alert">{error}<Button variant="ghost" onClick={() => setRetry(value => value + 1)}>Retry totals</Button><ReportProblemButton fromError /></p>}
    {value && <>
      <dl className="owner-total-grid analytics-total-grid"><div><dt>Listeners</dt><dd data-testid="owner-listeners">{count(value.authenticated_listeners)}</dd><small>Signed-in accounts that listened</small></div><div><dt>Minutes listened</dt><dd data-testid="owner-minutes" title={`${value.listened_ms.toLocaleString()} measured milliseconds`}>{count(value.listening_minutes)}</dd><small>Measured audible time</small></div><div><dt>Stories published</dt><dd data-testid="owner-treatments">{value.published_treatments === null ? "Unknown" : count(value.published_treatments)}</dd><small>New story versions; style edits excluded</small></div><div><dt>Returning listeners</dt><dd data-testid="owner-returning">{value.returning_listeners === undefined ? "Unknown" : count(value.returning_listeners)}</dd><small>At least two distinct UTC dates</small></div></dl>
      {!value.audience_attribution_complete && <p className="feedback-help">Older listening records are excluded.</p>}
      {!value.publication_lineage_complete && <p className="feedback-help">Older publications lack enough history to calculate this total.</p>}
      <p className="feedback-help">Excludes your listening and test sessions.</p>
      {value.daily && <AudienceTrend rows={value.daily} />}
      {(value.coverage || value.publications) && <section className="analytics-section"><div className="analytics-section-heading"><h3>Publication performance</h3><div className="station-form audience-filter"><label className="analytics-period">Group by<select aria-label="Performance grouping" value={group} onChange={event => setGroup(event.target.value as typeof group)}><option value="coverage">Story version</option><option value="publications">Exact publication</option></select></label></div></div>
        {!rows.length ? <p className="feedback-help">No publication or measured publication activity in this period.</p> : <div className="analytics-table-scroll"><table aria-label={group === "coverage" ? "Story version performance" : "Publication performance"}><thead><tr><th scope="col">Story</th><th scope="col">Listeners</th><th scope="col">Minutes</th><th scope="col">Completed</th><th scope="col">Reports</th></tr></thead><tbody>{rows.map(row => <tr key={row.publication_id || row.coverage_id}><th scope="row"><strong>{row.title || "Published story"}</strong><small>{utcDate(row.published_at)}{row.correction_epoch > 0 ? " · Corrected version" : ""}</small>{group === "publications" && <details><summary>Publication identity</summary><code>{row.publication_id}</code></details>}</th><td>{count(row.listeners)}</td><td>{count(row.listening_minutes)}</td><td>{count(row.completed_occurrences)}</td><td>{count(row.feedback_reports)}</td></tr>)}</tbody></table></div>}
        {!!value.unmapped_listened_ms && <p className="feedback-help">{count(value.unmapped_listened_ms / 60000)} minutes cannot be attributed to a publication.</p>}{(group === "coverage" ? value.coverage_total : value.publications_total)! > rows.length && <p className="feedback-help">Showing {rows.length} of {group === "coverage" ? value.coverage_total : value.publications_total} matching rows.</p>}
      </section>}
      {value.feedback && <FeedbackSummary value={value.feedback} />}
      <details className="analytics-definitions"><summary>How these totals are measured</summary><p className="feedback-help">{value.returning_definition || "Returning listeners have positive audible time on at least two distinct UTC dates in this period."}</p><p className="feedback-help">{value.performance_definition || "Time describes accepted client-reported audible activity."}</p></details>
    </>}
  </section>;
}
