import { useEffect, useRef, useState } from "react";
import { Info, Play, Stop } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { TRANSITION_SOUND_IDS, type TransitionSound, type TransitionStyle } from "@/lib/models";
import { playStoryTransition, type StoryTransition } from "@/lib/story-transition";
import { transitionSounds } from "@/lib/transition-sounds";
import "./transition-sound-picker.css";

export function TransitionSoundPicker({ choice, onChange, volume, disabled = false, followStation = false, name, legend, description }: {
  choice: TransitionStyle; onChange: (sound: TransitionStyle) => void; volume: number; disabled?: boolean; followStation?: boolean;
  name: string; legend: string; description: string;
}) {
  const active = useRef<StoryTransition | null>(null), sequence = useRef(0);
  const [playing, setPlaying] = useState<TransitionSound | null>(null), [status, setStatus] = useState("");
  const cancel = () => { active.current?.cancel(); active.current = null; };
  useEffect(() => { cancel(); setPlaying(null); setStatus(""); }, [choice]);
  useEffect(() => { active.current?.setVolume(volume); }, [volume]);
  useEffect(() => cancel, []);
  const preview = (sound: TransitionSound) => {
    cancel();
    if (playing === sound) { setPlaying(null); setStatus(""); return; }
    setPlaying(null);
    if (sound === "host") { setStatus("The hosts speak a short line between stories. If it isn't ready, the station's sound plays."); return; }
    const pending = playStoryTransition(new Audio(), sequence.current++, volume, sound);
    active.current = pending; setPlaying(sound); setStatus(`Previewing ${transitionSounds[sound].name}.`);
    void pending.finished.then(result => {
      if (active.current !== pending) return;
      active.current = null; setPlaying(null);
      setStatus(result === "failed" ? "The preview could not play. Try again." : "");
    });
  };
  const options: TransitionStyle[] = followStation ? ["station", ...TRANSITION_SOUND_IDS] : [...TRANSITION_SOUND_IDS];
  return <fieldset className="transition-sound-picker" disabled={disabled}>
    <legend>{legend}</legend>
    <p>{description}</p>
    <div className="transition-sound-options">{options.map(sound => <div key={sound} className="transition-sound-option" data-sound={sound}>
      <label><input type="radio" name={name} value={sound} checked={choice === sound} onChange={() => onChange(sound)} /><span><strong>{sound === "station" ? "Each station's default" : transitionSounds[sound].name}</strong><small>{sound === "station" ? "Follow the station's choice." : transitionSounds[sound].line}</small></span></label>
      {sound !== "station" && <Button type="button" variant="ghost" size="sm" aria-label={`${playing === sound ? "Stop preview" : "Preview"}: ${transitionSounds[sound].name}`} onClick={() => preview(sound)}>{sound === "host" ? <Info aria-hidden="true" /> : playing === sound ? <Stop aria-hidden="true" /> : <Play aria-hidden="true" />}<span>{playing === sound ? "Stop" : "Preview"}</span></Button>}
    </div>)}</div>
    <p className="transition-preview-status" role="status">{status}</p>
  </fieldset>;
}
