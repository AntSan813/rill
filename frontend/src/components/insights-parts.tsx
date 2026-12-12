import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { ArrowLeft, ArrowRight, ArrowSquareOut, Info } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Loader } from "@/components/loader";
import { PageSection, SectionHeading } from "@/components/page-header";
import { Sparkline } from "@/components/insights-charts";
import { insightsAPI, insightCount as count, insightDuration, insightLabel, insightRatio, insightSmallSample, insightUSD, INSIGHT_TIMELINE_PREVIEW_SIZE, type InsightAnnotation, type InsightBreakdown, type InsightDefinition, type InsightMetric, type InsightRecord, type InsightRecordFilter, type InsightSnapshot, type InsightWindow } from "@/lib/insights-api";
import type { InsightsData, InsightsView } from "@/hooks/use-insights";

export type RecordsLink = (metric: string, by?: string, key?: string, day?: string) => string;
export type InsightsViewProps = {
  data: InsightsData; definitions: Map<string, InsightDefinition>; window: InsightWindow;
  records: RecordsLink; navigate: (view: InsightsView) => void; inspect: (definition: InsightDefinition) => void;
};
export function SmallSample({ count: size }: { count?: number }) { return <span className="insights-small-sample">Small sample{size != null ? ` · ${count(size)} observations` : ""}</span>; }
export function Unknown({ children }: { children?: ReactNode }) { return <span className="insights-unknown">Unknown{children && <small>{children}</small>}</span>; }
export function MetricValue({ definition, metric }: { definition?: InsightDefinition; metric?: InsightSnapshot }) {
  if (!metric || metric.value == null) return <>Unknown</>;
  const value = metric.median ?? metric.value;
  if (definition?.unit === "ratio") return <>{count(value * 100)}%</>;
  if (definition?.unit === "usd") return <>{metric.unknown > 0 ? "≥ " : ""}{insightUSD(value)}</>;
  if (definition?.unit === "milliseconds") return <>{insightDuration(value)}</>;
  return <>{count(value)}</>;
}
export function metricDetail(definition: InsightDefinition | undefined, metric: InsightSnapshot | undefined): string {
  if (!metric) return "Measurement not available from this server.";
  if (metric.reason === "station_unattributed" || metric.reason === "not_attributable_to_station") return "Not attributable to a station.";
  if (definition?.unit === "ratio") return metric.denominator > 0 ? `${count(metric.numerator)} of ${count(metric.denominator)} ${definition.counts.replaceAll("_", " ")}` : "No known denominator.";
  if (definition?.unit === "milliseconds") return `${count(metric.count)} observations${metric.value == null ? " · median unavailable" : " · median"}`;
  if (definition?.unit === "usd") {
    if (definition.id === "cost_per_listened_hour") return `${insightUSD(metric.numerator)} known ÷ ${count(metric.denominator, 2)} real listening hours`;
    if (definition.id === "cost_per_prepared_story") return `${insightUSD(metric.numerator)} known ÷ ${count(metric.denominator)} confirmed recorded publications`;
    return `${count(Math.max(0, metric.count - metric.unknown))} priced of ${count(metric.count)} attempts`;
  }
  if (definition?.unit === "minutes") return `${count(metric.numerator * 60)} audible seconds`;
  if (definition?.id === "recorded_publications") return `${count(metric.numerator)} confirmed of ${count(metric.count)} publications`;
  return `${count(metric.count)} ${definition?.counts.replaceAll("_", " ") || "observations"}`;
}
function change(definition: InsightDefinition | undefined, metric: InsightMetric | undefined): string {
  if (!metric?.previous || metric.value == null || metric.previous.value == null) return "Previous period unknown";
  const difference = (metric.median ?? metric.value) - (metric.previous.median ?? metric.previous.value);
  const sign = difference > 0 ? "+" : difference < 0 ? "−" : "";
  if (definition?.unit === "ratio") return `${sign}${count(Math.abs(difference) * 100)} points`;
  if (definition?.unit === "usd") return `${sign}${insightUSD(Math.abs(difference))} known`;
  if (definition?.unit === "milliseconds") return `${sign}${insightDuration(Math.abs(difference))}`;
  return `${sign}${count(Math.abs(difference))}${definition?.unit === "minutes" ? " minutes" : ""}`;
}
export function MetricCard({ id, label, data, definitions, records, inspect, compare, annotations = [], problem = false }: {
  id: string; label?: string; data: InsightsData; definitions: Map<string, InsightDefinition>; records: RecordsLink;
  inspect: (definition: InsightDefinition) => void; compare: boolean; annotations?: InsightAnnotation[]; problem?: boolean;
}) {
  const metric = data.metrics[id], definition = definitions.get(id), title = label || definition?.name || insightLabel(id), detail = metricDetail(definition, metric);
  const content = <><strong className="insights-metric-value" data-testid={id === "listeners" ? "system-listeners" : id === "provider_attempts" ? "system-attempts" : id === "spend_usd" ? "system-cost" : undefined}><MetricValue definition={definition} metric={metric} /></strong><span className="insights-metric-detail">{detail}</span>{metric?.small_sample && <SmallSample />}{!!metric?.unknown && <span className="insights-metric-detail">{count(metric.unknown)} unknown</span>}<span className="insights-metric-bottom"><span>{compare ? change(definition, metric) : "Selected period"}</span><Sparkline timeZone={metric?.time_zone} annotations={annotations} problem={problem} points={(metric?.series || []).map(point => ({ key: point.day, label: point.day, value: point.value, detail: definition?.unit === "ratio" ? `${insightRatio(point.numerator, point.denominator)} ${definition.counts}` : point.value == null ? "Unknown" : definition?.unit === "usd" ? insightUSD(point.value) : definition?.unit === "milliseconds" ? insightDuration(point.value) : `${count(point.value)} ${definition?.unit || ""}` }))} /></span></>;
  return <article className={`insights-metric${problem && (metric?.value || 0) > 0 ? " is-problem" : ""}`} data-testid={`metric-${id}`}><header><span>{title}</span>{definition && <button className="insights-info" onClick={() => inspect(definition)} aria-label={`How ${title.toLowerCase()} is measured`}><Info aria-hidden="true" /></button>}</header>{definition ? <Link className="insights-metric-open" to={records(id)} aria-label={`${title}: ${metric?.value == null ? "Unknown" : definition.unit === "ratio" ? `${count(metric.value * 100)}%` : count(metric.value)}. View records`}>{content}</Link> : <div className="insights-metric-open">{content}</div>}</article>;
}

