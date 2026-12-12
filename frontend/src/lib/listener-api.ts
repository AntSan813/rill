import { ApiError, listenerID, request } from "@/lib/http";
import { accountAuthority, isCurrentAccount } from "@/lib/session";
import type { ListenerPlayerStyle, TransitionStyle } from "@/lib/models";
import { normalizeTransitionStyle } from "@/lib/transition-sounds";

export type { TransitionStyle } from "@/lib/models";
export type ListenerPreferences = {
  version: number;
  favorite_station_ids: string[];
  playback_rate: number;
  volume: number;
  transition_style: TransitionStyle;
  player_style: ListenerPlayerStyle;
};
export type ListenerPreferencePatch = Partial<Omit<ListenerPreferences, "version">>;
export type ListeningSkip = {
  segment_id: string;
  position_ms: number;
  duration_ms: number;
};
export type ListeningWait = {
  kind: "start" | "between";
  ms: number;
  segment_id: string;
};
export type ListeningHeartbeat = {
  station_id: string | null;
  started_at?: string;
  listened_ms: number;
  segments: { segment_id: string; listened_ms: number }[];
  skips?: ListeningSkip[];
  waits?: ListeningWait[];
  ended: boolean;
};
export type ListeningSession = {
  session_id: string;
  station_id: string | null;
  started_at: string;
  updated_at: string;
  listened_ms: number;
  ended: boolean;
};
export type ListenerHistoryItem = {
  segment_id: string;
  story_id: string;
  title: string;
  station_id: string | null;
  station_name: string;
  completed_at: string;
  listened_ms: number | null;
};
export type ListenerInsights = {
  listener_id: string;
  tracking_started_at: string;
  from: string | null;
  to: string;
  days: number;
  total: {
    listened_ms: number;
    sessions: number;
    finished_stories: number;
    completed_recordings: number;
    active_days: number;
  };
  stations: {
    station_id: string | null;
    station_name: string;
    listened_ms: number;
    sessions: number;
    finished_stories: number;
  }[];
  daily: { date: string; listened_ms: number; sessions: number; finished_stories: number }[];
  recent: ListenerHistoryItem[];
  history_without_listening_time: number;
};

export const listenerIdentity = () => listenerID();
const path = (generation?: number) => {
  if (generation !== undefined && !isCurrentAccount(generation)) throw new DOMException("The listener account changed.", "AbortError");
  return `/v1/listeners/${encodeURIComponent(listenerIdentity())}`;
};

const withTransitionStyle = (value: ListenerPreferences): ListenerPreferences => ({ ...value, transition_style: normalizeTransitionStyle(value.transition_style) });

export const listenerApi = {
  insights: (days = 30, signal?: AbortSignal) => request<ListenerInsights>(`${path()}/insights?days=${days}`, { signal }),
  preferences: (signal?: AbortSignal, accountGeneration?: number) => request<ListenerPreferences>(`${path(accountGeneration)}/preferences`, { signal, accountGeneration }).then(withTransitionStyle),
  updatePreferences: (patch: ListenerPreferencePatch, signal?: AbortSignal, accountGeneration?: number) => request<ListenerPreferences>(`${path(accountGeneration)}/preferences`, {
    method: "PATCH", body: JSON.stringify(patch), signal, accountGeneration,
  }).then(withTransitionStyle),
  heartbeat: async (sessionId: string, body: ListeningHeartbeat, keepalive = false, accountGeneration?: number) => {
    const generation = accountGeneration ?? accountAuthority().generation;
    const send = (value: ListeningHeartbeat) => request<ListeningSession>(`${path(generation)}/sessions/${encodeURIComponent(sessionId)}`, {
      method: "POST", body: JSON.stringify(value), keepalive, accountGeneration: generation,
    });
    try { return await send(body); }
    catch (error) {
      if (!(error instanceof ApiError) || error.status !== 400 || error.code !== "invalid_json" || body.waits === undefined) throw error;
      // An older server can reject the additive field. Preserve cumulative
      // listening and skips, with one retry under the original account fence.
      const withoutWaits = { ...body };
      delete withoutWaits.waits;
      return send(withoutWaits);
    }
  },
};
