export function safeReferenceURL(value?: string): string | undefined {
  if (!value) return undefined;
  try {
    const url = new URL(value);
    return url.protocol === "https:" || url.protocol === "http:" ? url.href : undefined;
  } catch { return undefined; }
}

export const storyReferenceAnchor = (scope: string, id: string) => `${scope}-story-${id}`;
export function revealStoryReference(scope: string, id: string) {
  const element = document.getElementById(storyReferenceAnchor(scope, id));
  if (element instanceof HTMLDetailsElement) element.open = true;
  element?.scrollIntoView({ block: "nearest", behavior: "instant" });
}
