import { existingOnboarding } from "./fixtures/onboarding";
import { expect, test, type Page } from "@playwright/test";
import type { Channel, Connection, CreateStation, SourceConfig, Topic } from "../src/lib/api";
import { FiniteFixture } from "./fixtures/finite-listening";
import { openAccountPage, openSection, openStation, openStudio, player } from "./fixtures/navigation";

const actor = "station-fixture-listener";
const stamp = "2026-10-02T12:00:00Z";
const hosts = [
  { id: "mara", name: "Mara", role: "anchor", voice: "marin", personality: "Calm and precise." },
  { id: "jules", name: "Jules", role: "co-host", voice: "cedar", personality: "Curious and practical." },
];
const curation = { stories_per_show: 5, max_age_hours: 168, max_segment_seconds: 180, diversity: "balanced" as const };
const stationSeed = (id: string, name: string, category: "public" | "my" | "community", topic: string): Channel => ({
  id, name, description: `${name} conversations for a fictional browser fixture.`, category, owner_id: category === "public" ? "system" : category === "my" ? actor : "another-listener", visibility: category === "public" ? "public" : category === "my" ? "private" : "community", owned: category === "my", can_edit: category === "my", settings_version: 1, hosts, labels: [topic], topic_ids: [`topic-${topic.toLowerCase()}`], source_ids: [topic === "Energy" ? "energy-source" : "ai-source"], curation,
});

function silence() {
  const size = 60 * 8000 * 2;
  const data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28);
  data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40);
  return data;
}

