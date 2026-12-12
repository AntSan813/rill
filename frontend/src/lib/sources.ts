import type { Channel, SourceActivity, SourceConfig, StationOptions } from "@/lib/models";
import { elapsed } from "@/lib/format";
import { sourceFailure } from "@/lib/pipeline-copy";

// Keep the kind's short badge and ordinary noun together for future connectors.
const kindLabels: Record<string, { badge: string; noun: string }> = {
  rss: { badge: "RSS", noun: "RSS feed" },
  website: { badge: "Website", noun: "Website" },
  bluesky: { badge: "Bluesky", noun: "Bluesky account" },
};
// Two initials fit the existing host-sized tile without crowding its name.
const SOURCE_INITIAL_LETTERS = 2;
// Match the server's seven-day rate window when converting the count to a daily rate.
const SOURCE_RATE_DAYS = 7;
// Two station names keep usage readable on a phone; summarize the remainder.
const SOURCE_USAGE_NAMES = 2;

export function sourceKindLabel(kind: string, form: "badge" | "noun" = "badge"): string {
  return kindLabels[kind]?.[form] || kind;
}

export function sourceInitials(name: string): string {
  return Array.from((name.match(/[\p{L}\p{N}]+/gu) || []).slice(0, SOURCE_INITIAL_LETTERS).map(word => Array.from(word)[0]).join("").toLocaleUpperCase()).slice(0, SOURCE_INITIAL_LETTERS).join("");
}

export function sourceHost(url?: string): string {
  try { return new URL(url || "").hostname.replace(/^www\./i, ""); }
  catch { return ""; }
}

export function sourceAddressLabel(source: Pick<SourceConfig, "kind" | "url" | "bluesky">): string {
  if (source.kind === "bluesky" && source.bluesky?.handle) return `@${source.bluesky.handle}`;
  return source.kind === "bluesky" ? source.url || "" : sourceHost(source.url);
}

export function itemsRate(activity: SourceActivity): string {
  const count = activity.items_7d;
  if (count >= SOURCE_RATE_DAYS) return `About ${Math.round(count / SOURCE_RATE_DAYS)} a day`;
  if (count > 0) return `${count} in the past week`;
  if (activity.latest_at) return "None in the past week";
  if (activity.health.state === "needs_topic" || activity.health.state === "waiting") return "No items yet";
  return "No items in the last 30 days";
}

export function healthView(health: SourceActivity["health"], scope: "owned" | "catalog", now: number): {
  label: string; variant: "healthy" | "destructive" | "secondary" | "outline"; detail: string; action?: "topics" | "resume";
} {
  const worked = health.last_success ? `Last worked ${elapsed(health.last_success, now)}.` : "It hasn't worked yet.";
  switch (health.state) {
    case "healthy": return { label: "Healthy", variant: "healthy", detail: health.last_success ? `Checked ${elapsed(health.last_success, now)}` : "Checked successfully." };
    case "failing": {
      const reason = scope === "catalog" ? "Rill can't read it right now" : sourceFailure(health.failure || "");
      return { label: "Failing", variant: "destructive", detail: `${reason[0].toUpperCase()}${reason.slice(1)}. ${worked}` };
    }
    case "waiting": return { label: "New", variant: "secondary", detail: health.last_success ? "Waiting for a check with the new settings." : "Waiting for its first check." };
    case "checking": return { label: "Checking", variant: "secondary", detail: "Checking now." };
    case "needs_topic": return { label: "Needs a topic", variant: "secondary", detail: scope === "owned" ? "Choose a topic so Rill starts checking it." : "Not connected to a topic yet.", ...(scope === "owned" ? {action: "topics" as const} : {}) };
    case "paused": return { label: "Paused", variant: "outline", detail: scope === "owned" ? "Rill doesn't check it while it's paused." : "Paused by Rill.", ...(scope === "owned" ? {action: "resume" as const} : {}) };
  }
}

export function stationsUsing(source: Pick<SourceConfig, "id" | "enabled">, stations: Channel[]): string[] {
  return stations.filter(station => station.owned && (station.source_ids == null ? source.enabled : station.source_ids.includes(source.id))).map(station => station.name);
}

export function usageCopy(names: string[]): string {
  if (!names.length) return "Not used by a station yet";
  if (names.length <= SOURCE_USAGE_NAMES) return `Used by ${names.join(" and ")}`;
  return `Used by ${names.slice(0, SOURCE_USAGE_NAMES).join(", ")} and ${names.length - SOURCE_USAGE_NAMES} more`;
}

export function activeTopics(source: Pick<SourceConfig, "id">, options: Pick<StationOptions, "connections" | "topics">): string[] {
  const connected = new Set(options.connections.filter(connection => connection.source_id === source.id && connection.enabled).map(connection => connection.topic_id));
  return options.topics.filter(topic => topic.enabled && connected.has(topic.id)).map(topic => topic.name);
}
