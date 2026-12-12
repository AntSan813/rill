import { request } from "@/lib/http";

// Match the server bounds for manual report text, incident references and triage notes.
export const REPORT_DESCRIPTION_MAX = 2000;
export const REPORT_RECENT_ERRORS_MAX = 10;
export const REPORT_NOTE_MAX = 2000;

export type ListenerReportStatus = "new" | "triaged" | "planned" | "fixed" | "wont_fix";
export type ReportContext = {
  build?: string; route?: string; client?: string; player_style?: string;
  play_state?: string; position_ms?: number; play_id?: string;
  recent_errors?: string[]; format?: string;
};
export type ListenerReportInput = {
  request_id: string; kind: "problem" | "idea";
  category?: "playback" | "audio" | "content" | "account" | "other";
  station_id?: string; segment_id?: string; publication_id?: string;
  description: string; context?: ReportContext;
};
export type ListenerReportReceipt = { id: string; received_at: string };
export type ListenerReport = {
  id: string; kind: "problem" | "idea"; category?: string; status: ListenerReportStatus;
  station_id?: string; segment_id?: string; publication_id?: string;
  created_at: string; revision: number; legacy: boolean;
  data: { description: string; context: ReportContext };
};
export type ListenerReportDetail = { report: ListenerReport; revisions: {
  report_id: string; revision: number; legacy: boolean; status: ListenerReportStatus;
  actor_id: string; at: string; note?: string;
}[] | null };
export type ListenerReportFilter = { kind?: "problem" | "idea"; status?: ListenerReportStatus | "all"; station?: string; cursor?: string; limit?: number };
const path = (id: string) => `/v1/admin/reports/${encodeURIComponent(id)}`;
export const reportAPI = {
  submit: (input: ListenerReportInput, signal?: AbortSignal) => request<ListenerReportReceipt>("/v1/reports", { method: "POST", body: JSON.stringify(input), signal }),
  reports: (filter: ListenerReportFilter = {}, signal?: AbortSignal) => {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(filter)) if (value !== undefined && value !== "") query.set(key, String(value));
    return request<{ reports: ListenerReport[]; next_cursor?: string }>(`/v1/admin/reports?${query}`, { signal });
  },
  report: (id: string, signal?: AbortSignal) => request<ListenerReportDetail>(path(id), { signal }),
  triage: (id: string, revision: number, status: ListenerReportStatus, note?: string, signal?: AbortSignal) => request<ListenerReport>(path(id), { method: "PATCH", body: JSON.stringify({ revision, status, ...(note === undefined ? {} : { note }) }), signal }),
};