export function InsightsTable({ title, columns, rows, empty = "No records in this period." }: { title: string; columns: string[]; rows: { key: string; cells: ReactNode[] }[]; empty?: string }) {
  return rows.length ? <div className="insights-table-wrap"><table className="insights-table" aria-label={title}><thead><tr>{columns.map(c => <th scope="col" key={c}>{c}</th>)}</tr></thead><tbody>{rows.map(row => <tr key={row.key}>{row.cells.map((cell, i) => i === 0 ? <th key={i} scope="row">{cell}</th> : <td key={i} data-label={columns[i]}>{cell}</td>)}</tr>)}</tbody></table></div> : <p className="insights-empty">{empty}</p>;
}
export const breakdown = (data: InsightsData, id: string, by: string) => data.breakdowns[`${id}:${by}`];
export function breakdownGroups(data: InsightsData, ids: string[], by: string): InsightBreakdown[] | undefined {
  const groups = ids.map(id => breakdown(data, id, by)).filter((rows): rows is InsightBreakdown[] => rows !== undefined);
  return groups.length ? [...new Map(groups.flat().map(row => [row.key, row])).values()] : undefined;
}
// A missing group in a successful complete aggregate means no matching facts.
// An unavailable aggregate remains unknown rather than becoming an empty group.
export function breakdownRow(data: InsightsData, id: string, by: string, key: string): InsightBreakdown | undefined {
  const rows = breakdown(data, id, by);
  return rows?.find(row => row.key === key) || (rows ? { key, label: key, numerator: 0, denominator: 0, unknown: 0, count: 0 } : undefined);
}
export function BreakdownState({ rows }: { rows: InsightBreakdown[] | undefined }) { return rows === undefined ? <p className="insights-empty">Unknown. This breakdown is unavailable.</p> : !rows.length ? <p className="insights-empty">No records in this period.</p> : null; }
export function rowUnknown(row: InsightBreakdown | undefined) { return !row || (row.unknown > 0 && row.unknown >= row.count && row.numerator === 0 && row.denominator === 0); }
// Match the server's all-unpriced rule even when listening supplies a denominator.
export function costRowUnknown(row: InsightBreakdown | undefined) { return rowUnknown(row) || (!!row && row.count > 0 && row.unknown === row.count); }
export function RatioCell({ row, href, definition }: { row?: InsightBreakdown; href: string; definition?: InsightDefinition }) { return !row || rowUnknown(row) ? <Unknown /> : <span><Link to={href}>{insightRatio(row.numerator, row.denominator)}</Link>{insightSmallSample(definition, row.denominator) && <SmallSample />}{row.unknown > 0 && <small className="insights-block">{count(row.unknown)} unknown</small>}</span>; }

