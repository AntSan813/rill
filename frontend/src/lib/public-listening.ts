import { composeAbortSignals } from "@/lib/abort-signals";

/** Anonymous listening has a deliberately small, read-only transport surface. */
export type PublicHost = { id: string; name: string };
export type PublicStation = { id: string; name: string; description: string; hosts: PublicHost[]; recorded_count: number };
export type PublicRecording = {
  id: string; title: string; summary: string; published_at: string; duration_seconds: number; audio_url: string;
  /** Older public responses omit story identity; playback remains available without a story hue. */
  story_id?: string;
  hosts: PublicHost[]; transcript: { host_id: string; speaker: string; text: string }[];
  sources: { title: string; url: string }[];
  writer: string; review: string; audio_provider: { name: string; model: string; mode: string };
};
export type PublicStationDetail = { station: PublicStation; segments: PublicRecording[] };

export async function publicRead<T>(path: string, signal?: AbortSignal): Promise<T> {
  const deadline = new AbortController();
  const timer = window.setTimeout(() => deadline.abort(), 12_000);
  const composition = composeAbortSignals(signal ? [signal, deadline.signal] : [deadline.signal]);
  try {
    const response = await fetch(path, { method: "GET", credentials: "same-origin", cache: "no-store", signal: composition.signal });
    if (!response.ok) throw new Error(response.status === 404 ? "This public station is no longer available." : "We couldn’t load the recordings. Please try again.");
    return await response.json() as T;
  } catch (error) {
    if (signal?.aborted) throw error;
    if (deadline.signal.aborted || error instanceof TypeError) throw new Error("We couldn’t connect to Rill. Please try again.");
    throw error;
  } finally { composition.dispose(); window.clearTimeout(timer); }
}

export function publicStationPath(id: string, segmentID?: string) {
  return `/listen/${encodeURIComponent(id)}${segmentID ? `/${encodeURIComponent(segmentID)}` : ""}`;
}
export function isPreviewRecording(recording: PublicRecording) {
  return [recording.writer, recording.review, recording.audio_provider.name, recording.audio_provider.mode].some(label => /preview|fixture|demo/i.test(label));
}
export function sourceURL(value: string) {
  try { const url = new URL(value); return url.protocol === "http:" || url.protocol === "https:" ? url.href : null; }
  catch { return null; }
}
export function recordingDuration(seconds: number) {
  const whole = Number.isFinite(seconds) && seconds > 0 ? Math.floor(seconds) : 0;
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}
