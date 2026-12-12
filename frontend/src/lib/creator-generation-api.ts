import { request } from "@/lib/http";
import type { DraftGenerationJob, DraftGenerationRequest } from "@/lib/models";

const path = (station: string) => `/v1/channels/${encodeURIComponent(station)}/draft-generations`;
export const creatorGenerationAPI = {
  jobs: (station: string, signal?: AbortSignal) => request<DraftGenerationJob[]>(path(station), { signal }),
  generate: (station: string, value: DraftGenerationRequest, signal?: AbortSignal) => request<DraftGenerationJob>(path(station), { method: "POST", body: JSON.stringify(value), signal }),
  job: (station: string, id: string, signal?: AbortSignal) => request<DraftGenerationJob>(`${path(station)}/${encodeURIComponent(id)}`, { signal }),
};
