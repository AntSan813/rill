import { useId } from "react";
import { Link } from "react-router";
import { insightCount, type InsightAnnotation } from "@/lib/insights-api";

// Small SVG primitives promoted from the approved Insights design fixture.
// Values stay in HTML as well as titles, and linked marks are keyboard targets.
export type ChartPoint = { key: string; label: string; value: number | null; detail?: string; href?: string };
export type ChartSeries = { label: string; points: ChartPoint[]; secondary?: boolean; previous?: boolean };
const finite = (value: number | null): value is number => value !== null && Number.isFinite(value);
function annotationDay(at: string, timeZone: string) {
  const parts = new Intl.DateTimeFormat("en", { timeZone, year: "numeric", month: "2-digit", day: "2-digit" }).formatToParts(new Date(at));
  return ["year", "month", "day"].map(name => parts.find(part => part.type === name)?.value).join("-");
}
const pathSegments = (points: ChartPoint[], x: (i: number) => number, y: (v: number) => number) => {
  const paths: string[][] = [[]];
  points.forEach((point, i) => { if (finite(point.value)) paths.at(-1)!.push(`${x(i)},${y(point.value)}`); else if (paths.at(-1)!.length) paths.push([]); });
  return paths.filter(path => path.length).map(path => path.join(" "));
};

export function ChartAnnotations({ annotations }: { annotations: InsightAnnotation[] }) {
  if (!annotations.length) return null;
  return <details className="insights-annotations"><summary>{annotations.length} period {annotations.length === 1 ? "marker" : "markers"}</summary><ul>{annotations.map(marker => <li key={marker.id}><time dateTime={marker.at}>{new Date(marker.at).toLocaleString(undefined, { timeZone: "UTC" })} UTC</time> · {marker.label}</li>)}</ul></details>;
}

export function Sparkline({ points, annotations = [], problem = false, timeZone = "UTC" }: { points: ChartPoint[]; annotations?: InsightAnnotation[]; problem?: boolean; timeZone?: string }) {
  const id = useId(), values = points.map(p => p.value).filter(finite);
  if (!values.length) return <span className="insights-spark-empty">Trend unknown</span>;
  const lo = Math.min(...values), hi = Math.max(lo + 1, ...values), x = (i: number) => 3 + i / Math.max(1, points.length - 1) * 82, y = (v: number) => 27 - (v - lo) / (hi - lo) * 20;
  const markers = annotations.map(a => points.findIndex(p => p.key === annotationDay(a.at, timeZone))).filter(i => i >= 0);
  return <svg viewBox="0 0 88 34" role="img" aria-labelledby={id} className={`insights-spark${problem ? " is-problem" : ""}`}><title id={id}>{points.map(p => `${p.label}: ${p.detail || insightCount(p.value)}`).join("; ")}{annotations.length ? `. Period markers: ${annotations.map(a => a.label).join("; ")}` : ""}</title>{markers.map((i, n) => <line key={n} x1={x(i)} x2={x(i)} y1="3" y2="32" className="insights-marker" />)}{pathSegments(points, x, y).map((path, i) => <polyline key={i} points={path} fill="none" stroke="currentColor" strokeWidth="1.5" />)}</svg>;
}

