import { test, expect, type Page } from "@playwright/test";
import { FiniteFixture } from "./fixtures/finite-listening";
import { hiddenSelection as serverSelection } from "./fixtures/hidden-selection";
import type {} from "./fixtures/coverage-listening-app";
import type { SelectionRequest, StationCandidate, StationSelection } from "../src/lib/finite-api";

const coverageFields = ["passed_coverage_ids", "completed_coverage_ids", "known_coverage_ids", "prepared_coverage_ids"] as const;
const invalidCoverage = (options: SelectionRequest) => coverageFields.some(field => {
  const ids = options[field] || [];
  return ids.some(id => typeof id !== "string" || !/^[a-f0-9]{24}$/.test(id)) || new Set(ids).size !== ids.length;
});

async function openCoverageListening(page: Page) {
  await page.route("**/__coverage_listening__", route => route.fulfill({ contentType: "text/html", body: `<!doctype html><html><body><div id="root"></div><script type="module">
    const refresh = (await import('/@react-refresh')).default;
    refresh.injectIntoGlobalHook(window); window.$RefreshReg$ = () => {}; window.$RefreshSig$ = () => type => type; window.__vite_plugin_react_preamble_installed__ = true;
    await import('/tests/fixtures/coverage-listening-app.tsx');
    </script></body></html>` }));
  await page.goto("/__coverage_listening__");
  await page.waitForFunction(() => !!window.coverageListening?.preview);
  await page.evaluate(async () => {
    window.coverageListening.begin("ai-tech");
    const next = await window.coverageListening.next(new AbortController().signal);
    if (!next.entry) throw new Error("Missing active fixture entry");
    window.coverageListening.pin(next.entry);
    window.coverageActive = next.entry;
    window.coverageWindow = { requested: [] };
  });
}

// Drive the actual hook and HTTP serialization with strict API validation.
// Repeated preparation is reachable after a failed recording or pause/resume;
// a retained hidden target must not be appended twice on either path.
for (const reason of ["incoming", "breaking", "visible-control"] as const) {
  test(`retaining a ${reason} production target twice keeps coverage sets unique`, async ({ page }, testInfo) => {
    const errors: string[] = [];
    page.on("pageerror", error => errors.push(error.message));
    const fixture = new FiniteFixture("2026-10-26T16:00:00Z"), station = "ai-tech";
    const make = (id: string, ready: boolean) => fixture.candidate(station, {
      id: `segment-${id}`, story_id: `story-${id}`, title: `Fixture ${id}`, mode: "new",
    }, { script: true, audio: ready });
    const active = make("active", true);
    const first = structuredClone(serverSelection.selected!), second = structuredClone(serverSelection.upcoming[0]);
    const pending = structuredClone(serverSelection.production_targets![0]);
    pending.breaking = reason === "breaking";
    let arrived = reason === "breaking";
    const requests: { path: string; options: SelectionRequest }[] = [];
    const invalid: typeof requests = [];
    const selection = (request: SelectionRequest): StationSelection => {
      const available = (reason === "visible-control" && arrived ? [active, first] : [active, first, second]).filter(value => value.publication_id !== request.active_publication_id);
      const known = [...new Set([...(request.known_coverage_ids || []), ...[active, first, second].map(value => value.coverage_id), ...(arrived ? [pending.coverage_id] : [])])];
      const incoming = arrived && request.baseline_complete && !request.known_coverage_ids?.includes(pending.coverage_id) ? [pending.coverage_id] : [];
      const visible: StationCandidate[] = reason === "visible-control" && arrived ? [available[0], pending] : available.slice(0, 2);
      return { station_id: station, at: fixture.stamp, policy_version: "station-unheard-v3-scored", preparation_depth: serverSelection.preparation_depth,
        state: "ready", selected: visible[0], upcoming: visible.slice(1),
        production_targets: arrived ? [pending] : [], known_coverage: known, baseline_complete: true,
        incoming, incoming_count: incoming.length, source_health: { state: "healthy", connections: [] } };
    };
    await page.route("**/v1/**", async route => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "local", authenticated: false } });
      if (path.endsWith("/selection") || path.endsWith("/prepare")) {
        const body = route.request().postDataJSON();
        const options: SelectionRequest = path.endsWith("/prepare") ? body.selection : body;
        const observed = { path, options }; requests.push(observed);
        if (invalidCoverage(options)) {
          invalid.push(observed);
          return route.fulfill({ status: 400, json: { error: "invalid_selection", message: "Coverage sets must contain unique canonical coverage IDs." } });
        }
        if (path.endsWith("/selection")) return route.fulfill({ json: selection(options) });
        // A failed recording remains unheard/pending. No fabricated malformed ID
        // or duplicate is ever supplied by the server, including this response.
        const preparedSegment = { id: "fixture-prepared-hidden", story_id: pending.story_id, title: pending.title, mode: "recap" };
        const association = { ...fixture.coverage(station, preparedSegment), coverage: pending.coverage, coverage_id: pending.coverage_id };
        Object.assign(pending, { segment_id: preparedSegment.id, publication_id: association.publication_id, script_ready: true });
        return route.fulfill({ json: { candidate: pending,
          segment: { ...preparedSegment, review: "approved", turns: [] },
          show: { id: "fixture-pending-show", channel_id: station, items: [{ position: 0, segment_id: preparedSegment.id, coverage: association }] },
          preparation_error: { code: "speech_unavailable", message: "Fixture recording is still unavailable." },
        } });
      }
      if (path.startsWith("/v1/segments/")) {
        const candidate = [active, first, second, pending].find(value => path.endsWith(value.segment_id!));
        return route.fulfill({ json: { id: candidate!.segment_id, story_id: candidate!.story_id, title: candidate!.title, review: "approved", turns: [] } });
      }
      throw new Error(`Unexpected API request: ${path}`);
    });
    await openCoverageListening(page);
    arrived = true;
    for (let attempt = 0; attempt < 2; attempt++) {
      await page.evaluate(async () => {
        await window.coverageListening.prepareAhead(new AbortController().signal, window.coverageActive, true, () => {}, window.coverageWindow);
      });
    }
    const error = await page.evaluate(async () => {
      try { await window.coverageListening.refresh(new AbortController().signal); return ""; }
      catch (error) { return (error as Error).message; }
    });
    await testInfo.attach("coverage-requests", { contentType: "application/json", body: JSON.stringify({ reason, invalid, requests, error }, null, 2) });
    expect(error, "Valid unique server candidates must not poison the next selection request").toBe("");
    expect(invalid).toEqual([]);
    const pins = requests.filter(value => value.path.endsWith("/selection")).at(-1)!.options.prepared_coverage_ids;
    expect(pins).toEqual([pending.coverage_id]);
    expect(requests.filter(value => value.path.endsWith("/prepare"))).toHaveLength(2);
    expect(errors).toEqual([]);
  });
}

