import { ReportProblemButton } from "@/components/listener-reporter";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowSquareOut, Check, DownloadSimple, FileText, PencilSimple, PlugsConnected, Plus, Sparkle, Trash } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { CreatorStoryline } from "@/components/creator-storyline";
import { CreatorReview } from "@/components/creator-review";
import { PublicationReadView, StationPublications } from "@/components/creator-publications";
import { DraftTurnTrack, ReviewTurnTracks } from "@/components/script-turn-track";
import { creatorAPI } from "@/lib/creator-api";
import { requestID } from "@/lib/request-id";
import { accountAuthority } from "@/lib/session";
import { hasCapability, privateReach } from "@/lib/access";
import { api, ApiError, published, type Channel, type CreatorContent, type CreatorDraft, type CreatorPublication, type PublishDraft, type Segment, type Story, type Turn } from "@/lib/api";
import type { StoryDocument } from "@/lib/models";

const CreatorPipeline = lazy(() => import("@/components/creator-pipeline").then(module => ({ default: module.CreatorPipeline })));
const CreatorStoryPicker = lazy(() => import("@/components/creator-story-picker").then(module => ({ default: module.CreatorStoryPicker })));
const CreatorGeneration = lazy(() => import("@/components/creator-generation").then(module => ({ default: module.CreatorGeneration })));

const message = (error: unknown) => error instanceof Error ? error.message : "Your draft could not be saved. Please try again.";
const copyContent = (value: CreatorContent): CreatorContent => ({ ...value, references: (value.references || []).map(reference => ({ ...reference })), ...(value.story_references ? { story_references: value.story_references.map(reference => ({ ...reference })) } : {}), turns: (value.turns || []).map(turn => ({ ...turn, source_ids: [...(turn.source_ids || [])] })) });
const initialContent = (draft: CreatorDraft, station: Channel): CreatorContent => draft.content.turns?.length ? copyContent(draft.content) : { ...copyContent(draft.content), turns: station.hosts.map(host => ({ host_id: host.id, text: "", kind: "commentary", source_ids: [] })) };
const countWords = (content: CreatorContent) => content.turns.reduce((total, turn) => total + (turn.text.trim() ? turn.text.trim().split(/\s+/).length : 0), 0);

