import { expect, type Page } from "@playwright/test";
import type { CompletionAssertion, SelectionRequest, StationCandidate } from "../../src/lib/finite-api";
import type { ListenerPreferences } from "../../src/lib/listener-api";
import type { Segment, TransitionSound, TransitionStyle } from "../../src/lib/models";
import { FiniteFixture } from "./finite-listening";
import { existingOnboarding } from "./onboarding";

const stamp = "2026-10-13T12:00:00Z";
const hosts = [
  { id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." },
  { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." },
];

export function fixtureWave(seconds: number) {
  const samples = Math.round(seconds * 8000), data = Buffer.alloc(44 + samples * 2);
  data.write("RIFF"); data.writeUInt32LE(36 + samples * 2, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28);
  data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(samples * 2, 40);
  // A labeled synthetic transport fixture, never provider or reviewed speech.
  for (let i = 0; i < samples; i++) data.writeInt16LE(Math.round(Math.sin(2 * Math.PI * 640 * i / 8000) * 2500), 44 + i * 2);
  return data;
}

export async function storyBoundaryFixture(page: Page, options: { transition?: TransitionStyle | "cue"; stationSound?: TransitionSound; owner?: boolean; conflictOnce?: boolean; ids?: string[]; ready?: string[]; seconds?: number; deviceSpeech?: boolean; recording?: { bytes: Buffer; contentType: string } } = {}) {
  const finite = new FiniteFixture(stamp), station = { id: "ai-tech", name: "Boundary fixture station", description: "Fictional boundary checks.", hosts, labels: ["AI"], settings_version: 1, visibility: "public", publication_mode: "automatic", source_mode: "catalog", transition_sound: options.stationSound as TransitionSound | null | undefined, owned: !!options.owner, can_edit: !!options.owner };
  const segments: Segment[] = ["a", "b", "c"].map(id => ({ id, channel_id: station.id, story_id: `boundary-${id}`, story_version: 1, title: `Boundary story ${id.toUpperCase()}`, mode: "new", hosts, turns: [{ host_id: "mara", text: "Fictional transport fixture only.", kind: "fact", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: options.seconds || 60, writer: "fixture", review: options.deviceSpeech ? "source-excerpt-preview" : "model-reviewed" }));
  const preferences: Omit<ListenerPreferences, "transition_style"> & { transition_style: TransitionStyle | "cue" } = { version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: options.transition || "cue", player_style: "neon" };
  const state = {
    station, preferences, stationPatches: [] as Record<string, unknown>[], preferencePatches: [] as Record<string, unknown>[], conflictOnce: !!options.conflictOnce,
    ids: options.ids || ["a", "b"], ready: new Set(options.ready || ["a", "b"]), writing: new Set<string>(),
    readGate: undefined as Promise<void> | undefined, prepareGate: undefined as Promise<void> | undefined,
    audioGate: undefined as Promise<void> | undefined,
    hostGate: undefined as Promise<void> | undefined,
    preferenceGate: undefined as Promise<void> | undefined,
    audioPrepares: [] as string[],
    candidateOverrides: {} as Record<string, Partial<StationCandidate>>,
    completions: [] as CompletionAssertion[], prepares: [] as string[], reads: 0,
    requests: [] as { path: string; method: string }[], heartbeats: [] as { listened_ms: number; segments: { segment_id: string; listened_ms: number }[] }[],
  };
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    state.requests.push({ path, method: request.method() });
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path === "/v1/auth/session") return json({ mode: "local", authenticated: false });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") return json([station]);
    if (path === `/v1/channels/${station.id}`) {
      if (request.method() === "PATCH") {
        const { settings_version, ...patch } = request.postDataJSON(); state.stationPatches.push({ settings_version, ...patch });
        if (state.conflictOnce || settings_version !== station.settings_version) { state.conflictOnce = false; station.settings_version++; return json({ error: "settings_changed", message: "Station settings changed in another window. Reload before saving." }, 409); }
        Object.assign(station, patch, { settings_version: station.settings_version + 1 });
      }
      return json(station);
    }
    if (path === `/v1/channels/${station.id}/options`) return json({ sources: [], topics: [], connections: [] });
    if (path === "/v1/sources" || path === "/v1/topics") return json([]);
    if (path === "/v1/capabilities") { await state.readGate; return json({ recorded_audio: !options.deviceSpeech, speech_generation_available: !options.deviceSpeech, ai_generated: !options.deviceSpeech, text: { name: "fixture", mode: options.deviceSpeech ? "preview" : "generated" }, speech: { name: "fixture", mode: options.deviceSpeech ? "preview" : "generated" }, memory: "local" }); }
    if (path === "/v1/news/status" || path.endsWith("/news/status")) return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path === "/v1/stories") return json(state.ids.map(id => { const value = segments.find(value => value.id === id)!; return { id: value.story_id, title: value.title, summary: "Fictional fixture only.", version: 1, latest_published_at: stamp, updated_at: stamp, sources: [], labels: ["AI"], importance: .5, latest_segment_id: value.id }; }));
    if (path.endsWith("/preferences")) { if (request.method() === "PATCH") { state.preferencePatches.push(request.postDataJSON()); await state.preferenceGate; Object.assign(preferences, request.postDataJSON(), { version: preferences.version + 1 }); } return json(preferences); }
    if (path.includes("/sessions/")) { state.heartbeats.push(request.postDataJSON()); return json({ ...request.postDataJSON(), session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp }); }
    const scoped = path.match(/^\/v1\/listeners\/([^/]+)\/stations\/ai-tech\/(.+)$/);
    const candidates = () => state.ids.map(id => ({ ...finite.candidate(station.id, segments.find(value => value.id === id)!, { script: !state.writing.has(id), audio: state.ready.has(id) }), ...state.candidateOverrides[id] }));
    if (scoped?.[2] === "selection") {
      state.reads++; await state.readGate;
      return json(finite.selection(scoped[1], station.id, candidates(), request.postDataJSON() as SelectionRequest));
    }
    if (scoped?.[2] === "prepare") {
      const body = request.postDataJSON(), segment = segments.find(segment => finite.coverage(station.id, segment).coverage_id === body.expected_coverage_id)!;
      expect(segment).toBeTruthy(); state.prepares.push(segment.id); await state.prepareGate;
      state.ready.add(segment.id); state.writing.delete(segment.id);
      const show = { id: `boundary-show-${segment.id}`, channel_id: station.id, hosts, created_at: stamp, writer: "fixture", items: [{ position: 0, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: segment.mode, breaking: false, bridge_after: [] }] };
      const prepared = finite.prepared(station.id, segment, show), age = state.candidateOverrides[segment.id];
      if (age?.first_eligible_at) prepared.show.items[0].coverage.first_eligible_at = age.first_eligible_at;
      return json({ ...prepared, candidate: { ...prepared.candidate, older: age?.older, first_eligible_at: age?.first_eligible_at || prepared.candidate.first_eligible_at } });
    }
    const coverage = scoped?.[2].match(/^segments\/([^/]+)\/coverage$/)?.[1];
    if (coverage) return json({ ...finite.coverage(station.id, segments.find(segment => segment.id === coverage)!), ...(state.candidateOverrides[coverage]?.first_eligible_at ? { first_eligible_at: state.candidateOverrides[coverage].first_eligible_at } : {}),
      ...(url.searchParams.get("continuation") === "1" ? { continuation_eligible: state.ids.includes(coverage) } : {}) });
    if (path.endsWith("/completed")) {
      const body = request.postDataJSON() as CompletionAssertion, segment = segments.find(segment => segment.id === body.segment_id)!;
      const result = finite.complete(path.split("/")[3], body, finite.coverage(station.id, segment));
      if (result.first) state.completions.push(body);
      return json(result.receipt);
    }
    const segment = segments.find(segment => path === `/v1/segments/${segment.id}`);
    if (segment) return json(segment);
    if (path.endsWith("/voice-map")) return json({ error: "recording_not_ready", message: "Fixture has no speech alignment." }, 409);
    if (path.endsWith("/audio")) {
      const id = path.match(/\/segments\/([^/]+)\/audio$/)?.[1];
      const contentType = id && options.recording ? options.recording.contentType : "audio/wav";
      if (request.method() === "HEAD") { if (id === "b") await state.audioGate; if (!id) await state.hostGate; return route.fulfill({ status: !id || state.ready.has(id) ? 200 : 409, contentType }); }
      if (request.method() === "POST") {
        expect(id).toBe("b"); state.audioPrepares.push(id!); state.ready.add(id!);
        return json({ url: path });
      }
      // Cached reads never ask for fixture recording generation.
      expect(request.method()).toBe("GET");
      const data = id && options.recording ? options.recording.bytes : fixtureWave(id ? options.seconds || 60 : 1);
      const range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) {
        const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1);
        return route.fulfill({ status: 206, contentType, headers: { "Cache-Control": "private, no-cache, must-revalidate", "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) });
      }
      return route.fulfill({ contentType, headers: { "Cache-Control": "private, no-cache, must-revalidate", "Accept-Ranges": "bytes" }, body: data });
    }
    return json({ error: "not_found", message: "Optional fixture read unavailable." }, 404);
  });
  return state;
}

export async function startBoundaryStation(page: Page) {
  await page.goto("/");
  await page.getByRole("button", { name: /^(Play|Start listening)$/ }).first().click();
  await expect(page.getByText("Now playing", { exact: true })).toBeVisible();
}
