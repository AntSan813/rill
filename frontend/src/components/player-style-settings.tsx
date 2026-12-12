import { useEffect, useRef, useState } from "react";
import { Check } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { PlayerStylePreview, type PreviewPhase } from "@/components/player-style-preview";
import { stageHosts } from "@/components/player-stage";
import { api, ApiError, type Channel } from "@/lib/api";
import { PLAYER_STYLE_IDS, type PlayerStyle } from "@/lib/models";
import { defaultPlayerStyle, playerStyles } from "@/lib/player-styles";

const message = (error: unknown) => error instanceof Error ? error.message : "The player style could not be saved.";
const shows: [PreviewPhase, string][] = [["playing", "Playing"], ["waiting", "Waiting"], ["caught-up", "Caught up"]];

/** An omitted style means the station has not chosen one, so a save that clears it
 * must clear the copy the shell keeps rather than merge over it. */
const withStyle = (station: Channel): Channel => ({ ...station, player_style: station.player_style ?? null });

/** Studio › Player style: the station's default for every listener who has not chosen their own. */
export function PlayerStyleSettings({ station, onSaved }: { station: Channel; onSaved: (station: Channel) => void }) {
  const { success, showSuccess } = useSaveFeedback();
  const saved = station.player_style ?? defaultPlayerStyle;
  const [choice, setChoice] = useState<PlayerStyle>(saved), [show, setShow] = useState<PreviewPhase>("playing");
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [conflict, setConflict] = useState(false);
  const controller = useRef<AbortController | null>(null);
  useEffect(() => () => controller.current?.abort(), []);
  const dirty = choice !== saved;
  const save = async () => {
    const pending = new AbortController(); controller.current = pending; setBusy(true); setError("");
    try {
      const updated = await api.saveStation(station.id, station.settings_version || 1, { player_style: choice }, pending.signal);
      if (!pending.signal.aborted && await showSuccess(pending.signal) && !pending.signal.aborted) onSaved(withStyle(updated));
    } catch (error) { if (!pending.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!pending.signal.aborted) setBusy(false); }
  };
  const reload = () => void api.channel(station.id).then(value => onSaved(withStyle(value))).catch(error => setError(message(error)));
  return <form className="station-form player-style-form" onSubmit={event => { event.preventDefault(); void save(); }}>
    <div className="player-style-picker">
      <fieldset className="player-style-options" disabled={busy}>
        <legend>Default player style</legend>
        <p>What listeners see while {station.name} plays, unless they choose their own.</p>
        {PLAYER_STYLE_IDS.map(id => <label key={id} className="player-style-option">
          <input type="radio" name="station-player-style" value={id} checked={choice === id} onChange={() => setChoice(id)} />
          <span><strong>{playerStyles[id].name}{id === defaultPlayerStyle && <>{" "}<em className="default-tag">Default</em></>}</strong><small>{playerStyles[id].line}</small></span>
        </label>)}
      </fieldset>
      <section className="player-style-live" aria-label="Live preview">
        <div className="player-style-live-head">
          <span><Check aria-hidden="true" />Live preview with sample content</span>
          <div className="player-style-show" role="group" aria-label="Preview state">{shows.map(([value, label]) => <button key={value} type="button" aria-pressed={show === value} onClick={() => setShow(value)}>{label}</button>)}</div>
        </div>
        <div className="player-style-frame">
          <PlayerStylePreview style={choice} phase={show} hosts={stageHosts(station.hosts)} />
          <p className="player-style-sample"><span>{stageHosts(station.hosts).join(" & ")}</span>A sample story, for layout only</p>
        </div>
      </section>
    </div>
    <StationFormActions success={success} error={error} status={busy ? "Saving player style…" : dirty ? "Unsaved changes" : "All changes saved."}>
      {conflict && <Button type="button" variant="outline" disabled={busy} onClick={reload}>Reload station</Button>}
      <Button type="button" variant="ghost" disabled={busy || !dirty} onClick={() => { setChoice(saved); setError(""); }}>Cancel</Button>
      <Button disabled={!dirty || busy || conflict}>{busy && <Loader />}Save style</Button>
    </StationFormActions>
  </form>;
}
