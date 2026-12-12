import { ReportProblemButton } from "@/components/listener-reporter";
import { lazy, Suspense, useEffect, useId, useRef, useState, type MouseEvent } from "react";
import { Check, PencilSimple, Plus } from "@phosphor-icons/react";
import { SectionHeading } from "@/components/page-header";
import { SourceCard, SourceItemsDialog } from "@/components/source-card";
import type { SourceActivityFeed } from "@/hooks/use-source-activity";
import { activeTopics } from "@/lib/sources";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, ApiError, WEBSITE_MIN_INTERVAL_MINUTES, type Connection, type SourceConfig, type StationOptions, type Topic } from "@/lib/api";

const SourceEditor = lazy(() => import("@/components/admin-studio").then(module => ({ default: module.SourceEditor })));
const emptySource: SourceConfig = { id: "", version: 0, name: "", url: "", kind: "rss", categories: [], access: "public", enabled: true, scope: "owned", owned: true };
const message = (error: unknown) => error instanceof Error ? error.message : "Please try again.";

type SourceDialog = { mode: "add" } | { mode: "edit"; id: string } | { mode: "topics"; id: string; afterAdd: boolean } | { mode: "preview"; id: string };

/** The same owned cards and source workflows serve Sources and station Studio. */
export function OwnedSources({ options, activity, onChanged, onCreated, usage }: {
  options: StationOptions; activity: SourceActivityFeed; onChanged: () => Promise<void>; onCreated?: (id: string) => void; usage?: (sourceID: string) => string;
}) {
  const [dialog, setDialog] = useState<SourceDialog | null>(null);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [busyID, setBusyID] = useState<string | null>(null);
  const trigger = useRef<HTMLButtonElement | null>(null);
  const body = useRef<HTMLDivElement | null>(null);
  const controller = useRef<AbortController | null>(null);
  const limitID = useId();
  useEffect(() => () => controller.current?.abort(), []);
  useEffect(() => {
    if (dialog?.mode === "topics") body.current?.querySelector<HTMLInputElement>('input[type="checkbox"]')?.focus();
  }, [dialog]);
  const sources = options.sources.filter(source => source.owned).sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
  const active = sources.filter(source => source.enabled).length;
  const limit = options.owned_source_limit;
  const minimum = options.owned_source_min_interval_minutes || 15;
  const full = limit !== undefined && active >= limit;
  const current = dialog && dialog.mode !== "add" ? options.sources.find(source => source.id === dialog.id) : undefined;
  const changed = async () => { activity.refresh(); await onChanged(); };
  const open = (value: SourceDialog, event: MouseEvent<HTMLButtonElement>) => {
    trigger.current = event.currentTarget; setNotice(""); setError(""); setDialog(value);
  };
  const toggle = async (source: SourceConfig) => {
    const pending = new AbortController(); controller.current = pending;
    setBusyID(source.id); setError(""); setNotice("");
    try {
      await api.saveOwnedSource({ ...source, enabled: !source.enabled }, pending.signal);
      if (pending.signal.aborted) return;
      await changed();
      if (!pending.signal.aborted) setNotice(`${source.name} ${source.enabled ? "paused" : "resumed"}.`);
    } catch (error) {
      if (!pending.signal.aborted) setError(error instanceof ApiError && error.status === 409 ? "This source changed elsewhere. Reload the page and try again." : message(error));
    } finally { if (!pending.signal.aborted) setBusyID(null); }
  };
  return <section className="station-catalog owned-sources" aria-label="Your sources">
    <SectionHeading title="Your sources" description={limit === undefined ? `${active} active.` : `${active} of ${limit} active.`} actions={<Button size="sm" variant="outline" disabled={full} aria-describedby={full ? limitID : undefined} onClick={event => open({ mode: "add" }, event)}><Plus />Add source</Button>} />
    {!usage && activity.status === "unavailable" && <p className="settings-help" role="status">Source status isn't available right now.</p>}
    {!usage && activity.status === "loading" && <p className="settings-help loading-state" role="status"><Loader placement="panel" />Loading source status…</p>}
    {full && <p className="settings-help" id={limitID}>All {limit} active-source slots are in use; pause a source to add another.</p>}
    {notice && dialog?.mode !== "topics" && <p className="voice-saved" role="status"><Check />{notice}</p>}
    {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
    {sources.length ? <ul className="station-grid" role="list">{sources.map(source => {
      const stats = activity.status === "ready" ? activity.byId.get(source.id) : undefined;
      const topics = activeTopics(source, options);
      const needsTopic = stats ? stats.health.state === "needs_topic" : source.enabled && !topics.length;
      return <li key={source.id}><SourceCard source={source} activity={stats} topics={topics} usage={usage?.(source.id)}
        edit={<Button variant="ghost" size="icon" disabled={busyID === source.id} aria-label={`Edit ${source.name} source`} onClick={event => open({ mode: "edit", id: source.id }, event)}><PencilSimple /></Button>}
        actions={<>
          <Button variant="outline" size="sm" aria-label={`Preview ${source.name}`} onClick={event => open({ mode: "preview", id: source.id }, event)}>Preview</Button>
          <Button variant={needsTopic ? "default" : "outline"} size="sm" aria-label={`${needsTopic ? "Choose topics" : "Topics"} for ${source.name}`} onClick={event => open({ mode: "topics", id: source.id, afterAdd: false }, event)}>{needsTopic ? "Choose topics" : "Topics"}</Button>
          <Button variant={source.enabled ? "outline" : "default"} size="sm" disabled={busyID !== null || !source.enabled && full} aria-describedby={!source.enabled && full ? limitID : undefined} aria-label={`${source.enabled ? "Pause" : "Resume"} ${source.name}`} onClick={() => void toggle(source)}>{busyID === source.id && <Loader />}{source.enabled ? "Pause" : "Resume"}</Button>
        </>} /></li>;
    })}</ul> : <div className="page-empty"><strong>No sources of your own yet</strong>Add a public website, feed or Bluesky account. Rill checks connected sources for new stories.</div>}
    <Dialog open={!!dialog} onOpenChange={open => { if (!open) setDialog(null); }}><DialogContent className="studio-dialog pipeline-dialog" onCloseAutoFocus={event => { event.preventDefault(); trigger.current?.focus(); }}>
      {dialog?.mode === "preview" && current ? <SourceItemsDialog source={current} activity={activity.byId.get(current.id)} /> : <>
        <DialogHeader><DialogTitle>{dialog?.mode === "topics" ? <>{dialog.afterAdd ? "Choose topics" : "Topics"} for {current?.kind === "bluesky" ? <bdi>{current.name}</bdi> : current?.name || "source"}</> : current ? <>Edit {current.kind === "bluesky" ? <bdi>{current.name}</bdi> : current.name}</> : "Add source"}</DialogTitle><DialogDescription>{dialog?.mode === "topics" ? `${dialog.afterAdd ? "Saved. " : ""}Rill checks a source only for the topics you connect it to.` : "Add a public website, feed or Bluesky account that works without sign-in."}</DialogDescription></DialogHeader>
        <div className="admin-dialog-body" ref={body}>
          {dialog?.mode === "topics" && current ? <>
            {notice && <p className="voice-saved" role="status">{notice}</p>}
            <OwnedConnections inStation={!usage} key={`${current.id}-${options.connections.filter(value => value.source_id === current.id).map(value => `${value.topic_id}:${value.version}`).join("-")}-${options.topics.map(topic => `${topic.id}:${topic.version}:${topic.enabled}`).join("-")}`} source={current} topics={options.topics} connections={options.connections} minimum={current.kind === "website" ? options.website_min_interval_minutes || WEBSITE_MIN_INTERVAL_MINUTES : minimum} onSaved={async () => { await changed(); setNotice(`${current.name} connections saved.`); setDialog(null); }} onReload={async () => { await changed(); setNotice("Connections reloaded. Review before saving."); }} />
          </> : dialog && (dialog.mode === "add" || current) && <Suspense fallback={<p role="status" className="loading-state"><Loader placement="panel" />Loading source editor…</p>}><SourceEditor key={current?.id || "add"} source={current || emptySource} current={current} owned onCancel={() => setDialog(null)} onSaved={async value => {
            await changed();
            if (dialog.mode === "add") { onCreated?.(value.id); setDialog({ mode: "topics", id: value.id, afterAdd: true }); }
            else { setNotice("Source saved."); setDialog(null); }
          }} /></Suspense>}
        </div>
      </>}
    </DialogContent></Dialog>
  </section>;
}

function OwnedConnections({ inStation, source, topics, connections, minimum, onSaved, onReload }: { inStation: boolean; source: SourceConfig; topics: Topic[]; connections: Connection[]; minimum: number; onSaved: () => Promise<void>; onReload: () => Promise<void> }) {
  const { success, showSuccess } = useSaveFeedback();
  const heading=useId();
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [conflict, setConflict] = useState(false);
  const controller = useRef<AbortController | null>(null);
  useEffect(() => () => controller.current?.abort(), []);
  const initial = topics.filter(topic => topic.enabled).map(topic => connections.find(value => value.source_id === source.id && value.topic_id === topic.id) || { source_id: source.id, topic_id: topic.id, version: 0, interval_minutes: minimum, enabled: false });
  const baseline = useRef(new Map(initial.map(value => [value.topic_id, value])));
  const [draft, setDraft] = useState(initial);
  const changed = draft.filter(value => { const previous = baseline.current.get(value.topic_id); return previous && (value.enabled !== previous.enabled || value.interval_minutes !== previous.interval_minutes); });
  const save = async () => {
    const pending = new AbortController(); controller.current = pending; setBusy(true); setError("");
    let accepted = 0;
    try {
      // Each connection keeps its own version and cadence. A partial save is
      // visible on reload and cannot silently overwrite a concurrent edit.
      for (const value of changed) {
        const saved = await api.saveOwnedConnection(value, pending.signal);
        if (pending.signal.aborted) return;
        accepted++;
        baseline.current.set(saved.topic_id, saved);
        setDraft(values => values.map(value => value.topic_id === saved.topic_id ? { ...value, ...saved, state: "unknown" } : value));
      }
      if (!pending.signal.aborted) { if (!await showSuccess(pending.signal)) return; if (!pending.signal.aborted) await onSaved(); }
    } catch (error) {
      if (!pending.signal.aborted) { setError(`${accepted ? `${accepted} ${accepted === 1 ? "connection was" : "connections were"} saved. Remaining changes were kept. ` : ""}${message(error)}`); setConflict(error instanceof ApiError && error.status === 409); }
    } finally { if (!pending.signal.aborted) setBusy(false); }
  };
  return <form className="station-form owned-connections" onSubmit={event => { event.preventDefault(); void save(); }}>
    {/* A topic's schedule and check status appear once it is connected. */}
    <fieldset className="form-section" disabled={busy} aria-labelledby={heading}><h3 id={heading}>Topic connections <small>{draft.filter(value=>value.enabled).length} selected</small></h3>{draft.map((value, index) => <div className="owned-connection" key={value.topic_id}>
      <label className="form-choice"><input type="checkbox" checked={value.enabled} onChange={event => setDraft(values => values.map((value, at) => at === index ? { ...value, enabled: event.target.checked } : value))} /><span>{topics.find(topic => topic.id === value.topic_id)?.name}</span></label>
      {value.enabled && <>
        <label className="form-field owned-interval">Check every (minutes)<Input type="number" aria-label={`${source.name} ${topics.find(topic => topic.id === value.topic_id)?.name} interval (minutes)`} value={value.interval_minutes || ""} min={minimum} max={10080} step={1} onChange={event => setDraft(values => values.map((value, at) => at === index ? { ...value, interval_minutes: Number(event.target.value) } : value))} /></label>
        <small>{value.state === "unavailable" ? "Source currently unavailable" : value.state === "checking" ? "Checking this source configuration" : value.state === "unknown" ? "Waiting for this source configuration's first check" : value.last_success ? `Last checked ${new Date(value.last_success).toLocaleString()}` : "Waiting for the first check"}</small>
      </>}
    </div>)}</fieldset>
    <p className="settings-help">Minimum interval: {minimum} minutes{inStation?"; select this source in your station’s Sources list.":"."}</p>
    <StationFormActions success={success} error={error} status={busy?"Saving connections…":changed.length?"Unsaved changes":"All changes saved."}>{conflict && <Button type="button" variant="outline" disabled={busy} onClick={() => void onReload().catch(error => setError(message(error)))}>Reload connections</Button>}<Button type="button" variant="ghost" disabled={busy||!changed.length} onClick={()=>{setDraft(values=>values.map(value=>({...baseline.current.get(value.topic_id)!})));setError("");}}>Cancel</Button><Button disabled={busy || conflict || !changed.length || changed.some(value => !Number.isInteger(value.interval_minutes) || value.interval_minutes < minimum || value.interval_minutes > 10080)}>{busy && <Loader />}Save connections</Button></StationFormActions>
  </form>;
}
