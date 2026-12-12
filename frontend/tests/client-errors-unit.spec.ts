import { expect, test, type Page } from "@playwright/test";

type Diagnostic = { kind: string; name: string; code: string; frame: string; route: string; build: string; client: string; play_id?: string; station_id?: string };
type ErrorProbe = Window & {
  diagnostics: typeof import("../src/lib/client-errors");
  keepalives: boolean[];
  collectorCleanup: () => void;
};

async function fixture(page: Page, guest = false) {
  const requests: { path: string; body: { device_id?: string; errors: Diagnostic[] } }[] = [];
  const time = new Date("2026-10-26T12:00:00Z");
  await page.clock.install({ time }); await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await page.route("**/client-errors-contract", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Structured error fixture</title>" }));
  await page.route("**/v1/auth/session", route => route.fulfill({ json: guest ? { mode: "invited", authenticated: false } : { mode: "local", authenticated: false } }));
  await page.route("**/client-errors", route => {
    requests.push({ path: new URL(route.request().url()).pathname, body: route.request().postDataJSON() });
    return route.fulfill({ json: { accepted: requests.at(-1)!.body.errors.length, dropped: 0 } });
  });
  await page.goto("/client-errors-contract");
  await page.evaluate(async () => {
    const { discoverSession } = await import("/src/lib/session.ts");
    await discoverSession();
    const probe = window as ErrorProbe;
    probe.keepalives = [];
    const original = window.fetch;
    window.fetch = (input, init) => { if (String(input).endsWith("/client-errors")) probe.keepalives.push(init?.keepalive ?? false); return original(input, init); };
    probe.diagnostics = await import("/src/lib/client-errors.ts");
    probe.collectorCleanup = probe.diagnostics.installClientErrors();
    probe.diagnostics.setClientErrorRoute("/stations/:stationId");
    probe.diagnostics.setClientErrorContext(() => ({ play_id: "fixture-play", station_id: "fixture-station" }));
  });
  return requests;
}

test("window failures and media errors are structured, deduplicated and flushed together", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const script = document.createElement("script");
    script.textContent = 'throw new TypeError("private article https://private.test/person?token=secret")';
    document.head.append(script);
    void Promise.reject(new RangeError("secret rejection https://private.test/?email=person"));
    const collector = (window as ErrorProbe).diagnostics;
    collector.recordClientError("media_error", { name: "MediaError", message: "secret native media failure" }, "3");
    collector.recordClientError("media_error", { name: "MediaError", message: "another secret" }, "3");
  });
  await page.clock.runFor(2);
  expect(requests).toEqual([]);
  await page.clock.runFor(10_000);
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].path).toMatch(/^\/v1\/listeners\/[A-Za-z0-9_-]+\/client-errors$/);
  expect(requests[0].body).toEqual({ errors: expect.arrayContaining([
    { kind: "js_error", name: "TypeError", code: "", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
    { kind: "unhandled_rejection", name: "RangeError", code: "", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
    { kind: "media_error", name: "MediaError", code: "3", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
  ]) });
  expect(requests[0].body.errors).toHaveLength(3);
  expect(JSON.stringify(requests)).not.toMatch(/private|secret|message|stack|https?:/);
});

test("only our first bundled stack frame is kept and its column does not evade deduplication", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const collector = (window as ErrorProbe).diagnostics;
    const make = (column: number) => ({ name: "TypeError", stack: `TypeError: private https://private.test/message.js:8:9\n    at external (https://other.test/assets/index-ZX0OnBQj.js:8:9)\n    at legacy (${location.origin}/assets/old.js:1:2)\n    at app (${location.origin}/assets/Info.es-f6i_fMBW.js?token=private:12:${column})\n    at later (${location.origin}/assets/index-ZX0OnBQj.js:14:5)` });
    collector.recordClientError("js_error", make(3));
    collector.recordClientError("js_error", make(99));
    collector.recordClientError("autoplay_blocked", { name: "NotAllowedError" }, "autoplay_blocked");
    collector.recordClientError("first_audio_failed", { name: "person@example.test" }, "https://private.test");
    collector.setClientErrorRoute("/stations/private-station");
    collector.recordClientError("recording_retry_exhausted", { name: "NetworkError" });
    window.dispatchEvent(new Event("pagehide"));
  });
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].body.errors).toEqual([
    { kind: "js_error", name: "TypeError", code: "", frame: "Info.es-f6i_fMBW.js:12:3", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
    { kind: "autoplay_blocked", name: "NotAllowedError", code: "autoplay_blocked", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
    { kind: "first_audio_failed", name: "Other", code: "", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
    { kind: "recording_retry_exhausted", name: "NetworkError", code: "", frame: "", route: "other", build: "development", client: "desktop_browser", play_id: "fixture-play", station_id: "fixture-station" },
  ]);
  expect(await page.evaluate(() => (window as ErrorProbe).keepalives)).toEqual([true]);
  expect(JSON.stringify(requests)).not.toMatch(/private|https?:|token|message|stack/);
});

test("report details retain only the route template in diagnostics", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const collector = (window as ErrorProbe).diagnostics;
    history.pushState({}, "", "/admin/reports/private-report-id");
    collector.setClientErrorRoute("/admin/reports/:reportId");
    collector.recordClientError("js_error", { name: "Error" }, "template");
    collector.setClientErrorRoute(location.pathname);
    collector.recordClientError("js_error", { name: "Error" }, "concrete");
    window.dispatchEvent(new Event("pagehide"));
  });
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].body.errors.map(error => error.route)).toEqual(["/admin/reports/:reportId", "other"]);
  expect(JSON.stringify(requests)).not.toContain("private-report-id");
});

