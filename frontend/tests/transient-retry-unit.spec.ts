import { expect, test, type Page } from "@playwright/test";
import { withoutModernAbortSignals } from "./fixtures/older-browser";

async function client(page: Page) {
  const time = new Date("2026-10-19T12:00:00Z");
  await page.clock.install({ time });
  await page.clock.pauseAt(new Date(time.getTime() + 1000));
  await page.route("**/retry-contract", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Retry contract fixture</title>" }));
  await page.route("**/v1/auth/session", route => route.fulfill({ json: { mode: "local", authenticated: false } }));
  await page.goto("/retry-contract");
  await page.evaluate(async () => { const { discoverSession } = await import("/src/lib/session.ts"); await discoverSession(); });
}

test("older-browser request completion releases account and caller listeners throughout a station visit", async ({ page }) => {
  await withoutModernAbortSignals(page);
  await client(page);
  const result = await page.evaluate(async () => {
    const { accountAuthority } = await import("/src/lib/session.ts");
    const { fetchWithActor, request } = await import("/src/lib/http.ts");
    const { publicRead } = await import("/src/lib/public-listening.ts");
    const { prepareBufferedAudio, cachedBufferedAudio } = await import("/src/lib/api.ts");
    const { finiteAPI } = await import("/src/lib/finite-api.ts");
    const caller = new AbortController(), parents = [accountAuthority().signal, caller.signal];
    const active = parents.map(() => new Set<EventListenerOrEventListenerObject>());
    parents.forEach((signal, index) => {
      const add = signal.addEventListener.bind(signal), remove = signal.removeEventListener.bind(signal);
      signal.addEventListener = (type, listener, options) => { if (type === "abort") active[index].add(listener!); add(type, listener, options); };
      signal.removeEventListener = (type, listener, options) => { if (type === "abort") active[index].delete(listener!); remove(type, listener, options); };
    });
    const fetch = window.fetch;
    window.fetch = async (path, options) => new Response(options?.method === "HEAD" ? null
      : String(path).endsWith("/prepare") ? JSON.stringify({ candidate: {} })
      : String(path).endsWith("/malformed") ? "invalid JSON" : JSON.stringify({ ready: true }), { headers: { "Content-Type": "audio/wav" } });
    let leaked = false, malformed = "";
    try {
      for (let poll = 0; poll < 240; poll++) {
        await request("/v1/station-poll", { signal: caller.signal });
        await publicRead("/v1/public/station-poll", caller.signal);
        leaked ||= active.some(listeners => listeners.size > 0);
      }
      try { await request("/v1/malformed", { signal: caller.signal }); } catch (error) { malformed = (error as Error).name; }
      await fetchWithActor("/v1/audio", { method: "HEAD", signal: caller.signal });
      await prepareBufferedAudio("/v1/audio", caller.signal);
      await cachedBufferedAudio("/v1/audio", caller.signal);
      await finiteAPI.prepare("fixture", "exact", {}, caller.signal);
      return { leaked, active: active.map(listeners => listeners.size), malformed, aborted: parents.some(signal => signal.aborted) };
    } finally { window.fetch = fetch; }
  });
  expect(result).toEqual({ leaked: false, active: [0, 0], malformed: "SyntaxError", aborted: false });
});

for (const parent of ["caller", "account"]) test(`older-browser ${parent} cancellation remains connected after response headers arrive`, async ({ page }) => {
  await withoutModernAbortSignals(page);
  await client(page);
  const result = await page.evaluate(async parent => {
    const { discoverSession } = await import("/src/lib/session.ts");
    const { request } = await import("/src/lib/http.ts");
    const caller = new AbortController(), fetch = window.fetch;
    let bodyStarted!: () => void, bodyAborted = false;
    const started = new Promise<void>(resolve => { bodyStarted = resolve; });
    window.fetch = async (path, options) => {
      if (String(path).endsWith("/auth/session")) return new Response(JSON.stringify({ mode: "local", authenticated: false }));
      return { ok: true, status: 200, json: () => new Promise((_resolve, reject) => {
        options!.signal!.addEventListener("abort", () => { bodyAborted = true; reject(new DOMException("Download canceled", "AbortError")); }, { once: true });
        bodyStarted();
      }) } as Response;
    };
    try {
      const reading = request("/v1/slow-body", { signal: caller.signal }).then(() => "completed", error => (error as Error).name);
      await started;
      if (parent === "caller") caller.abort();
      else await discoverSession(true);
      return { result: await reading, bodyAborted };
    } finally { window.fetch = fetch; }
  }, parent);
  expect(result).toEqual({ result: "AbortError", bodyAborted: true });
});

for (const status of [502, 503, 504]) for (const method of ["GET", "HEAD"]) {
  test(`recording ${method} retries transient HTTP ${status} using the existing backoff`, async ({ page }) => {
    await client(page);
    let calls = 0;
    await page.route("**/v1/retry-read", route => route.request().method() === method && ++calls === 1
      ? route.fulfill({ status, contentType: "text/html", body: "Gateway interrupted" })
      : route.fulfill({ status: 200, body: "Recovered" }));
    const result = page.evaluate(async method => {
      const { prepareAudio, prepareBufferedAudio } = await import("/src/lib/api.ts");
      const prepare = method === "HEAD" ? prepareAudio : prepareBufferedAudio;
      await prepare("/v1/retry-read", new AbortController().signal);
      return "ready";
    }, method);
    await expect.poll(() => calls).toBe(1);
    await page.clock.runFor(2999); expect(calls).toBe(1);
    await page.clock.runFor(2);
    expect(await result).toBe("ready"); expect(calls).toBe(2);
  });
}

for (const status of [502, 503, 504]) {
  test(`ordinary GET and HEAD reads expose HTTP ${status} immediately without automatic retry`, async ({ page }) => {
    await client(page);
    let calls = 0;
    await page.route("**/v1/retry-read", route => { calls++; return route.fulfill({ status }); });
    const values = await page.evaluate(async () => {
      const { fetchWithActor } = await import("/src/lib/http.ts");
      return Promise.all(["GET", "HEAD"].map(async method => (await fetchWithActor("/v1/retry-read", { method })).status));
    });
    expect(values).toEqual([status, status]);
    await page.clock.runFor(60_000); expect(calls).toBe(2);
  });
}

test("gateway read retries are bounded, respect Retry-After and stop on cancellation", async ({ page }) => {
  await client(page);
  let calls = 0;
  await page.route("**/v1/retry-read", route => { calls++; return route.fulfill({ status: 503, headers: { "Retry-After": "5" } }); });
  const result = page.evaluate(async () => {
    const { fetchWithActor } = await import("/src/lib/http.ts");
    return (await fetchWithActor("/v1/retry-read", { retryTransientRead: true })).status;
  });
  await expect.poll(() => calls).toBe(1);
  await page.clock.runFor(4999); expect(calls).toBe(1);
  await page.clock.runFor(2); await expect.poll(() => calls).toBe(2);
  await page.clock.runFor(6001); await expect.poll(() => calls).toBe(3);
  await page.clock.runFor(12001);
  expect(await result).toBe(503); expect(calls).toBe(4);
  await page.clock.runFor(60_000); expect(calls).toBe(4);

  const canceled = page.evaluate(async () => {
    const { fetchWithActor } = await import("/src/lib/http.ts");
    const controller = new AbortController();
    (window as Window & { cancelRead?: () => void }).cancelRead = () => controller.abort();
    try { await fetchWithActor("/v1/retry-read", { signal: controller.signal, retryTransientRead: true }); return "finished"; }
    catch (error) { return (error as Error).name; }
  });
  await expect.poll(() => calls).toBe(5);
  await page.evaluate(() => (window as Window & { cancelRead: () => void }).cancelRead());
  expect(await canceled).toBe("AbortError");
  await page.clock.runFor(60_000); expect(calls).toBe(5);
});

test("read 4xx and ordinary mutations retain their single-attempt behavior", async ({ page }) => {
  await client(page);
  const calls: string[] = [];
  await page.route("**/v1/retry-control/*", route => {
    calls.push(`${route.request().method()} ${new URL(route.request().url()).pathname}`);
    return route.fulfill({ status: route.request().url().endsWith("missing") ? 404 : 503, json: { error: "unavailable" } });
  });
  const values = await page.evaluate(async () => {
    const { fetchWithActor } = await import("/src/lib/http.ts");
    const values: number[] = [];
    for (const method of ["GET", "HEAD"]) values.push((await fetchWithActor("/v1/retry-control/missing", { method, retryTransientRead: true })).status);
    for (const method of ["POST", "PUT", "PATCH", "DELETE"]) values.push((await fetchWithActor("/v1/retry-control/mutation", { method, retryTransientRead: true })).status);
    return values;
  });
  expect(values).toEqual([404, 404, 503, 503, 503, 503]);
  await page.clock.runFor(60_000); expect(calls).toHaveLength(6);
});

for (const status of [502, 503, 504]) {
  test(`existing retryable production calls recover from HTTP ${status}`, async ({ page }) => {
    await client(page);
    await page.evaluate(async status => {
      const { ApiError } = await import("/src/lib/http.ts");
      const { retryBusyProduction } = await import("/src/lib/production-retry.ts");
      const probe = window as Window & { productionCalls: number; productionResult?: string };
      probe.productionCalls = 0;
      void retryBusyProduction(new AbortController().signal, async () => {
        if (++probe.productionCalls === 1) throw new ApiError(status, "request_failed", "Gateway interrupted");
        return "ready";
      }).then(value => { probe.productionResult = value; }).catch(error => { probe.productionResult = (error as Error).message; });
    }, status);
    await expect.poll(() => page.evaluate(() => (window as Window & { productionCalls: number }).productionCalls)).toBe(1);
    await page.clock.runFor(3001);
    await expect.poll(() => page.evaluate(() => (window as Window & { productionResult?: string }).productionResult)).toBe("ready");
    expect(await page.evaluate(() => (window as Window & { productionCalls: number }).productionCalls)).toBe(2);
  });
}

test("production 4xx and optional nonretrying preparation still fail immediately", async ({ page }) => {
  await client(page);
  const values = await page.evaluate(async () => {
    const { ApiError } = await import("/src/lib/http.ts");
    const { retryBusyProduction } = await import("/src/lib/production-retry.ts");
    const values: { calls: number; status: number }[] = [];
    for (const status of [404, 503]) {
      let calls = 0;
      try { await retryBusyProduction(new AbortController().signal, async () => { calls++; throw new ApiError(status, "request_failed", "Unavailable"); }, status !== 503); }
      catch (error) { values.push({ calls, status: (error as InstanceType<typeof ApiError>).status }); }
    }
    return values;
  });
  expect(values).toEqual([{ calls: 1, status: 404 }, { calls: 1, status: 503 }]);
});

test("structured production blocks retain their existing terminal player semantics", async ({ page }) => {
  await client(page);
  const values = await page.evaluate(async () => {
    const { ApiError } = await import("/src/lib/http.ts");
    const { productionBlocked, retryBusyProduction } = await import("/src/lib/production-retry.ts");
    const values: { calls: number; code: string; blocked: boolean }[] = [];
    for (const code of ["speech_unavailable", "production_stopped"]) {
      let calls = 0;
      try { await retryBusyProduction(new AbortController().signal, async () => { calls++; throw new ApiError(503, code, "Settings change required"); }); }
      catch (error) { values.push({ calls, code: (error as InstanceType<typeof ApiError>).code, blocked: productionBlocked(error) }); }
    }
    return values;
  });
  expect(values).toEqual([{ calls: 1, code: "speech_unavailable", blocked: true }, { calls: 1, code: "production_stopped", blocked: true }]);
});

test("session discovery and public browsing expose errors until explicitly retried", async ({ page }) => {
  await client(page);
  let sessions = 0, recordings = 0;
  await page.route("**/v1/auth/session", route => ++sessions === 1
    ? route.fulfill({ status: 503, body: "Reloading" })
    : route.fulfill({ json: { mode: "local", authenticated: false } }));
  await page.route("**/v1/public-recording", route => ++recordings === 1
    ? route.fulfill({ status: 502, body: "Reloading" })
    : route.fulfill({ json: { title: "Ready recording" } }));
  const result = page.evaluate(async () => {
    const { discoverSession, authSnapshot } = await import("/src/lib/session.ts");
    const { publicRead } = await import("/src/lib/public-listening.ts");
    const [, recording] = await Promise.allSettled([discoverSession(), publicRead<{ title: string }>("/v1/public-recording")]);
    return { status: authSnapshot().status, recording: recording.status };
  });
  expect(await result).toEqual({ status: "error", recording: "rejected" });
  await page.clock.runFor(60_000);
  expect([sessions, recordings]).toEqual([1, 1]);
  const retried = await page.evaluate(async () => {
    const { discoverSession, authSnapshot } = await import("/src/lib/session.ts");
    const { publicRead } = await import("/src/lib/public-listening.ts");
    const [, recording] = await Promise.all([discoverSession(), publicRead<{ title: string }>("/v1/public-recording")]);
    return { status: authSnapshot().status, recording };
  });
  expect(retried).toEqual({ status: "ready", recording: { title: "Ready recording" } });
  expect([sessions, recordings]).toEqual([2, 2]);
});
