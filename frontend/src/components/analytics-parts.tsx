import { useState } from "react";
import type { AnalyticsDay, AnalyticsPeriod, FeedbackTotals } from "@/lib/analytics-api";
import "./analytics.css";

export const analyticsCount = (value: number) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(value);
export const analyticsDate = (value: string) => new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" }).format(new Date(value));
export const analyticsTime = (value: string) => new Date(value).toLocaleString(undefined, { timeZone: "UTC" });
export { formatUSD as analyticsUSD } from "@/lib/money";

export function AnalyticsPeriodPicker({ value, onChange, label }: { value: AnalyticsPeriod; onChange: (value: AnalyticsPeriod) => void; label: string }) {
  return <label className="analytics-period">Period<select aria-label={label} value={value} onChange={event => onChange(Number(event.target.value) as AnalyticsPeriod)}><option value={7}>7 days</option><option value={30}>30 days</option><option value={90}>90 days</option></select></label>;
}

export function AudienceTrend({ rows }: { rows: AnalyticsDay[] }) {
  const [expanded, setExpanded] = useState(false);
  const maxAudience = Math.max(1, ...rows.map(row => row.listeners)), maxMinutes = Math.max(1, ...rows.map(row => row.listening_minutes));
  if (!rows.length) return null;
  const width = 600, height = 100, spacing = width / rows.length;
  return <section className="analytics-section"><h3>Daily audience & listening</h3><p className="feedback-help">Daily listener counts are not additive across dates.</p><div className="analytics-trends">
    {[{ title: "Listeners", max: maxAudience, value: (row: AnalyticsDay) => row.listeners, tone: "audience" }, { title: "Minutes listened", max: maxMinutes, value: (row: AnalyticsDay) => row.listening_minutes, tone: "minutes" }].map(metric => <figure key={metric.title}><figcaption>{metric.title}</figcaption><svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`Daily ${metric.title.toLowerCase()} in UTC`} preserveAspectRatio="none">{rows.map((row, index) => { const size = metric.value(row) / metric.max * (height - 5); return <rect className={`analytics-bar-${metric.tone}`} key={row.day} x={index * spacing + spacing * .15} y={height - size} width={Math.max(.5, spacing * .7)} height={size}><title>{row.day}: {analyticsCount(metric.value(row))} {metric.title.toLowerCase()}</title></rect>; })}</svg><div className="analytics-axis"><span>{analyticsDate(`${rows[0].day}T00:00:00Z`)}</span><span>{analyticsDate(`${rows.at(-1)!.day}T00:00:00Z`)}</span></div></figure>)}
  </div><button className="analytics-details-toggle" aria-expanded={expanded} onClick={() => setExpanded(value => !value)}>{expanded ? "Hide daily values" : "Show daily values"}</button>{expanded && <div className="analytics-table-scroll"><table><caption>Daily values · UTC dates with no measured activity show zero</caption><thead><tr><th scope="col">Date (UTC)</th><th scope="col">Listeners</th><th scope="col">Minutes listened</th></tr></thead><tbody>{rows.map(row => <tr key={row.day}><th scope="row">{row.day}</th><td>{analyticsCount(row.listeners)}</td><td>{analyticsCount(row.listening_minutes)}</td></tr>)}</tbody></table></div>}</section>;
}

export function FeedbackSummary({ value }: { value: FeedbackTotals }) {
  return <section className="analytics-section"><h3>Feedback in this period</h3><dl className="analytics-inline-metrics"><div><dt>Reports</dt><dd>{analyticsCount(value.reports)}</dd></div><div><dt>Currently open</dt><dd>{analyticsCount(value.open)}</dd></div><div><dt>Currently resolved</dt><dd>{analyticsCount(value.resolved)}</dd></div>{Object.entries(value.categories).map(([category, total]) => <div key={category}><dt>{category[0].toUpperCase() + category.slice(1)}</dt><dd>{analyticsCount(total)}</dd></div>)}</dl><p className="feedback-help">Reports submitted in this period, with their current status.</p></section>;
}