export function PlayTimeline({ record }: { record: InsightRecord }) {
  if (!record.timeline?.length) return <Unknown>Coverage was not recorded.</Unknown>;
  const heard = record.timeline.filter(Boolean).length;
  return <span className={`insights-coverage${record.end_reason === "skipped" ? " is-skip" : ""}`} role="img" aria-label={`${heard} of ${record.timeline.length} five-percent bands heard. ${record.timeline.map((yes, i) => yes ? `${i * 5}–${(i + 1) * 5}%` : "").filter(Boolean).join(", ")}`}>
    {record.timeline.map((yes, i) => <i key={i} data-heard={yes} aria-hidden="true" />)}
  </span>;
}

export function PlayTimelines({ window, records }: { window: InsightWindow; records: RecordsLink }) {
  const [state, setState] = useState<{ records: InsightRecord[]; loading: boolean; error: boolean }>({ records: [], loading: true, error: false });
  const key = JSON.stringify(window);
  useEffect(() => {
    const controller = new AbortController(); setState({ records: [], loading: true, error: false });
    void insightsAPI.records(window, { metric: "plays" }, controller.signal, undefined, INSIGHT_TIMELINE_PREVIEW_SIZE).then(page => { if (!controller.signal.aborted) setState({ records: page.records || [], loading: false, error: false }); }).catch(() => { if (!controller.signal.aborted) setState({ records: [], loading: false, error: true }); });
    return () => controller.abort();
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps
  return <div><div className="insights-subheading"><h3>Individual play timelines</h3><Link className="insights-text-link" to={records("plays")}>View all plays <ArrowRight aria-hidden="true" /></Link></div>{state.loading ? <p role="status"><Loader />Loading play timelines…</p> : state.error ? <p className="insights-muted">Play timelines are unknown. Open records to retry.</p> : !state.records.length ? <p className="insights-empty">No plays in this period.</p> : <div className="insights-timelines">{state.records.map((record, i) => <div className="insights-timeline" key={record.id}><span><strong>{record.listener_label || "Listener (unknown)"} · Play {i + 1}</strong><small>{record.format ? insightLabel(record.format) : "Format unknown"} · {new Date(record.at).toLocaleString(undefined, { timeZone: "UTC" })} UTC</small></span><PlayTimeline record={record} /><span className="insights-timeline-state">{record.end_reason ? insightLabel(record.end_reason) : "End unknown"}{record.duration_ms && record.position_ms != null ? ` at ${count(100 * record.position_ms / record.duration_ms)}%` : ""}</span></div>)}</div>}<p className="insights-footnote">Up to the first {INSIGHT_TIMELINE_PREVIEW_SIZE} plays in chronological order. Each block represents a band actually heard. Listeners use anonymous numbers.</p></div>;
}

export function recordLink(record: InsightRecord): { to: string; label: string } | undefined {
  // The Pipeline route reuses its existing read-only detail dialogs.
  const target = record.kind === "report" && record.report_id ? { kind: "report", id: record.report_id } : record.fetch_id ? { kind: "fetch", id: String(record.fetch_id) } : record.story_id ? { kind: "story", id: record.story_id } : undefined;
  if (target) return { to: `/admin/pipeline?${new URLSearchParams({ inspect: target.kind, record: target.id, ...(record.station_id ? { station: record.station_id } : {}) })}`, label: target.kind === "report" ? "Open article history" : target.kind === "fetch" ? "Open source check" : "Follow the story" };
  if (record.kind === "problem" || record.kind === "idea" || record.kind === "feedback" || record.rating) return { to: "/admin/reports", label: "Open Admin Reports" };
  if (record.operation_id || record.provider) return { to: "/admin/production", label: "Open production details" };
  return undefined;
}

function RecordMeasurement({ definition, record }: { definition: InsightDefinition; record: InsightRecord }) {
  const value = record.value ?? (definition.id === "first_audio_wait" ? record.first_audio_ms ?? record.wait_ms : undefined);
  const formatted = value == null ? "Unknown" : definition.unit === "milliseconds" ? insightDuration(value) : definition.unit === "usd" ? insightUSD(value) : definition.unit === "minutes" ? `${count(value)} min` : count(value);
  const when = (at: string) => `${new Date(at).toLocaleString(undefined, { timeZone: "UTC" })} UTC`;
  return <dl className="insights-record-fields"><div><dt>Measured value</dt><dd>{formatted}</dd></div>
    {record.retrieved_at && <div><dt>First report retrieved</dt><dd>{when(record.retrieved_at)}</dd></div>}
    {record.published_at && <div><dt>Published</dt><dd>{when(record.published_at)}</dd></div>}
    {record.first_play_at && <div><dt>First audible play</dt><dd>{when(record.first_play_at)}</dd></div>}
    {record.kind === "publication" && <div><dt>Recording receipt</dt><dd>{record.recorded === true ? "Confirmed" : "Unknown"}</dd></div>}
    {record.kind === "session" && <div><dt>Session state</dt><dd>{record.terminal === true ? "Ended" : record.terminal === false ? "Still open · duration can increase" : "Unknown"}</dd></div>}
  </dl>;
}

export function InsightRecordsView({ definition, window, filter, back, backLabel }: { definition?: InsightDefinition; window: InsightWindow; filter: InsightRecordFilter; back: string; backLabel: string }) {
  const [rows, setRows] = useState<InsightRecord[]>([]), [cursor, setCursor] = useState<string | undefined>(), [loading, setLoading] = useState(true), [error, setError] = useState(false), [retry, setRetry] = useState(0);
  const request = useRef<AbortController | null>(null);
  const key = JSON.stringify([window, filter]);
  const load = async (next?: string) => {
    request.current?.abort(); const controller = new AbortController(); request.current = controller; setLoading(true); setError(false);
    try { const page = await insightsAPI.records(window, filter, controller.signal, next); if (!controller.signal.aborted) { setRows(existing => next ? [...existing, ...(page.records || [])] : page.records || []); setCursor(page.next_cursor); } }
    catch { if (!controller.signal.aborted) setError(true); }
    finally { if (!controller.signal.aborted) setLoading(false); }
  };
  useEffect(() => { setRows([]); setCursor(undefined); if (definition) void load(); else setLoading(false); return () => request.current?.abort(); }, [key, definition, retry]); // eslint-disable-line react-hooks/exhaustive-deps
  return <div className="insights-view insights-records"><Link to={back} className="insights-text-link"><ArrowLeft aria-hidden="true" />Back to {backLabel}</Link><SectionHeading title={definition?.name || "Metric unavailable"} description={filter.day ? `${filter.day} · UTC · Your filters are preserved` : "Your filters are preserved · Chronological order"} />
    <PageSection title="What is counted?" description={definition?.definition || "This metric is not available from the current server."}><p className="insights-muted">{definition ? `Unit: ${definition.unit} · Counts: ${definition.counts.replaceAll("_", " ")} · ${definition.day_basis === "utc" ? "UTC day boundaries" : "Production time zone"}` : "No records were requested."}{filter.by ? ` · ${insightLabel(filter.by)}: ${insightLabel(filter.key || "Standalone")}` : ""}</p><p className="insights-footnote">Rows preserve the metric's numerator, denominator and unknown contribution. A ratio can include rows that contribute only to its denominator.</p></PageSection>
    {definition && <PageSection title="Records" description="Listener names, emails, report descriptions and private workflow bodies are excluded.">
      {error && <p className="insights-error" role="alert">Records could not be loaded. <Button variant="outline" onClick={() => rows.length ? void load(cursor) : setRetry(v => v + 1)}>Retry records</Button></p>}
      {loading && <p className="insights-loading" role="status"><Loader />Loading records…</p>}
      {!loading && !error && !rows.length && <p className="insights-empty">No records in this period.</p>}
      <div className="insights-record-list">{rows.map(record => { const link = recordLink(record); return <article key={record.id} className="insights-record"><header><strong>{record.title || (record.listener_label ? `${record.listener_label} · ${record.play_id ? "Play" : "Activity"}` : record.operation_id ? "Production operation" : record.publication_id ? "Publication" : insightLabel(record.kind))}</strong><time dateTime={record.at}>{new Date(record.at).toLocaleString(undefined, { timeZone: "UTC" })} UTC</time></header>
        {record.timeline && <PlayTimeline record={record} />}
        <RecordMeasurement definition={definition} record={record} />
        <dl className="insights-record-fields">{[["Outcome", record.end_reason || record.outcome || record.status], ["Format", record.format], ["Stage", record.stage], ["Code", record.code], ["Model", record.model], ["Client", record.client], ["Listener", record.listener_label], ["Rating", record.rating], ["Audible time", record.audible_ms != null ? insightDuration(record.audible_ms) : record.listened_ms != null ? insightDuration(record.listened_ms) : undefined], ["Time zone", record.timezone ? `${record.timezone}${record.timezone_inferred ? " (inferred)" : ""}` : undefined]].filter(([, v]) => v != null && v !== "").map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{insightLabel(String(value))}</dd></div>)}<div><dt>Numerator / denominator</dt><dd>{count(record.numerator)} / {count(record.denominator)}</dd></div><div><dt>Unknown</dt><dd>{count(record.unknown)}</dd></div></dl>
        {(record.publication_id || record.segment_id) && <p className="insights-footnote insights-record-identity">{record.publication_id && <>Publication: {record.publication_id} · </>}{record.segment_id && <>Segment: {record.segment_id}</>}</p>}
        {record.reasons?.length ? <p className="insights-muted">Reasons: {record.reasons.map(insightLabel).join(" · ")}</p> : null}
        {link && <Link className="insights-text-link" to={link.to}>{link.label} <ArrowSquareOut aria-hidden="true" /></Link>}
      </article>; })}</div>
      {cursor && !error && <Button variant="outline" disabled={loading} onClick={() => void load(cursor)}>Load more records</Button>}
      {!!rows.length && <p className="insights-footnote">{count(rows.length)} records shown{cursor ? " · More records available" : " · End of results"}.</p>}
    </PageSection>}
  </div>;
}