export function LineChart({ title, series, annotations = [] }: { title: string; series: ChartSeries[]; annotations?: InsightAnnotation[] }) {
  const id = useId(), primary = series.filter(s => !s.secondary).flatMap(s => s.points.map(p => p.value).filter(finite)), secondary = series.filter(s => s.secondary).flatMap(s => s.points.map(p => p.value).filter(finite));
  const max = Math.max(1, ...primary), secondMax = Math.max(1, ...secondary), keys = series[0]?.points || [], left = 38, right = 656, top = 32, bottom = 182;
  const x = (i: number) => left + (right - left) * (keys.length === 1 ? .5 : i / Math.max(1, keys.length - 1));
  const y = (value: number, second = false) => bottom - value / (second ? secondMax : max) * (bottom - top);
  const ticks = [0, .25, .5, .75, 1];
  return <div className="insights-chart"><div className="insights-legend">{series.map((s, i) => <span key={i}><i className={s.previous ? "is-previous" : s.secondary ? "is-secondary" : ""} />{s.label}{s.secondary && " (right)"}</span>)}</div>
    {primary.length + secondary.length === 0 ? <p className="insights-empty">No known daily values in this period.</p> : <svg viewBox="0 0 700 215" role="group" aria-labelledby={id}><title id={id}>{title}. Daily values and period markers are available below.</title>
      {ticks.map(t => <g key={t}><line x1={left} x2={right} y1={y(t * max)} y2={y(t * max)} className="insights-gridline" /><text x={left - 8} y={y(t * max) + 4} textAnchor="end">{insightCount(t * max)}</text>{secondary.length > 0 && <text x={right + 12} y={y(t * max) + 4}>{insightCount(t * secondMax)}</text>}</g>)}
      {annotations.map(marker => { const i = keys.findIndex(p => p.key === marker.at.slice(0, 10)); return i < 0 ? null : <g key={marker.id}><title>{marker.label} · {marker.at}</title><line x1={x(i)} x2={x(i)} y1={top - 12} y2={bottom} className="insights-marker" /><text x={Math.min(right - 20, Math.max(left + 20, x(i)))} y="14" textAnchor="middle">{marker.kind === "deploy" ? "Deploy" : marker.kind === "brief" ? "Brief" : "Change"}</text></g>; })}
      {series.map((s, seriesIndex) => <g key={seriesIndex} className={s.previous ? "insights-previous-line" : s.secondary ? "insights-second-line" : "insights-primary-line"}>
        {pathSegments(s.points, x, v => y(v, s.secondary)).map((path, i) => <polyline key={i} points={path} />)}
        {s.points.map((point, i) => finite(point.value) ? point.href ? <Link key={point.key} to={point.href} tabIndex={0} aria-label={`${s.label}, ${point.label}: ${point.detail || insightCount(point.value)}. View records`}><title>{point.detail || insightCount(point.value)}</title><circle cx={x(i)} cy={y(point.value, s.secondary)} r="4" /></Link> : <circle key={point.key} cx={x(i)} cy={y(point.value, s.secondary)} r="3"><title>{point.label}: {point.detail || insightCount(point.value)}</title></circle> : null)}
      </g>)}
      {keys.map((point, i) => i % Math.max(1, Math.ceil(keys.length / 7)) === 0 || i === keys.length - 1 ? <text key={point.key} x={x(i)} y="205" textAnchor="middle">{point.label}</text> : null)}
    </svg>}
    <details className="insights-chart-values"><summary>Show daily values</summary><div className="insights-table-wrap"><table className="insights-table"><caption>{title}: daily values</caption><thead><tr><th scope="col">Day</th>{series.map((s, i) => <th key={i} scope="col">{s.label}</th>)}</tr></thead><tbody>{keys.map((point, i) => <tr key={point.key}><th scope="row">{point.key}</th>{series.map((s, j) => <td key={j}>{s.points[i]?.href ? <Link to={s.points[i].href!}>{s.points[i]?.detail || insightCount(s.points[i]?.value)}</Link> : s.points[i]?.detail || insightCount(s.points[i]?.value)}</td>)}</tr>)}</tbody></table></div></details>
    <ChartAnnotations annotations={annotations} />
  </div>;
}

export function HorizontalBars({ title, rows, unit = "", annotations = [] }: { title: string; rows: ChartPoint[]; unit?: string; annotations?: InsightAnnotation[] }) {
  const max = Math.max(1, ...rows.map(row => row.value).filter(finite));
  return <div className="insights-bars" role="group" aria-label={title}>{!rows.length && <p className="insights-empty">No records in this period.</p>}{rows.map(row => <div className="insights-bar-row" key={row.key}><div>{row.href ? <Link to={row.href}>{row.label}</Link> : <span>{row.label}</span>}<strong>{insightCount(row.value)}{row.value != null && unit ? ` ${unit}` : ""}</strong></div><svg viewBox="0 0 400 9" preserveAspectRatio="none" aria-hidden="true"><rect width="400" height="9" rx="4.5" className="insights-bar-track" />{finite(row.value) && <rect width={Math.max(0, row.value / max * 400)} height="9" rx="4.5" className="insights-bar-fill" />}</svg>{row.detail && <small>{row.detail}</small>}</div>)}<ChartAnnotations annotations={annotations} /></div>;
}

