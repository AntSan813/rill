import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useState } from "react";
import Markdown from "react-markdown";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Loader } from "@/components/loader";
import type { InstructionRevision, RoleDefinition, TextRole } from "@/lib/model-settings-api";

const readableCore = (text: string) => {
  if (text.includes("\n")) return text;
  const sentences = text.split(/(?<=[.!?])\s+(?=[A-Z])/u);
  return sentences.reduce<string[]>((paragraphs, sentence, index) => {
    if (index % 3 === 0) paragraphs.push(sentence); else paragraphs[paragraphs.length - 1] += ` ${sentence}`;
    return paragraphs;
  }, []).join("\n\n");
};

export function OperationInstructions({ role, label, definition, instructions, savedInstructions, history, busy, changed, canSave, error, notice, returnFocus, onClose, onChange, onSave }: {
  role: TextRole | null; label: string; definition?: RoleDefinition; instructions: string; savedInstructions: string; history?: InstructionRevision[];
  busy: boolean; changed: boolean; canSave: boolean; error: string; notice: string; returnFocus: HTMLElement | null;
  onClose: () => void; onChange: (text: string) => void; onSave: () => void;
}) {
  const [full, setFull] = useState(false), [variantID, setVariantID] = useState(""), [reset, setReset] = useState(false);
  useEffect(() => { setFull(false); setVariantID(""); setReset(false); }, [role]);
  const variants = definition?.instruction_variants || [];
  const variant = variants.find(item => item.id === variantID) || variants[0];
  const core = variant?.core_instructions || definition?.core_instructions;
  const exact = !!variant && definition?.additional_instructions_prefix !== undefined && definition?.additional_instructions_suffix !== undefined;
  const fullPrompt = core && exact ? core + (instructions ? definition!.additional_instructions_prefix! + instructions + definition!.additional_instructions_suffix! : "") : "";
  return <Dialog open={!!role} onOpenChange={open => { if (!open) onClose(); }}>
    <DialogContent className="system-prompt-panel" onCloseAutoFocus={event => { event.preventDefault(); returnFocus?.focus(); }}>
      <DialogHeader><DialogTitle>{label} instructions</DialogTitle><DialogDescription>Guide this operation. Changes apply to new work after saving.</DialogDescription></DialogHeader>
      <div className="system-prompt-scroll">
        {variants.length > 1 && <div className="system-prompt-variants" role="group" aria-label="Instruction template">{variants.map(item => <Button key={item.id} type="button" variant={item.id === variant?.id ? "secondary" : "ghost"} size="sm" aria-pressed={item.id === variant?.id} onClick={() => setVariantID(item.id)}>{item.label}</Button>)}</div>}
        <section className="system-prompt-core" aria-label={`${label} core instructions`}><h3>Always applied</h3>{core ? <div className="system-prompt-prose"><Markdown>{readableCore(core)}</Markdown></div> : <p>Core instructions are unavailable. Close this panel and refresh AI settings to load them.</p>}</section>
        <section className="system-prompt-editor"><div className="system-prompt-editor-heading"><label htmlFor="operation-instructions">Your instructions</label><Button type="button" variant="ghost" size="sm" disabled={busy || !instructions} onClick={() => setReset(true)}>Reset to default</Button></div>
          {reset && <div className="system-prompt-confirm" role="group" aria-label="Reset instructions confirmation"><p>Clear your instructions? The core instructions will still apply. Save to keep this reset.</p><div><Button type="button" variant="ghost" size="sm" onClick={() => setReset(false)}>Keep instructions</Button><Button type="button" variant="destructive" size="sm" disabled={busy} onClick={() => { onChange(""); setReset(false); }}>Clear instructions</Button></div></div>}
          <Textarea id="operation-instructions" aria-label={`${label} additional instructions`} maxLength={2000} rows={8} disabled={busy} value={instructions} placeholder="Add guidance, examples or a preferred tone…" onChange={event => onChange(event.target.value)} />
          <div className="system-prompt-editor-meta"><p>Core grounding, citation, safety and output rules still apply.</p><span>{instructions.length.toLocaleString()} / 2,000 characters</span></div>
        </section>
        <section className="system-prompt-full"><Button type="button" variant="outline" aria-expanded={full} aria-controls="operation-full-prompt" onClick={() => setFull(!full)}>Full prompt as sent</Button>
          {full && <div id="operation-full-prompt"><p className="settings-help">{variant?.runtime_note ? `Fixed instruction template plus your additions. ${variant.runtime_note}` : "Exact instruction text for this template and your additions. Story evidence and the output schema are supplied separately for each request."}{changed ? " This preview includes unsaved changes." : ""}</p>{exact ? <pre tabIndex={0} aria-label={`${label} full prompt`}>{fullPrompt}</pre> : <p>Exact prompt preview is unavailable in this response. Close this panel and refresh AI settings.</p>}</div>}
        </section>
        <section className="system-prompt-history" aria-label="Saved instruction changes"><h3>Saved changes</h3><p className="settings-help">Restoring puts a saved version in your editor. Save AI settings to apply it.</p>
          {history?.length ? <ol>{history.map(entry => <li key={entry.revision}><div className="system-prompt-history-heading"><p><time dateTime={entry.at}>{new Date(entry.at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}</time><span>{entry.actor_label || entry.actor_id}</span></p><Button type="button" variant="ghost" size="sm" aria-label={`Restore revision ${entry.revision}`} disabled={busy || entry.additional_instructions === instructions} onClick={() => onChange(entry.additional_instructions)}>Restore</Button></div><p className="system-prompt-history-text">{entry.additional_instructions || "Default — no additional instructions."}</p></li>)}</ol> : <p className="system-prompt-history-empty">No saved instruction changes are available.</p>}
        </section>
      </div>
      <div className="system-prompt-bottom">{error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}{changed && !busy && !canSave && !error && <p className="settings-help">Some model or retry settings need attention. Close this panel to review them.</p>}{notice && <p className="voice-saved" role="status">{notice}</p>}<DialogFooter><span className="system-prompt-save-state">{changed ? "Unsaved changes" : "All changes saved."}</span><Button type="button" variant="ghost" disabled={busy || instructions === savedInstructions} onClick={() => { onChange(savedInstructions); setReset(false); }}>Discard edits</Button><Button type="button" disabled={!canSave} onClick={onSave}>{busy && <Loader />}Save AI settings</Button></DialogFooter></div>
    </DialogContent>
  </Dialog>;
}
