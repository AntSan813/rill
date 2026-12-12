import { createContext, useCallback, useContext, useEffect, useId, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { ArrowRight, CheckCircle, Flag, Info } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Loader } from "@/components/loader";
import { clientBuild, clientErrorRoute, recentClientErrorFingerprints } from "@/lib/client-errors";
import { telemetryClient } from "@/lib/telemetry";
import { PlayClockMaxMs } from "@/lib/play-telemetry";
import { authSnapshot, isCurrentAccount, subscribeAuth } from "@/lib/session";
import { reportAPI, REPORT_DESCRIPTION_MAX, type ListenerReportInput, type ListenerReportReceipt, type ReportContext } from "@/lib/listener-reports-api";
import { requestID } from "@/lib/request-id";
import { formatLabel } from "@/lib/formats";
import "./listener-reporter.css";

export type ReportSnapshot = {
  station_id?: string; segment_id?: string; publication_id?: string;
  stationName?: string; segmentTitle?: string; context: ReportContext;
};
type OpenReport = Partial<ReportSnapshot> & { fromError?: boolean; category?: ListenerReportInput["category"] };
type Reporter = { open: (options?: OpenReport, trigger?: HTMLElement | null) => void; snapshot: () => ReportSnapshot; register: (read: () => ReportSnapshot) => () => void };
const ReporterContext = createContext<Reporter | null>(null);
export const useReporter = () => useContext(ReporterContext);

const clientLabels: Record<string, string> = { installed_app: "Installed app", phone_browser: "Phone browser", tablet_browser: "Tablet browser", desktop_browser: "Desktop browser", unknown: "Unknown device" };
const styleLabels: Record<string, string> = { cover: "Cover ring", neon: "Neon faces", disc: "Disc ring", lines: "Lines" };
const time = (milliseconds = 0) => `${Math.floor(milliseconds / 60000)}:${String(Math.floor(milliseconds / 1000) % 60).padStart(2, "0")}`;
const categories = [["playback", "Playback problem"], ["audio", "Audio problem"], ["content", "Content problem"], ["account", "Account problem"], ["other", "Other problem"]] as const;

