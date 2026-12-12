import { request } from "@/lib/http";
import { publicRead } from "@/lib/public-listening";
import type { VoiceMap } from "@/lib/voice-levels";

/** The voice map beside a story recording, invited or public, read with the
 * same exact recording key. Transitions and other recordings have none. */
export function voiceMapPath(recording: string): string | null {
  const url = new URL(recording, window.location.origin);
  const segment = url.pathname.match(/(\/v1\/segments\/[^/]+|\/v1\/public\/stations\/[^/]+\/segments\/[^/]+)\/audio$/)?.[1];
  const key = url.searchParams.get("key");
  return segment && key ? `${segment}/voice-map?key=${encodeURIComponent(key)}` : null;
}

// A recording's map never changes, so recent ones are kept for replays.
const recent = new Map<string, Promise<VoiceMap>>();

/** Loads a voice map once; a failed read is forgotten so a later play retries. */
export function loadVoiceMap(path: string): Promise<VoiceMap> {
  let pending = recent.get(path);
  if (!pending) {
    // A guest's read carries no listener identity, like every other public read.
    pending = path.startsWith("/v1/public/") ? publicRead<VoiceMap>(path) : request<VoiceMap>(path);
    recent.set(path, pending);
    pending.catch(() => recent.delete(path));
    for (const old of recent.keys()) if (recent.size > 12) recent.delete(old);
  }
  return pending;
}

/** A story's voice map already read this session for one of its recordings, without
 * any request: reading a transcript never asks the server about recordings. */
export function loadedVoiceMap(segment: string): Promise<VoiceMap> | null {
  const prefix = `/v1/segments/${segment}/voice-map?`;
  for (const [path, pending] of recent) if (path.startsWith(prefix)) return pending;
  return null;
}
