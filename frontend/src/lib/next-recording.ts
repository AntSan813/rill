import { cachedBufferedAudio, prepareBufferedAudio } from "@/lib/api";

type Result = { url: string; objectURL: string; error?: never } | { error: unknown; url?: never; objectURL?: never };
type ServerResult = { url: string; error?: never } | { error: unknown; url?: never };
export type NextRecording = {
  path: string;
  controller: AbortController;
  audio: HTMLAudioElement;
  /** Server identity for voice maps and the actual cached host variant. */
  url: string;
  objectURL: string | null;
  /** Exact server recording confirmed, without waiting for its byte download. */
  serverReady: Promise<ServerResult>;
  ready: Promise<Result>;
};

// Only an active station listener creates this one-slot preparation. Server
// jobs/cache coalesce across listeners. Fetch saved bytes even on iOS, where
// media preload is ignored; the separate element reads only this local blob.
export function nextRecording(path: string, cachedFallback?: string): NextRecording {
  const controller = new AbortController();
  const audio = new Audio();
  audio.preload = "auto";
  let confirm!: (result: ServerResult) => void;
  const serverReady = new Promise<ServerResult>(resolve => { confirm = resolve; });
  // A delayed host line uses its cached alternative instead of retrying speech.
  const ready: Promise<Result> = prepareBufferedAudio(path, controller.signal, !cachedFallback, url => {
    job.url = url; confirm({ url });
  }).catch(async error=>{
    if (!cachedFallback || controller.signal.aborted) throw error;
    const cached = await cachedBufferedAudio(cachedFallback, controller.signal);
    if (!cached) throw error;
    return cached;
  }).then(({ url, bytes }) => {
    if (controller.signal.aborted) throw new DOMException("Playback canceled", "AbortError");
    const objectURL = URL.createObjectURL(bytes);
    job.url = url; job.objectURL = objectURL;
    confirm({ url });
    audio.src = objectURL; audio.load();
    return { url, objectURL };
  }).catch(error => { confirm({ error }); return { error }; });
  const job: NextRecording = { path, controller, audio, ready, serverReady, url: "", objectURL: null };
  return job;
}

export function abandonRecording(job: NextRecording | null) {
  if (!job) return;
  job.controller.abort();
  job.audio.pause();
  job.audio.removeAttribute("src");
  job.audio.load();
  // The owner must first detach any playing element. Idempotence covers late
  // canceled callbacks and a prepared job that became the current recording.
  if (job.objectURL) { URL.revokeObjectURL(job.objectURL); job.objectURL = null; }
}
