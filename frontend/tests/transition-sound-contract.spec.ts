import { expect, test } from "@playwright/test";

test("transition clients use the existing saves, preserve null and omission, and interpret old cue responses without saving", async ({ page }) => {
  const stationPatches: unknown[] = [], preferencePatches: unknown[] = [];
  const station = { id: "sound-contract", settings_version: 1, transition_sound: null as string | null };
  const preferences = { version: 4, favorite_station_ids: [], playback_rate: 1.25, volume: .4, transition_style: "cue", player_style: "disc" };
  await page.addInitScript(() => localStorage.setItem("finalfm.listener", "sound-listener"));
  await page.route("**/transition-contract", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Transition client fixture</title>" }));
  await page.route("**/v1/**", route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "local", authenticated: false } });
    if (path === "/v1/channels/sound-contract" && request.method() === "PATCH") {
      const patch = request.postDataJSON(); stationPatches.push(patch);
      Object.assign(station, patch, { settings_version: station.settings_version + 1 });
      return route.fulfill({ json: station });
    }
    if (path === "/v1/listeners/sound-listener/preferences") {
      if (request.method() === "PATCH") { const patch = request.postDataJSON(); preferencePatches.push(patch); Object.assign(preferences, patch, { version: preferences.version + 1 }); }
      return route.fulfill({ json: preferences });
    }
    throw new Error(`Unexpected client request: ${request.method()} ${path}`);
  });
  await page.goto("/transition-contract");
  const values = await page.evaluate(async () => {
    const { discoverSession } = await import("/src/lib/session.ts"); await discoverSession();
    const { api } = await import("/src/lib/api.ts");
    const { listenerApi } = await import("/src/lib/listener-api.ts");
    const legacy = await listenerApi.preferences();
    const chosen = await api.saveStation("sound-contract", 1, { transition_sound: "ident" });
    const omitted = await api.saveStation("sound-contract", 2, { name: "Fixture renamed" });
    const cleared = await api.saveStation("sound-contract", 3, { transition_sound: null });
    const override = await listenerApi.updatePreferences({ transition_style: "classic" });
    const followed = await listenerApi.updatePreferences({ transition_style: "station" });
    return { legacy, chosen, omitted, cleared, override, followed };
  });
  expect(values.legacy).toMatchObject({ version: 4, transition_style: "station", player_style: "disc" });
  expect(stationPatches).toEqual([{ settings_version: 1, transition_sound: "ident" }, { settings_version: 2, name: "Fixture renamed" }, { settings_version: 3, transition_sound: null }]);
  expect(values.chosen.transition_sound).toBe("ident"); expect(values.omitted.transition_sound).toBe("ident"); expect(values.cleared.transition_sound).toBeNull();
  expect(preferencePatches).toEqual([{ transition_style: "classic" }, { transition_style: "station" }]);
  expect(values.override).toMatchObject({ transition_style: "classic", playback_rate: 1.25, volume: .4, player_style: "disc" });
  expect(values.followed.transition_style).toBe("station");
});
