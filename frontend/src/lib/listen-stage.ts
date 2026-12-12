import type { Player } from "../hooks/use-player";
import type { StagePhase } from "./voice-renderers";

// These are reading windows, independent of the cue or spoken segue's length.
export const nextStoryLead = 2.5;
export const nextStoryHold = 1.5;

// Recorded positions use media seconds; reading and motion windows use real time.
function stageTime(player: Player) {
  const rate = player.recorded ? player.rate : 1, position = player.position();
  return { elapsed: position / rate, remaining: (player.duration - position) / rate };
}

export function nextStoryCard(player: Player) {
  if (!player.station || player.adBreak) return null;
  const time = stageTime(player);
  if (player.boundary && (player.transition || player.phase === "preparing" || player.phase === "playing" && time.elapsed < nextStoryHold)) return player.boundary.to;
  if (player.entry && player.nextEdition && player.phase === "preparing") return player.nextEntry;
  if (player.phase === "playing" && player.audible && player.nextEntry && player.duration > 0 && time.remaining <= nextStoryLead) return player.nextEntry;
  return null;
}

export function stageHandoff(player: Player, gentle: number) {
  if (!player.station || player.adBreak) return null;
  if (player.boundary && player.transition) {
    const gap = player.boundaryPosition();
    return { phase: "gap", merge: 1, progress: gap.duration > 0 ? Math.min(1, gap.seconds / gap.duration) : 0 };
  }
  if (player.phase === "preparing" && (player.boundary || player.nextEdition && player.nextEntry)) return { phase: "gap", merge: 0, progress: 0 };
  const time = stageTime(player);
  if (player.boundary && player.phase === "playing" && time.elapsed < gentle) return { phase: "starting", merge: 1 - time.elapsed / gentle, progress: 1 };
  const remaining = time.remaining;
  if (player.nextEntry && player.phase === "playing" && player.audible && remaining <= gentle) return { phase: "ending", merge: 1 - Math.max(0, remaining) / gentle, progress: 0 };
  return null;
}

/** The player's state in a few words, shared by the Listen stage and the mini player. */
export function listeningStatus(player: Player): string {
  if (player.adBreak) return player.adBreak.kind === "sponsor" ? `Advertisement · ${player.adBreak.sponsor}` : player.adBreak.label;
  if (player.transition) return "Up next";
  if (player.phase === "preparing") return player.nextEdition ? "Getting the next story ready" : "Getting the story ready";
  if (player.phase === "playing") return player.audible ? "Now playing" : "Loading audio";
  if (player.phase === "waiting") return player.waitState === "caught_up" ? "Caught up" : "Listening for new stories";
  if (player.phase === "blocked") return "Recording unavailable";
  if (player.phase === "paused") return "Paused";
  return "";
}

/** The stage's phase from the player: Pause freezes, preparation waits, caught up rests. */
export function listenStagePhase(player: Player, preparing: boolean, caughtUp: boolean): StagePhase {
  const live = player.phase === "playing" && player.audible;
  if (caughtUp) return "caught-up";
  // A transition between stories plays inside the stage handoff.
  if (player.transition && !player.adBreak) return "playing";
  if (preparing && !live) return "waiting";
  if (player.adBreak) return "idle";
  // Ready successors still pass through read/loading steps. Hold the finished
  // story's picture until the transition/next recording starts, without a wait.
  if (player.phase === "preparing" && (player.boundary || player.nextEdition && player.nextEntry)) return "paused";
  if (player.phase === "playing") return "playing";
  if (player.phase === "paused") return player.entry ? "paused" : "idle";
  if (player.phase === "waiting") return "waiting";
  return "idle";
}
