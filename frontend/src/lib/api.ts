import { ApiError, fetchWithActor, NetworkUnavailableError, recordingURL, request } from "@/lib/http";
import { retryBusyProduction } from "@/lib/production-retry";
import { accountAuthority, authSnapshot, isCurrentAccount } from "@/lib/session";
import { composeAbortSignals } from "@/lib/abort-signals";
import type {
  Story,
  Segment,
  Show,
  Channel,
  StationOptions,
  CreateStation,
  StationPatch,
  CurationSettings,
  CurationPreview,
  Capabilities,
  SourceConfig,
  SourceActivity,
  SourceDiscovery,
  SourcePreviewRequest,
  SourceSearchRequest,
  SourceCandidate,
  Topic,
  Connection,
  Pipeline,
  PipelineFlow,
  FetchDetail,
  ReportDetail,
  NewsStatus,
  VoiceCatalog,
  HostVoice,
  VoiceAudition,
  ModelRate,
  Pricing,
  UsageReport,
  Program,
  StoryDetail,
} from "@/lib/models";

export * from "@/lib/models";
export { ApiError, audioURL, listenerID, request, setAdminMode } from "@/lib/http";
export { clock, published } from "@/lib/format";

const sourceBody = ({id,version,name,publisher,url,kind,website,bluesky,categories,access,enabled,fuller_evidence}:SourceConfig) => JSON.stringify({id,version,name,publisher,url,kind,categories,access,enabled,...(kind === "website" && website ? {website} : {}),...(kind === "bluesky" && bluesky ? {bluesky} : {}),...(fuller_evidence ? {fuller_evidence} : {})});