async function stationFixture(page: Page, config: { agentSession?: boolean; conflict?: boolean; startupStoriesGate?: Promise<void>; selectedSelectionGate?: Promise<void>; historyStationId?: string; audioGate?: Promise<void> } = {}) {
  await page.addInitScript(value => { localStorage.setItem("finalfm.listener", value); }, actor);
  const channels = [stationSeed("ai-tech", "The AI Signal", "public", "AI"), stationSeed("my-desk", "My Research Desk", "my", "AI"), stationSeed("community-energy", "The Energy Exchange", "community", "Energy")];
  if (config.agentSession) Object.assign(channels[1], { source_mode: "agent_session", publication_mode: "automatic", labels: ["Agent sessions"], topic_ids: [], source_ids: [] });
  const topics: Topic[] = [
    { id: "topic-ai", name: "AI", description: "Models and research.", keywords: ["model"], enabled: true, version: 1 },
    { id: "topic-energy", name: "Energy", description: "Power and infrastructure.", keywords: ["power"], enabled: true, version: 1 },
  ];
  const sources: SourceConfig[] = [
    { id: "ai-source", name: "AI News", url: "https://fixture.example/ai.xml", kind: "rss", access: "public", enabled: true, version: 1, categories: ["AI"] },
    { id: "energy-source", name: "Energy News", url: "https://fixture.example/energy.xml", kind: "rss", access: "public", enabled: true, version: 1, categories: ["Energy"] },
  ];
  const connections: Connection[] = [{ topic_id: "topic-ai", source_id: "ai-source", version: 1, interval_minutes: 15, enabled: true }];
  const created: CreateStation[] = [], saved: Record<string, unknown>[] = [], savedScopes: Record<string, unknown>[] = [], savedTopics: Topic[] = [], savedSources: SourceConfig[] = [], savedConnections: Connection[] = [], produced: string[] = [], prepared: string[] = [], rendered: string[] = [], completed: string[] = [];
  const preferences = { version: 1, favorite_station_ids: [] as string[], playback_rate: 1, volume: .8 };
  const ready = new Set<string>();
  const published = new Set(["ai-tech"]);
  const finite = new FiniteFixture(stamp);
  const requestedStories: string[] = [], requestedShows: string[] = [], requestedSelections: string[] = [];
  const failedAudio: string[] = [];
  page.on("requestfailed", request => { if (request.method() === "POST" && /\/(?:audio|prepare)$/.test(new URL(request.url()).pathname)) failedAudio.push(new URL(request.url()).pathname); });
  const segmentFor = (station: Channel) => ({ id: `${station.id}-segment`, story_id: `${station.id}-story`, story_version: 1, title: `${station.name} lead story`, channel_id: station.id, hosts, mode: "new", turns: [{ host_id: "mara", text: "A fictional test conversation.", kind: "fact", source_ids: [] }], sources: [], created_at: stamp, estimated_seconds: 60, writer: "fixture", review: "model-reviewed" });
  const showFor = (station: Channel) => { const segment = segmentFor(station); return { id: `${station.id}-show`, channel_id: station.id, hosts, writer: "fixture", created_at: stamp, items: [{ position: 0, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: "new", breaking: false, bridge_after: [] }] }; };
  await page.route("**/v1/**", async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname;
    const json = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (path === "/v1/admin/feed-preview") { const body = request.postDataJSON(); return json({ kind: "rss", url: body.url, name: "Fictional source feed", items: [], allowed_hosts: [new URL(body.url).hostname], alternatives: [] }); }
    if (path === "/v1/auth/session") return json({ mode: "local", authenticated: false });
    if (path.endsWith("/onboarding")) return json(existingOnboarding());
    if (path === "/v1/channels") {
      if (request.method() === "POST") {
        const body: CreateStation = request.postDataJSON(); created.push(body);
        const value: Channel = { ...stationSeed(`created-${created.length}`, body.name, "my", "AI"), description: body.description, visibility: body.visibility, topic_ids: body.topic_ids, source_ids: body.source_ids, labels: topics.filter(topic => body.topic_ids.includes(topic.id)).map(topic => topic.name) };
        channels.push(value); return json(value, 201);
      }
      return json(channels);
    }
    if (path === "/v1/topics") return json(topics);
    if (path === "/v1/sources") return json(sources);
    if (path === "/v1/capabilities") return json({ ai_generated: true, recorded_audio: true, text: { name: "fixture", mode: "generated" }, speech: { name: "fixture", mode: "generated" } });
    if (path.endsWith("/news/status") || path === "/v1/news/status") return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, last_success: stamp, feed_errors: [] });
    if (path === "/v1/stories") { const station = channels.find(channel => channel.id === url.searchParams.get("channel_id")) || channels[0], segment = segmentFor(station); requestedStories.push(station.id); if (station.id === "ai-tech") await config.startupStoriesGate; return json([{ id: segment.story_id, title: segment.title, summary: "Fictional report.", labels: station.labels, sources: [], version: 1, latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false, latest_segment_id: segment.id }]); }
    const listeningRoute = path.match(/^\/v1\/listeners\/([^/]+)\/stations\/([^/]+)\/(.+)$/);
    if (listeningRoute) {
      const station = channels.find(channel => channel.id === listeningRoute[2]);
      if (!station) return json({ error: "not_found" }, 404);
      expect(listeningRoute[1]).toBe(actor);
      const segment = segmentFor(station), audioPath = `/v1/segments/${segment.id}/audio`, endpoint = listeningRoute[3];
      if (endpoint === "selection") {
        requestedSelections.push(station.id);
        if (station.id === "my-desk") await config.selectedSelectionGate;
        return json(finite.selection(actor, station.id, [finite.candidate(station.id, segment, { script: published.has(station.id), audio: ready.has(audioPath) })], request.postDataJSON()));
      }
      if (endpoint === "prepare") {
        expect(request.postDataJSON().expected_coverage_id).toBe(finite.coverage(station.id, segment).coverage_id);
        prepared.push(station.id);
        if (!ready.has(audioPath)) { rendered.push(audioPath); await config.audioGate; ready.add(audioPath); }
        published.add(station.id);
        return json(finite.prepared(station.id, segment, showFor(station)));
      }
      if (endpoint === `segments/${segment.id}/coverage`) return json(finite.coverage(station.id, segment));
    }
    const stationRoute = path.match(/^\/v1\/channels\/([^/]+)(?:\/(.+))?$/);
    if (stationRoute) {
      const station = channels.find(channel => channel.id === stationRoute[1]);
      if (!station) return json({ error: "not_found" }, 404);
      const endpoint = stationRoute[2];
      if (endpoint === "options") return json({ topics, sources, connections, can_catalog_edit: true });
      if (endpoint === "owner-insights") return json({ station_id: station.id, days: 30, from: stamp, to: stamp, authenticated_listeners: 0, listened_ms: 0, listening_minutes: 0, published_treatments: null, audience_attribution_complete: true, publication_lineage_complete: false });
      if (endpoint === "show") { requestedShows.push(station.id); return published.has(station.id) ? json(showFor(station)) : json({ error: "not_found" }, 404); }
      if (endpoint === "produce") { produced.push(station.id); return json({ error: "obsolete_queue_production", message: "Listening must use exact station preparation." }, 409); }
      if (endpoint === "curation" && request.method() === "PATCH") { const body = request.postDataJSON(); savedScopes.push(body); Object.assign(station, body, { settings_version: (station.settings_version || 1) + 1 }); return json(station); }
      if (!endpoint && request.method() === "PATCH") {
        const body = request.postDataJSON(); saved.push(body);
        if (config.conflict) { config.conflict = false; Object.assign(station, { name: "A newer saved station", settings_version: 2 }); return json({ error: "settings_changed", message: "Station settings changed in another window. Reload before saving." }, 409); }
        Object.assign(station, body, { settings_version: (station.settings_version || 1) + 1 }); return json(station);
      }
      if (!endpoint) return json(station);
    }
    if (path.startsWith("/v1/admin/topics/") && request.method() === "PUT") {
      const [, topic_id, source_id] = path.match(/topics\/([^/]+)\/sources\/([^/]+)/)!;
      const body = request.postDataJSON(), current = connections.find(connection => connection.source_id === source_id && connection.topic_id === topic_id);
      const value: Connection = { ...body, source_id, topic_id, version: (current?.version || 0) + 1 }; savedConnections.push(value);
      if (current) Object.assign(current, value); else connections.push(value); return json(value);
    }
    if (path.startsWith("/v1/admin/topics")) {
      const body: Topic = request.postDataJSON(); const current = topics.find(topic => topic.id === body.id);
      const value = { ...body, id: current?.id || `topic-${topics.length}`, version: (current?.version || 0) + 1 }; savedTopics.push(value);
      if (current) Object.assign(current, value); else topics.push(value); return json(value);
    }
    if (path === "/v1/admin/sources/capture-stats") return json({ from: stamp, to: stamp, sources: sources.map(source => ({ source_id: source.id, acquired: 0, attempted: 0 })) });
    if (path.startsWith("/v1/admin/sources")) {
      const body: SourceConfig = request.postDataJSON(); const current = sources.find(source => source.id === body.id);
      const value = { ...body, id: current?.id || `source-${sources.length}`, version: (current?.version || 0) + 1 }; savedSources.push(value);
      if (current) Object.assign(current, value); else sources.push(value); return json(value);
    }
    if (path.endsWith("/preferences")) { if (request.method() === "PATCH") Object.assign(preferences, request.postDataJSON(), { version: preferences.version + 1 }); return json(preferences); }
    if (path.endsWith("/insights")) {
      const station = channels.find(channel => channel.id === config.historyStationId), segment = station && segmentFor(station);
      return json({ listener_id: actor, tracking_started_at: stamp, from: stamp, to: stamp, days: Number(url.searchParams.get("days")), total: { listened_ms: station ? 4000 : 0, sessions: station ? 1 : 0, finished_stories: station ? 1 : 0, completed_recordings: station ? 1 : 0, active_days: station ? 1 : 0 }, stations: station ? [{ station_id: station.id, station_name: station.name, listened_ms: 4000, sessions: 1, finished_stories: 1 }] : [], daily: [{ date: "2026-10-02", listened_ms: station ? 4000 : 0, sessions: station ? 1 : 0, finished_stories: station ? 1 : 0 }], recent: station && segment ? [{ segment_id: segment.id, story_id: segment.story_id, title: segment.title, station_id: station.id, station_name: station.name, completed_at: stamp, listened_ms: 4000 }] : [], history_without_listening_time: 0 });
    }
    if (path.includes("/sessions/")) { const value = request.postDataJSON(); return json({ ...value, session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp }); }
    if (path.endsWith("/completed")) {
      const body = request.postDataJSON(), station = channels.find(channel => channel.id === body.station_id);
      expect(station).toBeTruthy();
      const result = finite.complete(actor, body, finite.coverage(station!.id, segmentFor(station!)));
      if (result.first) completed.push(body.segment_id);
      return json(result.receipt);
    }
    if (path.endsWith("/audio")) {
      if (request.method() === "HEAD") return route.fulfill({ status: ready.has(path) ? 200 : 409 });
      if (request.method() === "POST") { rendered.push(path); await config.audioGate; ready.add(path); return json({ url: path, audio: { duration_seconds: 60 } }); }
      const data = silence(), range = request.headers().range?.match(/^bytes=(\d+)-(\d*)$/);
      if (range) { const start = Number(range[1]), end = Math.min(range[2] ? Number(range[2]) : data.length - 1, data.length - 1); return route.fulfill({ status: 206, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes", "Content-Range": `bytes ${start}-${end}/${data.length}` }, body: data.subarray(start, end + 1) }); }
      return route.fulfill({ status: 200, contentType: "audio/wav", headers: { "Accept-Ranges": "bytes" }, body: data });
    }
    if (path.startsWith("/v1/segments/")) { const station = channels.find(channel => path.endsWith(`/${channel.id}-segment`)); return station ? json(segmentFor(station)) : json({ error: "not_found" }, 404); }
    return json({ error: "unhandled_fixture", path }, 404);
  });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "The AI Signal", exact: true })).toBeVisible();
  return { channels, topics, sources, connections, created, saved, savedScopes, savedTopics, savedSources, savedConnections, produced, prepared, rendered, completed, preferences, requestedStories, requestedShows, requestedSelections, failedAudio };
}

