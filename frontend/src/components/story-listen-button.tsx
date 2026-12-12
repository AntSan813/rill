import { Clock } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { PlayPauseIcon } from "@/components/play-pause-icon";

export function StoryListenButton({ aired, onAir, playing, busy, labelled = false, describedBy, onListen, onToggle }: {
  aired: boolean;
  onAir: boolean;
  playing: boolean;
  busy: boolean;
  labelled?: boolean;
  describedBy?: string;
  onListen: () => void;
  onToggle: () => void;
}) {
  const label = !aired ? "Not aired yet" : onAir ? playing ? "Pause story" : "Resume story" : "Listen";
  const content = <>{!aired ? <Clock /> : <PlayPauseIcon playing={busy || onAir && playing} />}{labelled && label}</>;
  const props = { "aria-label": label, "aria-describedby": describedBy, "aria-busy": busy, "data-preparing": busy, disabled: busy || !aired, onClick: () => { if (onAir) onToggle(); else onListen(); } };
  return labelled ? <Button className="story-listen-action" {...props}>{content}</Button> : <button className="library-play" {...props}>{content}</button>;
}
