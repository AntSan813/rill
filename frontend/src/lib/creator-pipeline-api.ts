import { request } from "@/lib/http";
import type { CreateStoryDocument, CreatorToken, SaveStoryDocument, StationProgramming, StationProgrammingRequest, StoryDocument } from "@/lib/models";

const stationPath = (station: string) => `/v1/channels/${encodeURIComponent(station)}`;
export const creatorPipelineAPI = {
  tokens: (station: string, signal?: AbortSignal) => request<CreatorToken[]>(`${stationPath(station)}/creator-tokens`, { signal }),
  issue: (station: string, name: string, expiresInDays: number, signal?: AbortSignal, allowGeneration = false) => request<{ credential: CreatorToken; token: string }>(`${stationPath(station)}/creator-tokens`, { method: "POST", body: JSON.stringify({ name, expires_in_days: expiresInDays, allow_generation: allowGeneration }), signal }),
  revoke: (station: string, token: CreatorToken, signal?: AbortSignal) => request<CreatorToken>(`${stationPath(station)}/creator-tokens/${encodeURIComponent(token.id)}/revoke`, { method: "POST", body: JSON.stringify({ revision: token.revision }), signal }),
  programming: (station: string, signal?: AbortSignal) => request<StationProgramming>(`${stationPath(station)}/programming`, { signal }),
  program: (station: string, value: StationProgrammingRequest, signal?: AbortSignal) => request<StationProgramming>(`${stationPath(station)}/programming`, { method: "PATCH", body: JSON.stringify(value), signal }),
  documents: (station: string, signal?: AbortSignal) => request<StoryDocument[]>(`${stationPath(station)}/story-documents`, { signal }),
  document: (station: string, id: string, signal?: AbortSignal) => request<StoryDocument>(`${stationPath(station)}/story-documents/${encodeURIComponent(id)}`, { signal }),
  createDocument: (station: string, value: CreateStoryDocument, signal?: AbortSignal) => request<StoryDocument>(`${stationPath(station)}/story-documents`, { method: "POST", body: JSON.stringify(value), signal }),
  saveDocument: (station: string, id: string, value: SaveStoryDocument, signal?: AbortSignal) => request<StoryDocument>(`${stationPath(station)}/story-documents/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(value), signal }),
  documentRevision: (station: string, id: string, revision: number, signal?: AbortSignal) => request<StoryDocument>(`${stationPath(station)}/story-documents/${encodeURIComponent(id)}/revisions/${revision}`, { signal }),
};