test("selection and preparation serialize all four coverage sets as stable canonical IDs", async ({ page }, testInfo) => {
  const fixture = new FiniteFixture("2026-10-26T16:00:00Z"), station = "ai-tech";
  const active = fixture.candidate(station, { id: "active", story_id: "active", title: "Active fixture", mode: "new" }, { audio: true });
  const first = serverSelection.selected.coverage_id, second = serverSelection.upcoming[0].coverage_id;
  // Corrupt/legacy browser data and malformed responses must not become wire
  // IDs. Include non-strings to exercise runtime validation beyond TS types.
  const dirty = [second, "", first.toUpperCase(), first, second, null, undefined, 1234, "a".repeat(23), "a".repeat(25), `${first}\n`, `${first}\r\n`] as unknown as string[];
  let targets: StationCandidate[] = [];
  const requests: { path: string; options: SelectionRequest }[] = [];
  const invalid: typeof requests = [], errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/v1/**", async route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "local", authenticated: false } });
    if (path === "/v1/segments/active") return route.fulfill({ json: { id: "active", story_id: "active", title: "Active fixture", review: "approved", turns: [] } });
    if (path.endsWith("/selection") || path.endsWith("/prepare")) {
      const body = route.request().postDataJSON(), options: SelectionRequest = path.endsWith("/prepare") ? body.selection : body;
      const observed = { path, options }; requests.push(observed);
      if (invalidCoverage(options)) {
        invalid.push(observed);
        return route.fulfill({ status: 400, json: { error: "invalid_selection", message: "Coverage sets must contain unique canonical coverage IDs." } });
      }
      if (path.endsWith("/prepare")) return route.fulfill({ status: 400, json: { error: "fixture_unavailable", message: "Fixture target remains unprepared." } });
      return route.fulfill({ json: {
        station_id: station, at: fixture.stamp, policy_version: "station-unheard-v3-scored", preparation_depth: 1,
        state: "ready", selected: options.active_publication_id ? undefined : active, upcoming: [],
        production_targets: targets, known_coverage: dirty, baseline_complete: true, incoming: [], incoming_count: 0,
        source_health: { state: "healthy", connections: [] },
      } satisfies StationSelection });
    }
    throw new Error(`Unexpected API request: ${path}`);
  });
  await openCoverageListening(page);
  await page.evaluate(dirty => {
    window.coverageCompletions = dirty;
    for (const id of dirty) window.coverageListening.pass({ ...window.coverageActive, coverage: { ...window.coverageActive.coverage!, coverage_id: id } });
  }, dirty);
  // The same malformed candidates contaminate the retained preparation order.
  // Failed target requests keep it available for the next selection read.
  for (const id of dirty) {
    targets = [{ ...serverSelection.production_targets[0], coverage_id: id, breaking: true }];
    await page.evaluate(async () => {
      await window.coverageListening.prepareAhead(new AbortController().signal, window.coverageActive, true, () => {}, window.coverageWindow);
    });
  }
  await page.evaluate(async () => {
    await window.coverageListening.prepareAhead(new AbortController().signal, window.coverageActive, true, () => {}, window.coverageWindow);
    await window.coverageListening.refresh(new AbortController().signal);
    await window.coverageListening.prepareAhead(new AbortController().signal, window.coverageActive, true, () => {}, window.coverageWindow);
  });
  await testInfo.attach("coverage-requests", { contentType: "application/json", body: JSON.stringify(requests, null, 2) });
  const selection = requests.filter(request => request.path.endsWith("/selection")).at(-1)!.options;
  const preparation = requests.filter(request => request.path.endsWith("/prepare")).at(-1)!.options;
  for (const field of coverageFields) {
    expect(selection[field], `selection ${field}`).toEqual([second, first]);
    expect(preparation[field], `preparation ${field}`).toEqual([second, first]);
  }
  expect(invalid).toEqual([]);
  expect(errors).toEqual([]);
  // Normalizing a request must preserve pending local completion evidence.
  expect(await page.evaluate(() => window.coverageCompletions)).toEqual(dirty);
});
