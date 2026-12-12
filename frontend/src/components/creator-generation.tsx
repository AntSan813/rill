import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { ArrowLeft, Check, DownloadSimple, FileText, PencilSimple, Plus, Sparkle } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { StoryMarkdown } from "@/components/story-references";
import { creatorPipelineAPI } from "@/lib/creator-pipeline-api";
import { creatorGenerationAPI } from "@/lib/creator-generation-api";
import { creatorAPI } from "@/lib/creator-api";
import { api } from "@/lib/api";
import { ApiError } from "@/lib/http";
import { hasCapability } from "@/lib/access";
import { requestID } from "@/lib/request-id";
import { accountAuthority, authSnapshot, isCurrentAccount, subscribeAuth } from "@/lib/session";
import type { Channel, CreateStoryDocument, CreatorDraft, DraftGenerationJob, DraftGenerationRequest, SaveStoryDocument, StoryDocument, StoryDocumentContent } from "@/lib/models";
import "@/components/creator-generation.css";

const message = (error: unknown) => error instanceof Error ? error.message : "The request could not be completed.";
const blocked = new Set(["production_stopped", "production_unconfigured", "production_period_inactive", "payer_unavailable", "payer_not_allowed", "allowance_exhausted", "owner_budget_exhausted", "station_budget_exhausted", "shared_budget_exhausted", "platform_cap", "plan_required", "generation_unavailable", "generation_busy"]);
const copyStory = (content: StoryDocumentContent): StoryDocumentContent => ({ ...content, references: content.references.map(value => ({ ...value })), categories: [...content.categories] });
const emptyStory = (): StoryDocumentContent => ({ title: "", markdown: "", references: [], categories: [], audience: "private" });