export function CreatorWorkspace({ station, onSaved, onPlay, initialDraftId, onDraftOpened, onDraftSaved }: { station: Channel; onSaved: (station: Channel) => void; onPlay: (segment: Segment) => Promise<void>; initialDraftId?: string; onDraftOpened?: (draft: CreatorDraft) => void; onDraftSaved?: (draft: CreatorDraft) => void }) {
  const [drafts, setDrafts] = useState<CreatorDraft[]>([]), [draft, setDraft] = useState<CreatorDraft | null>(null), [publication, setPublication] = useState<CreatorPublication | null>(null);
  const [loading, setLoading] = useState(true), [busy, setBusy] = useState(false), [error, setError] = useState(""), [retry, setRetry] = useState(0), [refresh, setRefresh] = useState(0), [picker, setPicker] = useState(false);
  const pending = useRef<AbortController | null>(null);
  const [pipeline, setPipeline] = useState(false);
 const [grouping,setGrouping]=useState(false);
  const [draftAudience, setDraftAudience] = useState<PublishDraft["audience"]>();
  const [generationOpen, setGenerationOpen] = useState(false), [generationLoaded, setGenerationLoaded] = useState(false);
  const canWrite = hasCapability(accountAuthority().session, "write_scripts");
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError("");
    void creatorAPI.drafts(station.id, controller.signal).then(values => { if (!controller.signal.aborted) setDrafts(values); }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [station.id, retry]);
  useEffect(() => () => pending.current?.abort(), []);
  const open = async (id?: string, fromSegment?: string, sourceAudience?: PublishDraft["audience"]) => {
    if (!id && !canWrite) return;
    pending.current?.abort(); const controller = new AbortController(); pending.current = controller;
    setBusy(true); setError("");
    try {
      const value = id ? await creatorAPI.draft(station.id, id, controller.signal) : await creatorAPI.create(station.id, fromSegment, controller.signal);
      let audience = sourceAudience;
      if (audience === undefined && (value.generation || value.from_segment_id)) {
        const publications = await creatorAPI.publications(station.id, controller.signal);
        const existing = publications.find(publication => publication.draft_id === value.id || publication.segment_id === value.from_segment_id);
        if (existing) audience = existing.audience === "community" ? "community" : "private";
        else if (value.generation) audience = "private";
      }
      if (!controller.signal.aborted) { setDraftAudience(audience); setDraft(value); setPublication(null); setPicker(false); setDrafts(values => [value, ...values.filter(draft => draft.id !== value.id)]); if (!id) onDraftOpened?.(value); }
    } catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  useEffect(() => { if (initialDraftId && !draft) void open(initialDraftId); }, [station.id, initialDraftId]);
  if (publication) return <section className="creator-workspace"><Button variant="ghost" className="creator-back" onClick={() => { setPublication(null); setDraft(null); }}><ArrowLeft />Back to Studio</Button><p className="voice-saved" role="status"><Check />Published as a saved transcript.</p><PublicationReadView value={publication} station={station} onPlay={onPlay} focusHeading /></section>;
  if (draft) return <DraftEditor key={draft.id} initial={draft} initialAudience={draftAudience} station={station} onStationSaved={onSaved} onClose={() => setDraft(null)} onSaved={value => { setDrafts(values => values.map(draft => draft.id === value.id ? value : draft)); onDraftSaved?.(value); }} onPublished={value => { setPublication(value); setRefresh(value => value + 1); }} />;
  return <section className="creator-workspace" aria-label="Creator Studio">
    <SectionHeading title="Drafts" description="Drafts stay private until you choose to publish them." actions={<><Button disabled={busy} onClick={() => { setGenerationLoaded(true); setGenerationOpen(true); }}><Sparkle />Generate segment</Button><Button variant="outline" disabled={busy || !canWrite} onClick={() => void open()}><Plus />Write a segment</Button>{station.owned && station.publication_mode === "manual" && station.source_mode !== "original_only" && <Button variant="outline" disabled={busy || !canWrite} onClick={()=>setGrouping(true)}>Group related stories</Button>}<Button variant="outline" disabled={busy || !canWrite} onClick={() => setPicker(true)}><PencilSimple />Edit a published transcript</Button>{station.owned && station.can_edit && station.publication_mode === "manual" && <Button variant="ghost" onClick={() => setPipeline(true)}><PlugsConnected />Pipeline</Button>}</>} />
    {!canWrite && <p className="plan-access-note">Creator or Studio access is required to write and publish. Your private drafts remain readable and can be downloaded.</p>}
    {loading && <p className="creator-note" role="status"><Loader />Loading private drafts…</p>}
    {busy && <p className="creator-note" role="status">Opening your private draft…</p>}
    {error && <p className="voice-form-error" role="alert">{error}<Button variant="ghost" onClick={() => setRetry(value => value + 1)}>Try again</Button><ReportProblemButton fromError /></p>}
    {!loading && <section className="creator-drafts" aria-label="Private drafts"><SectionHeading title="Private drafts" actions={<Badge variant="secondary">{privateReach(station)}</Badge>} />{!drafts.length ? <p className="page-empty">Your first segment starts with a blank page or a published transcript.</p> : <div className="creator-draft-list">{drafts.map(value => <button key={value.id} disabled={busy} onClick={() => void open(value.id)} aria-label={`Open draft ${value.content.title || "Untitled segment"}`}><FileText /><span><strong>{value.content.title || "Untitled segment"}</strong><small>Revision {value.revision} · Saved {published(value.updated_at)}</small></span><Badge variant="outline">{value.origin === "creator" ? "Original" : "Reported"}</Badge></button>)}</div>}</section>}
    <StationPublications station={station} onPlay={onPlay} onEdit={canWrite ? (id, audience) => void open(undefined, id, audience) : undefined} refresh={refresh} />
    <CreatorStoryline station={station} open={grouping} onClose={()=>setGrouping(false)} onDraft={value=>{setGrouping(false);setDraftAudience("private");setDraft(value);setDrafts(values=>[value,...values]);onDraftOpened?.(value);}} />
    <PublishedTranscriptPicker station={station} open={picker} busy={busy} onOpenChange={setPicker} onChoose={id => void open(undefined, id)} error={error} />
    {pipeline && <Suspense fallback={<p role="status" className="creator-note loading-state"><Loader placement="panel" />Opening station pipeline…</p>}><CreatorPipeline key={station.id} station={station} onClose={() => setPipeline(false)} /></Suspense>}
    {generationLoaded && <Suspense fallback={<p role="status" className="creator-note loading-state"><Loader placement="panel" />Opening story workspace…</p>}><CreatorGeneration key={station.id} station={station} open={generationOpen} onClose={() => setGenerationOpen(false)} onStationSaved={onSaved} onDraft={(value, audience) => { setGenerationOpen(false); setDraftAudience(audience); setDraft(value); setDrafts(values => [value, ...values.filter(item => item.id !== value.id)]); onDraftOpened?.(value); }} /></Suspense>}
  </section>;
}

function PublishedTranscriptPicker({ station, open, busy, onOpenChange, onChoose, error }: { station: Channel; open: boolean; busy: boolean; onOpenChange: (open: boolean) => void; onChoose: (segment: string) => void; error: string }) {
  const [stories, setStories] = useState<Story[]>([]), [segments, setSegments] = useState<Segment[]>([]), [query, setQuery] = useState(""), [loading, setLoading] = useState(false), [loadError, setLoadError] = useState("");
  const request = useRef<AbortController | null>(null);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController(); request.current = controller; setLoading(true); setLoadError(""); setSegments([]); setQuery("");
    void api.stories(controller.signal).then(values => { if (!controller.signal.aborted) setStories(values.filter(story => story.latest_segment_id)); }).catch(error => { if (!controller.signal.aborted) setLoadError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => request.current?.abort();
  }, [open]);
  const inspect = async (id: string) => {
    request.current?.abort(); const controller = new AbortController(); request.current = controller; setLoading(true); setLoadError("");
    try { const detail = await api.story(id, controller.signal); if (!controller.signal.aborted) setSegments(detail.segments); }
    catch (error) { if (!controller.signal.aborted) setLoadError(message(error)); }
    finally { if (!controller.signal.aborted) setLoading(false); }
  };
  return <Dialog open={open} onOpenChange={value => { if (!busy) onOpenChange(value); }}><DialogContent className="studio-dialog creator-picker-dialog"><DialogHeader><DialogTitle>Edit a published transcript</DialogTitle><DialogDescription>Create a private draft from a published transcript.</DialogDescription></DialogHeader><div className="creator-dialog-body">
    {station.source_mode === "original_only" && <p className="creator-note">Choose a creator-authored original for this station. To publish a treatment of reported news, create a catalog station.</p>}
    {segments.length ? <><Button variant="ghost" onClick={() => setSegments([])}><ArrowLeft />Choose another story</Button><div className="creator-transcript-choices">{segments.map(segment => { const allowed = station.source_mode !== "original_only" || segment.origin === "creator"; return <article key={segment.id}><div><h3>{segment.title}</h3><p>{published(segment.created_at)} · {segment.hosts.map(host => host.name).join(" & ")} · {segment.turns.length} turns</p><CreatorReview review={segment.review} /><p className="creator-transcript-excerpt">{segment.turns[0]?.text}</p></div><Button disabled={busy || !allowed} onClick={() => onChoose(segment.id)} aria-label={`Edit transcript ${segment.id}`}>{busy ? <Loader /> : <PencilSimple />}{allowed ? "Use this transcript" : "Catalog station required"}</Button></article>; })}</div></> : <><Input aria-label="Search published transcripts" placeholder="Search published stories" value={query} onChange={event => setQuery(event.target.value)} /><div className="creator-story-choices">{stories.filter(story => `${story.title} ${story.summary}`.toLowerCase().includes(query.toLowerCase())).map(story => <button key={story.id} disabled={loading || busy} onClick={() => void inspect(story.id)}><strong>{story.title}</strong></button>)}</div>{!loading && !stories.length && <p className="page-empty">No authorized published transcripts are available yet.</p>}</>}
    {loading && <p role="status" className="creator-note">Loading published transcripts…</p>}{(loadError || error) && <p role="alert" className="voice-form-error">{loadError || error}<ReportProblemButton fromError /></p>}
  </div></DialogContent></Dialog>;
}

function DraftEditor({ initial, initialAudience, station, onStationSaved, onClose, onSaved, onPublished }: { initial: CreatorDraft; initialAudience?: PublishDraft["audience"]; station: Channel; onStationSaved: (station: Channel) => void; onClose: () => void; onSaved: (draft: CreatorDraft) => void; onPublished: (publication: CreatorPublication) => void }) {
  const { success, showSuccess } = useSaveFeedback();
  const [base, setBase] = useState(initial), [content, setContent] = useState(() => initialContent(initial, station));
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [saved, setSaved] = useState(false), [draftConflict, setDraftConflict] = useState(false), [settingsConflict, setSettingsConflict] = useState(false), [reload, setReload] = useState(false), [publishing, setPublishing] = useState(false);
  const [audience, setAudience] = useState<PublishDraft["audience"]>(initialAudience || (initial.generation && !initial.from_segment_id ? "private" : station.visibility === "community" ? "community" : "private")), [change, setChange] = useState<PublishDraft["change_kind"]>("style");
  const pending = useRef<AbortController | null>(null), attempt = useRef<{ fingerprint: string; value: PublishDraft } | null>(null);
  const [storyNames, setStoryNames] = useState<StoryDocument[]>([]);
  const [referenceEpoch, setReferenceEpoch] = useState(0);
  // The transcript this draft edits, read once so the turn track can mark what changed.
  const [published, setPublished] = useState<Segment | null>(null), [editing, setEditing] = useState<number>();
  useEffect(() => {
    if (!initial.from_segment_id) return;
    const controller = new AbortController();
    void api.segment(initial.from_segment_id, controller.signal).then(value => { if (!controller.signal.aborted) setPublished(value); }).catch(() => { /* The track still shows the draft. */ });
    return () => controller.abort();
  }, [initial.from_segment_id]);
  useEffect(() => () => pending.current?.abort(), []);
  const session = accountAuthority().session;
  const canWrite = hasCapability(session, "write_scripts"), canPublish = hasCapability(session, "publish_scripts");
  const dirty = JSON.stringify(content) !== JSON.stringify(base.content);
  const words = countWords(content), ceiling = base.word_ceiling, turnCeiling = base.turn_ceiling;
  const copiedStories = base.copied_story_references || [];
  const storyPins = content.story_references || [];
  const citations = [...base.evidence.map(source => ({ id: source.id, title: source.publisher, url: source.url })), ...content.references.filter(reference => reference.id), ...storyPins.map(reference => ({ id: reference.document_id, title: `${storyNames.find(value => value.id === reference.document_id && value.revision === reference.revision)?.content.title || copiedStories.find(value => value.id === reference.document_id && value.revision === reference.revision)?.title || `Story ${reference.document_id}`} · revision ${reference.revision}` })), ...copiedStories.filter(value => !storyPins.some(reference => reference.document_id === value.id)).map(value => ({ id: value.id, title: `${value.title} · copied revision ${value.revision}` }))];
  const problems: string[] = [];
  if (!content.title.trim()) problems.push("Give the segment a title.");
  if (content.turns.length < 2 || content.turns.length > turnCeiling || content.turns.some(turn => !turn.text.trim() || !station.hosts.some(host => host.id === turn.host_id))) problems.push(`Use 2–${turnCeiling} nonempty turns from your configured hosts.`);
  if (words > ceiling) problems.push(`Keep the transcript within ${ceiling} words.`);
  if (content.turns.some(turn => turn.source_ids.some(id => !citations.some(reference => reference.id === id)))) problems.push("Remove citations that are no longer part of this draft.");
  if (station.source_mode === "original_only" && base.origin !== "creator") problems.push("Reported transcripts need a catalog station to publish.");
  const update = (next: CreatorContent) => { setContent(next); setSaved(false); setError(""); };
  const turn = (index: number, next: Partial<Turn>) => update({ ...content, turns: content.turns.map((turn, at) => at === index ? { ...turn, ...next } : turn) });
  const save = async () => {
    if (!canWrite) { setError("Creator or Studio access is required to save a draft. Your local text remains available to download."); return; }
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try { const value = await creatorAPI.save(station.id, base.id, base.revision, content, controller.signal); if (!controller.signal.aborted) { if (!await showSuccess(controller.signal)) return; if (controller.signal.aborted) return; setBase(value); setContent(copyContent(value.content)); setSaved(true); setDraftConflict(false); onSaved(value); } }
    catch (error) { if (!controller.signal.aborted) { setError(message(error)); setDraftConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const reloadDraft = async () => {
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try { const value = await creatorAPI.draft(station.id, base.id, controller.signal); if (!controller.signal.aborted) { setReferenceEpoch(value => value + 1); setBase(value); setContent(copyContent(value.content)); setDraftConflict(false); setReload(false); setSaved(false); onSaved(value); } }
    catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const reloadSettings = async () => {
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try { const value = await api.channel(station.id, controller.signal); if (!controller.signal.aborted) { onStationSaved(value); setSettingsConflict(false); attempt.current = null; } }
    catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const publish = async () => {
    if (!canPublish) { setError("Creator or Studio access is required to publish. Your draft remains private."); return; }
    const payload = { revision: base.revision, settings_version: station.settings_version || 1, change_kind: change, audience };
    const fingerprint = JSON.stringify(payload);
    if (attempt.current?.fingerprint !== fingerprint) attempt.current = { fingerprint, value: { ...payload, request_id: requestID() } };
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try { const value = await creatorAPI.publish(station.id, base.id, attempt.current.value, controller.signal); if (!controller.signal.aborted) { attempt.current = null; onPublished(value); } }
    catch (error) { if (!controller.signal.aborted) { setError(message(error)); if (error instanceof ApiError && error.status === 409) { setDraftConflict(error.code === "draft_changed"); setSettingsConflict(error.code === "settings_changed"); attempt.current = null; } } }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const download = () => {
    const url = URL.createObjectURL(new Blob([JSON.stringify({ draft_id: base.id, revision: base.revision, content }, null, 2)], { type: "application/json" }));
    const anchor = document.createElement("a"); anchor.href = url; anchor.download = `rill-${base.id}.json`; anchor.click(); URL.revokeObjectURL(url);
  };
  return <section className="creator-draft-editor" aria-label="Private draft editor">
    <div className="creator-section-heading"><Button variant="ghost" disabled={busy || dirty || draftConflict} onClick={onClose}><ArrowLeft />Private drafts</Button><span className="creator-note">Private · Saved revision {base.revision}{dirty ? " · Unsaved changes" : ""}</span></div>
    <CreatorReview review={base.review} sourceReview={base.source_review} />
    {!canWrite && <div className="creator-conflict"><p>Creator or Studio access is required to save or publish. Your text stays available to read and download.</p><Button variant="outline" onClick={download}><DownloadSimple />Download draft</Button></div>}
    <form className="station-form" onSubmit={event => { event.preventDefault(); void save(); }}>
      <div className="creator-content-fields"><label className="form-field">Segment title<Input maxLength={500} autoFocus value={content.title} disabled={busy || !canWrite} onChange={event => update({ ...content, title: event.target.value })} /></label><label className="form-field">Story context<Textarea aria-label="Story context" rows={4} maxLength={12000} value={content.context} disabled={busy || !canWrite} placeholder="Give listeners the background and your perspective." onChange={event => update({ ...content, context: event.target.value })} /></label></div>
      <section className="creator-reference-editor"><div className="creator-section-heading"><div><h3>Author references</h3><p>Use public links.</p></div><Button type="button" variant="outline" disabled={busy || !canWrite || content.references.length >= 16} onClick={() => update({ ...content, references: [...content.references, { title: "", url: "" }] })}><Plus />Add reference</Button></div>{content.references.map((reference, index) => <div className="creator-reference-row" key={index}><label className="form-field">Reference {index + 1} title<Input value={reference.title} maxLength={500} disabled={busy || !canWrite} onChange={event => update({ ...content, references: content.references.map((reference, at) => at === index ? { ...reference, title: event.target.value } : reference) })} /></label><label className="form-field">Reference {index + 1} URL<Input type="url" value={reference.url} maxLength={2000} disabled={busy || !canWrite} placeholder="https://…" onChange={event => update({ ...content, references: content.references.map((reference, at) => at === index ? { ...reference, id: undefined, url: event.target.value } : reference), turns: content.turns.map(turn => ({ ...turn, source_ids: turn.source_ids.filter(id => id !== reference.id) })) })} /></label><Button type="button" size="icon" variant="ghost" disabled={busy || !canWrite} aria-label={`Remove reference ${index + 1}`} onClick={() => update({ ...content, references: content.references.filter((_, at) => at !== index), turns: content.turns.map(turn => ({ ...turn, source_ids: turn.source_ids.filter(id => id !== reference.id) })) })}><Trash /></Button></div>)}{!!content.references.length && <p className="creator-note">Save new or changed references before attaching them to a turn.</p>}</section>
      {!!base.evidence.length && <section className="creator-evidence"><h3>Preserved source reporting</h3>{base.group && <p className="creator-note">{base.group.question}</p>}{base.evidence.map(source => <a key={source.id} href={source.url} target="_blank" rel="noopener noreferrer">{source.title}<ArrowSquareOut /></a>)}</section>}
      <Suspense fallback={<p className="creator-note loading-state" role="status"><Loader placement="panel" />Opening story references…</p>}><CreatorStoryPicker key={`${base.id}:${base.revision}:${referenceEpoch}`} stationID={station.id} values={storyPins} copied={copiedStories} disabled={busy || !canWrite} onResolved={setStoryNames} onChange={change => { setSaved(false); setError(""); setContent(current => { const prior = current.story_references || []; const values = change.action === "add" ? [...prior.filter(value => value.document_id !== change.reference.document_id), change.reference] : prior.filter(value => value.document_id !== change.documentID); const allowed = new Set([...values.map(value => value.document_id), ...copiedStories.map(value => value.id)]); const removed = new Set(prior.filter(value => !allowed.has(value.document_id)).map(value => value.document_id)); return { ...current, story_references: values, turns: current.turns.map(turn => ({ ...turn, source_ids: turn.source_ids.filter(id => !removed.has(id)) })) }; }); }} /></Suspense>
      <section className="creator-turn-editor"><div className="creator-section-heading"><div><h3>Host turns</h3></div><Badge variant={words > ceiling ? "destructive" : "secondary"}>{words} / {ceiling} words</Badge></div><DraftTurnTrack turns={content.turns} hosts={station.hosts} published={published?.turns} current={editing} />{content.turns.map((value, index) => <fieldset className="creator-turn form-section" key={index} disabled={busy || !canWrite} aria-label={`Turn ${index + 1}`} onFocus={() => setEditing(index)}><h3>Turn {index + 1}</h3><div className="creator-turn-tools"><label className="form-field">Host for turn {index + 1}<Select value={value.host_id} onValueChange={host_id => turn(index, { host_id })}><SelectTrigger aria-label={`Host for turn ${index + 1}`}><SelectValue placeholder="Choose a host" /></SelectTrigger><SelectContent>{value.host_id && !station.hosts.some(host => host.id === value.host_id) && <SelectItem value={value.host_id}>Choose a host</SelectItem>}{station.hosts.map(host => <SelectItem key={host.id} value={host.id}>{host.name}</SelectItem>)}</SelectContent></Select></label><label className="form-field">Kind for turn {index + 1}<Select value={value.kind} onValueChange={kind => turn(index, { kind: kind as Turn["kind"] })}><SelectTrigger aria-label={`Kind for turn ${index + 1}`}><SelectValue /></SelectTrigger><SelectContent><SelectItem value="commentary">Commentary</SelectItem><SelectItem value="question">Question</SelectItem><SelectItem value="fact">Fact</SelectItem></SelectContent></Select></label><Button type="button" variant="ghost" size="icon" aria-label={`Remove turn ${index + 1}`} onClick={() => update({ ...content, turns: content.turns.filter((_, at) => at !== index) })}><Trash /></Button></div><label className="form-field">Text for turn {index + 1}<Textarea aria-label={`Text for turn ${index + 1}`} rows={4} maxLength={16000} value={value.text} onChange={event => turn(index, { text: event.target.value })} /></label>{!!citations.length && <div className="creator-citations" role="group" aria-label={`Citations for turn ${index + 1}`}>{citations.map(reference => <label className="form-choice" key={reference.id}><input type="checkbox" checked={value.source_ids.includes(reference.id!)} onChange={event => turn(index, { source_ids: event.target.checked ? [...value.source_ids, reference.id!] : value.source_ids.filter(id => id !== reference.id) })} /><span>{reference.title}</span></label>)}</div>}</fieldset>)}<Button type="button" variant="outline" disabled={busy || !canWrite || content.turns.length >= turnCeiling} onClick={() => update({ ...content, turns: [...content.turns, { host_id: station.hosts[content.turns.length % station.hosts.length]?.id || "", text: "", kind: "commentary", source_ids: [] }] })}><Plus />Add host turn</Button></section>
      {draftConflict && <div className="creator-conflict" role="status"><h3>Your local text is still here.</h3><p>Another window saved a newer revision. Download your local work before replacing it with the saved version.</p><Button type="button" variant="outline" onClick={download}><DownloadSimple />Download local draft</Button><Button type="button" variant="outline" disabled={busy} onClick={() => setReload(true)}>Reload saved draft</Button></div>}
      {!!problems.length && <p className="creator-note">Before publication: {problems.join(" ")}</p>}
      <StationFormActions success={success} error={!publishing?error:undefined} status={busy?"Saving draft…":saved?"Private draft saved.":dirty?"Unsaved changes":undefined}>{dirty && !draftConflict && <Button type="button" variant="ghost" disabled={busy} onClick={() => { setReferenceEpoch(value => value + 1); setContent(copyContent(base.content)); setSaved(false); setError(""); }}>Cancel</Button>}<Button type="button" variant="outline" disabled={busy || !canPublish || dirty || draftConflict || !!problems.length} onClick={() => { setError(""); setPublishing(true); }}>Review & publish</Button><Button type="submit" disabled={busy || !canWrite || !dirty || draftConflict || content.turns.length > turnCeiling}>{busy && <Loader />}Save private draft</Button></StationFormActions>
    </form>
    <Dialog open={reload} onOpenChange={value => { if (!busy) setReload(value); }}><DialogContent className="studio-dialog creator-confirm-dialog"><DialogHeader><DialogTitle>Replace local text?</DialogTitle><DialogDescription>Reloading replaces this editor with the server's saved draft. Download your local draft first if you want to keep it.</DialogDescription></DialogHeader><div className="creator-confirm-actions"><Button variant="outline" onClick={download}><DownloadSimple />Download local draft</Button><Button disabled={busy} onClick={() => void reloadDraft()}>Replace with saved draft</Button></div></DialogContent></Dialog>
    <Dialog open={publishing} onOpenChange={value => { if (!busy) setPublishing(value); }}><DialogContent className="studio-dialog creator-publish-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>Review publication</DialogTitle></DialogHeader><div className="creator-dialog-body station-form">
      <h3>{content.title}</h3><CreatorReview review={base.review} sourceReview={base.source_review} /><p className="creator-note">{words} words · {station.hosts.map(host => host.name).join(" & ")} </p>
      <ReviewTurnTracks turns={content.turns} hosts={station.hosts} published={published} revision={base.revision} />
      <label className="form-field">Publication audience<Select value={audience} disabled={busy} onValueChange={value => setAudience(value as PublishDraft["audience"])}><SelectTrigger aria-label="Publication audience"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="private">Private · {privateReach(station).toLowerCase()}</SelectItem><SelectItem value="community">Community · while this station is shared</SelectItem></SelectContent></Select></label>
      <label className="form-field">Type of change<Select value={change} disabled={busy} onValueChange={value => setChange(value as PublishDraft["change_kind"])}><SelectTrigger aria-label="Type of change"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="style">Style or context edit</SelectItem><SelectItem value="treatment">Distinct authored treatment</SelectItem><SelectItem value="correction">Request a correction review</SelectItem></SelectContent></Select></label>
      {change === "correction" && <p className="creator-note">Corrections require review.</p>}
      {settingsConflict && <Button variant="outline" disabled={busy} onClick={() => void reloadSettings()}>Reload station settings</Button>}
      {draftConflict && <div className="creator-conflict"><p>Your local text is preserved. Return to the draft to download or deliberately reload it.</p><Button variant="outline" onClick={() => setPublishing(false)}>Return to draft</Button></div>}
    </div><StationFormActions error={error || problems.join(" ")} status={busy?"Publishing…" : undefined}><Button variant="ghost" disabled={busy} onClick={() => setPublishing(false)}>Keep private</Button><Button disabled={busy || !canPublish || dirty || draftConflict || settingsConflict || !!problems.length} onClick={() => void publish()}>{busy && <Loader />}Publish transcript</Button></StationFormActions></DialogContent></Dialog>
  </section>;
}
