import type { Story } from "@/lib/models";

// Station umbrella labels do not describe an individual story.
const umbrellaTopics = new Set(["AI", "Technology"]);
export const isSpecificTopic = (label: string) => !umbrellaTopics.has(label);
export const storyTopic = (story: Pick<Story, "labels">) => story.labels.find(isSpecificTopic) || "Technology";

export function clock(seconds: number): string {
  if (!Number.isFinite(seconds)) return "0:00";
  const value = Math.max(0, Math.floor(seconds));
  return `${Math.floor(value / 60)}:${String(value % 60).padStart(2, "0")}`;
}
export function published(stamp: string): string {
  return new Intl.DateTimeFormat("en", {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  }).format(new Date(stamp));
}

const validDate = (stamp: string) => { const date = new Date(stamp); return Number.isNaN(date.getTime()) ? null : date; };
const localDay = (date: Date) => new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();

/** "Today", "Yesterday" or the weekday and date, for grouping a list by day. */
export function dayLabel(stamp: string, now = new Date()): string {
  const date = validDate(stamp);
  if (!date) return "Undated";
  const days = Math.round((localDay(now) - localDay(date)) / 86_400_000);
  if (days === 0) return "Today";
  if (days === 1) return "Yesterday";
  return new Intl.DateTimeFormat("en", { weekday: "long", month: "short", day: "numeric", ...(date.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }) }).format(date);
}

/** The clock time alone, for rows already grouped under their day. */
export function timeOfDay(stamp: string): string {
  const date = validDate(stamp);
  return date ? new Intl.DateTimeFormat("en", { hour: "numeric", minute: "2-digit" }).format(date) : "";
}

/** How long ago, in a few words: "just now", "4 min ago", "3 h ago", then the date. */
export function elapsed(stamp: string, now = Date.now()): string {
  const date = validDate(stamp);
  if (!date) return "";
  const minutes = Math.floor((now - date.getTime()) / 60_000);
  if (minutes < 1) return "just now";
  if (minutes < 60) return `${minutes} min ago`;
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)} h ago`;
  return published(stamp);
}
