import { request } from "@/lib/http";
import type { Channel } from "@/lib/models";
export type SetupRequest = { request_id: string; settings_version: number; prompt: string };
export type SetupProposal = { name: string; description: string; brief?: string; source_ids: string[]; topic_ids: string[]; allowed_formats: string[]; preferred_depth: string; explanation: string };
export type SetupSuggestion = SetupRequest & { id: string; station_id: string; status: "running" | "succeeded" | "failed"; proposal?: SetupProposal; writer: { name: string; model: string }; error?: { code: string; message: string }; created_at: string; updated_at: string };
const path = (station: string) => `/v1/channels/${encodeURIComponent(station)}/setup-suggestions`;
export const stationAssistantAPI = {
 list: (station: string, signal?: AbortSignal) => request<SetupSuggestion[]>(path(station), { signal }),
 start: (station: string, value: SetupRequest, signal?: AbortSignal) => request<SetupSuggestion>(path(station), { method: "POST", body: JSON.stringify(value), signal }),
 get: (station: string, id: string, signal?: AbortSignal) => request<SetupSuggestion>(`${path(station)}/${encodeURIComponent(id)}`, { signal }),
 apply: (station: string, id: string, settings_version: number, proposal: SetupProposal, signal?: AbortSignal) => request<Channel>(`${path(station)}/${encodeURIComponent(id)}/apply`, { method: "POST", body: JSON.stringify({ settings_version, proposal }), signal }),
};
