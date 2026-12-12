import { Check, Square } from "@phosphor-icons/react";
import { preparationWaitMessage } from "@/lib/production-retry";
import { Button } from "@/components/ui/button";
import { ReportProblemButton } from "@/components/listener-reporter";
import { PlayPauseIcon } from "@/components/play-pause-icon";
import type { Player } from "@/hooks/use-player";
import { stationMessage } from "@/hooks/use-station-listening";
import type { StationSelection } from "@/lib/finite-api";
import { olderStoryLabel, preparationSteps, upNextState, type Readiness, type StoryAge } from "@/lib/up-next";
import "./station-wait.css";

export type WaitingStory = { title: string; readiness?: Readiness } & StoryAge;

/** Every state where no story is playing: what is happening, then what the listener can do. */
export function StationWait({ phase, selection, message, station, next, recordingsRequired, onToggle, onStop }: {
  phase: Player["phase"]; selection: StationSelection | null; message: string;
  /** The station's name, for the caught-up promise. */
  station: string;
  /** The story being prepared, when the selection names it. */
  next?: WaitingStory | null;
  recordingsRequired: boolean;
  onToggle: () => void; onStop: () => void;
}) {
  const paused = phase === "paused";
  const readiness = next?.readiness || selection?.selected;
  const preparation = readiness?.preparation;
  const waitingOnBudgetOrStop = preparation?.state === "waiting" && ["station_budget_exhausted", "shared_budget_exhausted", "owner_budget_exhausted", "allowance_exhausted", "platform_cap", "production_stopped"].includes(preparation.code || "");
  const failed = !paused && !!readiness && upNextState(readiness, recordingsRequired) === "unavailable";
  const preparing = phase === "preparing" && !failed, blocked = phase === "blocked" || phase === "error" || failed || !paused && !preparing && selection?.state === "production_blocked";
  const listening = !paused && !preparing && !blocked;
  const caughtUp = listening && selection?.state === "caught_up";
  const kicker = paused ? "Paused" : preparing ? "Up next" : blocked ? "Needs your attention" : "Listening for new stories";
  const title = paused ? "Listening paused." : preparing ? next?.title || "Your next story" : failed ? "Story unavailable." : blocked ? "Recording unavailable." : caughtUp ? "You're caught up." : selection?.state === "reporting_unavailable" ? "Reporting is unavailable." : selection?.state === "passed_for_now" ? "You've passed for now." : "Checking for your next story.";
  const description = paused ? "Resume when you're ready. The stories you passed remain unheard."
    : preparing ? preparation?.message || preparationWaitMessage
    : failed ? preparation?.message || message
    : blocked && message ? message
    : caughtUp ? `The next new story on ${station} will play on its own. You can leave this open or stop.`
    : selection ? stationMessage(selection) : message;
  const steps = preparing && next?.readiness ? preparationSteps(next.readiness, recordingsRequired) : [];
  const ageLabel = preparing && next ? olderStoryLabel(next) : null;
  return <div className="station-wait" aria-label="Station listening state" aria-live="polite" data-wait={paused ? "paused" : preparing ? "preparing" : blocked ? "blocked" : caughtUp ? "caught-up" : "listening"}>
    <p className="wait-kicker"><i className="wait-light" aria-hidden="true" />{kicker}</p>
    <h2>{title}</h2>
    {ageLabel && <p className="story-age">{ageLabel}</p>}
    {description && <p className="wait-body">{description}</p>}
    {steps.length > 0 && <ol className="wait-steps" aria-label="Preparation steps">
      {steps.map(step => <li key={step.label} data-state={step.state} aria-current={step.state === "now" ? "step" : undefined}>{step.state === "done" ? <Check weight="bold" aria-hidden="true" /> : <i aria-hidden="true" />}{step.label}</li>)}
    </ol>}
    {steps.length > 0 && !blocked && !waitingOnBudgetOrStop && <p className="wait-estimate">Usually about a minute</p>}
    <div className="station-wait-actions">
      <Button variant="secondary" onClick={onToggle}><PlayPauseIcon playing={!paused && !blocked} />{paused ? "Resume listening" : failed ? "Check for ready stories" : blocked ? "Retry recording" : "Pause"}</Button>
      {(blocked || selection?.state === "reporting_unavailable") && <ReportProblemButton fromError />}
      <Button variant="ghost" onClick={onStop}><Square weight="fill" />Stop listening</Button>
    </div>
  </div>;
}
