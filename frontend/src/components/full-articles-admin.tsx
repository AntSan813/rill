import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { PageSection } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { Loader } from "@/components/loader";
import { ApiError } from "@/lib/http";
import { fullArticleAPI, type FullArticleResult, type FullArticleSettings } from "@/lib/fuller-evidence-api";
import "@/components/fuller-evidence.css";

export function FullArticlesAdmin({ onSaved }: { onSaved: () => Promise<void> }) {
  const [settings, setSettings] = useState<FullArticleSettings | null>(null), [note, setNote] = useState(""), [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState(""), [conflict, setConflict] = useState(false);
  const [results, setResults] = useState<FullArticleResult[] | null>(null);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  const perform = async (action: (signal: AbortSignal) => Promise<void>) => {
    request.current?.abort(); const controller = new AbortController(); request.current = controller;
    setBusy(true); setError(""); setNotice("");
    try { await action(controller.signal); }
    catch (error) { if (!controller.signal.aborted) { setError(error instanceof Error ? error.message : "The change could not be saved."); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const load = () => perform(async signal => { const next = await fullArticleAPI.settings(signal); if (!signal.aborted) { setSettings(next); setNote(next.permission_note); setConflict(false); } });
  const save = () => perform(async signal => {
    if (!settings) return;
    const next = await fullArticleAPI.saveSettings({ revision: settings.revision, permission_note: note }, signal);
    if (!signal.aborted) { setSettings(next); setNote(next.permission_note); setNotice("Default permission basis saved."); }
  });
  const enable = () => perform(async signal => {
    const next = await fullArticleAPI.enableCatalog(signal);
    if (!signal.aborted) { setResults(next.results); await onSaved(); }
  });
  return <PageSection title="Full articles" className="full-articles-admin" description="Full articles included in feeds are used automatically. Page fetching uses each source’s permitted hosts." actions={<Button type="button" variant="outline" disabled={busy} onClick={() => void enable()}>{busy && <Loader />}Use full articles for all catalog sources</Button>}>
    <details open={open} onToggle={event => { const expanded = event.currentTarget.open; setOpen(expanded); if (expanded && !settings && !busy) void load(); }}>
      <summary>Default permission basis</summary>
      {settings && <div className="full-article-default-form"><label className="form-field">Default permission basis<Textarea aria-label="Default permission basis" rows={4} maxLength={500} value={note} disabled={busy} onChange={event => setNote(event.target.value)} /></label><p className="settings-help">Applies to sources with no permission basis of their own.</p><div className="full-article-actions">{conflict && <Button type="button" variant="outline" disabled={busy} onClick={() => void load()}>Reload saved default</Button>}<Button type="button" disabled={busy || conflict || !note.trim() || note.trim() === settings.permission_note} onClick={() => void save()}>Save default</Button></div></div>}
      {!settings && !busy && <Button type="button" variant="outline" onClick={() => void load()}>Load default</Button>}
    </details>
    {results && <ul className="full-article-results" aria-label="Full article source results">{results.map(value => <li key={value.source_id}><strong>{value.name}</strong><span>{value.status === "enabled" ? "Full articles on" : value.status === "unchanged" ? "Already on" : `Could not update${value.error ? `: ${value.error}` : "."}`}</span></li>)}</ul>}
    {notice && <p role="status" className="settings-help">{notice}</p>}
    {error && <p role="alert" className="voice-form-error">{error}<ReportProblemButton fromError /></p>}
  </PageSection>;
}