export const api = {
  channels: (signal?: AbortSignal) => request<Channel[]>("/v1/channels", {signal}),
  channel: (id: string, signal?: AbortSignal) => request<Channel>(`/v1/channels/${id}`, {signal}),
  stationOptions: (id: string, signal?: AbortSignal) => request<StationOptions>(`/v1/channels/${id}/options`, {signal}),
  /** The shared catalog and the account's own sources, without choosing a station. */
  sourceOptions: (signal?: AbortSignal) => request<StationOptions>("/v1/sources/options", {signal}),
  sourceActivity: (signal?: AbortSignal) => request<{sources: SourceActivity[]}>("/v1/sources/activity", {signal}),
  createStation: (value: CreateStation, signal?: AbortSignal) => request<Channel>("/v1/channels", {method:"POST",body:JSON.stringify(value),signal}),
  saveStation: (id: string, version: number, value: StationPatch, signal?: AbortSignal) => request<Channel>(`/v1/channels/${id}`, {method:"PATCH",body:JSON.stringify({settings_version:version,...value}),signal}),
  voices: (signal?: AbortSignal) => request<VoiceCatalog>("/v1/voices", { signal }),
  saveHosts: (id: string, version: number, hosts: HostVoice[], signal?: AbortSignal) => request<Channel>(`/v1/channels/${id}/hosts`, {
    method: "PATCH", body: JSON.stringify({ settings_version: version, hosts }), signal,
  }),
  saveCuration: (id: string, version: number, labels: string[], curation: CurationSettings, signal?: AbortSignal, scope?: {topic_ids:string[];source_ids:string[]}) => request<Channel>(`/v1/channels/${id}/curation`, {
    method: "PATCH", body: JSON.stringify({settings_version: version, labels, curation,...scope}), signal,
  }),
  curationPreview: (id:string,signal?:AbortSignal) => request<CurationPreview>(`/v1/channels/${id}/curation-preview`,{signal}),
  audition: (id: string, hosts: HostVoice[], signal?: AbortSignal) => request<VoiceAudition>(`/v1/channels/${id}/voice-auditions`, {
    method: "POST", body: JSON.stringify({ hosts: hosts.map(({id,voice,delivery})=>({id,voice,delivery})) }), signal,
  }),
  capabilities: (signal?:AbortSignal) => request<Capabilities>("/v1/capabilities",{signal}),
  usage: (days: number, station: string, signal?: AbortSignal) => request<UsageReport>(`/v1/usage?days=${days}${station ? `&station=${encodeURIComponent(station)}` : ""}`, {signal}),
  pricing: (signal?: AbortSignal) => request<Pricing>("/v1/settings/pricing", {signal}),
  savePricing: (version: number, rates: ModelRate[], signal?: AbortSignal) => request<Pricing>("/v1/settings/pricing", {method:"PATCH",body:JSON.stringify({version,rates}),signal}),
  topics: (signal?:AbortSignal) => request<Topic[]>("/v1/topics",{signal}),
  sources: (signal?:AbortSignal) => request<SourceConfig[]>("/v1/sources",{signal}),
  sourcePreview: (body:SourcePreviewRequest,{admin,signal}:{admin:boolean;signal?:AbortSignal}) => request<SourceDiscovery>(admin?"/v1/admin/feed-preview":"/v1/sources/preview",{method:"POST",body:JSON.stringify(body),signal}),
  sourceSearch: (body:SourceSearchRequest,{admin,signal}:{admin:boolean;signal?:AbortSignal}) => request<{candidates:SourceCandidate[]}>(admin?"/v1/admin/source-search":"/v1/sources/search",{method:"POST",body:JSON.stringify(body),signal}),
  saveOwnedSource: (value:SourceConfig,signal?:AbortSignal) => request<SourceConfig>(`/v1/sources${value.id ? `/${value.id}` : ""}`,{method:value.id ? "PATCH" : "POST",body:sourceBody({...value,access:"public"}),signal}),
  saveOwnedConnection: (value:Connection,signal?:AbortSignal) => request<Connection>(`/v1/sources/${value.source_id}/topics/${value.topic_id}`,{method:"PUT",body:JSON.stringify({version:value.version,interval_minutes:value.interval_minutes,enabled:value.enabled}),signal}),
  pipeline: (signal?:AbortSignal,channelID?:string) => request<Pipeline>(`/v1/admin/pipeline${channelID?`?channel_id=${encodeURIComponent(channelID)}`:""}`,{signal}),
  pipelineFlow: (signal?:AbortSignal) => request<PipelineFlow>("/v1/admin/pipeline/flow",{signal}),
  saveSource: (value:SourceConfig,signal?:AbortSignal) => request<SourceConfig>(`/v1/admin/sources${value.id ? `/${value.id}` : ""}`,{method:value.id ? "PATCH" : "POST",body:sourceBody(value),signal}),
  saveTopic: (value:Topic,signal?:AbortSignal) => request<Topic>(`/v1/admin/topics${value.id ? `/${value.id}` : ""}`,{method:value.id ? "PATCH" : "POST",body:JSON.stringify(value),signal}),
  saveConnection: (value:Connection,signal?:AbortSignal) => request<Connection>(`/v1/admin/topics/${value.topic_id}/sources/${value.source_id}`,{method:"PUT",body:JSON.stringify({version:value.version,interval_minutes:value.interval_minutes,enabled:value.enabled}),signal}),
  fetchDetail: (id:number,signal?:AbortSignal) => request<FetchDetail>(`/v1/admin/fetches/${id}`,{signal}),
  reportDetail: (id:string,signal?:AbortSignal) => request<ReportDetail>(`/v1/admin/reports/${id}`,{signal}),
  edition: (id:string,signal?:AbortSignal) => request<Show>(`/v1/shows/${id}`,{signal}),
  stories: (signal?: AbortSignal, channelID?: string) =>
    request<Story[]>(`/v1/stories${channelID ? `?channel_id=${encodeURIComponent(channelID)}` : ""}`, { signal }),
  newsStatus: (signal?: AbortSignal, channelID?: string) => request<NewsStatus>(`/v1/news/status${channelID ? `?channel_id=${encodeURIComponent(channelID)}` : ""}`, { signal }),
  latest: (id: string, signal?: AbortSignal) => request<Show>(`/v1/channels/${id}/show`, { signal }),
  produce: (id: string, signal?: AbortSignal, visited: string[] = []) =>
    request<Show>(`/v1/channels/${id}/produce`, {
      method: "POST",
      body: JSON.stringify({exclude_story_ids:visited}),
      signal,
    }),
  segment: (id: string, signal?: AbortSignal) =>
    request<Segment>(`/v1/segments/${id}`, { signal }),
  story: (id: string,signal?:AbortSignal,channelID?:string) => request<StoryDetail>(`/v1/stories/${id}${channelID ? `?channel_id=${encodeURIComponent(channelID)}` : ""}`,{signal}),
  completed: (listener: string, segment: string) =>
    request(`/v1/listeners/${listener}/completed`, {
      method: "POST",
      body: JSON.stringify({ segment_id: segment }),
    }),
};

