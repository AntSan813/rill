import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { BookOpen, Plus, Trash } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { creatorPipelineAPI } from "@/lib/creator-pipeline-api";
import { accountAuthority, isCurrentAccount } from "@/lib/session";
import type { StoryDocument, StoryDocumentReference, StoryDocumentSnapshot } from "@/lib/models";
import { StoryReferences } from "@/components/story-references";
import "@/components/creator-story-picker.css";

export type StoryReferenceChange = { action: "add"; reference: StoryDocumentReference } | { action: "remove"; documentID: string };
export function CreatorStoryPicker({ stationID, values, copied, disabled, onChange, onResolved }: { stationID: string; values: StoryDocumentReference[]; copied: StoryDocumentSnapshot[]; disabled: boolean; onChange: (change: StoryReferenceChange) => void; onResolved: (values: StoryDocument[]) => void }) {
  const [open, setOpen] = useState(false), [documents, setDocuments] = useState<StoryDocument[]>([]), [resolved, setResolved] = useState<StoryDocument[]>([]), [loading, setLoading] = useState(false), [error, setError] = useState("");
  const [revisions, setRevisions] = useState<Record<string, string>>({});
  const pending = useRef<AbortController | null>(null), generation = useRef(accountAuthority().generation).current;
  const current = (controller: AbortController) => !controller.signal.aborted && isCurrentAccount(generation);
  useEffect(() => () => pending.current?.abort(), []);
  const load = async () => {
    pending.current?.abort(); const controller = new AbortController(); pending.current = controller; setOpen(true); setLoading(true); setError("");
    try {
      const [documents, pinned] = await Promise.all([creatorPipelineAPI.documents(stationID, controller.signal), Promise.all(values.map(value => creatorPipelineAPI.documentRevision(stationID, value.document_id, value.revision, controller.signal)))]);
      if (current(controller)) { setDocuments(documents); setResolved(pinned); setRevisions(Object.fromEntries(documents.map(value => [value.id, String(value.revision)]))); onResolved(pinned); }
    } catch (error) { if (current(controller)) setError(error instanceof Error ? error.message : "Story references could not be loaded."); }
    finally { if (current(controller)) setLoading(false); }
  };
  const add = async (document: StoryDocument) => {
    const revision = Number(revisions[document.id]);
    if (!Number.isInteger(revision) || revision < 1 || revision > document.revision || disabled) return;
    const controller = new AbortController(); pending.current = controller; setLoading(true); setError("");
    try {
      const value = revision === document.revision ? document : await creatorPipelineAPI.documentRevision(stationID, document.id, revision, controller.signal);
      if (current(controller)) { const next = [...resolved.filter(item => item.id !== value.id), value]; setResolved(next); onResolved(next); onChange({ action: "add", reference: { document_id: value.id, revision: value.revision } }); }
    } catch (error) { if (current(controller)) setError(error instanceof Error ? error.message : "That story revision is unavailable."); }
    finally { if (current(controller)) setLoading(false); }
  };
  const selected = new Set(values.map(value => value.document_id)), combined = new Set([...selected, ...copied.map(value => value.id)]);
  return <section className="creator-story-picker" aria-label="Story references"><div className="creator-section-heading"><div><h3>Referenced stories</h3></div><Button type="button" variant="outline" disabled={loading} onClick={() => void load()}><BookOpen />{open ? "Reload story library" : "Choose stories"}</Button></div>
    <div className="creator-selected-stories">{values.map(value => { const exact = resolved.find(document => document.id === value.document_id && document.revision === value.revision), snapshot = copied.find(document => document.id === value.document_id && document.revision === value.revision); return <div key={value.document_id}><span><strong>{exact?.content.title || snapshot?.title || `Story ${value.document_id}`}</strong><small>Selected revision {value.revision}</small></span><Button type="button" variant="ghost" size="icon" disabled={disabled || loading} aria-label={`Remove story ${value.document_id} reference`} onClick={() => onChange({ action: "remove", documentID: value.document_id })}><Trash /></Button></div>; })}</div>
    {!!copied.length && <div className="creator-copied-stories"><p className="creator-note">A selected story version replaces the copied version when you publish.</p><StoryReferences values={copied.filter(value => !selected.has(value.id))} scope={`draft-${stationID}`} /></div>}
    {open && <div className="creator-story-library">{loading && <p className="creator-note" role="status">Loading your story library…</p>}{error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}{documents.filter(value => !selected.has(value.id)).map(value => <div key={value.id}><span><strong>{value.content.title}</strong><small>Latest revision {value.revision} · {value.content.audience === "private" ? "Private" : "Community"}</small></span><label className="form-field">Revision<Input type="number" min={1} max={value.revision} value={revisions[value.id] || ""} aria-label={`Revision of ${value.content.title}`} disabled={disabled || loading} onChange={event => setRevisions(current => ({ ...current, [value.id]: event.target.value }))} /></label><Button type="button" variant="outline" disabled={disabled || loading || (!combined.has(value.id) && combined.size >= 16) || !Number.isInteger(Number(revisions[value.id])) || Number(revisions[value.id]) < 1 || Number(revisions[value.id]) > value.revision} onClick={() => void add(value)} aria-label={`Reference ${value.content.title} story`}><Plus />Add</Button></div>)}{!loading && !documents.length && !error && <p className="creator-empty">Write a story in Generate segment, then choose its saved version here.</p>}</div>}
  </section>;
}
