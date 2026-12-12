import { useEffect, useRef, useState } from "react";
import { Check, Headphones, SlidersHorizontal, X } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { api, ApiError, audioURL, type Channel, type HostVoice, type VoiceAudition, type VoiceCatalog } from "@/lib/api";

const choices = (channel: Channel): HostVoice[] => channel.hosts.map(({ id, name, role, personality, voice, delivery }) => ({ id, name, role, personality, voice, delivery: delivery || "" }));
const errorMessage = (error: unknown) => error instanceof Error ? error.message : "The voice settings could not be saved.";

export function VoiceSettings({ channel, onSaved, isPlaying, onPreviewStart }: {
  channel: Channel;
  onSaved: (channel: Channel) => void;
  isPlaying: boolean;
  onPreviewStart: () => void;
}) {
  const { success, showSuccess } = useSaveFeedback();
  const [catalog, setCatalog] = useState<VoiceCatalog | null>(null);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(() => choices(channel));
  const [version, setVersion] = useState(channel.settings_version || 1);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");
  const [conflict, setConflict] = useState(false);
  const [busyPreview, setBusyPreview] = useState<string | null>(null);
  const [preview, setPreview] = useState<(VoiceAudition & { label: string }) | null>(null);
  const [previewHint, setPreviewHint] = useState("");
  const audio = useRef<HTMLAudioElement | null>(null);
  const previewController = useRef<AbortController | null>(null);
  const saveController = useRef<AbortController | null>(null);
  const previewRun = useRef(0);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    const controller = new AbortController();
    void api.voices(controller.signal).then(setCatalog).catch(() => {
      if (!controller.signal.aborted) setCatalog(null);
    });
    return () => {
      mounted.current = false;
      controller.abort();
      previewController.current?.abort();
      saveController.current?.abort();
      previewRun.current++;
      audio.current?.pause();
    };
  }, [channel.id]);

  useEffect(() => {
    if (isPlaying) {
      previewRun.current++;
      previewController.current?.abort();
      audio.current?.pause();
      setBusyPreview(null);
    }
  }, [isPlaying]);

  useEffect(() => {
    if (!preview) return;
    const run = previewRun.current;
    const failed = () => {
      if (mounted.current && previewRun.current === run) setPreviewHint("Your sample is ready. Press play to listen.");
    };
    const element = audio.current;
    element?.addEventListener("error", failed);
    void element?.play().catch(failed);
    return () => element?.removeEventListener("error", failed);
  }, [preview]);

  const stopPreview = () => {
    previewRun.current++;
    previewController.current?.abort();
    audio.current?.pause();
    setBusyPreview(null);
  };
  const begin = () => {
    setDraft(choices(channel));
    setVersion(channel.settings_version || 1);
    setError(""); setSaved(""); setConflict(false); setEditing(true);
  };
  const change = (id: string, values: Partial<HostVoice>) => {
    stopPreview(); setPreview(null); setPreviewHint("");
    setDraft((old) => old.map((host) => host.id === id ? { ...host, ...values } : host));
    setError("");
  };
  const available = (host: HostVoice) => !!host.voice.trim() && (catalog?.voices.length ? catalog.voices.some(voice => voice.id === host.voice) : channel.hosts.some(saved => saved.id === host.id && saved.voice === host.voice));
  const audition = async (hosts: HostVoice[], label: string) => {
    stopPreview(); setPreview(null); setPreviewHint(""); setError("");
    onPreviewStart();
    const run = previewRun.current;
    const controller = new AbortController();
    previewController.current = controller;
    setBusyPreview(label);
    try {
      const value = await api.audition(channel.id, hosts, controller.signal);
      if (mounted.current && run === previewRun.current && !controller.signal.aborted) setPreview({ ...value, label });
    } catch (error) {
      if (mounted.current && run === previewRun.current && !controller.signal.aborted) setError(errorMessage(error));
    } finally {
      if (mounted.current && run === previewRun.current) setBusyPreview(null);
    }
  };
  const save = async () => {
    stopPreview(); setPreview(null); setError(""); setSaving(true);
    const controller = new AbortController();
    saveController.current = controller;
    try {
      const updated = await api.saveHosts(channel.id, version, draft, controller.signal);
      if (!mounted.current || controller.signal.aborted) return;
      if (!await showSuccess(controller.signal)) return;
      if (!mounted.current || controller.signal.aborted) return;
      onSaved(updated);
      setEditing(false);
      setSaved("Hosts saved for future stories.");
    } catch (error) {
      if (mounted.current && !controller.signal.aborted) {
        setError(errorMessage(error));
        setConflict(error instanceof ApiError && error.status === 409);
      }
    } finally { if (mounted.current) setSaving(false); }
  };
  const reload = async () => {
    setSaving(true);
    try {
      const updated = (await api.channels()).find((item) => item.id === channel.id);
      if (!updated || !mounted.current) return;
      onSaved(updated); setDraft(choices(updated)); setVersion(updated.settings_version || 1);
      setConflict(false); setError("");
    } catch (error) { if (mounted.current) setError(errorMessage(error)); }
    finally { if (mounted.current) setSaving(false); }
  };

  return <section className="station-voices" aria-label="Station voices">
    <SectionHeading title="Hosts" description={saved && <span className="voice-saved" role="status"><Check />{saved}</span>} actions={!editing && <Button variant="outline" onClick={begin}><SlidersHorizontal /> Edit hosts</Button>} />
    {editing ? <form className="station-form voice-editor" onSubmit={(event) => { event.preventDefault(); void save(); }}>
      <div className="voice-editor-grid">
        {channel.hosts.map((host) => {
          const value = draft.find((item) => item.id === host.id)!;
          return <article className="voice-editor-host" key={host.id}>
            <div className="voice-host-heading"><span className="voice-monogram">{host.name.slice(0, 1)}</span><div><h3>{host.name}<small>{host.role}</small></h3><p>{host.personality.split(/(?<=[.!?])\s/)[0]}</p></div></div>
            <div className="form-field"><label htmlFor={`${host.id}-name`}>Name</label>
            <Input id={`${host.id}-name`} aria-label={`${host.name} name`} required maxLength={60} value={value.name || ""} disabled={saving} onChange={event=>change(host.id,{name:event.target.value})}/>
            </div><div className="form-field"><label htmlFor={`${host.id}-role`}>Role</label>
            <Input id={`${host.id}-role`} aria-label={`${host.name} role`} required maxLength={60} value={value.role || ""} disabled={saving} onChange={event=>change(host.id,{role:event.target.value})}/>
            </div><div className="form-field"><label htmlFor={`${host.id}-personality`}>Personality</label>
            <Textarea id={`${host.id}-personality`} aria-label={`${host.name} personality`} required maxLength={1000} value={value.personality || ""} disabled={saving} onChange={event=>change(host.id,{personality:event.target.value})} placeholder="What does this host notice, question or explain?"/>
            </div><div className="form-field"><label htmlFor={`${host.id}-voice`}>Voice</label>
            <Select value={catalog?.voices.length && !available(value) ? "" : value.voice} disabled={saving || !catalog?.voices.length} onValueChange={(voice) => change(host.id, { voice })}>
              <SelectTrigger id={`${host.id}-voice`} aria-label={`${host.name} voice`} aria-describedby={!catalog?.voices.length ? `${host.id}-voice-help` : undefined}><SelectValue placeholder="Choose a voice" /></SelectTrigger>
              <SelectContent>{catalog?.voices.length ? catalog.voices.map((voice) => <SelectItem value={voice.id} key={voice.id}>{voice.name}{voice.description && ` · ${voice.description}`}</SelectItem>) : value.voice && <SelectItem value={value.voice}>{value.voice}</SelectItem>}</SelectContent>
            </Select>
            {!catalog?.voices.length && <p className="settings-help" id={`${host.id}-voice-help`}>Voice choices are unavailable right now; your saved voice is kept.</p>}
            </div><div className="form-field"><label htmlFor={`${host.id}-delivery`}>Delivery</label>
            <Textarea id={`${host.id}-delivery`} aria-label={`${host.name} delivery`} value={value.delivery} disabled={saving} maxLength={400} onChange={(event) => change(host.id, { delivery: event.target.value })} placeholder="Describe tone, pace and energy." />
            </div>
            <div className="voice-host-actions"><Button type="button" variant="ghost" disabled={!catalog?.auditions_available || saving || !!busyPreview || !available(value)} onClick={() => void audition([value], host.name)}>{busyPreview === host.name ? <Loader /> : <Headphones />}Preview {host.name}</Button></div>
          </article>;
        })}
      </div>
      <div className="voice-preview-area">
        <div><Button type="button" variant="outline" disabled={!catalog?.auditions_available || saving || !!busyPreview || !draft.every(available) || draft.length !== 2} onClick={() => void audition(draft, "Both hosts")}><Headphones />Hear hosts together</Button>{!catalog?.auditions_available && <span>Voice previews are unavailable right now.</span>}</div>
        {busyPreview && <p role="status" className="voice-preview-loading"><Loader />Preparing {busyPreview === "Both hosts" ? "your hosts" : `${busyPreview}'s voice`}<Button type="button" variant="ghost" onClick={stopPreview}>Cancel</Button></p>}
        {preview && <div className="voice-audition"><div><strong>{preview.label}</strong><span>{preview.description}</span></div><audio ref={audio} aria-label="Voice audition" controls src={audioURL(preview.url)} onPlay={onPreviewStart} preload="metadata" />{previewHint && <p>{previewHint}</p>}</div>}
      </div>
      <StationFormActions success={success} error={error} status={saving ? "Saving hosts…" : undefined}>{conflict && <Button type="button" variant="outline" onClick={() => void reload()} disabled={saving}>Reload settings</Button>}<Button type="button" variant="ghost" disabled={saving} onClick={() => { stopPreview(); setPreview(null); setEditing(false); setError(""); }}><X />Cancel</Button><Button type="submit" disabled={saving || conflict || !draft.every(available) || draft.some(host=>!host.name?.trim()||!host.role?.trim()||!host.personality?.trim())}>{saving && <Loader />}Save hosts</Button></StationFormActions>
    </form> : <div className="host-profiles">
      {channel.hosts.map((host, index) => <article key={host.id} data-host={index}><span>{host.name.slice(0, 1)}</span><div><h3>{host.name}<small>{host.role}</small></h3><p>{host.personality.split(/(?<=[.!?])\s/)[0]}</p><span className="host-voice-name">{catalog?.voices.find((voice) => voice.id === host.voice)?.name || host.voice}</span></div></article>)}
    </div>}
  </section>;
}