const openDirectory = async (page: Page) => { await openSection(page, "Stations"); await expect(page.getByRole("heading", { name: "Stations", exact: true })).toBeVisible(); };

for (const width of [390, 1280, 1440, 1920]) for (const theme of ["light", "dark"]) test(`directory controls fit ${width} ${theme}`, async ({ page }) => {
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(value => localStorage.setItem("finalfm.theme", value), theme);
  const state = await stationFixture(page);
  await openDirectory(page);
  await page.evaluate(() => document.fonts.ready);
  if (process.env.W7_CAPTURE_DIR) await page.screenshot({ path: `${process.env.W7_CAPTURE_DIR}/${process.env.W7_CAPTURE_PHASE || "after"}-stations-${width}-${theme}.png`, animations: "disabled" });
  const search = await page.getByRole("textbox", { name: "Search stations", exact: true }).boundingBox();
  const filter = await page.getByRole("combobox", { name: "Filter stations by topic", exact: true }).boundingBox();
  const collections = await page.getByRole("group", { name: "Station collections", exact: true }).boundingBox();
  expect(search!.width).toBeLessThanOrEqual(576);
  expect(search!.x).toBe(collections!.x);
  if (width === 390) {
    expect(filter!.x).toBe(search!.x);
    expect(filter!.y).toBeGreaterThanOrEqual(search!.y + search!.height + 10);
  } else {
    expect(filter!.x - search!.x - search!.width).toBe(16);
    expect(filter!.y).toBe(search!.y);
  }
  expect(collections!.y).toBeGreaterThanOrEqual(filter!.y + filter!.height);
  await expect(page.getByRole("combobox", { name: "Filter stations by topic", exact: true })).toHaveAttribute("data-slot", "select-trigger");
  await page.getByRole("textbox", { name: "Search stations", exact: true }).fill("energy");
  const clear = await page.getByRole("button", { name: "Clear station search", exact: true }).boundingBox();
  expect(clear!.x + clear!.width).toBeLessThanOrEqual(search!.x + search!.width);
  await page.getByRole("button", { name: "Clear station search", exact: true }).click();
  expect(await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight }))).toEqual(page.viewportSize());
  expect(state.produced).toEqual([]); expect(state.prepared).toEqual([]); expect(state.rendered).toEqual([]);
});

