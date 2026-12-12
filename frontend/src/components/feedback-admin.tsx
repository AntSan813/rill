import { useEffect, useId, useRef, useState } from "react";
import { ArrowClockwise } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { PageHeader } from "@/components/page-header";
import { ReportProblemButton } from "@/components/listener-reporter";
import { ApiError } from "@/lib/http";
import { REPORT_NOTE_MAX, reportAPI, type ListenerReport, type ListenerReportDetail, type ListenerReportStatus } from "@/lib/listener-reports-api";
import "@/components/reports-admin.css";

const statuses: ListenerReportStatus[] = ["new", "triaged", "planned", "fixed", "wont_fix"];
const label = (value: string) => value === "wont_fix" ? "Won’t fix" : value.charAt(0).toUpperCase() + value.slice(1);
const message = (error: unknown) => error instanceof ApiError && error.status === 404 ? "Reports are unavailable on this server version." : error instanceof Error ? error.message : "Reports could not be loaded.";
// Keep each inbox read bounded while exposing the server's opaque continuation.
const REPORTS_PAGE_SIZE = 30;

export function FeedbackAdmin({ reportId }: { reportId?: string } = {}) {
  const fieldID = useId();
  const [kind, setKind] = useState(""), [status, setStatus] = useState(""), [station, setStation] = useState("");
  const [reports, setReports] = useState<ListenerReport[]>([]), [cursor, setCursor] = useState(""), [next, setNext] = useState("");
  const [selected, setSelected] = useState<ListenerReportDetail | null>(null), [targetStatus, setTargetStatus] = useState<ListenerReportStatus>("new"), [note, setNote] = useState("");
  const [loading, setLoading] = useState(true), [opening, setOpening] = useState(false), [saving, setSaving] = useState(false);
  const [error, setError] = useState(""), [detailError, setDetailError] = useState(""), [conflict, setConflict] = useState(false), [retry, setRetry] = useState(0);
  const detailRequest = useRef<AbortController | null>(null);
  const requestedID = useRef("");
  useEffect(() => () => detailRequest.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError(""); setNext("");
    void reportAPI.reports({ kind: kind as "problem" | "idea" || undefined, status: status as ListenerReportStatus || undefined, station, cursor, limit: REPORTS_PAGE_SIZE }, controller.signal)
      .then(page => { if (!controller.signal.aborted) { setReports(page.reports || []); setNext(page.next_cursor || ""); } })
      .catch(error => { if (!controller.signal.aborted) setError(message(error)); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [kind, status, station, cursor, retry]);
  const read = async (id: string) => {
    const controller = new AbortController(); detailRequest.current?.abort(); detailRequest.current = controller; requestedID.current = id;
    setOpening(true); setSaving(false); setDetailError(""); setConflict(false); setSelected(null); setNote("");
    try { const detail = await reportAPI.report(id, controller.signal); if (!controller.signal.aborted) { setSelected(detail); setTargetStatus(detail.report.status); } }
    catch (error) { if (!controller.signal.aborted) setDetailError(message(error)); }
    finally { if (!controller.signal.aborted) setOpening(false); }
  };
  useEffect(() => { if (reportId) void read(reportId); }, [reportId]);
  const save = async () => {
    if (!selected || saving || conflict) return;
    const controller = new AbortController(); detailRequest.current?.abort(); detailRequest.current = controller;
    setSaving(true); setDetailError("");
    try {
      await reportAPI.triage(selected.report.id, selected.report.revision, targetStatus, note.trim() || undefined, controller.signal);
      if (!controller.signal.aborted) { setRetry(value => value + 1); await read(selected.report.id); }
    } catch (error) { if (!controller.signal.aborted) { setDetailError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  const filter = (set: (value: string) => void, value: string) => { set(value); setCursor(""); };
  const context = selected?.report.data.context;
  return <section className="reports-admin" aria-label="Reports inbox">
    <PageHeader title="Reports" actions={<Button variant="ghost" size="icon" disabled={loading} onClick={() => setRetry(value => value + 1)} aria-label="Reload reports"><ArrowClockwise /></Button>} />
    <div className="reports-filters">
      <div><label htmlFor={`${fieldID}-kind`}>Kind</label><select id={`${fieldID}-kind`} value={kind} onChange={e => filter(setKind, e.target.value)}><option value="">All kinds</option><option value="problem">Problem</option><option value="idea">Idea</option></select></div>
      <div><label htmlFor={`${fieldID}-status`}>Status</label><select id={`${fieldID}-status`} value={status} onChange={e => filter(setStatus, e.target.value)}><option value="">All statuses</option>{statuses.map(value => <option key={value} value={value}>{label(value)}</option>)}</select></div>
      <div><label htmlFor={`${fieldID}-station`}>Station ID</label><input id={`${fieldID}-station`} value={station} onChange={e => filter(setStation, e.target.value)} placeholder="All stations" /></div>
    </div>
    {error && <div role="alert" className="reports-error"><p>{error}</p><ReportProblemButton fromError /></div>}
    {loading && <p role="status"><Loader /> Loading reports…</p>}
    {!loading && !error && !reports.length && <p className="page-empty">No reports match these filters.</p>}
    <div className="reports-columns"><div className="reports-list" aria-label="Report list" aria-busy={loading}>
      {!loading && !error && reports.map(report => <button key={report.id} type="button" onClick={() => void read(report.id)} aria-pressed={selected?.report.id === report.id}><strong>{label(report.kind)} · {label(report.status)}{report.legacy ? " · Legacy" : ""}</strong><span>{report.data.description || "No description supplied"}</span><small>{report.category && `${label(report.category)} · `}{new Date(report.created_at).toLocaleString()}</small><small>{report.station_id || "General report"}</small></button>)}
      <div className="reports-pagination">{cursor && <Button variant="ghost" disabled={loading} onClick={() => setCursor("")}>First page</Button>}{next && <Button variant="outline" disabled={loading} onClick={() => setCursor(next)}>Next page</Button>}</div>
    </div><div className="reports-detail" aria-label="Report detail">
      {opening && <p role="status">Loading report…</p>}
      {!selected && !opening && !detailError && <p className="reports-help">Select a report to inspect its frozen context and triage history.</p>}
      {selected && <><h3>{label(selected.report.kind)} · {label(selected.report.status)}</h3><p className="reports-description">{selected.report.data.description || "No description was supplied."}</p>
        <h4>Frozen report context</h4><p className="reports-help">Captured when submitted; this is not current operational state.</p>
        <dl>{Object.entries({ "Report ID": selected.report.id, Received: new Date(selected.report.created_at).toLocaleString(), Category: selected.report.category, Station: selected.report.station_id, Segment: selected.report.segment_id, Publication: selected.report.publication_id, Revision: selected.report.revision, Build: context?.build, Route: context?.route, Client: context?.client, "Player style": context?.player_style, "Play state": context?.play_state, "Position (ms)": context?.position_ms, "Play ID": context?.play_id, Format: context?.format }).filter(([, value]) => value !== undefined && value !== "").map(([key, value]) => <div key={key}><dt>{key}</dt><dd>{value}</dd></div>)}</dl>
        {!!context?.recent_errors?.length && <><h4>Recent error references</h4><ul>{context.recent_errors.map((value, i) => <li key={`${value}-${i}`}><code>{value}</code></li>)}</ul></>}
        {selected.report.legacy && <p className="reports-help">Legacy report: Fixed and Won’t fix map to Fixed; other statuses map to New. Earlier legacy transitions may have no history.</p>}
        <form onSubmit={e => { e.preventDefault(); void save(); }}><fieldset disabled={saving || conflict}><legend>Triage</legend><label htmlFor={`${fieldID}-triage`}>New status</label><select id={`${fieldID}-triage`} value={targetStatus} onChange={e => setTargetStatus(e.target.value as ListenerReportStatus)}>{statuses.map(value => <option key={value} value={value}>{label(value)}</option>)}</select><label htmlFor={`${fieldID}-note`}>Administrator note</label><textarea id={`${fieldID}-note`} value={note} onChange={e => setNote(e.target.value)} maxLength={REPORT_NOTE_MAX} rows={3} /><Button type="submit" disabled={targetStatus === selected.report.status && !note.trim()}>{saving ? "Saving…" : "Save triage"}</Button></fieldset></form>
        <h4>Revision history</h4>{!selected.revisions?.length ? <p className="reports-help">No recorded revisions.</p> : <ol className="reports-revisions">{selected.revisions.map(revision => <li key={revision.revision}><strong>Revision {revision.revision} · {label(revision.status)}</strong><small>{new Date(revision.at).toLocaleString()} · {revision.actor_id || "Initial submission"}</small>{revision.note && <p className="reports-description">{revision.note}</p>}</li>)}</ol>}
      </>}
      {detailError && <div className="reports-error" role="alert"><p>{detailError}</p>{conflict && <p>Another administrator changed this report. Reload before saving again.</p>}<Button variant="outline" disabled={saving || opening} onClick={() => void read(requestedID.current)}>Reload current report</Button><ReportProblemButton fromError /></div>}
    </div></div>
  </section>;
}
