import { useEffect, useRef, useState } from "react";
import { Check } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { PageSection } from "@/components/page-header";
import { ReportProblemButton } from "@/components/listener-reporter";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, cachedBufferedAudio, type VoiceCatalog } from "@/lib/api";
import { ApiError } from "@/lib/http";
import { sponsorAudioPath, sponsorSpotsAPI, type SponsorLimits, type SponsorSpot, type SponsorSpotUpdate } from "@/lib/advertising-api";
import "@/components/sponsor-spots-settings.css";

const message = (error: unknown) => error instanceof Error ? error.message : "The sponsor spot could not be saved.";
const localDate = (value: string) => {
  const date = new Date(value);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
};
const displayDate = (value: string) => new Date(value).toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
type Draft = { sponsor: string; script: string; voice: string; starts: string; ends: string; cap: string; enabled: boolean };
const draftOf = (spot: SponsorSpot): Draft => ({ sponsor: spot.sponsor, script: spot.script, voice: spot.voice, starts: localDate(spot.starts_at), ends: spot.ends_at ? localDate(spot.ends_at) : "", cap: String(spot.daily_cap), enabled: spot.enabled });
const newDraft = (limits: SponsorLimits, voice: string): Draft => ({ sponsor: "", script: "", voice, starts: localDate(new Date().toISOString()), ends: "", cap: String(limits.default_daily_cap), enabled: false });
const statusOf = (spot: SponsorSpot, now: number) => !spot.recording_current ? "Needs recording" : !spot.enabled ? "Off" : spot.ends_at && Date.parse(spot.ends_at) <= now ? "Ended" : Date.parse(spot.starts_at) > now ? "Scheduled" : "Active";

