import { useEffect, useRef, useState } from "react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { SectionHeading } from "@/components/page-header";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { api, ApiError, type Channel } from "@/lib/api";
import "./station-brief-settings.css";

const withText = (station: Channel): Channel => ({ ...station, brief: station.brief ?? "", writing_instructions: station.writing_instructions ?? "" });

export function StationBriefSettings({ station, onSaved }: { station: Channel; onSaved: (station: Channel) => void }) {
  const { success, showSuccess } = useSaveFeedback();
  const [brief, setBrief] = useState(station.brief || ""), [instructions, setInstructions] = useState(station.writing_instructions || "");
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [conflict, setConflict] = useState(false);
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);
  const dirty = brief !== (station.brief || "") || instructions !== (station.writing_instructions || "");
  const save = async () => {
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError("");
    try {
      const next = await api.saveStation(station.id, station.settings_version || 1, { brief, writing_instructions: instructions }, controller.signal);
      if (!controller.signal.aborted && await showSuccess(controller.signal) && !controller.signal.aborted) onSaved(withText(next));
    } catch (error) {
      if (!controller.signal.aborted) { setError(error instanceof Error ? error.message : "The station brief could not be saved."); setConflict(error instanceof ApiError && error.status === 409); }
    } finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const reload = async () => {
    const controller = new AbortController(); pending.current?.abort(); pending.current = controller; setBusy(true);
    try { const next = await api.channel(station.id, controller.signal); if (!controller.signal.aborted) onSaved(withText(next)); }
    catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "The station could not be reloaded."); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  return <form className="station-form station-brief-form" aria-label="Station brief and writing instructions" onSubmit={event => { event.preventDefault(); void save(); }}>
    <SectionHeading title="Station brief" />
    <fieldset disabled={busy}>
      <label className="form-field">Station brief<Textarea aria-label="Station brief" aria-describedby="station-brief-help" rows={4} maxLength={1000} value={brief} onChange={event => setBrief(event.target.value)} placeholder="AI research, meaningful product launches and industry policy. Leave out event ticket sales." /></label>
      <p className="settings-help" id="station-brief-help">What this station covers and leaves out. Without a brief, its name, description and topics guide story selection.</p>
      <span className="station-brief-count">{Array.from(brief).length} / 1000 characters</span>
      <label className="form-field">Writing instructions<Textarea aria-label="Writing instructions" aria-describedby="station-writing-help" rows={4} maxLength={1000} value={instructions} onChange={event => setInstructions(event.target.value)} placeholder="Explain the context before the details. Give important stories room for a deep dive; keep minor updates short." /></label>
      <p className="settings-help" id="station-writing-help">Guide length, depth and tone for new scripts. Example: “Explain technical terms in plain language.” Reporting and citations still govern every claim; sparse evidence stays short.</p>
      <span className="station-brief-count">{Array.from(instructions).length} / 1000 characters</span>
    </fieldset>
    <StationFormActions success={success} error={error} status={busy ? "Saving station brief…" : dirty ? "Unsaved changes" : "All changes saved."}>
      {conflict && <Button type="button" variant="outline" disabled={busy} onClick={() => void reload()}>Reload station</Button>}
      <Button type="button" variant="ghost" disabled={busy || !dirty} onClick={() => { setBrief(station.brief || ""); setInstructions(station.writing_instructions || ""); setError(""); }}>Cancel</Button>
      <Button disabled={busy || !dirty || conflict}>{busy && <Loader />}Save brief & instructions</Button>
    </StationFormActions>
  </form>;
}
