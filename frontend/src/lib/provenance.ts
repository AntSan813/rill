const reviewNames: Record<string, string> = {
  "creator-authored-unreviewed": "Creator authored · Unreviewed",
  "creator-edited-unreviewed": "Creator edited · Unreviewed",
  "creator-authored-unverified": "Creator supplied · Unverified",
  "source-excerpt-preview": "Source-excerpt preview",
  "model-reviewed": "Model reviewed",
};
export const reviewLabel = (review: string) => reviewNames[review] || review.replaceAll("-", " ");
export const isCreatorReview = (review?: string) => !!review?.startsWith("creator-");
export const isPreviewReview = (review?: string) => !!review?.includes("preview");
export function transcriptDisclosure(review?: string): string {
  if (isCreatorReview(review)) return `${reviewLabel(review!)}.`;
  if (isPreviewReview(review)) return "A source-excerpt preview. This is not an AI-generated conversation.";
  if (review === "model-reviewed") return "AI-generated dialogue, model reviewed against its supplied sources.";
  return review ? `Transcript review: ${reviewLabel(review)}.` : "This transcript has no recorded review status.";
}
