import { request } from "@/lib/http";
import { SOURCE_ARTICLE_HOST_LIMIT } from "@/lib/models";

export type FullArticleSettings = { revision: number; permission_note: string; updated_at?: string };
export type FullArticleDefaults = { allowed_hosts: string[]; permission_note: string };
export type FullArticleResult = { source_id: string; name: string; status: "enabled" | "unchanged" | "failed"; error?: string };
export type SourceCaptureStats = { source_id: string; acquired: number; attempted: number; most_common_failure?: string; first_recorded_at?: string };

export const fullArticleAPI = {
  captureStats: (signal?: AbortSignal) => request<{ from: string; to: string; sources: SourceCaptureStats[] }>("/v1/admin/sources/capture-stats", { signal }),
  settings: (signal?: AbortSignal) => request<FullArticleSettings>("/v1/admin/settings/fuller-evidence", { signal }),
  saveSettings: (value: FullArticleSettings, signal?: AbortSignal) => request<FullArticleSettings>("/v1/admin/settings/fuller-evidence", { method: "PUT", body: JSON.stringify({ revision: value.revision, permission_note: value.permission_note }), signal }),
  defaults: (url: string, sourceID: string, signal?: AbortSignal) => request<FullArticleDefaults>("/v1/admin/full-article-defaults", { method: "POST", body: JSON.stringify({ url, ...(sourceID ? { source_id: sourceID } : {}) }), signal }),
  enableCatalog: (signal?: AbortSignal) => request<{ results: FullArticleResult[] }>("/v1/admin/sources/full-articles", { method: "POST", body: "{}", signal }),
};

export function feedHost(raw: string): string[] {
  try {
    const url = new URL(raw), host = url.hostname.toLowerCase();
    if (!/^https?:$/.test(url.protocol) || url.username || url.password || url.port && !["80", "443"].includes(url.port) || !/^[a-z0-9-]+(?:\.[a-z0-9-]+)+$/.test(host) || /^[\d.]+$/.test(host)) return [];
    return [host];
  } catch { return []; }
}

// Match the server's ArticleSite rule without broadening a named site's scope.
const articleSite = (host: string) => {
  const site = host.trim().toLowerCase().replace(/\.$/, "");
  const withoutWWW = site.replace(/^www\./, "");
  return withoutWWW.includes(".") ? withoutWWW : site;
};

export function linkedArticleHosts(links: string[]): string[] {
  return Array.from(new Set(links.flatMap(feedHost).map(articleSite))).slice(0, SOURCE_ARTICLE_HOST_LIMIT);
}

export function articleHostAllowed(url: string, allowedHosts: string[]): boolean {
  return feedHost(url).some(host => allowedHosts.some(value => {
    const site = articleSite(value);
    return !!site && (host === site || host.endsWith(`.${site}`));
  }));
}