test("deduplication expires after the named window and every media code is canonical", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const collector = (window as ErrorProbe).diagnostics;
    for (const code of ["1", "2", "3", "4", "03", "9", "private"]) collector.recordClientError("media_error", { name: "MediaError" }, code);
    collector.recordClientError("media_error", { name: "MediaError" }, "1");
  });
  await page.clock.runFor(10_001);
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].body.errors.map(error => error.code)).toEqual(["1", "2", "3", "4", ""]);
  await page.clock.runFor(50_001);
  await page.evaluate(() => {
    (window as ErrorProbe).diagnostics.recordClientError("media_error", { name: "MediaError" }, "1");
    window.dispatchEvent(new Event("pagehide"));
  });
  await expect.poll(() => requests.length).toBe(2);
  expect(requests[1].body.errors).toHaveLength(1);
});

test("full batches contain twenty items and the remaining item waits for the timer", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => {
    const collector = (window as ErrorProbe).diagnostics;
    for (let line = 1; line <= 21; line++) collector.recordClientError("js_error", { name: "TypeError", stack: `TypeError: private\n    at app (${location.origin}/assets/index-ZX0OnBQj.js:${line}:2)` });
  });
  await page.clock.runFor(1);
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].body.errors).toHaveLength(20);
  await page.clock.runFor(10_001);
  await expect.poll(() => requests.length).toBe(2);
  expect(requests[1].body.errors).toHaveLength(1);
});

test("guest batches have only the random device identity and collector failures stay swallowed", async ({ page }) => {
  const requests = await fixture(page, true);
  await page.evaluate(() => {
    const collector = (window as ErrorProbe).diagnostics;
    collector.setClientErrorContext(() => { throw new Error("private context"); });
    collector.recordClientError("js_error", new Error("not sent"));
    collector.setClientErrorContext(() => ({ guest: true }));
    const hostile = Object.defineProperty({}, "name", { get() { throw new Error("private getter"); } });
    collector.recordClientError("js_error", hostile);
    collector.recordClientError("js_error", { name: "Error" });
    window.dispatchEvent(new Event("pagehide"));
  });
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].path).toBe("/v1/public/client-errors");
  expect(requests[0].body).toEqual({ device_id: await page.evaluate(() => localStorage.getItem("finalfm.device-id")), errors: [
    { kind: "js_error", name: "Error", code: "", frame: "", route: "/stations/:stationId", build: "development", client: "desktop_browser" },
  ] });
});

test("buffered diagnostics cannot move to a replacement account", async ({ page }) => {
  const requests = await fixture(page);
  await page.evaluate(() => (window as ErrorProbe).diagnostics.recordClientError("js_error", new TypeError("old private context")));
  const previous = await page.evaluate(() => (window as ErrorProbe).diagnostics.recentClientErrorFingerprints());
  expect(previous).toHaveLength(1);
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "invited", authenticated: false } }));
  const trail = await page.evaluate(async () => {
    const { discoverSession } = await import("/src/lib/session.ts");
    await discoverSession();
    const collector = (window as ErrorProbe).diagnostics;
    const before = await collector.recentClientErrorFingerprints();
    collector.setClientErrorContext(() => ({ guest: true }));
    history.pushState({}, "", "/listen/private-station/private-story?secret=private");
    collector.recordClientError("unhandled_rejection", new RangeError("new context"));
    window.dispatchEvent(new Event("pagehide"));
    return { before, after: await collector.recentClientErrorFingerprints() };
  });
  expect(trail.before).toEqual([]); expect(trail.after).toHaveLength(1); expect(trail.after).not.toEqual(previous);
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].path).toBe("/v1/public/client-errors");
  expect(requests[0].body.errors).toEqual([
    { kind: "unhandled_rejection", name: "RangeError", code: "", frame: "", route: "other", build: "development", client: "desktop_browser" },
  ]);
});

test("errors and queued play sends share one fifty-item memory budget", async ({ page }) => {
  const requests = await fixture(page);
  expect(await page.evaluate(async () => {
    const telemetry = await import("/src/lib/telemetry.ts");
    const collector = (window as ErrorProbe).diagnostics;
    const original = window.fetch;
    window.fetch = (input, init) => String(input).endsWith("/plays") ? new Promise<Response>(() => {}) : original(input, init);
    const error = (line: number) => collector.recordClientError("js_error", { name: "TypeError", stack: `TypeError: private\n    at app (${location.origin}/assets/index-ZX0OnBQj.js:${line}:2)` });
    for (let line = 1; line <= 5; line++) error(line);
    const target = telemetry.telemetryTarget("plays");
    for (let index = 0; index < 60; index++) telemetry.sendTelemetry(target, { fixture: index });
    for (let line = 6; line <= 15; line++) error(line);
    const size = telemetry.pendingTelemetryItems();
    window.dispatchEvent(new Event("pagehide"));
    return size;
  })).toBe(50);
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0].body.errors).toHaveLength(5);
});
