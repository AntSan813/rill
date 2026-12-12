export type SharedLink = { station: string; publication?: string; invalid: boolean };

const validID = (id: string) => /^[a-zA-Z0-9_-]{1,80}$/.test(id);
const routed = /^\/stations\/([^/]+)/;

export const stationPath = (station: string) => `/stations/${encodeURIComponent(station)}`;
export const studioPath = (station: string, section?: string) => `${stationPath(station)}/studio${section ? `/${section}` : ""}`;

/** Reads a station link from a /stations/{id} route or the earlier ?station= form. */
export function readSharedLink(pathname: string, search: string): SharedLink | null {
  const query = new URLSearchParams(search);
  const publication = query.get("publication") || undefined;
  const badPublication = query.getAll("publication").length > 1 || query.has("publication") && (!publication || !validID(publication));
  const match = routed.exec(pathname);
  if (match) {
    let station = "";
    try { station = decodeURIComponent(match[1]); } catch { /* A malformed escape is an invalid link. */ }
    return { station, publication, invalid: !validID(station) || badPublication };
  }
  if (!query.has("station") && !query.has("publication")) return null;
  const station = query.get("station") || "";
  return { station, publication, invalid: !validID(station) || query.getAll("station").length !== 1 || badPublication };
}

export function shareLink(station: string, publication?: string): string {
  const url = new URL(stationPath(station), window.location.origin);
  if (publication) url.searchParams.set("publication", publication);
  return url.href;
}

/**
 * Rewrites an earlier ?station= link to its /stations/{id} route before the
 * router starts. An invalid one keeps its query on /stations, which explains
 * that the shared link is unavailable.
 */
export function canonicalizeSharedLinkURL() {
  const { pathname, search, hash } = window.location;
  if (routed.test(pathname)) return;
  const link = readSharedLink(pathname, search);
  if (!link) return;
  const target = link.invalid ? `/stations${search}` : `${stationPath(link.station)}${link.publication ? `?publication=${encodeURIComponent(link.publication)}` : ""}`;
  window.history.replaceState(null, "", `${target}${hash}`);
}
