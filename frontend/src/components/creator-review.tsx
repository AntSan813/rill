import { Badge } from "@/components/ui/badge";
import { isPreviewReview, reviewLabel } from "@/lib/provenance";
export function CreatorReview({ review, sourceReview }: { review: string; sourceReview?: string }) {
  return <div className="creator-review">
    <Badge variant="outline">{reviewLabel(review)}</Badge>
    {sourceReview && <Badge variant="secondary">{sourceReview === "creator-authored-unverified" ? "Story evidence" : "Original transcript"}: {reviewLabel(sourceReview)}</Badge>}
    {sourceReview === "creator-authored-unverified" && <p>Model review checks the supplied story. It does not independently verify its claims.</p>}
    {isPreviewReview(sourceReview) && <p>The original transcript is a source-excerpt preview. The edited text remains unreviewed.</p>}
  </div>;
}
