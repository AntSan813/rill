import { expect, test } from "@playwright/test";
import { PLAYER_STYLE_IDS } from "../src/lib/models";

test("player style clients preserve style-only saves, null clearing and listener overrides", async ({ page }) => {
  expect(PLAYER_STYLE_IDS).toEqual(["cover", "neon", "disc", "lines"]);
  const stationPatches: unknown[] = [], preferencePatches: unknown[] = [];
  const station = { id: "style-contract", settings_version: 1, name: "Fictional style fixture", player_style: null as string | null };
  const preferences = { version: 0, favorite_station_ids: [], playback_rate: 1.25, volume: .4, transition_style: "host", player_style: "station" };
  await page.addInitScript(() => localStorage.setItem("finalfm.listener", "style-listener"));
  await page.route("**/player-style-contract", route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>Player style client fixture</title>" }));
  await page.route("**/v1/**", route => {
    const request = route.request(), path = new URL(request.url()).pathname;
    if (path === "/v1/auth/session") return route.fulfill({ json: { mode: "local", authenticated: false } });
    if (path === "/v1/channels/style-contract" && request.method() === "PATCH") {
      const patch = request.postDataJSON();
      stationPatches.push(patch);
      Object.assign(station, patch, { settings_version: station.settings_version + 1 });
      return route.fulfill({ json: station });
    }
    if (path === "/v1/listeners/style-listener/preferences") {
      if (request.method() === "PATCH") {
        const patch = request.postDataJSON();
        preferencePatches.push(patch);
        Object.assign(preferences, patch, { version: preferences.version + 1 });
      }
      return route.fulfill({ json: preferences });
    }
    throw new Error(`Unexpected client request: ${request.method()} ${path}`);
  });
  await page.goto("/player-style-contract");
  const values = await page.evaluate(async () => {
    const { discoverSession } = await import("/src/lib/session.ts");
    await discoverSession();
    const { api } = await import("/src/lib/api.ts");
    const { listenerApi } = await import("/src/lib/listener-api.ts");
    const chosen = await api.saveStation("style-contract", 1, { player_style: "disc" });
    const omitted = await api.saveStation("style-contract", 2, { name: "Revised fixture" });
    const cleared = await api.saveStation("style-contract", 3, { player_style: null });
    const override = await listenerApi.updatePreferences({ player_style: "neon" });
    const followed = await listenerApi.updatePreferences({ player_style: "station" });
    const read = await listenerApi.preferences();
    return { chosen, omitted, cleared, override, followed, read };
  });
  expect(stationPatches).toEqual([
    { settings_version: 1, player_style: "disc" },
    { settings_version: 2, name: "Revised fixture" },
    { settings_version: 3, player_style: null },
  ]);
  expect(values.chosen.player_style).toBe("disc");
  expect(values.omitted.player_style).toBe("disc");
  expect(values.cleared.player_style).toBeNull();
  expect(preferencePatches).toEqual([{ player_style: "neon" }, { player_style: "station" }]);
  expect(values.override).toMatchObject({ player_style: "neon", playback_rate: 1.25, volume: .4, transition_style: "host" });
  expect(values.followed.player_style).toBe("station");
  expect(values.read).toEqual(values.followed);
});
