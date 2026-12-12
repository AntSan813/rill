import { useEffect, useRef, useState } from "react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { TransitionSoundPicker } from "@/components/transition-sound-picker";
import { api, ApiError, type Channel } from "@/lib/api";
import type { TransitionSound } from "@/lib/models";
import { defaultTransitionSound } from "@/lib/transition-sounds";

const message = (error: unknown) => error instanceof Error ? error.message : "The transition sound could not be saved.";
const withSound = (station: Channel): Channel => ({ ...station, transition_sound: station.transition_sound ?? null });

export function TransitionSoundSettings({ station, onSaved, volume }: { station: Channel; onSaved: (station: Channel) => void; volume: number }) {
  const { success, showSuccess } = useSaveFeedback();
  const saved = station.transition_sound ?? defaultTransitionSound;
  const [choice, setChoice] = useState<TransitionSound>(saved);
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [conflict, setConflict] = useState(false);
  const controller = useRef<AbortController | null>(null);
  useEffect(() => () => controller.current?.abort(), []);
  const dirty = choice !== saved;
  const save = async () => {
    const pending = new AbortController(); controller.current = pending; setBusy(true); setError("");
    try {
      const updated = await api.saveStation(station.id, station.settings_version || 1, { transition_sound: choice }, pending.signal);
      if (!pending.signal.aborted && await showSuccess(pending.signal) && !pending.signal.aborted) onSaved(withSound(updated));
    } catch (error) { if (!pending.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!pending.signal.aborted) setBusy(false); }
  };
  const reload = () => void api.channel(station.id).then(value => onSaved(withSound(value))).catch(error => setError(message(error)));
  return <form className="station-form" onSubmit={event => { event.preventDefault(); void save(); }}>
    <TransitionSoundPicker choice={choice} onChange={value => setChoice(value as TransitionSound)} volume={volume} disabled={busy} name="station-transition-sound" legend="Default transition sound" description={`What listeners hear between stories on ${station.name}, unless they choose their own.`} />
    <StationFormActions success={success} error={error} status={busy ? "Saving transition sound…" : dirty ? "Unsaved changes" : "All changes saved."}>
      {conflict && <Button type="button" variant="outline" disabled={busy} onClick={reload}>Reload station</Button>}
      <Button type="button" variant="ghost" disabled={busy || !dirty} onClick={() => { setChoice(saved); setError(""); }}>Cancel</Button>
      <Button disabled={!dirty || busy || conflict}>{busy && <Loader />}Save sound</Button>
    </StationFormActions>
  </form>;
}