test("tab markers, tab content and favorites read motion tokens and skip reduced motion", async ({ page }) => {
  type MotionWindow = Window & { motionCalls: { duration: number; easing: string; marker: boolean }[] };
  await page.addInitScript(() => {
    const probe = window as MotionWindow, animate = Element.prototype.animate;
    probe.motionCalls = [];
    Element.prototype.animate = function (frames, options) {
      if (typeof options === "object") probe.motionCalls.push({ duration: Number(options.duration), easing: options.easing || "linear", marker: options.pseudoElement === "::after" });
      return animate.call(this, frames, options);
    };
  });
  await stationFixture(page);
  await page.evaluate(() => {
    document.documentElement.style.setProperty("--motion-quick", ".19s");
    document.documentElement.style.setProperty("--motion-standard", "375ms");
    document.documentElement.style.setProperty("--motion-ease-out", "cubic-bezier(.1, .7, .2, 1)");
    document.documentElement.style.setProperty("--motion-ease-move", "cubic-bezier(.3, 0, .7, 1)");
  });
  await openDirectory(page);
  await page.getByRole("button", { name: "Favorite My Research Desk", exact: true }).click();
  const calls = () => page.evaluate(() => (window as MotionWindow).motionCalls);
  await expect.poll(calls).toContainEqual({ duration: 190, easing: "cubic-bezier(.1, .7, .2, 1)", marker: false });
  await openStation(page, "My Research Desk");
  await openStudio(page, "Hosts & voices");
  await expect.poll(calls).toContainEqual({ duration: 375, easing: "cubic-bezier(.3, 0, .7, 1)", marker: true });
  await expect.poll(calls).toContainEqual({ duration: 375, easing: "cubic-bezier(.1, .7, .2, 1)", marker: false });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.evaluate(async () => {
    await Promise.all(document.getAnimations().map(animation => animation.finished.catch(() => {})));
    (window as MotionWindow).motionCalls = [];
  });
  await openStudio(page, "Details");
  expect(await calls()).toEqual([]);
  expect(await page.evaluate(() => document.getAnimations().filter(animation => animation.playState === "running").length)).toBe(0);
});