export async function programFor(
  show: Show,
  signal?: AbortSignal,
): Promise<Program> {
  const entries = await Promise.all(
    show.items.map(async (item) => ({
      item,
      showId: show.id,
      segment: await api.segment(item.segment_id, signal),
    })),
  );
  return { show, entries };
}

// Resolve one exact saved recording. Page loads and GET/HEAD never voice scripts.
async function preparedAudioPath(
  path: string,
  signal: AbortSignal,
  retryProviderDelays = true,
): Promise<string> {
  return retryBusyProduction(signal, async () => {
    const cached = await fetchWithActor(path, { method: "HEAD", signal, retryTransientRead: true });
    let readyPath = cached.headers.get("Content-Location") || path;
    if (cached.status === 409) {
      const result = await request<{url?:string}>(path, { method: "POST", body: "{}", signal });
      readyPath = result.url || path;
    }
    else if (!cached.ok)
      throw new ApiError(
        cached.status,
        "audio_unavailable",
        "This recording is unavailable. Please try again.",
      );
    return readyPath;
  }, retryProviderDelays);
}

// Unprepared starts stream directly from the server after explicit preparation.
export async function prepareAudio(path: string, signal: AbortSignal, retryProviderDelays = true): Promise<string> {
  return recordingURL(await preparedAudioPath(path, signal, retryProviderDelays));
}

// Optional transition fallback may reuse an already paid variant. This read
// never turns a missing alternative into another generation request.
async function cachedAudioPath(path: string, signal: AbortSignal, publicSponsor = false): Promise<string | null> {
  const response = await fetchWithActor(path, { method: "HEAD", signal, retryTransientRead: true, publicSponsor });
  if (!response.ok) return null;
  const readyPath = response.headers.get("Content-Location") || path;
  return readyPath;
}

export async function cachedAudio(path: string, signal: AbortSignal): Promise<string | null> {
  const readyPath = await cachedAudioPath(path, signal);
  return readyPath ? recordingURL(readyPath) : null;
}

async function recordingBytes(path: string, signal: AbortSignal, publicSponsor = false) {
  const { generation } = publicSponsor ? authSnapshot() : accountAuthority();
  return fetchWithActor(path, { signal, accountGeneration: generation, retryTransientRead: true, publicSponsor }, async response => {
    if (!response.ok) throw new ApiError(response.status, "audio_unavailable", "This recording is unavailable. Please try again.");
    const checkAccount = () => {
      if (signal.aborted || (publicSponsor ? authSnapshot().generation !== generation || authSnapshot().status !== "ready" : !isCurrentAccount(generation))) throw new DOMException("Playback canceled", "AbortError");
    };
    let bytes: Blob;
    try { bytes = await response.blob(); }
    catch { checkAccount(); throw new NetworkUnavailableError(); }
    checkAccount();
    return { url: publicSponsor ? path : recordingURL(path), bytes };
  });
}

// Fetch all bytes rather than relying on media preload or revalidation caches.
export async function prepareBufferedAudio(path: string, signal: AbortSignal, retryProviderDelays = true, confirmed?: (url: string) => void) {
  const composition = composeAbortSignals([signal, accountAuthority().signal]);
  signal = composition.signal;
  try {
    const readyPath = await preparedAudioPath(path, signal, retryProviderDelays);
    signal.throwIfAborted();
    confirmed?.(recordingURL(readyPath));
    return await retryBusyProduction(signal, () => recordingBytes(readyPath, signal), retryProviderDelays);
  } finally { composition.dispose(); }
}

export async function cachedBufferedAudio(path: string, signal: AbortSignal, publicSponsor = false) {
  const composition = composeAbortSignals(publicSponsor ? [signal] : [signal, accountAuthority().signal]);
  signal = composition.signal;
  try {
    const readyPath = await cachedAudioPath(path, signal, publicSponsor);
    return readyPath ? await recordingBytes(readyPath, signal, publicSponsor) : null;
  } finally { composition.dispose(); }
}
