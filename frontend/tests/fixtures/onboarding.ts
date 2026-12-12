import { e2eOrigin } from "./origin";
import { expect, type BrowserContext, type Route } from "@playwright/test";
import type { Channel, CreatorDraft, Segment, StationOptions } from "../../src/lib/models";
import type { Onboarding, OnboardingChange, OnboardingFlow } from "../../src/lib/onboarding-api";
import { fixtureAccess } from "./access";
import { FiniteFixture } from "./finite-listening";

export const onboardingHosts = [
  { id: "mara", name: "Mara", role: "anchor", voice: "Sulafat", personality: "Clear and grounded." },
  { id: "jules", name: "Jules", role: "co-host", voice: "Puck", personality: "Curious and practical." },
];
const stamp = "2026-10-05T12:00:00Z", origin = e2eOrigin, cookie = "finalfm-onboarding-fixture";
const clone = <T,>(value: T): T => structuredClone(value);
export function onboardingSeed(): Onboarding {
  return {
    listening: { revision: 0, status: "not_started", step: 0, choices: { topic_ids: [], station_id: "" } },
    creation: { revision: 0, status: "not_started", step: 0, choices: { purpose: "", name: "", visibility: "private", source_mode: "original_only", source_ids: [], topic_ids: [], hosts: clone(onboardingHosts), station_id: "", draft_id: "" } },
    topics: [], stations: [], can_create: true,
  };
}
// Established playback fixtures deliberately represent accounts that dismissed
// both page guides. New-user flow tests use the unstarted seed below.
export function existingOnboarding(): Onboarding {
  const value = onboardingSeed(); value.listening.status = "dismissed"; value.creation.status = "dismissed";
  value.listening.revision = 1; value.creation.revision = 1; return value;
}
function silence() {
  const size = 60 * 8000 * 2, data = Buffer.alloc(44 + size);
  data.write("RIFF", 0); data.writeUInt32LE(36 + size, 4); data.write("WAVEfmt ", 8); data.writeUInt32LE(16, 16); data.writeUInt16LE(1, 20); data.writeUInt16LE(1, 22); data.writeUInt32LE(8000, 24); data.writeUInt32LE(16000, 28); data.writeUInt16LE(2, 32); data.writeUInt16LE(16, 34); data.write("data", 36); data.writeUInt32LE(size, 40); return data;
}
export class OnboardingFixture {
  progress = new Map<string, Onboarding>();
  plan: "free" | "creator" | "studio" = "studio";
  local = false;
  noStarters = false;
  emptyStation = false;
  audioUnavailable = false;
  prepareGate: Promise<void> | undefined;
  changeGate: Promise<void> | undefined;
  gatedAccount = "a";
  requests: { account: string; path: string; method: string; body?: unknown }[] = [];
  errors: string[] = [];
  failures: string[] = [];
  expiresAt = new Date(Date.now() + 3600000).toISOString();
  prepare: string[] = [];
  ready = new Set<string>();
  drafts: CreatorDraft[] = [];
  channels: Channel[] = [
    this.station("ai-tech", "The AI Signal", "topic-ai"),
    this.station("energy", "The Energy Exchange", "topic-energy"),
  ];
  options: StationOptions = {
    topics: [{ id: "topic-ai", name: "AI & technology", description: "Models, software and the people building them.", keywords: [], enabled: true, version: 1 }, { id: "topic-energy", name: "Energy", description: "Power, infrastructure and a changing climate.", keywords: [], enabled: true, version: 1 }],
    sources: [{ id: "catalog-ai", name: "Fixture AI journal", kind: "rss", access: "public", categories: ["AI"], enabled: true, version: 1 }, { id: "catalog-energy", name: "Fixture Energy journal", kind: "rss", access: "public", categories: ["Energy"], enabled: true, version: 1 }], connections: [], can_catalog_edit: false,
  };
  finite = new FiniteFixture(stamp);
  private station(id: string, name: string, topicID: string): Channel {
    return { id, name, description: `Fictional ${name.toLowerCase()} conversations for a local browser fixture.`, hosts: clone(onboardingHosts), settings_version: 1, labels: [topicID === "topic-ai" ? "AI" : "Energy"], topic_ids: [topicID], source_ids: [topicID === "topic-ai" ? "catalog-ai" : "catalog-energy"], visibility: "public", category: "public", owned: false, can_edit: false, source_mode: "catalog", publication_mode: "automatic", curation: { stories_per_show: 5, max_age_hours: 168, max_segment_seconds: 180, diversity: "balanced" } };
  }
  account(account = "a") {
    if (!this.progress.has(account)) this.progress.set(account, onboardingSeed());
    return this.progress.get(account)!;
  }
  response(account: string): Onboarding {
    const value = clone(this.account(account)); value.topics = clone(this.options.topics); value.can_create = this.plan !== "free" || this.local;
    value.stations = this.noStarters ? [] : this.channels.filter(station => !station.owned).map(station => ({ id: station.id, name: station.name, description: station.description, topic_ids: station.topic_ids || [], matched_topic_ids: (station.topic_ids || []).filter(id => value.listening.choices.topic_ids.includes(id)) })).sort((a, b) => b.matched_topic_ids.length - a.matched_topic_ids.length || a.name.localeCompare(b.name));
    return value;
  }
  segment(station: Channel): Segment {
    return { id: `${station.id}-segment`, channel_id: station.id, story_id: `${station.id}-story`, story_version: 1, title: `${station.name}: fictional source excerpt`, hosts: station.hosts, mode: "new", sources: [], turns: [{ host_id: "mara", text: "This is a fictional preview for a local browser test.", kind: "fact", source_ids: [] }], created_at: stamp, estimated_seconds: 60, writer: "fixture", review: "source-excerpt-preview" };
  }
  async attach(context: BrowserContext, account = "a", theme: "light" | "dark" = "light") {
    await context.addCookies([{ name: cookie, value: account, url: origin, httpOnly: true, sameSite: "Lax" }]);
    await context.addInitScript(theme => {
      try { localStorage.setItem("finalfm.theme", theme); localStorage.setItem("finalfm.listener", "fixture-local"); } catch { /* New blank tabs do not yet have an origin. */ }
      const target = window as Window & { onboardingAborted: string[] }; target.onboardingAborted = [];
      const original = window.fetch;
      window.fetch = (input, options) => {
        const path = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
        if (options?.signal && /\/onboarding\/(?:listening|creation)$/.test(path)) options.signal.addEventListener("abort", () => target.onboardingAborted.push(new URL(path, location.origin).pathname), { once: true });
        return original(input, options);
      };
    }, theme);
    context.on("page", page => { page.on("pageerror", error => this.errors.push(error.message)); page.on("requestfailed", request => this.failures.push(new URL(request.url()).pathname)); });
    await context.route("**/v1/**", route => this.route(route));
  }
  private async route(route: Route) {
    const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method(), body = request.postData() ? request.postDataJSON() : undefined;
    const account = this.local ? "local" : request.headers().cookie?.match(new RegExp(`(?:^|; )${cookie}=([^;]+)`))?.[1] || "";
    this.requests.push({ account, path, method, body });
    const json = (value: unknown, status = 200, headers?: Record<string, string>) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(value) });
    const session = (who = account) => this.local ? { mode: "local", authenticated: false } : who ? { mode: "invited", authenticated: true, principal: { account_id: `account-${who}`, listener_id: `listener-${who}`, role: "listener", handle: who === "a" ? "QuietRiver" : "PaperMoon" }, expires_at: this.expiresAt, access: fixtureAccess(this.plan) } : { mode: "invited", authenticated: false };
    if (path === "/v1/auth/session") return json(session());
    if (path === "/v1/auth/logout") return json(session(""), 200, { "Set-Cookie": `${cookie}=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax` });
    if (path === "/v1/auth/exchange") return json(session("b"), 200, { "Set-Cookie": `${cookie}=b; Path=/; HttpOnly; SameSite=Lax` });
    expect(account).not.toBe("");
    if (!this.local) { expect(request.headers()["x-finalfm-listener"]).toBeUndefined(); expect(request.headers()["x-finalfm-admin"]).toBeUndefined(); expect(url.searchParams.has("listener")).toBe(false); }
    const onboarding = path.match(/^\/v1\/listeners\/([^/]+)\/onboarding(?:\/(listening|creation))?$/);
    if (onboarding) {
      expect(onboarding[1]).toBe(this.local ? "fixture-local" : `listener-${account}`);
      if (method === "GET") return json(this.response(account));
      const flow = onboarding[2] as OnboardingFlow, saved = this.account(account)[flow], change = body as OnboardingChange & { revision: number };
      if (change.action === "dismiss" && (change.step !== undefined || change.listening || change.creation)) return json({ error: "invalid_onboarding", message: "Dismissal retains saved choices." }, 400);
      if (account === this.gatedAccount) await this.changeGate;
      if (flow === "creation" && this.plan === "free" && !this.local && change.action !== "dismiss") return json({ error: "plan_required", message: "Creator or Studio access is required." }, 403);
      if (saved.revision !== change.revision) return json({ error: "onboarding_changed", message: "Setup changed in another window. Reload saved choices before continuing." }, 409);
      if (change[flow]) Object.assign(saved, { choices: clone(change[flow]) });
      if (change.step !== undefined) saved.step = change.step;
      if (change.action === "start" || change.action === "resume") saved.status = "in_progress";
      if (change.action === "dismiss") saved.status = "dismissed";
      if (change.action === "complete") saved.status = "completed";
      saved.revision++; return json(this.response(account));
    }
    if (path === "/v1/channels") {
      if (method === "POST") { const station: Channel = { ...clone(this.channels[0]), ...body, id: `created-${this.channels.length - 1}`, labels: [], hosts: clone(onboardingHosts), owned: true, can_edit: true, owner_id: `account-${account}`, category: "my" }; this.channels.push(station); return json(station, 201); }
      return json(this.channels.filter(station => !station.owned || station.owner_id === `account-${account}`));
    }
    if (path === "/v1/topics") return json(this.options.topics);
    if (path === "/v1/capabilities") return json({ ai_generated: false, recorded_audio: true, text: { name: "fixture", mode: "preview" }, speech: { name: "fixture", mode: "preview" } });
    if (path === "/v1/news/status" || path.endsWith("/news/status")) return json({ enabled: true, refreshing: false, producing: false, interval_seconds: 120, feed_errors: [] });
    if (path === "/v1/stories") return json([]);
    if (path.endsWith("/preferences")) return json({ version: 1, favorite_station_ids: [], playback_rate: 1, volume: .8, transition_style: "cue" });
    if (path.endsWith("/completed") && method === "GET") return json([]);
    if (path.includes("/sessions/")) return json({ ...body, session_id: path.split("/").at(-1), started_at: stamp, updated_at: stamp });
    const listening = path.match(/^\/v1\/listeners\/([^/]+)\/stations\/([^/]+)\/(.+)$/);
    if (listening) {
      const station = this.channels.find(station => station.id === listening[2])!, segment = this.segment(station), coverage = this.finite.coverage(station.id, segment);
      if (listening[3] === "selection") return json(this.finite.selection(listening[1], station.id, station.owned || this.emptyStation ? [] : [this.finite.candidate(station.id, segment, { script: true, audio: this.ready.has(station.id) })], body));
      if (listening[3] === "prepare") { this.prepare.push(station.id); await this.prepareGate; if (this.audioUnavailable) return json({ error: "speech_unavailable", message: "The recording is unavailable. Please try another station." }, 503); this.ready.add(station.id); return json(this.finite.prepared(station.id, segment, { id: `${station.id}-show`, channel_id: station.id, hosts: station.hosts, writer: "fixture", created_at: stamp, items: [{ position: 0, segment_id: segment.id, story_id: segment.story_id, title: segment.title, mode: "new", breaking: false, bridge_after: [] }] })); }
      if (listening[3].endsWith("/coverage")) return json(coverage);
    }
    const channel = path.match(/^\/v1\/channels\/([^/]+)(?:\/(.+))?$/);
    if (channel) {
      const station = this.channels.find(station => station.id === channel[1]); if (!station) return json({ error: "not_found" }, 404);
      if (!channel[2]) return json(station);
      if (channel[2] === "options") return json(this.options);
      if (channel[2] === "publications") return json([]);
      if (channel[2] === "drafts") {
        if (method === "GET") return json(this.drafts.filter(draft => draft.station_id === station.id));
        const draft: CreatorDraft = { id: `draft-${this.drafts.length + 1}`, station_id: station.id, revision: 1, origin: "creator", story_id: "fictional-original", story_snapshot: { id: "fictional-original", title: "", summary: "", sources: [], labels: [], version: 1, latest_published_at: stamp, updated_at: stamp, importance: .5, breaking: false }, evidence: [], content: { title: "", context: "", references: [], turns: [] }, word_ceiling: 1500, turn_ceiling: 24, review: "creator-authored-unreviewed", created_at: stamp, updated_at: stamp };
        this.drafts.push(draft); return json(draft, 201);
      }
      if (channel[2].startsWith("drafts/")) { const draft = this.drafts.find(draft => draft.id === channel[2]!.split("/")[1]); if (!draft) return json({ error: "not_found" }, 404); if (method === "PATCH") Object.assign(draft, { content: body.content, revision: draft.revision + 1 }); return json(draft); }
    }
    const segment = this.channels.map(station => this.segment(station)).find(segment => path === `/v1/segments/${segment.id}`);
    if (segment) return json(segment);
    if (path.endsWith("/audio") && method === "GET") return route.fulfill({ contentType: "audio/wav", body: silence() });
    return json([]);
  }
}
