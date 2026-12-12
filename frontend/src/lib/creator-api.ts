import { request } from "@/lib/http";
import type { CreatorContent, CreatorDraft, CreatorPublication, Publication, PublishDraft } from "@/lib/models";

const stationPath = (station: string) => `/v1/channels/${encodeURIComponent(station)}`;
export const creatorAPI = {
  drafts: (station: string, signal?: AbortSignal) => request<CreatorDraft[]>(`${stationPath(station)}/drafts`, { signal }),
  draft: (station: string, id: string, signal?: AbortSignal) => request<CreatorDraft>(`${stationPath(station)}/drafts/${encodeURIComponent(id)}`, { signal }),
  create: (station: string, fromSegment?: string, signal?: AbortSignal) => request<CreatorDraft>(`${stationPath(station)}/drafts`, { method: "POST", body: JSON.stringify(fromSegment ? { from_segment_id: fromSegment } : {}), signal }),
  save: (station: string, id: string, revision: number, content: CreatorContent, signal?: AbortSignal) => request<CreatorDraft>(`${stationPath(station)}/drafts/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify({ revision, content }), signal }),
  publish: (station: string, id: string, value: PublishDraft, signal?: AbortSignal) => request<CreatorPublication>(`${stationPath(station)}/drafts/${encodeURIComponent(id)}/publish`, { method: "POST", body: JSON.stringify(value), signal }),
  publications: (station: string, signal?: AbortSignal) => request<Publication[]>(`${stationPath(station)}/publications`, { signal }),
  publication: (station: string, id: string, signal?: AbortSignal) => request<CreatorPublication>(`${stationPath(station)}/publications/${encodeURIComponent(id)}`, { signal }),
  withdraw: (station: string, id: string, signal?: AbortSignal) => request<Publication>(`${stationPath(station)}/publications/${encodeURIComponent(id)}/withdraw`, { method: "POST", body: "{}", signal }),
};
