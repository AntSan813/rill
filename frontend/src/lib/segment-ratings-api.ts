import { listenerID, request } from "@/lib/http";
import { accountAuthority } from "@/lib/session";

export type RatingValue = "up" | "down" | "none";
export type SegmentRatingInput = { rating: RatingValue; reasons?: string[]; note?: string; play_id?: string; position_ms?: number };
export type SegmentRatingRecord = SegmentRatingInput & { listener_id: string; publication_id: string; station_id: string; segment_id: string; created_at: string; updated_at: string; revision: number; report_created?: boolean };
export const segmentRatingsApi = {
  save(publication: string, value: SegmentRatingInput) {
    const { generation } = accountAuthority();
    return request<SegmentRatingRecord>(`/v1/listeners/${encodeURIComponent(listenerID())}/ratings/${encodeURIComponent(publication)}`, { method: "PUT", body: JSON.stringify(value), accountGeneration: generation });
  },
};
