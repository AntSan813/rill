import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { request } from "@/lib/http";
import type { Channel, CreatorDraft, Story } from "@/lib/models";

export function CreatorStoryline({ station, open, onClose, onDraft }: { station: Channel; open: boolean; onClose: () => void; onDraft: (draft: CreatorDraft) => void }) {
  const [stories, setStories] = useState<Story[]>([]), [selected, setSelected] = useState<string[]>([]), [question, setQuestion] = useState("");
  const [loading, setLoading] = useState(false), [busy, setBusy] = useState(false), [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController(); setSelected([]); setQuestion(""); setStories([]); setLoading(true); setError("");
    void request<Story[]>(`/v1/channels/${encodeURIComponent(station.id)}/storyline-options`, { signal: controller.signal }).then(values => { if (!controller.signal.aborted) setStories(values); }).catch(error => { if (!controller.signal.aborted) setError(error.message); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [open, station.id]);
  useEffect(() => () => pending.current?.abort(), []);
  const save = async () => {
    const controller = new AbortController(); pending.current?.abort(); pending.current = controller; setBusy(true); setError("");
    try {
      const value = await request<CreatorDraft>(`/v1/channels/${encodeURIComponent(station.id)}/storyline-drafts`, { method: "POST", body: JSON.stringify({ question: question.trim(), story_ids: selected, settings_version: station.settings_version }), signal: controller.signal });
      if (!controller.signal.aborted) onDraft(value);
    } catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "Your group could not be saved."); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  return <Dialog open={open} onOpenChange={value => { if (!value && !busy) onClose(); }}><DialogContent className="studio-dialog creator-picker-dialog"><DialogHeader><DialogTitle>Group related stories</DialogTitle><DialogDescription>Choose stories that answer one clear question.</DialogDescription></DialogHeader><div className="creator-dialog-body">
    <label className="form-field">Common question<Input value={question} maxLength={280} onChange={event => setQuestion(event.target.value)} placeholder="How do these approaches compare?" disabled={busy} /></label>
    <div className="creator-story-choices">{stories.map(story => <label className="form-choice" key={story.id}><input type="checkbox" checked={selected.includes(story.id)} disabled={busy || !selected.includes(story.id) && selected.length >= 6} onChange={event => setSelected(values => event.target.checked ? [...values, story.id] : values.filter(id => id !== story.id))} /><span>{story.title}</span></label>)}</div>
    {loading && <p role="status">Loading selected source stories…</p>}{!loading && !stories.length && <p>No stories from this station's selected sources are available yet.</p>}{error && <p role="alert" className="voice-form-error">{error}<ReportProblemButton fromError /></p>}
    <p className="creator-note">Choose two to six stories.</p>
    </div><div className="creator-confirm-actions"><Button variant="ghost" disabled={busy} onClick={onClose}>Cancel</Button><Button disabled={busy || loading || !question.trim() || selected.length < 2} onClick={() => void save()}>{busy ? "Saving private draft…" : "Create private draft"}</Button></div>
  </DialogContent></Dialog>;
}