export function ReportContextDetails({ context, stationID, segmentID, publicationID, stationName, segmentTitle }: { context: ReportContext; stationID?: string; segmentID?: string; publicationID?: string; stationName?: string; segmentTitle?: string }) {
  const rows = [
    ["Station", stationName || stationID || "No station"], ["Story", segmentTitle || segmentID || "No story"],
    ["Segment", segmentID || "None"], ["Publication", publicationID || "None"], ["Position", time(context.position_ms)],
    ["Format / player", `${context.format ? formatLabel(context.format) : "No story format"} · ${styleLabels[context.player_style || ""] || context.player_style || "Not active"}`],
    ["Player state", context.play_state || "idle"], ["App version", context.build || "unknown"], ["Screen", context.route || "other"],
    ["Device", clientLabels[context.client || "unknown"] || "Unknown device"], ["Play", context.play_id || "None"],
    ["Recent technical errors", context.recent_errors?.length ? context.recent_errors.join(", ") : "None recorded"],
  ];
  return <dl className="report-context-details">{rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>;
}

export function ListenerReporterProvider({ children }: { children: ReactNode }) {
  const { generation } = useSyncExternalStore(subscribeAuth, authSnapshot);
  return <ReporterScope key={generation}>{children}</ReporterScope>;
}

function ReporterScope({ children }: { children: ReactNode }) {
  const generation = useRef(authSnapshot().generation).current;
  const returnFocus = useRef<HTMLElement | null>(null);
  const source = useRef<(() => ReportSnapshot) | null>(null);
  const [opened, setOpened] = useState(false);
  const [anchor, setAnchor] = useState<ReportSnapshot | null>(null);
  const [ready, setReady] = useState(false);
  const [kind, setKind] = useState<"problem" | "idea">("problem");
  const [category, setCategory] = useState<ListenerReportInput["category"]>("other");
  const [description, setDescription] = useState("");
  const [error, setError] = useState("");
  const [sending, setSending] = useState(false);
  const [receipt, setReceipt] = useState<ListenerReportReceipt | null>(null);
  const attempt = useRef<{ signature: string; input: ListenerReportInput } | null>(null);
  const pending = useRef<AbortController | null>(null);
  const capturing = useRef(0);
  const descriptionID = useId();
  useEffect(() => () => { pending.current?.abort(); capturing.current++; }, []);
  const register = useCallback((read: () => ReportSnapshot) => {
    source.current = read;
    return () => { if (source.current === read) source.current = null; };
  }, []);
  const snapshot = useCallback((): ReportSnapshot => {
    const value = source.current?.() || { context: { play_state: "idle", position_ms: 0 } };
    return { ...value, context: { ...value.context, position_ms: Math.floor(Math.max(0, Math.min(PlayClockMaxMs, value.context.position_ms || 0))), build: clientBuild(), route: clientErrorRoute(), client: telemetryClient(), recent_errors: [] } };
  }, []);
  const open = useCallback((options: OpenReport = {}, trigger?: HTMLElement | null) => {
    if (!isCurrentAccount(generation)) return;
    returnFocus.current = trigger ?? (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    // Reopen an unsent draft with its original envelope and idempotency identity.
    if (anchor && !receipt && (description.trim() || attempt.current)) { setOpened(true); return; }
    pending.current?.abort(); attempt.current = null;
    const value = snapshot();
    const replaced = options.segment_id !== undefined && options.segment_id !== value.segment_id || options.station_id !== undefined && options.station_id !== value.station_id;
    const frozen = { ...value, ...options, context: { ...value.context, ...(replaced ? { play_id: undefined, position_ms: 0 } : {}), ...options.context } };
    if (replaced && options.publication_id === undefined) delete frozen.publication_id;
    if (options.station_id !== undefined && options.station_id !== value.station_id && options.stationName === undefined) delete frozen.stationName;
    const capture = ++capturing.current;
    const errors = recentClientErrorFingerprints();
    setAnchor(frozen); setReady(false); setKind("problem"); setCategory(options.fromError ? "playback" : options.category || "other");
    setDescription(""); setError(""); setReceipt(null); setSending(false); setOpened(true);
    void errors.then(recent_errors => { if (capture === capturing.current && isCurrentAccount(generation)) { setAnchor({ ...frozen, context: { ...frozen.context, recent_errors } }); setReady(true); } });
  }, [anchor, receipt, description, generation, snapshot]);
  const submit = async () => {
    if (!anchor || !ready || !description.trim() || pending.current || !isCurrentAccount(generation)) return;
    const input = { kind, category: kind === "problem" ? category : undefined, description: description.trim(), context: anchor.context,
      station_id: anchor.station_id, segment_id: anchor.segment_id, publication_id: anchor.publication_id };
    const signature = JSON.stringify(input);
    if (attempt.current?.signature !== signature) attempt.current = { signature, input: { ...input, request_id: requestID() } };
    const controller = new AbortController(); pending.current = controller;
    setSending(true); setError("");
    try { const value = await reportAPI.submit(attempt.current.input, controller.signal); if (!controller.signal.aborted && isCurrentAccount(generation)) setReceipt(value); }
    catch (error) { if (!controller.signal.aborted && isCurrentAccount(generation)) setError(error instanceof Error ? error.message : "Your report could not be sent. Try again."); }
    finally { if (pending.current === controller) { pending.current = null; setSending(false); } }
  };
  return <ReporterContext.Provider value={{ open, snapshot, register }}>{children}
    <Dialog open={opened} onOpenChange={setOpened}><DialogContent className="listener-report-sheet" onCloseAutoFocus={event => { event.preventDefault(); returnFocus.current?.focus(); }}>
      <DialogHeader><DialogTitle>{receipt ? "Thanks. We have your report." : "Report a problem or idea"}</DialogTitle><DialogDescription>{receipt ? "You can keep listening." : "Tell us what happened, or what you’d like to see."}</DialogDescription></DialogHeader>
      {receipt ? <><div className="listener-report-receipt" role="status"><CheckCircle /><div>Report received<strong>Report {receipt.id}</strong></div></div><Button onClick={() => setOpened(false)}>Back to listening</Button></> : <form onSubmit={event => { event.preventDefault(); void submit(); }}>
        <div className="listener-report-kinds" role="group" aria-label="Report kind">{(["problem", "idea"] as const).map(value => <Button key={value} type="button" variant={kind === value ? "secondary" : "ghost"} aria-pressed={kind === value} disabled={sending} onClick={() => setKind(value)}>{value === "problem" ? "Problem" : "Idea"}</Button>)}</div>
        {kind === "problem" && <label className="listener-report-category">Category <span>(optional)</span><select value={category} disabled={sending} onChange={event => setCategory(event.target.value as typeof category)}>{categories.map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select></label>}
        <label htmlFor={descriptionID}>{kind === "problem" ? "What happened?" : "What’s your idea?"}</label>
        <textarea id={descriptionID} rows={3} value={description} disabled={sending} required onChange={event => setDescription(Array.from(event.target.value).slice(0, REPORT_DESCRIPTION_MAX).join(""))} placeholder="A short description is all we need." />
        <div className="listener-report-attached"><strong><Info />What’s attached</strong><p>This story and your place in it, your app version, the kind of device you’re using, and recent technical errors.</p><p>No screenshot, password or browsing history is attached.</p><details><summary>View details</summary>{anchor && <ReportContextDetails context={anchor.context} stationID={anchor.station_id} segmentID={anchor.segment_id} publicationID={anchor.publication_id} stationName={anchor.stationName} segmentTitle={anchor.segmentTitle} />}</details></div>
        {error && <p className="listener-report-error" role="alert">{error} Your draft is kept. Try sending again.</p>}
        <p className="listener-report-help">Your description is visible to administrators. If sending fails, your draft stays here so you can try again.</p>
        <div className="listener-report-actions"><Button type="submit" disabled={!ready || sending || !description.trim()}>{sending ? <Loader /> : <ArrowRight />}Send report</Button><Button type="button" variant="ghost" onClick={() => setOpened(false)}>Cancel</Button></div>
      </form>}
    </DialogContent></Dialog>
  </ReporterContext.Provider>;
}

export function ReportProblemButton({ fromError = false }: { fromError?: boolean }) {
  const reporter = useReporter();
  if (!reporter) return null;
  return <Button type="button" variant="ghost" size="sm" className="report-problem-action" onClick={event => reporter.open({ fromError }, event.currentTarget)}><Flag />Report a problem or idea</Button>;
}
