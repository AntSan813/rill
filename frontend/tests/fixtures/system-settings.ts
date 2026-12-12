import { createHash } from "node:crypto";
import { e2eOrigin } from "./origin";
import { expect, type BrowserContext, type Page } from "@playwright/test";
import type { Segment } from "../../src/lib/models";
import type { CompletionAssertion, SelectionRequest } from "../../src/lib/finite-api";
import type { ModelSettings, ModelSettingsUpdate } from "../../src/lib/model-settings-api";
import type { AdvertisingSettings, ListenerAdPolicy, SponsorSpot } from "../../src/lib/advertising-api";
import type { ListeningHeartbeat } from "../../src/lib/listener-api";
import { existingOnboarding } from "./onboarding";
import { fixtureAccess } from "./access";
import { defaultDeveloperSettings } from "./system-settings-data";
import { FiniteFixture } from "./finite-listening";
import { openAdmin } from "./navigation";

const stamp = "2026-10-05T12:00:00Z", origin = e2eOrigin, cookie = "system-settings-account";
const sponsorFingerprint = (script: string, voice: string) => createHash("sha256").update(["sponsor-spot-read-v1", script, voice].join("\0")).digest("hex").slice(0, 24);
export const fictionalSponsor = (id = "spot-a", sponsor = "Fictional sponsor"): SponsorSpot => {
  const script = "A fictional sponsor read for local browser checks.", voice = "Sulafat";
  return { id, revision: 1, sponsor, script, voice, starts_at: stamp, ends_at: null, daily_cap: 3, enabled: true, recording_current: true, recording: { audio_key: `fixture-${id}`, duration_seconds: 12, fingerprint: sponsorFingerprint(script, voice), recorded_at: stamp }, report: { plays: 17, completed: 12, listeners: 9, plays_7d: 8, completed_7d: 6 } };
};
const hosts = [{ id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear." }, { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious." }];
const newSegment = (id: string): Segment => ({ id, channel_id: "ai-tech", story_id: `story-${id}`, story_version: 1, title: `Fictional story ${id.toUpperCase()}`, hosts, mode: "new", turns: [{ host_id: "mara", text: "An attributed fictional browser fixture.", kind: "fact", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: 60, writer: "preview", review: "source-excerpt-preview" });
function silence(seconds = 60) {
  const size = seconds * 8000 * 2, data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16); data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28); data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40); return data;
}
export type SystemProbe = Window & { systemAudio: HTMLAudioElement | null; systemSpeech: SpeechSynthesisUtterance[]; systemCanceled: number; systemPaused: boolean };
export async function systemFixture(context: BrowserContext, config: { generated?: boolean; ids?: string[]; cached?: string[]; tier?: "free" | "creator" | "studio"; admin?: boolean; theme?: "light" | "dark"; now?: number; preparationDepth?: 0 | 1 | 2 } = {}) {
  const finite = new FiniteFixture(stamp), segments = new Map(["a", "b", "c", "d"].map(id => [id, newSegment(id)])), ready = new Set(config.cached || []), scripts = new Set(segments.keys());
  const station = { id: "ai-tech", name: "The AI Signal", description: "A fictional station for system-settings browser checks.", hosts, labels: ["AI"], settings_version: 1, visibility: "public", category: "public", owned: true, can_edit: true, topic_ids: [], source_ids: [], curation: { stories_per_show: 5, max_age_hours: 168, max_segment_seconds: 180, diversity: "balanced" } };
  const textPreview = { provider: "preview", model: "" }, speechNone = { provider: "none", model: "" }, textPaid = { provider: "gemini", model: "fixture-writer" }, speechPaid = { provider: "gemini", model: "fixture-voices" }, speechOther = { provider: "openai", model: "fixture-other-voices" };
  const compatible = { compatible: true, incompatible_stations: [] };
  const expiresAt = new Date((config.now ?? Date.now()) + 3_600_000).toISOString();
  const voiceConflict = { compatible: false, incompatible_stations: [{ station_id: station.id, station_name: station.name, unsupported_voice_ids: ["Sulafat", "Puck"] }] };
  const models: ModelSettings = {
    settings: { revision: 1, text: config.generated === false ? textPreview : textPaid, speech: config.generated === false ? speechNone : speechPaid, updated_at: stamp },
    active: { text: { name: "", model: "", mode: "" }, speech: { name: "", model: "", mode: "" } },
    catalog: {
      text: [{ ...textPreview, label: "Source excerpt preview", ready: true }, { ...textPaid, label: "Gemini · Fixture writer", ready: true }, { provider: "openai", model: "fixture-unavailable", label: "OpenAI · Missing server key", ready: false, unavailable_reason: "Configure the server credential first." }],
      speech: [{ ...speechNone, label: "Device preview · No speech provider", ready: true, voices: [], voice_compatibility: compatible }, { ...speechPaid, label: "Gemini · Fixture voices", ready: true, voices: [{ id: "Sulafat", name: "Sulafat", description: "Fixture" }, { id: "Puck", name: "Puck", description: "Fixture" }], voice_compatibility: compatible }, { ...speechOther, label: "OpenAI · Fixture other voices", ready: true, voices: [{ id: "marin", name: "marin", description: "Fixture" }], voice_compatibility: voiceConflict }],
    }, readiness_scope: "local_configuration", applies_to: "new_jobs",
  };
  for (const choice of [...models.catalog.text, ...models.catalog.speech]) {
    choice.rate_known = true;
    choice.info = { name: choice.provider, model: choice.model, namespace: `${choice.provider}-fixture`, mode: ["preview", "none"].includes(choice.provider) ? "preview" : "generated" };
  }
  let generatedHistory = config.generated !== false;
  const activeModels = () => {
    models.active.text = { name: models.settings.text.provider, model: models.settings.text.model, mode: models.settings.text.provider === "preview" ? "preview" : "generated" };
    models.active.speech = { name: models.settings.speech.provider, model: models.settings.speech.model, mode: models.settings.speech.provider === "none" ? "unavailable" : "generated" };
    generatedHistory ||= models.active.speech.mode === "generated";
  };
  activeModels();
  const advertising: AdvertisingSettings = { revision: 1, updated_at: stamp, enabled: false, basis: "unconfigured", tiers: { free: { ad_free: false, interval: null }, creator: { ad_free: false, interval: null }, studio: { ad_free: true, interval: null } }, house_creative_id: null };
  const state = { ids: config.ids || ["a", "b"], tier: config.tier || "free", admin: config.admin !== false, modelConflict: false, advertisingConflict: false, rejectVoicesOnce: false, policyFailure: false, policyGate: undefined as Promise<void> | undefined, selectionGate: undefined as Promise<void> | undefined, capabilityGate: undefined as Promise<void> | undefined, audioBlocked: false, sponsorConflict: false, sponsorRecordingError: "", sponsorRecordingSeconds: 12 };
  const requests: { path: string; method: string; account: string; body: unknown; query: string }[] = [], completed: CompletionAssertion[] = [], prepares: string[] = [], renders: string[] = [], modelSaves: ModelSettingsUpdate[] = [], adSaves: AdvertisingSettings[] = [], heartbeats: ListeningHeartbeat[] = [], errors: string[] = [];
  const sponsorSpots: SponsorSpot[] = [], sponsorPlays: { play_id: string; spot_id: string; audio_key: string; heard_ms: number; completed: boolean }[] = [];
  const sponsorCurrent = (spot: SponsorSpot) => !!spot.recording && spot.recording.fingerprint === sponsorFingerprint(spot.script, spot.voice);
  const activeSpots = () => sponsorSpots.filter(spot => spot.enabled && sponsorCurrent(spot) && Date.parse(spot.starts_at) <= Date.now() && (!spot.ends_at || Date.parse(spot.ends_at) > Date.now()));
  const policy = (): ListenerAdPolicy => ({ revision: advertising.revision, effective_tier: state.tier, enabled: advertising.enabled && state.tier !== "studio", basis: advertising.basis, ad_free: state.tier === "studio", interval: advertising.tiers[state.tier].interval, sponsor_spots: advertising.enabled && state.tier !== "studio" ? activeSpots().map(spot => ({ id: spot.id, sponsor: spot.sponsor, audio_url: `/v1/sponsor-spots/${spot.id}/audio?key=${spot.recording!.audio_key}`, duration_seconds: spot.recording!.duration_seconds, daily_cap: spot.daily_cap })) : [], ...(state.tier !== "studio" && advertising.google ? { google: { ...advertising.google, audio_enabled: advertising.enabled && advertising.google.audio_enabled } } : {}) });
  const enableAds = (interval = 1) => Object.assign(advertising, { enabled: true, basis: "completed_segments", house_creative_id: null, tiers: { free: { ad_free: false, interval }, creator: { ad_free: false, interval: interval + 1 }, studio: { ad_free: true, interval: null } } });
  await context.addCookies([{ name: cookie, value: "a", url: origin, httpOnly: true, sameSite: "Lax" }]);
  await context.addInitScript(theme => {
    localStorage.setItem("finalfm.theme", theme); localStorage.setItem("finalfm.station", "ai-tech");
    const target = window as SystemProbe; target.systemAudio = null; target.systemSpeech = []; target.systemCanceled = 0; target.systemPaused = false;
    const NativeAudio = window.Audio;
    window.Audio = class extends NativeAudio { constructor(src?: string) { super(src); this.addEventListener("playing", () => { if (this.src.includes("/v1/segments/")) target.systemAudio = this; }); } };
    Object.defineProperty(window, "speechSynthesis", { value: { getVoices: () => [], speak: (utterance: SpeechSynthesisUtterance) => { target.systemSpeech.push(utterance); window.setTimeout(() => utterance.onstart?.(new Event("start") as SpeechSynthesisEvent), 0); }, pause: () => { target.systemPaused = true; }, resume: () => { target.systemPaused = false; }, cancel: () => { target.systemCanceled++; }, get paused() { return target.systemPaused; } } });
  }, config.theme || "light");
  context.on("page", page => page.on("pageerror", error => errors.push(error.message)));
  await context.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname, body = request.postData() ? request.postDataJSON() : undefined;
    const account = request.headers().cookie?.match(new RegExp(`(?:^|; )${cookie}=([^;]+)`))?.[1] || "";
    requests.push({ path, method: request.method(), account, body, query: url.search });
    expect(request.headers()["x-finalfm-admin"]).toBeUndefined(); expect(request.headers()["x-finalfm-listener"]).toBeUndefined();
    const json = (value: unknown, status = 200, headers?: Record<string, string>) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(value) });
    const session = (who = account) => who ? { mode: "invited", authenticated: true, principal: { account_id: `account-${who}`, listener_id: `listener-${who}`, role: state.admin ? "admin" : "listener", handle: who === "a" ? "QuietRiver" : "PaperMoon" }, expires_at: expiresAt, access: fixtureAccess(state.tier) } : { mode: "invited", authenticated: false };
    if (path === "/v1/auth/session") return json(session());
    if (path === "/v1/auth/logout") return json(session(""), 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    if (path === "/v1/auth/exchange") return json(session("b"), 200, { "Set-Cookie": `${cookie}=b; Path=/; HttpOnly; SameSite=Lax` });
    if (!account) return json({ error: "authentication_required" }, 401);
    if (path === "/v1/admin/settings/developer" && request.method() === "GET") return json(defaultDeveloperSettings);
    const listener = path.match(/^\/v1\/listeners\/([^/]+)\//)?.[1]; if (listener) expect(listener).toBe(`listener-${account}`);
    if (path === "/v1/capabilities") { await state.capabilityGate; return json({ ai_generated: models.active.text.mode === "generated", recorded_audio: generatedHistory, speech_generation_available: models.active.speech.mode === "generated", ...models.active, memory: "fixture" }); }
    if (path === "/v1/admin/settings/models/refresh") {
      expect(request.method()).toBe("POST"); expect(request.postDataJSON()).toEqual({});
      return json(models);
    }
    if (path === "/v1/admin/settings/models") {
      if (request.method() === "PUT") {
        modelSaves.push(body);
        if (state.modelConflict || body.revision !== models.settings.revision) return json({ error: "settings_changed", message: "Production models changed in another session." }, 409);
        if (body.speech.provider === "openai" && (!body.allow_incompatible_voices || state.rejectVoicesOnce)) { state.rejectVoicesOnce = false; return json({ error: "voice_incompatible", message: "Review incompatible station voices.", voice_compatibility: voiceConflict }, 409); }
        models.settings = { revision: models.settings.revision + 1, text: body.text, speech: body.speech, roles: body.roles, speech_retries: body.speech_retries, updated_at: stamp }; activeModels();
      }
      return json(models);
    }
    if (path === "/v1/admin/settings/advertising") {
      if (request.method() === "PUT") { adSaves.push(body); if (state.advertisingConflict) return json({ error: "advertising_changed", message: "Advertising settings changed in another session." }, 409); Object.assign(advertising, body, { revision: advertising.revision + 1, updated_at: stamp }); }
      return json({ settings: advertising, creatives: [] });
    }
    if (path === "/v1/voices") return json({ voices: [{ id: "Sulafat", name: "Sulafat", description: "Fictional warm voice" }, { id: "Puck", name: "Puck", description: "Fictional bright voice" }], auditions_available: true });
    if (path === "/v1/admin/sponsor-spots") {
      if (request.method() === "POST") {
        const spot: SponsorSpot = { ...body, id: `spot-${sponsorSpots.length + 1}`, revision: 1, recording_current: false, recording: null, report: { plays: 0, completed: 0, listeners: 0, plays_7d: 0, completed_7d: 0 } }; sponsorSpots.unshift(spot); return json(spot);
      }
      return json({ spots: sponsorSpots.map(spot => ({ ...spot, recording_current: sponsorCurrent(spot) })), limits: { max_script_words: 80, max_daily_cap: 10, default_daily_cap: 3, max_seconds: 30 } });
    }
    const sponsorMatch = path.match(/^\/v1\/admin\/sponsor-spots\/([^/]+)(\/recording)?$/);
    if (sponsorMatch) {
      const spot = sponsorSpots.find(value => value.id === sponsorMatch[1]); if (!spot) return json({ error: "not_found" }, 404);
      if (state.sponsorConflict || body.revision !== spot.revision) return json({ error: "advertising_changed", message: "Sponsor spot changed in another window. Reload before saving." }, 409);
      if (sponsorMatch[2]) {
        if (state.sponsorRecordingError) return json({ error: "speech_unavailable", message: state.sponsorRecordingError }, 502);
        if (state.sponsorRecordingSeconds > 30) return json({ error: "sponsor_read_too_long", message: `This read runs ${state.sponsorRecordingSeconds} seconds. Shorten the script to 30 seconds or less.` }, 422);
        spot.recording = { audio_key: `fixture-${spot.id}-${spot.revision + 1}`, duration_seconds: state.sponsorRecordingSeconds, fingerprint: sponsorFingerprint(spot.script, spot.voice), recorded_at: stamp };
      } else {
        if (body.enabled && (!sponsorCurrent(spot) || body.script !== spot.script || body.voice !== spot.voice)) return json({ error: "invalid_sponsor_spot", message: "Record the script before turning this spot on." }, 400);
        Object.assign(spot, body);
      }
      spot.revision++; spot.recording_current = sponsorCurrent(spot); return json(spot);
    }
    if (path.endsWith("/sponsor-plays")) { sponsorPlays.push(body); return json(body); }
    const sponsorAudio = path.match(/^\/v1\/sponsor-spots\/([^/]+)\/audio$/)?.[1];
    if (sponsorAudio) {
      const spot = sponsorSpots.find(value => value.id === sponsorAudio);
      if (!spot?.recording || url.searchParams.get("key") !== spot.recording.audio_key) return json({ error: "not_found" }, 404);
      if (request.method() === "HEAD") return route.fulfill({ status: 200, headers: { "Content-Location": `${path}?key=${spot.recording.audio_key}` } });
      return route.fulfill({ contentType: "audio/wav", body: silence(spot.recording.duration_seconds) });
    }
    if (path.endsWith("/ad-policy")) { await state.policyGate; if (state.policyFailure) return route.abort("failed"); return json(policy()); }
    if (path === "/v1/admin/production") return json({ controls_enabled: false, report: { policy: { version: 1, stopped: false }, totals: { charged: 0, unknown_cost: 0, charged_microusd: 0, unknown_charge: 0 }, remaining_microusd: 0 }, in_flight: { jobs: 0, attempts: 0 } });
    if (path === "/v1/settings/pricing") return json({ settings: { version: 1, tracking_started_at: stamp, rates: [] }, models: [models.active.text, models.active.speech].filter(value => value.mode === "generated").map((value, index) => ({ ...value, namespace: "fixture", role: index === 0 ? "Dialogue & review" : "Host voices", tracking_available: true })) });
    if (path === "/v1/usage") return json({ tracking_started_at: stamp, total: { requests: 0, retries: 0, unknown_usage: 0, unpriced_requests: 0, estimated_usd: 0, input_tokens: 0, output_tokens: 0 }, models: [], stages: [] });
    if (path === "/v1/channels") return json([station]);
    if (path === "/v1/topics" || path === "/v1/sources") return json([]);
    if (path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, last_success: stamp, feed_errors: [] });
    if (path === "/v1/stories") return json(state.ids.map(id => { const value = segments.get(id)!; return { id: value.story_id, title: value.title, summary: "Fictional fixture reporting.", version: 1, labels: ["AI"], sources: [], latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false, latest_segment_id: value.id }; }));
    const story = path.match(/^\/v1\/stories\/story-([^/]+)$/)?.[1]; if (story) { const value = segments.get(story)!; return json({ story: { id: value.story_id, title: value.title, version: 1 }, segments: [value], versions: [] }); }
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" });
    if (path.endsWith("/insights")) return json({ listener_id: listener, total: { listened_ms: 0, sessions: 0, finished_stories: 0 }, stations: [], daily: [], recent: [] });
    if (path.includes("/sessions/")) { heartbeats.push(body); return json({ ...body, session_id: path.split("/").at(-1), updated_at: stamp }); }
    if (path.endsWith("/completed")) { const value = body as CompletionAssertion; const result = finite.complete(listener!, value, finite.coverage("ai-tech", segments.get(value.segment_id)!)); if (result.first) completed.push(value); return json(result.receipt); }
    if (path.endsWith("/selection")) {
      await state.selectionGate;
      const selection = body as SelectionRequest;
      const pool = state.ids.map(id => finite.candidate("ai-tech", segments.get(id)!, { script: scripts.has(id), audio: ready.has(id) }));
      const incoming = new Set(selection.baseline_complete ? pool.filter(value => !selection.known_coverage_ids?.includes(value.coverage_id)).map(value => value.coverage_id) : []);
      return json(finite.selection(listener!, "ai-tech", [...pool.filter(value => incoming.has(value.coverage_id)), ...pool.filter(value => !incoming.has(value.coverage_id))], selection, config.preparationDepth ?? 2));
    }
    if (path.endsWith("/prepare")) {
      const id = state.ids.find(id => finite.coverage("ai-tech", segments.get(id)!).coverage_id === body.expected_coverage_id)!; prepares.push(id); scripts.add(id);
      if (models.active.speech.mode === "generated" && !state.audioBlocked) { renders.push(id); ready.add(id); }
      const value = segments.get(id)!;
      const show = { id: `show-${id}`, channel_id: station.id, hosts, writer: value.writer, created_at: stamp, items: [{ position: 0, segment_id: id, story_id: value.story_id, title: value.title, mode: value.mode, breaking: false, bridge_after: [] }] };
      return json({ ...finite.prepared(station.id, value, show, ready.has(id)), ...(ready.has(id) ? { audio_url: `/v1/segments/${id}/audio?key=fixture-${id}` } : state.audioBlocked ? { preparation_error: { code: "speech_unavailable", message: "New speech is not configured." } } : {}) });
    }
    const coverage = path.match(/\/segments\/([^/]+)\/coverage$/)?.[1]; if (coverage) return json(finite.coverage("ai-tech", segments.get(coverage)!));
    if (path === `/v1/channels/${station.id}`) return json(station);
    if (path.endsWith("/show")) return json({ error: "not_found" }, 404);
    if (path.endsWith("/options")) return json({ topics: [], sources: [], connections: [] });
    if (path.endsWith("/publications")) return json([]);
    const audio = path.match(/^\/v1\/segments\/([^/]+)\/audio$/)?.[1];
    if (audio) {
      if (request.method() === "HEAD") return route.fulfill({ status: ready.has(audio) ? 200 : 409, ...(ready.has(audio) ? { headers: { "Content-Location": `${path}?key=fixture-${audio}` } } : {}) });
      if (request.method() === "POST") { if (state.audioBlocked || models.active.speech.mode !== "generated") return json({ error: "speech_unavailable", message: "New speech is not configured." }, 503); renders.push(audio); ready.add(audio); return json({ url: `${path}?key=fixture-${audio}` }); }
      const data = silence(), range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/); if (range) { const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1); return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) }); }
      return route.fulfill({ contentType: "audio/wav", body: data });
    }
    const segment = path.match(/^\/v1\/segments\/([^/]+)$/)?.[1]; if (segment) return json(segments.get(segment));
    return json({ error: "unhandled_fixture", path }, 404);
  });
  return { state, models, advertising, enableAds, segments, ready, scripts, requests, completed, prepares, renders, modelSaves, adSaves, heartbeats, errors, sponsorSpots, sponsorPlays };
}
export async function openSystemApp(page: Page) { await page.goto("/"); await expect(page.getByRole("heading", { name: "The AI Signal", exact: true })).toBeVisible(); }
export async function openSystemSettings(page: Page) { await openAdmin(page, "AI"); await expect(page.getByRole("heading", { name: "Operations", exact: true })).toBeVisible(); }
export async function openProductionSettings(page: Page) { await openAdmin(page, "Production"); await expect(page.getByRole("heading", { name: "Production", exact: true })).toBeVisible(); }
/** The advertising editor on its own for isolated validation checks. */
export async function openAdvertisingEditor(page: Page) {
  await page.route("**/__advertising_fixture__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module">
    const refresh = (await import('/@react-refresh')).default;
    refresh.injectIntoGlobalHook(window); window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type; window.__vite_plugin_react_preamble_installed__ = true;
    await import('/tests/fixtures/advertising-app.tsx');
    </script></body></html>` }));
  await page.goto("/__advertising_fixture__");
  // The dynamically imported fixture can outlive window load on a busy machine.
  await expect(page.getByRole("region", { name: "Advertising settings", exact: true }).getByRole("radiogroup", { name: "Count by", exact: true })).toBeVisible({ timeout: 30_000 });
}
export async function playSystemStory(page: Page) { await page.getByRole("button", { name: /^(Play|Play preview|Start listening)$/ }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); }
export async function finishSystemStory(page: Page) {
  await expect.poll(() => page.evaluate(() => {
    const probe = window as SystemProbe, audio = probe.systemAudio;
    return !!audio && !audio.paused && !audio.ended && Number.isFinite(audio.duration)
      || probe.systemSpeech.length > 0 && !probe.systemPaused;
  }), { message: "Story audio or device speech must start before finishing it" }).toBe(true);
  await page.evaluate(() => { const probe = window as SystemProbe; const audio = probe.systemAudio; if (audio && !audio.paused) audio.currentTime = audio.duration - .04; else { const speech = probe.systemSpeech.at(-1); speech?.onend?.(new Event("end") as SpeechSynthesisEvent); } });
}
export async function pickSetting(page: Page, label: string, option: string) { await page.getByLabel(label, { exact: true }).click(); await page.getByRole("option", { name: option, exact: true }).click(); }