export function DropOffChart({ rows, href, annotations = [] }: { rows: { key: string; numerator: number; denominator: number }[]; href: (band: string) => string; annotations?: InsightAnnotation[] }) {
  const id = useId(), left = 36, right = 656, top = 14, bottom = 146, sorted = [...rows].sort((a, b) => Number(a.key) - Number(b.key));
  const points: ChartPoint[] = sorted.map(r => ({ key: r.key, label: `${Number(r.key) * 5}–${(Number(r.key) + 1) * 5}%`, value: r.denominator > 0 ? r.numerator / r.denominator : null }));
  const x = (i: number) => left + (right - left) * i / Math.max(1, points.length - 1), y = (v: number) => bottom - v * (bottom - top);
  return <div className="insights-chart">{!points.some(p => p.value !== null) ? <p className="insights-empty">Coverage unknown. No ended plays with coverage in this period.</p> : <svg viewBox="0 0 700 180" role="group" aria-labelledby={id}><title id={id}>Listening coverage by five-percent band. Seeking does not fill a band.</title>{[0, .5, 1].map(t => <g key={t}><line x1={left} x2={right} y1={y(t)} y2={y(t)} className="insights-gridline" /><text x={left - 8} y={y(t) + 4} textAnchor="end">{t * 100}%</text></g>)}{pathSegments(points, x, y).map((path, i) => <polyline key={i} points={path} className="insights-primary-line" />)}{points.map((point, i) => finite(point.value) && <Link key={point.key} to={href(point.key)} tabIndex={0} aria-label={`${point.label} of segment: ${insightCount(sorted[i].numerator)} of ${insightCount(sorted[i].denominator)} plays, ${insightCount(point.value * 100)}%. View records`}><circle cx={x(i)} cy={y(point.value)} r="3.5" className="insights-chart-dot" /></Link>)}{[0, 25, 50, 75, 100].map(t => <text key={t} x={left + (right - left) * t / 100} y="170" textAnchor="middle">{t}%</text>)}</svg>}
    <details className="insights-chart-values"><summary>Show coverage values</summary><ul>{sorted.map((r, i) => <li key={r.key}><Link to={href(r.key)}>{points[i].label}: {insightCount(r.numerator)} of {insightCount(r.denominator)} plays · {r.denominator > 0 ? `${insightCount(r.numerator / r.denominator * 100)}%` : "Unknown"}</Link></li>)}</ul></details><ChartAnnotations annotations={annotations} />
  </div>;
}

export type FunnelRow = { key: string; label: string; value: number | null; unit: string; detail: string; href?: string };
export function FunnelChart({ title, rows, annotations = [] }: { title: string; rows: FunnelRow[]; annotations?: InsightAnnotation[] }) {
  const max = Math.max(1, ...rows.map(r => r.value).filter(finite));
  return <div role="group" aria-label={title}><ol className="insights-funnel">{rows.map((row, i) => <li key={row.key}><span className="insights-funnel-stage"><i>{String(i + 1).padStart(2, "0")}</i>{row.label}</span><div className="insights-funnel-count">{row.href ? <Link to={row.href} aria-label={`${row.label}: ${insightCount(row.value)} ${row.unit}. View records`}><strong>{insightCount(row.value)}</strong> <small>{row.unit}</small></Link> : <strong>{insightCount(row.value)}</strong>}<svg viewBox="0 0 150 4" preserveAspectRatio="none" aria-hidden="true">{finite(row.value) && <rect width={150 * row.value / max} height="4" rx="2" className="insights-bar-fill" />}</svg></div><span className="insights-muted">{row.detail}</span></li>)}</ol><ChartAnnotations annotations={annotations} /></div>;
}
