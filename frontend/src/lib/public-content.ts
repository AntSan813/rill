/** Shared with server-rendered public pages so policy statements stay consistent. */
import content from "../../../internal/api/public_content.json";

export const publicAbout = content.about;
export const publicLanding = content.landing;
export const publicCreators = content.creators;
export const publicPrivacy = [...content.privacy, {
  title: "Plays and technical errors",
  text: "Rill records how stories are played (start, stop, how much was heard, device type, time zone and player style) and technical errors without their text to improve the service. Guests are counted with a random device code, not their identity. Plays are kept for 13 months and errors for 90 days.",
}];
export function publicContact(): string {
  if (typeof document !== "undefined") {
    const meta = document.querySelector('meta[name="rill-public-contact"]')?.getAttribute("content")?.trim();
    if (meta) return meta;
  }
  return content.contact.trim();
}

export const publicPrivacyLinks = content.privacy_links;