test("station directory searches and filters Public, My stations and Community without producing", async ({ page }) => {
  const state = await stationFixture(page);
  await openDirectory(page);
  await expect(page.locator(".station-card")).toHaveCount(3);
  await page.getByRole("button", { name: /^My stations/ }).click();
  await expect(page.locator(".station-card")).toHaveCount(1);
  await expect(page.getByRole("heading", { name: "My Research Desk", exact: true })).toBeVisible();
  await page.getByRole("button", { name: /^Community/ }).click();
  await expect(page.getByRole("heading", { name: "The Energy Exchange", exact: true })).toBeVisible();
  await page.getByRole("button", { name: /^Public/ }).click();
  await expect(page.getByRole("heading", { name: "The AI Signal", exact: true })).toBeVisible();
  await page.getByRole("button", { name: /^All stations/ }).click();
  await page.getByRole("textbox", { name: "Search stations" }).fill("energy");
  await expect(page.locator(".station-card")).toHaveCount(1);
  await page.getByRole("button", { name: "Clear station search" }).click();
  const topicFilter = page.getByRole("combobox", { name: "Filter stations by topic", exact: true });
  await expect(topicFilter).toHaveAttribute("data-slot", "select-trigger");
  await topicFilter.click();
  await page.getByRole("option", { name: "AI", exact: true }).click();
  await expect(page.locator(".station-card")).toHaveCount(2);
  await topicFilter.click();
  await page.getByRole("option", { name: "All topics", exact: true }).click();
  await expect(page.locator(".station-card")).toHaveCount(3);
  await page.getByRole("button", { name: "Favorite My Research Desk", exact: true }).click();
  await expect(page.getByRole("button", { name: "Unfavorite My Research Desk", exact: true })).toHaveAttribute("aria-pressed", "true");
  expect(state.preferences.favorite_station_ids).toEqual(["my-desk"]);
  expect(state.produced).toEqual([]); expect(state.prepared).toEqual([]); expect(state.rendered).toEqual([]); expect(state.completed).toEqual([]);
});

