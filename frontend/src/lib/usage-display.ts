import { formatUSD } from "@/lib/money";

export { formatUSD, formatMicroUSD } from "@/lib/money";
export const formatCount = (value: number) => new Intl.NumberFormat("en-US").format(value);
export const estimatedCost = (value: number, unknown: number, attempts: number, format = formatUSD) => attempts > 0 && unknown === attempts ? "Unknown" : `${format(value)}${unknown ? "+" : ""}`;

export type UsageKind = "writing" | "checking" | "voicing" | "other";
export const usageStages: Record<string, { label: string; kind: UsageKind }> = {
  dialogue: { label: "Host dialogue", kind: "writing" },
  creator_dialogue: { label: "Creator dialogue", kind: "writing" },
  editorial_review: { label: "Factual review", kind: "checking" },
  story_judge: { label: "Story judgment", kind: "checking" },
  story_audio: { label: "Story recordings", kind: "voicing" },
  transition_dialogue: { label: "Host segues · Writing", kind: "writing" },
  transition_audio: { label: "Host segues · Voices", kind: "voicing" },
  voice_audition: { label: "Voice previews", kind: "voicing" },
  show_audio: { label: "Assembled shows", kind: "voicing" },
  speech: { label: "Other speech", kind: "voicing" },
  "": { label: "Other work", kind: "other" },
};
export const usageStageLabel = (stage: string) => usageStages[stage]?.label || stage;
export function groupStageAttempts(stages: Record<string, number>): Record<UsageKind, number> {
  const counts = { writing: 0, checking: 0, voicing: 0, other: 0 };
  for (const [stage, attempts] of Object.entries(stages)) counts[usageStages[stage]?.kind || "other"] += attempts;
  return counts;
}