export function CreatorGeneration({ station, open, onClose, onDraft, onStationSaved }: { station: Channel; open: boolean; onClose: () => void; onDraft: (draft: CreatorDraft, audience: "private" | "community") => void; onStationSaved: (station: Channel) => void }) {
  const generation = useRef(accountAuthority().generation).current;
  const pending = useRef<AbortController | null>(null), attempt = useRef<DraftGenerationRequest | null>(null);
  const openingDraft = useRef(false), onDraftRef = useRef(onDraft); onDraftRef.current = onDraft;
  const [documents, setDocuments] = useState<StoryDocument[]>([]), [jobs, setJobs] = useState<DraftGenerationJob[]>([]);
  const [selected, setSelected] = useState<StoryDocument | null>(null), [editing, setEditing] = useState<StoryDocument | "new" | null>(null);
  const [job, setJob] = useState<DraftGenerationJob | null>(null), [loading, setLoading] = useState(false), [starting, setStarting] = useState(false), [monitor, setMonitor] = useState(true);
  const [discard, setDiscard] = useState<"close" | "back" | null>(null);
  const [error, setError] = useState(""), [readError, setReadError] = useState(""), [uncertain, setUncertain] = useState(false), [conflict, setConflict] = useState(false);
  const [, setAccountRevision] = useState(0);
  const liveSession = authSnapshot().session;
  const canWrite = isCurrentAccount(generation) && !!liveSession && hasCapability(liveSession, "write_scripts");
  const canGenerate = isCurrentAccount(generation) && (liveSession?.mode === "local" || liveSession?.authenticated && liveSession.access.capabilities.write_scripts && liveSession.access.capabilities.new_production);
  const current = (controller: AbortController) => !controller.signal.aborted && isCurrentAccount(generation);
  useEffect(() => {
    const unsubscribe = subscribeAuth(() => {
      if (!isCurrentAccount(generation)) { pending.current?.abort(); attempt.current = null; setSelected(null); setEditing(null); setJob(null); setJobs([]); setDocuments([]); }
      else setAccountRevision(value => value + 1);
    });
    return () => { unsubscribe(); pending.current?.abort(); };
  }, [generation]);
  const adopt = (value: DraftGenerationJob) => {
    setJob(value); setJobs(values => [value, ...values.filter(item => item.id !== value.id)]); setMonitor(true); setReadError(""); setUncertain(false); setConflict(value.status === "failed" && value.error?.code === "settings_changed");
  };
  const openDraft = async (value: DraftGenerationJob) => {
    if (!value.draft || openingDraft.current) return;
    openingDraft.current = true;
    const controller = new AbortController(); pending.current = controller; setLoading(true); setReadError("");
    try { const [draft, publications] = await Promise.all([creatorAPI.draft(station.id, value.draft.id, controller.signal), creatorAPI.publications(station.id, controller.signal)]); if (current(controller)) { attempt.current = null; onDraftRef.current(draft, publications.find(publication => publication.draft_id === draft.id)?.audience === "community" ? "community" : "private"); } }
    catch (error) { if (current(controller)) setReadError(message(error)); }
    finally { if (current(controller)) { openingDraft.current = false; setLoading(false); } }
  };
  const load = async () => {
    pending.current?.abort(); const controller = new AbortController(); pending.current = controller;
    setLoading(true); setReadError("");
    try {
      const [documents, jobs] = await Promise.all([creatorPipelineAPI.documents(station.id, controller.signal), creatorGenerationAPI.jobs(station.id, controller.signal)]);
      if (!current(controller)) return;
      setDocuments(documents); setJobs(jobs);
      const original = attempt.current && jobs.find(value => value.request_id === attempt.current?.request_id);
      if (original) adopt(original);
    } catch (error) { if (current(controller)) setReadError(message(error)); }
    finally { if (current(controller)) setLoading(false); }
  };
  useEffect(() => {
    if (open) { openingDraft.current = false; setMonitor(true); void load(); }
    return () => pending.current?.abort();
  }, [open, station.id]);
  useEffect(() => {
    if (!open || !job || job.status !== "running" || !monitor || editing) return;
    const controller = new AbortController(); let timer: number | undefined;
    const check = async () => {
      try {
        const value = await creatorGenerationAPI.job(station.id, job.id, controller.signal);
        if (!current(controller)) return;
        if (value.id !== job.id || value.station_id !== station.id || value.request_id !== job.request_id || value.document_id !== job.document_id || value.document_revision !== job.document_revision || value.settings_version !== job.settings_version) throw new Error("The returned generation did not match this request. Reload generations.");
        setJob(value); setJobs(values => values.map(item => item.id === value.id ? value : item));
        if (value.status === "running") timer = window.setTimeout(() => void check(), 2000);
      } catch (error) { if (current(controller)) { setReadError(`Progress could not be checked. The request may still be running. ${message(error)}`); setMonitor(false); } }
    };
    void check();
    return () => { controller.abort(); if (timer !== undefined) window.clearTimeout(timer); };
  }, [open, job?.id, job?.status, monitor, editing, station.id]);
  useEffect(() => {
    if (open && !editing && job?.status === "succeeded" && job.draft && !openingDraft.current && isCurrentAccount(generation)) {
      void openDraft(job);
    }
  }, [open, editing, job, generation]);
  const choose = (document: StoryDocument) => {
    attempt.current = null; setSelected(document); setError(""); setReadError(""); setConflict(false); setUncertain(false);
    const active = jobs.find(value => value.status === "running" && value.document_id === document.id && value.document_revision === document.revision && value.settings_version === (station.settings_version || 1));
    setJob(active || null); setMonitor(true);
  };
  const inspectJob = async (value: DraftGenerationJob) => {
    if (value.status === "succeeded" && value.draft) { void openDraft(value); return; }
    pending.current?.abort(); const controller = new AbortController(); pending.current = controller; setLoading(true); setReadError("");
    try {
      const document = await creatorPipelineAPI.documentRevision(station.id, value.document_id, value.document_revision, controller.signal);
      if (current(controller)) { setSelected(document); attempt.current = null; setError(""); adopt(value); }
    } catch (error) { if (current(controller)) setReadError(message(error)); }
    finally { if (current(controller)) setLoading(false); }
  };
  const generate = async () => {
    if (!selected || !canGenerate || starting || loading || conflict || job?.status === "running") return;
    if (!attempt.current) attempt.current = { request_id: requestID(), document_id: selected.id, document_revision: selected.revision, settings_version: station.settings_version || 1 };
    const controller = new AbortController(); pending.current = controller; setStarting(true); setError(""); setReadError("");
    try {
      const value = await creatorGenerationAPI.generate(station.id, attempt.current, controller.signal);
      if (current(controller)) adopt(value);
    } catch (error) {
      if (current(controller)) {
        const unknown = !(error instanceof ApiError) || error.status >= 500 && !blocked.has(error.code);
        setUncertain(unknown);
        if (!unknown) { attempt.current = null; setConflict(error instanceof ApiError && error.status === 409 && (error.code === "settings_changed" || error.code === "generation_request_changed")); }
        setError(unknown ? "The response was not received. Retry this request to check the same generation without starting another." : message(error));
      }
    } finally { if (current(controller)) setStarting(false); }
  };
  const reloadSettings = async () => {
    const controller = new AbortController(); pending.current = controller; setLoading(true); setReadError("");
    try { const value = await api.channel(station.id, controller.signal); if (current(controller)) { onStationSaved(value); attempt.current = null; setConflict(false); if (job?.status === "failed" && job.error?.code === "settings_changed") setJob(null); setError(""); } }
    catch (error) { if (current(controller)) setReadError(message(error)); }
    finally { if (current(controller)) setLoading(false); }
  };
  const close = () => {
    if (editing) { setDiscard("close"); return; }
    pending.current?.abort();
    if (starting && attempt.current) { setStarting(false); setUncertain(true); setError("The response was not received. Retry this request to check the same generation without starting another."); }
    onClose();
  };
  const locked = starting || loading || uncertain || job?.status === "running";
  const settingsConflict = conflict || job?.status === "failed" && job.error?.code === "settings_changed";
  return <Dialog open={open} onOpenChange={value => { if (!value) close(); }}><DialogContent className="studio-dialog creator-generation-dialog" aria-describedby={editing ? undefined : "creator-generation-description"}><DialogHeader><DialogTitle>{editing ? editing === "new" ? "Write a story" : "Edit story" : "Generate segment"}</DialogTitle>{!editing && <DialogDescription id="creator-generation-description">Generated drafts stay private until you publish.</DialogDescription>}</DialogHeader><div className="creator-dialog-body">
    {editing ? <StoryEditor key={editing === "new" ? "new" : `${editing.id}:${editing.revision}`} stationID={station.id} initial={editing === "new" ? undefined : editing} canWrite={canWrite} onCancel={() => setDiscard("back")} onSaved={value => { setDocuments(values => [value, ...values.filter(item => item.id !== value.id)]); choose(value); setEditing(null); setDiscard(null); }} /> : <>
      <div className="creator-generation-tools"><Button variant="outline" disabled={locked || !canWrite} onClick={() => { setEditing("new"); setError(""); }}><Plus />Write a story</Button><Button variant="ghost" disabled={starting || loading} onClick={() => void load()}>Reload stories & generations</Button></div>
      {loading && <p className="creator-note" role="status"><Loader />Loading saved stories…</p>}
      {!selected && <div className="creator-generation-library" aria-label="Owned story library">{documents.map(value => <button key={value.id} disabled={locked} onClick={() => choose(value)} aria-label={`Choose ${value.content.title} for generation`}><FileText /><span><strong>{value.content.title}</strong><small>Revision {value.revision} · {value.content.audience === "private" ? "Private" : "Community"}</small></span></button>)}{!loading && !documents.length && !readError && <p className="creator-empty">Start with a story: a few useful facts, an explanation, or notes for the conversation.</p>}</div>}
      {selected && <section className="creator-generation-story" aria-label="Selected story"><div className="creator-section-heading"><div><h3>{selected.content.title}</h3><Badge variant="outline">Revision {selected.revision}</Badge><Badge variant="secondary">{selected.content.audience === "private" ? "Private" : "Community"}</Badge></div><div><Button variant="ghost" disabled={locked} onClick={() => { setSelected(null); setJob(null); setError(""); attempt.current = null; }}><ArrowLeft />Choose another</Button><Button variant="outline" disabled={locked || !canWrite} onClick={() => setEditing(selected)}><PencilSimple />Edit story</Button></div></div><div className="creator-generation-reading"><StoryMarkdown markdown={selected.content.markdown} /></div><p className="creator-note">{station.hosts.map(host => host.name).join(" & ")}</p>
        {(starting || job?.status === "running") && <div className="creator-generation-progress" role="status"><Loader /><div><strong>Generating a private draft…</strong><p>Generation continues if you close this dialog. Reopen to check progress.</p></div></div>}
        {job?.status === "failed" && <div className="creator-generation-failure" role="alert"><strong>{blocked.has(job.error?.code || "") ? "Generation is blocked" : "Generation did not finish"}</strong><p>{job.error?.message || "No draft was created. You can try another request deliberately."}</p><p>Generating again uses the station’s usage limit.</p><ReportProblemButton fromError /></div>}
        {!canGenerate && <p className="plan-access-note">Creator or Studio access is required to generate. Saved work stays available.</p>}
        <StationFormActions error={error || readError} status="Generation uses the station’s usage limit."><Button variant="ghost" aria-label="Close generation" disabled={starting || loading} onClick={close}>Close</Button>{settingsConflict && <Button variant="outline" disabled={loading} onClick={() => void reloadSettings()}>Reload station settings</Button>}{job?.status === "succeeded" ? <Button disabled={loading} onClick={() => void openDraft(job)}>Open private draft</Button> : !starting && job?.status !== "running" && <Button disabled={loading || !canGenerate || settingsConflict} onClick={() => { if (!uncertain && job?.status === "failed") attempt.current = null; void generate(); }}><Sparkle />{uncertain ? "Retry same request" : job?.status === "failed" ? "Generate again" : "Generate segment"}</Button>}{job?.status === "running" && !monitor && <Button variant="outline" onClick={() => { setReadError(""); setMonitor(true); }}>Check progress</Button>}</StationFormActions>
      </section>}
      {!!jobs.length && !selected && <section className="creator-recent-generations" aria-label="Recent generations"><h3>Recent generations</h3>{jobs.slice(0, 5).map(value => <div key={value.id}><span><strong>{documents.find(item => item.id === value.document_id)?.content.title || "Saved story"}</strong><small>Story revision {value.document_revision} · {value.status === "running" ? "Generating" : value.status === "succeeded" ? "Private draft ready" : "Did not finish"}</small></span><Button variant="outline" disabled={loading || starting} onClick={() => void inspectJob(value)}>{value.status === "succeeded" ? "Open draft" : "Check generation"}</Button></div>)}</section>}
    </>}
    {readError && !selected && <p className="voice-form-error" role="alert">{readError}<ReportProblemButton fromError /></p>}
    {discard && <div className="creator-confirm"><h3>Discard local story edits?</h3><p>Your saved story revisions remain available. Unsaved text in this editor will be discarded.</p><div><Button variant="outline" onClick={() => setDiscard(null)}>Keep editing</Button><Button onClick={() => { const closeDialog = discard === "close"; setEditing(null); setDiscard(null); if (closeDialog) onClose(); }}>Discard local edits</Button></div></div>}
  </div></DialogContent></Dialog>;
}