test("creating a station chooses topics, sources and sharing while preserving playback", async ({ page }) => {
  const state = await stationFixture(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  const footer = player(page);
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect.poll(() => state.prepared.length).toBe(1);
  const authorizedPreparation = [...state.prepared];
  await openDirectory(page);
  await page.getByRole("button", { name: "Create station", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Create your station" });
  await dialog.getByLabel("Station name", { exact: true }).fill("My morning research");
  await dialog.getByLabel("Description", { exact: true }).fill("Research conversations before work.");
  await dialog.getByRole("checkbox", { name: /^Energy Power/ }).uncheck();
  await dialog.getByRole("checkbox", { name: /^Energy News Energy/ }).uncheck();
  await dialog.getByRole("checkbox", { name: /^Share with the community/ }).check();
  await dialog.getByRole("button", { name: "Create station", exact: true }).click();
  await expect(page.getByRole("heading", { name: "My morning research", exact: true })).toBeVisible();
  expect(state.created).toEqual([{ name: "My morning research", description: "Research conversations before work.", visibility: "community", topic_ids: ["topic-ai"], source_ids: ["ai-source"] }]);
  await expect(page.getByRole("navigation", { name: "Station sections", exact: true }).getByRole("link", { name: "Studio", exact: true })).toBeVisible();
  await expect(footer.getByText("The AI Signal lead story", { exact: true })).toBeVisible();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  expect(state.prepared).toEqual(authorizedPreparation); expect(state.produced).toEqual([]); expect(state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio"]); expect(state.completed).toEqual([]);
});

test("only owned stations show editors and editing preserves current audio until Listen now", async ({ page }) => {
  const state = await stationFixture(page);
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.prepared.length).toBe(1);
  const authorizedPreparation = [...state.prepared];
  await openDirectory(page);
  await openStation(page, "The Energy Exchange");
  await expect(page.getByRole("link", { name: "Studio", exact: true })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Reporting from", exact: true })).toBeVisible();
  await page.getByRole("link", { name: "All stations", exact: true }).click();
  await openStation(page, "My Research Desk");
  await openStudio(page, "Details");
  await page.getByLabel("Station name", { exact: true }).fill("My careful briefing");
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expect(page.getByRole("heading", { name: "My careful briefing", exact: true })).toBeVisible();
  const footer = player(page);
  await expect(footer.getByText("The AI Signal lead story", { exact: true })).toBeVisible();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  expect(state.prepared).toEqual(authorizedPreparation); expect(state.produced).toEqual([]); expect(state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio"]);
  await page.getByRole("button", { name: "Listen now", exact: true }).click();
  await expect(page).toHaveURL(/\/stations\/my-desk\/studio\/details$/);
  await expect(page.getByRole("heading", { name: "My careful briefing", exact: true })).toBeVisible();
  await expect(footer.getByText("My careful briefing lead story", { exact: true })).toBeVisible();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  // Once on air, the station's own button pauses and resumes it in place.
  await expect(page.getByRole("main").getByRole("button", { name: "Pause", exact: true }).locator(".play-pause-icon")).toHaveAttribute("data-playing", "true");
  await page.getByRole("main").getByRole("button", { name: "Pause", exact: true }).click();
  await expect(footer.getByRole("button", { name: "Play", exact: true })).toBeVisible();
  await expect(page.getByRole("main").getByRole("button", { name: "Resume", exact: true }).locator(".play-pause-icon")).toHaveAttribute("data-playing", "false");
  await page.getByRole("main").getByRole("button", { name: "Resume", exact: true }).click();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  expect(state.prepared.slice(authorizedPreparation.length)).toContain("my-desk");
  expect(state.prepared.slice(authorizedPreparation.length).every(id => id === "my-desk")).toBeTruthy();
  expect(state.produced).toEqual([]);
  expect(state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio", "/v1/segments/my-desk-segment/audio"]);
  expect(state.completed).toEqual([]);
});

test("scope saves keep catalog controls unavailable until confirmation finishes", async ({ page }) => {
  const state = await stationFixture(page);
  await openDirectory(page); await openStation(page, "My Research Desk"); await openStudio(page, "Sources");
  await page.clock.install({ time: new Date() }); await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000));
  const save = page.getByRole("button", { name: "Save topics & sources", exact: true });
  await save.click(); await expect(save.locator(".success-check")).toBeVisible();
  const catalog = page.locator(".station-catalog");
  await expect(catalog.locator("button")).toHaveCount(6); await expect(catalog.locator("button:enabled")).toHaveCount(0);
  await expect(page.locator(".station-scope-form [role=status]")).toHaveText("Saving sources…");
  await page.clock.runFor(660); await expect(catalog.locator("button:enabled")).toHaveCount(6);
  await expect(page.locator(".station-scope-form [role=status]")).toHaveText("All changes saved.");
  await page.clock.resume(); await page.getByRole("button", { name: "Edit AI topic", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Edit AI", exact: true })).toBeVisible();
  expect(state.savedScopes).toHaveLength(1); expect(state.produced).toEqual([]); expect(state.prepared).toEqual([]); expect(state.rendered).toEqual([]);
});

test("owned station source/topic catalog and independent schedules can be configured without admin", async ({ page }) => {
  const state = await stationFixture(page);
  await openDirectory(page);
  await openStation(page, "My Research Desk");
  await openStudio(page, "Sources");
  await page.getByRole("checkbox", { name: /^Energy Power/ }).check();
  await page.getByRole("checkbox", { name: /^Energy News Energy/ }).check();
  await page.getByRole("button", { name: "Save topics & sources", exact: true }).click();
  await expect.poll(() => state.savedScopes.length).toBe(1);
  expect(state.savedScopes[0].topic_ids).toEqual(["topic-ai", "topic-energy"]);
  expect(state.savedScopes[0].source_ids).toEqual(["ai-source", "energy-source"]);
  await page.getByRole("button", { name: "Edit AI topic", exact: true }).click();
  let dialog = page.getByRole("dialog", { name: "Edit AI", exact: true });
  await dialog.getByLabel("Keywords", { exact: true }).fill("model, research");
  await dialog.getByRole("button", { name: "Save topic", exact: true }).click();
  await expect.poll(() => state.savedTopics.length).toBe(1);
  expect(state.savedTopics[0].keywords).toEqual(["model", "research"]);
  await dialog.getByRole("spinbutton", { name: "AI News fetch interval (minutes)", exact: true }).fill("45");
  await dialog.getByRole("button", { name: "Save interval", exact: true }).click();
  await expect.poll(() => state.savedConnections.length).toBe(1);
  expect(state.savedConnections[0].interval_minutes).toBe(45);
  await dialog.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Add source", exact: true }).click();
  dialog = page.getByRole("dialog", { name: "Add source", exact: true });
  await dialog.getByLabel("Source name", { exact: true }).fill("Research Lab");
  await dialog.getByLabel("Website or feed address", { exact: true }).fill("https://fixture.example/research.xml");
  await dialog.getByRole("button", { name: "Find", exact: true }).click();
  await expect(dialog.getByRole("region", { name: "Latest items", exact: true })).toBeVisible();
  await dialog.getByLabel("Category tags", { exact: true }).fill("Research, AI");
  await dialog.getByRole("button", { name: "Save source", exact: true }).click();
  await expect.poll(() => state.savedSources.length).toBe(1);
  await expect(page.getByRole("button", { name: "Edit Research Lab source", exact: true })).toBeVisible();
  expect(state.produced).toEqual([]); expect(state.prepared).toEqual([]); expect(state.rendered).toEqual([]); expect(state.completed).toEqual([]);
  await expect(page).not.toHaveURL(/\/admin/);
});

test("stale owned station metadata requires reloading the saved version", async ({ page }) => {
  const state = await stationFixture(page, { conflict: true });
  await openDirectory(page);
  await openStation(page, "My Research Desk");
  await openStudio(page, "Details");
  await page.getByLabel("Station name", { exact: true }).fill("Stale draft");
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expect(page.getByText("Station settings changed in another window. Reload before saving.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Save station", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Reload station", exact: true }).click();
  await expect(page.getByLabel("Station name", { exact: true })).toHaveValue("A newer saved station");
  await page.getByLabel("Station name", { exact: true }).fill("A reviewed briefing");
  await page.getByRole("button", { name: "Save station", exact: true }).click();
  await expect(page.getByRole("heading", { name: "A reviewed briefing", exact: true })).toBeVisible();
  expect(state.saved[1].settings_version).toBe(2);
});

test("mobile station creation and editing keep the document fixed", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await stationFixture(page);
  await openSection(page, "Stations");
  await page.getByRole("button", { name: "Create station", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Create your station", exact: true });
  await dialog.getByLabel("Station name", { exact: true }).fill("Mobile station");
  await dialog.getByRole("button", { name: "Create station", exact: true }).scrollIntoViewIfNeeded();
  const checkViewport = async () => { const value = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, height: document.documentElement.scrollHeight, viewportWidth: innerWidth, viewportHeight: innerHeight })); expect(value.width).toBe(value.viewportWidth); expect(value.height).toBe(value.viewportHeight); };
  await checkViewport();
  await dialog.getByRole("button", { name: "Create station", exact: true }).click();
  await openStudio(page, "Sources");
  await page.getByRole("button", { name: "Add source", exact: true }).scrollIntoViewIfNeeded();
  await checkViewport();
  await expect(page.getByRole("contentinfo", { name: "Persistent player" })).toBeVisible();
});

test("late startup station responses cannot replace a newly selected station or clear its waiting state", async ({ page }) => {
  let releaseStartup!: () => void, releaseSelected!: () => void;
  const startupStoriesGate = new Promise<void>(resolve => { releaseStartup = resolve; });
  const selectedSelectionGate = new Promise<void>(resolve => { releaseSelected = resolve; });
  const state = await stationFixture(page, { startupStoriesGate, selectedSelectionGate });
  await expect.poll(() => state.requestedStories.includes("ai-tech")).toBeTruthy();
  await openDirectory(page);
  await openStation(page, "My Research Desk");
  await page.getByRole("button", { name: "Listen now", exact: true }).click();
  await expect.poll(() => state.requestedSelections.includes("my-desk")).toBeTruthy();
  await expect(page.getByRole("heading", { name: "My Research Desk", exact: true })).toBeVisible();
  await expect(page.getByText("Preparing your station", { exact: false })).toBeVisible();
  releaseStartup();
  await page.waitForTimeout(300);
  await expect(page.getByText("Preparing your station", { exact: false })).toBeVisible();
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toHaveCount(0);
  await expect(page.getByText("The AI Signal lead story", { exact: true })).toHaveCount(0);
  expect(state.rendered).toEqual([]);
  expect(state.prepared).toEqual([]);
  expect(state.produced).toEqual([]);
  releaseSelected();
  const footer = player(page);
  await expect(footer.getByText("My Research Desk lead story", { exact: true })).toBeVisible();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect(page.getByText("Preparing your station", { exact: false })).toHaveCount(0);
  expect(state.rendered).toEqual(["/v1/segments/my-desk-segment/audio"]);
  expect(state.prepared).toEqual(["my-desk"]);
  expect(state.rendered.some(path => path.includes("ai-tech"))).toBeFalsy();
  expect(state.produced).toEqual([]);
});

test("cross-station history replay switches the story library and stays standalone", async ({ page }) => {
  const state = await stationFixture(page, { historyStationId: "my-desk" });
  await openSection(page, "Stories");
  await page.getByRole("textbox", { name: "Search the story library" }).fill("The AI Signal");
  await expect(page.locator(".library-story")).toHaveCount(1);
  await expect(page.locator(".library-story").getByRole("heading", { name: "The AI Signal lead story", exact: true })).toBeVisible();
  await openAccountPage(page, "Your listening");
  await page.getByRole("button", { name: "Play again: My Research Desk lead story", exact: true }).click();
  const footer = player(page);
  await expect(footer.getByText("My Research Desk lead story", { exact: true })).toBeVisible();
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await openSection(page, "Stories");
  await expect(page.getByRole("textbox", { name: "Search the story library" })).toHaveValue("");
  await expect(page.locator(".library-story")).toHaveCount(1);
  await expect(page.locator(".library-story").getByRole("heading", { name: "My Research Desk lead story", exact: true })).toBeVisible();
  await expect(page.locator(".library-story").getByRole("heading", { name: "The AI Signal lead story", exact: true })).toHaveCount(0);
  await expect.poll(() => state.requestedStories.filter(id => id === "my-desk").length).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(page.locator(".nav-count")).toHaveCount(0);
  expect(state.rendered).toEqual(["/v1/segments/my-desk-segment/audio"]);
  expect(state.produced).toEqual([]);
  expect(state.prepared).toEqual([]);
  expect(state.completed).toEqual([]);
  await expect(footer.getByRole("button", { name: "Pause", exact: true })).toBeVisible();
});

test("a station already preparing offers no second start from its page, and preparation completes in place", async ({ page }) => {
  let releaseAudio!: () => void;
  const audioGate = new Promise<void>(resolve => { releaseAudio = resolve; });
  const state = await stationFixture(page, { audioGate });
  await page.getByRole("button", { name: "Play", exact: true }).first().click();
  await expect.poll(() => state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio"]);
  const footer = page.getByRole("contentinfo", { name: "Persistent player" });
  await expect(page.getByRole("main").locator(".station-wait").getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  await expect(footer).toHaveCount(0);
  await openDirectory(page);
  await expect(footer).toHaveCount(0);
  await openStation(page, "The AI Signal");
  const preparing = page.getByRole("button", { name: "Preparing…", exact: true });
  await expect(preparing).toBeDisabled();
  await expect(preparing).toHaveAttribute("data-preparing", "true");
  await expect(preparing.locator(".loading-indicator")).toHaveCount(0);
  await expect(preparing.locator(".play-pause-icon")).toHaveAttribute("data-playing", "true");
  await expect(page.getByRole("button", { name: "Listen now", exact: true })).toHaveCount(0);
  await expect(page).toHaveURL(/\/stations\/ai-tech$/);
  await expect(footer).toHaveCount(0);
  expect(state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio"]);
  expect(state.prepared).toEqual(["ai-tech"]);
  expect(state.failedAudio).toEqual([]);
  releaseAudio();
  await expect(player(page).getByRole("button", { name: "Pause", exact: true })).toBeVisible();
  expect(state.rendered).toEqual(["/v1/segments/ai-tech-segment/audio"]);
  expect(state.prepared).toEqual(["ai-tech"]);
  expect(state.produced).toEqual([]);
  expect(state.failedAudio).toEqual([]);
  expect(state.completed).toEqual([]);
});

for (const viewport of [{name:"desktop",width:1440,height:900},{name:"mobile",width:390,height:844}]) test(`private agent station ${viewport.name} keeps its fixed source and audience`, async ({ page }) => {
  await page.setViewportSize(viewport);
  const state = await stationFixture(page, {agentSession:true});
  await openSection(page, "Stations");
  await openStation(page, "My Research Desk");
  await expect(page.getByRole("heading", {name:"Private agent reports",exact:true})).toBeVisible();
  await expect(page.getByRole("link", {name:/AI News/})).toHaveCount(0);
  await openStudio(page, "Details");
  await expect(page.getByRole("checkbox", {name:/Share with the community/})).toBeDisabled();
  await expect(page.getByRole("checkbox", {name:/Share with the community/})).not.toBeChecked();
  await openStudio(page, "Selection rules");
  await page.getByRole("button", {name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("group", {name:"Eligible topics",exact:true})).toHaveCount(0);
  await expect(page.getByRole("group", {name:"Publisher priorities",exact:true})).toHaveCount(0);
  await expect(page.getByLabel("Stories lined up at once",{exact:true})).toBeVisible();
  await openStudio(page, "Sources");
  await expect(page.getByRole("navigation", { name: "Studio sections", exact: true }).getByRole("link", { name: "Sources", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByText("This station follows reviewed updates from your agent sessions.", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", {name:"Save topics & sources",exact:true})).toHaveCount(0);
  await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollHeight<=innerHeight&&document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  if(process.env.FINALFM_AGENT_STATION_CAPTURE_DIR) await page.screenshot({path:`${process.env.FINALFM_AGENT_STATION_CAPTURE_DIR}/agent-session-${viewport.name}.png`});
  expect(state.saved).toEqual([]);expect(state.savedScopes).toEqual([]);expect(state.produced).toEqual([]);expect(state.prepared).toEqual([]);expect(state.rendered).toEqual([]);
});
