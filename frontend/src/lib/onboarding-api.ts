import { listenerID, request } from "@/lib/http";
import type { Host, Topic } from "@/lib/models";

export type OnboardingFlow = "listening" | "creation";
export type OnboardingStatus = "not_started" | "in_progress" | "dismissed" | "completed";
export type ListeningChoices = { topic_ids: string[]; station_id: string };
export type CreationChoices = {
  purpose: string; name: string; visibility: "private" | "community";
  source_mode: "original_only" | "catalog"; source_ids: string[]; topic_ids: string[];
  hosts: Host[]; station_id: string; draft_id: string;
};
export type OnboardingProgress<T> = {
  revision: number; status: OnboardingStatus; step: number; choices: T;
  started_at?: string; dismissed_at?: string; completed_at?: string;
};
export type StarterStation = {
  id: string; name: string; description: string; topic_ids: string[]; matched_topic_ids: string[];
};
export type Onboarding = {
  listening: OnboardingProgress<ListeningChoices>;
  creation: OnboardingProgress<CreationChoices>;
  topics: Topic[]; stations: StarterStation[]; can_create: boolean;
};
export type OnboardingChange = {
  action: "start" | "save" | "dismiss" | "resume" | "complete";
  step?: number; listening?: ListeningChoices; creation?: CreationChoices;
};
const path = () => `/v1/listeners/${encodeURIComponent(listenerID())}/onboarding`;
const checked = (value: Onboarding) => {
  if (!value?.listening?.choices || !value?.creation?.choices ||
    !Array.isArray(value.topics) || !Array.isArray(value.stations) ||
    !Number.isInteger(value.listening.revision) || !Number.isInteger(value.creation.revision)) {
    throw new Error("Your saved setup could not be loaded. Please try again.");
  }
  return value;
};
export const onboardingAPI = {
  read: (signal: AbortSignal, accountGeneration: number) => request<Onboarding>(path(), { signal, accountGeneration }).then(checked),
  change: (flow: OnboardingFlow, revision: number, value: OnboardingChange, signal: AbortSignal, accountGeneration: number) =>
    request<Onboarding>(`${path()}/${flow}`, { method: "POST", body: JSON.stringify({ revision, ...value }), signal, accountGeneration }).then(checked),
};
