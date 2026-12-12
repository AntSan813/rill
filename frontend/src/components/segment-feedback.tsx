import { Flag } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { useReporter } from "@/components/listener-reporter";

/** Historical feedback stays readable; all new story reports use the unified reporter. */
export function SegmentFeedback({ stationId, segmentId, publicationId, title }: { stationId: string; segmentId: string; publicationId?: string; title?: string }) {
  const reporter = useReporter();
  return <Button variant="ghost" className="segment-feedback-action" disabled={!reporter || !stationId || !segmentId} onClick={event => reporter?.open({ station_id: stationId, segment_id: segmentId, ...(publicationId ? { publication_id: publicationId } : {}), segmentTitle: title, category: "content" }, event.currentTarget)}><Flag />Report a problem</Button>;
}