function StoryEditor({ stationID, initial, canWrite, onSaved, onCancel }: { stationID: string; initial?: StoryDocument; canWrite: boolean; onSaved: (document: StoryDocument) => void; onCancel: () => void }) {
  const { success, showSuccess } = useSaveFeedback();
  const generation = useRef(accountAuthority().generation).current, pending = useRef<AbortController | null>(null);
  const [content, setContent] = useState<StoryDocumentContent>(() => initial ? copyStory(initial.content) : emptyStory());
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [uncertain, setUncertain] = useState(false), [conflict, setConflict] = useState(false), [replace, setReplace] = useState(false), [preview, setPreview] = useState(false);
  const attempt = useRef<CreateStoryDocument | SaveStoryDocument | null>(null);
  const current = (controller: AbortController) => !controller.signal.aborted && isCurrentAccount(generation);
  useEffect(() => () => pending.current?.abort(), []);
  const save = async () => {
    if (!canWrite || busy || conflict) return;
    if (!attempt.current) attempt.current = initial ? { revision: initial.revision, request_id: requestID(), content: copyStory(content) } : { external_id: `studio-${requestID()}`, request_id: requestID(), content: copyStory(content) };
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try {
      const value = initial ? await creatorPipelineAPI.saveDocument(stationID, initial.id, attempt.current as SaveStoryDocument, controller.signal) : await creatorPipelineAPI.createDocument(stationID, attempt.current as CreateStoryDocument, controller.signal);
      if (current(controller)) { attempt.current = null; if (!await showSuccess(controller.signal)) return; if (current(controller)) onSaved(value); }
    } catch (error) {
      if (current(controller)) {
        const unknown = !(error instanceof ApiError) || error.status >= 500;
        setUncertain(unknown); setConflict(error instanceof ApiError && error.status === 409);
        if (!unknown) attempt.current = null;
        setError(unknown ? "The save response was not received. Retry this save with the same request. Your text is still here." : message(error));
      }
    } finally { if (current(controller)) setBusy(false); }
  };
  const download = () => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(content, null, 2)], { type: "application/json" }));
    const anchor = document.createElement("a"); anchor.href = url; anchor.download = "rill-story.json"; anchor.click(); URL.revokeObjectURL(url);
  };
  const reload = async () => {
    if (!initial) return;
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try { const value = await creatorPipelineAPI.document(stationID, initial.id, controller.signal); if (current(controller)) onSaved(value); }
    catch (error) { if (current(controller)) setError(message(error)); }
    finally { if (current(controller)) setBusy(false); }
  };
  return <form className="station-form creator-story-editor" onSubmit={event => { event.preventDefault(); void save(); }}>
    <fieldset className="station-form form-section" disabled={busy || uncertain || !canWrite}><label className="form-field">Story title<Input autoFocus required aria-label="Story title" maxLength={500} value={content.title} onChange={event => setContent(value => ({ ...value, title: event.target.value }))} /></label><label className="form-field">Story text<Textarea aria-label="Story text" required maxLength={24000} rows={9} value={content.markdown} placeholder="Write facts and context for the conversation." onChange={event => setContent(value => ({ ...value, markdown: event.target.value }))} /></label><label className="form-field">Story audience<Select value={content.audience} disabled={busy || uncertain || !canWrite} onValueChange={audience => setContent(value => ({ ...value, audience: audience as StoryDocumentContent["audience"] }))}><SelectTrigger aria-label="Story audience"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="private">Private</SelectItem><SelectItem value="community">Community · may be included in a shared publication</SelectItem></SelectContent></Select></label></fieldset>
    <Button type="button" variant="ghost" onClick={() => setPreview(value => !value)}>{preview ? "Hide preview" : "Preview story"}</Button>{preview && <div className="creator-story-preview"><StoryMarkdown markdown={content.markdown} /></div>}
    {conflict && <div className="creator-conflict"><p>Another saved revision is available. Your local text is preserved.</p><Button type="button" variant="outline" onClick={download}><DownloadSimple />Download local story</Button><Button type="button" variant="outline" disabled={busy} onClick={() => setReplace(true)}>Reload saved story</Button>{replace && <div><p>Replacing discards the local text above. Download it first if you want to keep it.</p><Button type="button" disabled={busy} onClick={() => void reload()}>Replace with saved story</Button></div>}</div>}
    <StationFormActions success={success} error={error} status={busy ? "Saving story…" : undefined}><Button type="button" variant="ghost" disabled={busy || uncertain} onClick={onCancel}>Cancel</Button><Button disabled={busy || !canWrite || conflict || !content.title.trim() || !content.markdown.trim()}>{busy ? <Loader /> : <Check />}{uncertain ? "Retry same save" : "Save story"}</Button></StationFormActions>
  </form>;
}
