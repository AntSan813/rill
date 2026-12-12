import type { PreparationStatus } from "@/lib/finite-api";
import { workflowRejected, workflowWaiting } from "@/lib/workflows";

/** What the Up next list and waiting screen say from the selection's saved
 * readiness and safe preparation status. */
export type Readiness = { script_ready: boolean; audio_ready: boolean; preparation?: PreparationStatus };
export type UpNextState = "ready" | "recording" | "writing" | "reviewing" | "waiting" | "unavailable";

export const upNextLabel: Record<UpNextState, string> = { ready: "Ready", recording: "Being recorded", writing: "Being written", reviewing: "Checking facts", waiting: "Waiting", unavailable: "Unavailable" };

/** A story is ready when it can play now: with its recording, or from its script
 * alone when this station speaks with the device's voices. */
export function upNextState(story: Readiness, recordingsRequired: boolean): UpNextState {
  if (story.script_ready && (story.audio_ready || !recordingsRequired)) return "ready";
  if (workflowRejected(story.preparation?.state, story.preparation?.code)) return "unavailable";
  if (workflowWaiting(story.preparation?.state)) return "waiting";
  if (["review", "review_revision"].includes(story.preparation?.stage || "")) return "reviewing";
  if (!story.script_ready) return "writing";
  return "recording";
}

export type PreparationStep = { label: "Writing" | "Checking facts" | "Recording"; state: "done" | "now" | "later" };

/** Saved workflow stages describe progress before the script is published.
 * Older servers/stages fall back to script/audio readiness. */
export function preparationSteps(story: Readiness, recordingsRequired: boolean): PreparationStep[] {
  const state = upNextState(story, recordingsRequired);
  if (state === "unavailable") return [];
  const labels: PreparationStep["label"][] = recordingsRequired ? ["Writing", "Checking facts", "Recording"] : ["Writing", "Checking facts"];
  const stage = story.preparation?.stage;
  const position = stage === "draft" || stage === "cut" ? 0
    : stage === "review" || stage === "revision" || stage === "review_revision" ? 1
    : stage === "recording" ? 2 : story.script_ready ? 2 : 0;
  const reached = state === "ready" ? labels.length : Math.min(position, labels.length - 1);
  return labels.map((label, index) => ({ label, state: index < reached ? "done" : index === reached ? "now" : "later" }));
}

export type StoryAge = { older?: boolean; first_eligible_at?: string };
const earlierLabelWindowMillis = 48 * 60 * 60 * 1000; // Under two days, a relative label is clearer than a weekday.

/** The server decides whether coverage is older; a missing flag stays unlabeled. */
export function olderStoryLabel(story: StoryAge, now = Date.now(), locale?: string): string | null {
  if (!story.older) return null;
  const eligible = Date.parse(story.first_eligible_at || "");
  if (!Number.isFinite(eligible)) return null;
  return now - eligible < earlierLabelWindowMillis ? "From earlier" : `From ${new Date(eligible).toLocaleDateString(locale, { weekday: "long" })}`;
}

type NextStory = ({ segment: { title: string; story_id: string }; audioReady?: boolean; preparationError?: unknown; coverage?: { first_eligible_at: string }; item?: { coverage?: { first_eligible_at: string } } } | { title: string; story_id: string } & Readiness) & StoryAge;

/** The waiting screen's view of the next story, whether it is already prepared or
 * still only the selection's choice. */
export function waitingStory(next: NextStory) {
  return "segment" in next
    ? { title: next.segment.title, storyID: next.segment.story_id, older: next.older, first_eligible_at: (next.coverage || next.item?.coverage)?.first_eligible_at, readiness: { script_ready: true, audio_ready: !!next.audioReady && !next.preparationError } }
    : { title: next.title, storyID: next.story_id, older: next.older, first_eligible_at: next.first_eligible_at, readiness: { script_ready: next.script_ready, audio_ready: next.audio_ready, ...(next.preparation ? { preparation: next.preparation } : {}) } };
}