export function SponsorSpots({ readOnly, onActiveCount }: { readOnly: boolean; onActiveCount: (count: number | null) => void }) {
  const [spots, setSpots] = useState<SponsorSpot[]>([]), [limits, setLimits] = useState<SponsorLimits | null>(null), [catalog, setCatalog] = useState<VoiceCatalog | null>(null);
  const [now, setNow] = useState(Date.now());
  const [selected, setSelected] = useState<SponsorSpot | null>(null), [draft, setDraft] = useState<Draft | null>(null), [retry, setRetry] = useState(0);
  const [loading, setLoading] = useState(true), [busy, setBusy] = useState(false), [recording, setRecording] = useState(false), [conflict, setConflict] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [preview, setPreview] = useState<string | null>(null);
  const mutation = useRef<AbortController | null>(null), audio = useRef<HTMLAudioElement | null>(null);
  useEffect(() => () => mutation.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); onActiveCount(null);
    void Promise.all([sponsorSpotsAPI.list(controller.signal), api.voices(controller.signal)]).then(([response, voices]) => {
      if (controller.signal.aborted) return;
      setSpots(response.spots); setLimits(response.limits); setCatalog(voices); setError(""); setConflict(false);
      setSelected(null); setDraft(newDraft(response.limits, voices.voices[0]?.id || ""));
    }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [retry, onActiveCount]);
  useEffect(() => { const timer = window.setInterval(() => setNow(Date.now()), 60_000); return () => window.clearInterval(timer); }, []);
  useEffect(() => { if (!loading) onActiveCount(spots.filter(spot => statusOf(spot, now) === "Active").length); }, [spots, now, loading, onActiveCount]);
  useEffect(() => {
    setPreview(null);
    if (!selected?.recording) return;
    const controller = new AbortController(); let objectURL: string | null = null;
    void cachedBufferedAudio(sponsorAudioPath(selected), controller.signal).then(result => {
      if (!result || controller.signal.aborted) return;
      objectURL = URL.createObjectURL(result.bytes); setPreview(objectURL);
    }).catch(() => { /* Preview errors leave the saved recording available for a retry. */ });
    return () => { controller.abort(); audio.current?.pause(); if (objectURL) URL.revokeObjectURL(objectURL); };
  }, [selected?.id, selected?.recording?.audio_key]);
  const update = (patch: Partial<Draft>) => { setDraft(old => old && { ...old, ...patch, ...((patch.script !== undefined && patch.script !== old.script || patch.voice !== undefined && patch.voice !== old.voice) ? { enabled: false } : {}) }); setError(""); setNotice(""); };
  const choose = (spot: SponsorSpot | null) => {
    if (busy || !limits) return;
    setSelected(spot); setDraft(spot ? draftOf(spot) : newDraft(limits, catalog?.voices[0]?.id || "")); setError(""); setNotice(""); setConflict(false);
  };
  const words = draft?.script.trim().split(/\s+/).filter(Boolean).length || 0;
  const cap = Number(draft?.cap), start = Date.parse(draft?.starts || ""), end = draft?.ends ? Date.parse(draft.ends) : null;
  const catalogVoice = !!draft && !!catalog?.voices.some(voice => voice.id === draft.voice);
  const savedVoice = !!selected && !catalog?.voices.some(voice => voice.id === selected.voice);
  const validVoice = catalogVoice || !!selected && draft?.voice === selected.voice;
  const valid = !!draft && !!limits && draft.sponsor.trim().length >= 1 && draft.sponsor.trim().length <= 60 && words >= 1 && words <= limits.max_script_words && draft.script.trim().length <= 1000 && validVoice && Number.isFinite(start) && (end === null || Number.isFinite(end) && end > start) && Number.isSafeInteger(cap) && cap >= 1 && cap <= limits.max_daily_cap;
  const currentDraft = !!selected && selected.recording_current && draft?.script.trim() === selected.script && draft.voice === selected.voice;
  const changedRead = !!selected?.recording && !currentDraft;
  const dirty = !!draft && (!selected || JSON.stringify(draft) !== JSON.stringify(draftOf(selected)));
  const accept = (spot: SponsorSpot) => {
    const old = spots.find(value => value.id === spot.id);
    const next = { ...spot, report: spot.report ?? old?.report };
    setSpots(values => values.some(value => value.id === next.id) ? values.map(value => value.id === next.id ? next : value) : [next, ...values]);
    setSelected(next); setDraft(draftOf(next)); setConflict(false);
    return next;
  };
  const persist = async (shouldRecord: boolean) => {
    if (!valid || !draft || readOnly || busy || conflict || shouldRecord && !catalogVoice) return;
    const controller = new AbortController(); mutation.current = controller; setBusy(true); setRecording(shouldRecord); setError(""); setNotice("");
    const body: SponsorSpotUpdate = { sponsor: draft.sponsor.trim(), script: draft.script.trim(), voice: draft.voice, starts_at: new Date(start).toISOString(), ends_at: end === null ? null : new Date(end).toISOString(), daily_cap: cap, enabled: draft.enabled };
    try {
      let spot = selected;
      if (!spot || dirty) {
        spot = spot ? await sponsorSpotsAPI.save(spot.id, spot.revision, body, controller.signal) : await sponsorSpotsAPI.create({ ...body, enabled: false }, controller.signal);
        if (controller.signal.aborted) return;
        accept(spot);
      }
      if (shouldRecord) {
        spot = await sponsorSpotsAPI.record(spot.id, spot.revision, controller.signal);
        if (controller.signal.aborted) return;
        accept(spot);
      }
      setNotice(shouldRecord ? "Sponsor read recorded. Preview it before turning the spot on." : "Sponsor spot saved.");
    } catch (error) {
      if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); }
    } finally { if (!controller.signal.aborted) { setBusy(false); setRecording(false); } }
  };
  return <div className="page-sections sponsor-spots-section"><PageSection title="Sponsor spots" description="Approve a short script, record it in a Rill voice, then turn it on. Spots cannot be skipped.">
    {loading && <p className="admin-loading" role="status"><Loader /> Loading sponsor spots</p>}
    {notice && <p className="voice-saved" role="status"><Check />{notice}</p>}
    {error && <div className="admin-error" role="alert"><p>{error}{conflict && " Your edits are retained. Reload to replace them with the saved spot."}</p>{(conflict || !limits) && <Button type="button" variant="outline" disabled={loading} onClick={() => setRetry(value => value + 1)}>{conflict ? "Reload sponsor spots" : "Retry sponsor spots"}</Button>}<ReportProblemButton fromError /></div>}
    {!loading && limits && <>
      {spots.length === 0 ? <p className="admin-field-hint">No sponsor spots yet.</p> : <ul className="sponsor-spot-list" aria-label="Saved sponsor spots">{spots.map(spot => <li key={spot.id}>
        <div className="sponsor-spot-heading"><strong>{spot.sponsor}</strong><span>{statusOf(spot, now)}</span><Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => choose(spot)} aria-label={`Edit ${spot.sponsor}`}>Edit</Button></div>
        <p>{displayDate(spot.starts_at)} – {spot.ends_at ? displayDate(spot.ends_at) : "No end date"}{spot.recording && ` · ${spot.recording.duration_seconds.toFixed(1)} seconds`}</p>
        <dl className="sponsor-spot-report">{([ ["Plays", spot.report?.plays || 0], ["Completed", spot.report?.completed || 0], ["Listeners", spot.report?.listeners || 0], ["Plays, last 7 days", spot.report?.plays_7d || 0], ["Completed, last 7 days", spot.report?.completed_7d || 0] ] as const).map(([label, count]) => <div key={label}><dt>{label}</dt><dd>{count}</dd></div>)}</dl>
      </li>)}</ul>}
      <div className="sponsor-form-heading"><h3>{selected ? "Edit sponsor spot" : "Create sponsor spot"}</h3>{selected && <Button type="button" variant="ghost" disabled={busy || readOnly} onClick={() => choose(null)}>Create another spot</Button>}</div>
      {draft && <form className="sponsor-spot-form" aria-label="Sponsor spot" onSubmit={event => { event.preventDefault(); void persist(false); }}><fieldset disabled={busy || readOnly} className="admin-disabled-fieldset">
        <div className="admin-field"><label htmlFor="sponsor-name">Sponsor</label><Input id="sponsor-name" value={draft.sponsor} maxLength={60} onChange={event => update({ sponsor: event.target.value })} /></div>
        <div className="admin-field"><label htmlFor="sponsor-script">Script</label><Textarea id="sponsor-script" value={draft.script} maxLength={1000} aria-describedby="sponsor-word-count" onChange={event => update({ script: event.target.value })} /><p className={words > limits.max_script_words ? "admin-field-problem" : "admin-field-hint"} id="sponsor-word-count">{words} / {limits.max_script_words} words · The recorded read must be {limits.max_seconds} seconds or less.</p></div>
        <div className="admin-field"><label htmlFor="sponsor-voice">Voice</label><Select value={draft.voice} disabled={busy || readOnly || !catalog?.voices.length} onValueChange={voice => { if (voice) update({ voice }); }}><SelectTrigger id="sponsor-voice" aria-label="Sponsor voice"><SelectValue placeholder="Choose a voice" /></SelectTrigger><SelectContent>{savedVoice && <SelectItem value={selected.voice}>{selected.voice} (saved voice)</SelectItem>}{catalog?.voices.map(voice => <SelectItem key={voice.id} value={voice.id}>{voice.name}</SelectItem>)}</SelectContent></Select></div>
        <div className="admin-field-pair"><div className="admin-field"><label htmlFor="sponsor-starts">Starts</label><Input type="datetime-local" id="sponsor-starts" value={draft.starts} onChange={event => update({ starts: event.target.value })} /></div><div className="admin-field"><label htmlFor="sponsor-ends">Ends (optional)</label><Input type="datetime-local" id="sponsor-ends" value={draft.ends} onChange={event => update({ ends: event.target.value })} /></div></div>
        {end !== null && !(end > start) && <p className="admin-field-problem">End must be after the start.</p>}
        <div className="admin-field"><label htmlFor="sponsor-daily-limit">Daily limit per listener</label><Input type="number" id="sponsor-daily-limit" value={draft.cap} min={1} max={limits.max_daily_cap} onChange={event => update({ cap: event.target.value })} /></div>
        <label className="ad-switch"><span><strong>Spot on</strong><small>{currentDraft ? "Play during scheduled breaks while its dates are active." : "Record the script before turning this spot on."}</small></span><Switch aria-label="Spot on" checked={draft.enabled} disabled={!currentDraft || busy || readOnly} onCheckedChange={enabled => update({ enabled })} /></label>
        {changedRead && <p className="admin-field-problem">Record again to use these changes.</p>}
        <div className="sponsor-spot-actions"><Button type="submit" disabled={!valid || !dirty || conflict || busy || readOnly}>{busy && !recording && <Loader />}Save spot</Button><Button type="button" variant="outline" disabled={!valid || !catalogVoice || conflict || busy || readOnly || !catalog?.auditions_available} onClick={() => void persist(true)}>{recording && <Loader />}{recording ? "Recording…" : "Record"}</Button></div>
        {savedVoice && draft.voice === selected.voice && <p className="admin-field-hint">This saved voice is no longer available. You can save this spot or choose a current voice to record it again.</p>}
        {!catalog?.auditions_available && <p className="admin-field-hint">Voice recording is unavailable with the current speech provider.</p>}
      </fieldset></form>}
      {selected?.recording && <div className="voice-audition sponsor-preview"><p>{selected.recording.duration_seconds.toFixed(1)} seconds{!currentDraft && " · Previous read"}</p><Button type="button" variant="outline" disabled={!preview || busy} onClick={() => void audio.current?.play().catch(() => setError("The preview could not start. Try Play again."))}>Play preview</Button><audio ref={audio} aria-label="Sponsor read preview" controls src={preview || undefined} preload="metadata" /></div>}
    </>}
  </PageSection></div>;
}
