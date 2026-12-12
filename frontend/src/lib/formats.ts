import type { StationFormat } from "@/lib/models";

export const formats: Record<StationFormat, { label: string; help: string; oneVoice: boolean }> = {
  two_host: { label: "Conversation", help: "Both hosts talk the story through.", oneVoice: false },
  solo_reporter: { label: "Explainer", help: "One narrator: what happened, why it matters, what's unknown.", oneVoice: true },
  quick_take: { label: "Quick take", help: "One narrator, under about 75 seconds. Used for light or thinly sourced items.", oneVoice: true },
  host_critique: { label: "Host and critique", help: "The second host examines the explanation and its limits.", oneVoice: false },
};

export const formatChoices = Object.entries(formats) as [StationFormat, typeof formats[StationFormat]][];
export const formatLabel = (value: string) => formats[value as StationFormat]?.label || "Not recorded";
