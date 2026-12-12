import { expect, test, type Page } from "@playwright/test";
import { join } from "node:path";
import { mkdir } from "node:fs/promises";
import { finishSystemStory, fictionalSponsor, openAdvertisingEditor, openSystemApp, openSystemSettings, pickSetting, playSystemStory, systemFixture, type SystemProbe } from "./fixtures/system-settings";
import { adminNavigation, openSection } from "./fixtures/navigation";

const listen = (page: Page) => openSection(page, "Listen");
const stop = (page: Page) => page.getByRole("button", { name: "Stop listening", exact: true }).first().click();
const lastStory = (page: Page) => page.locator(".current-story h2");
const poll = (page: Page) => page.evaluate(() => window.dispatchEvent(new Event("focus")));
test("model choices expose readiness and require explicit station-voice acknowledgement without generation", async ({ page, context }) => {
  const fixture = await systemFixture(context); await openSystemApp(page); await openSystemSettings(page);
  await page.getByLabel("Default text model", { exact: true }).click(); await expect(page.getByRole("option", { name: "OpenAI · Missing server key · Needs a key", exact: true })).toBeDisabled(); await page.keyboard.press("Escape");
  await pickSetting(page, "Host voices model", "OpenAI · Fixture other voices");
  await expect(page.getByText("Sulafat, Puck", { exact: true })).toBeVisible(); await expect(page.getByRole("button", { name: "Save AI settings", exact: true })).toBeDisabled();
  await page.getByLabel("Allow this change. Owners will need compatible voices for new recordings.").check(); await page.getByRole("button", { name: "Save AI settings", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "AI settings saved for new jobs" })).toBeVisible();
  await adminNavigation(page).getByRole("link", { name: "Production", exact: true }).click();
  await expect(page.getByRole("region", { name: "Model pricing", exact: true }).getByText("fixture-other-voices", { exact: true })).toBeVisible();
  expect(fixture.modelSaves[0].allow_incompatible_voices).toBe(true); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("stale model and advertising saves retain edits until an explicit reload", async ({ page, context }) => {
  const fixture = await systemFixture(context); await openSystemApp(page); await openSystemSettings(page);
  fixture.state.modelConflict = true; await pickSetting(page, "Default text model", "Source excerpt preview"); await page.getByRole("button", { name: "Save AI settings", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: "Your unsaved choices are retained" })).toBeVisible(); await expect(page.getByLabel("Default text model")).toHaveText("Source excerpt preview"); await expect(page.getByRole("button", { name: "Save AI settings", exact: true })).toBeDisabled();
  fixture.state.modelConflict = false; await page.getByRole("button", { name: "Refresh AI settings", exact: true }).click(); await expect(page.getByLabel("Default text model")).toHaveText("Gemini · Fixture writer");
  await openAdvertisingEditor(page); fixture.state.advertisingConflict = true; await page.getByRole("radio", { name: "Stories heard", exact: true }).click(); await page.getByLabel("Free ad interval", { exact: true }).fill("2"); await page.getByLabel("Creator ad interval", { exact: true }).fill("4"); await page.getByRole("button", { name: "Save changes", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: "Your choices are retained" })).toBeVisible(); await expect(page.getByLabel("Free ad interval")).toHaveValue("2"); await expect(page.getByLabel("Creator ad interval")).toHaveValue("4"); await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled();
  await page.getByRole("button", { name: "Reload advertising settings", exact: true }).click(); await expect(page.getByRole("radio", { name: "Stories heard", exact: true })).not.toBeChecked(); await expect(page.getByRole("radio", { name: "Listening time", exact: true })).not.toBeChecked(); await expect(page.getByLabel("Free ad interval")).toHaveValue(""); expect(fixture.renders).toEqual([]);
});

test("advertising starts disabled and validates one positive basis with a strictly longer Creator interval", async ({ page, context }) => {
  const fixture = await systemFixture(context); await openAdvertisingEditor(page);
  const enabled = page.getByRole("switch", { name: "Audio breaks", exact: true }); await expect(enabled).not.toBeChecked(); await expect(enabled).toBeDisabled();
  await expect(page.getByText("Breaks play a sponsor spot. With Google audio on, Google is tried first while the screen is on.", { exact: true })).toBeVisible();
  await expect(page.getByText("No ads", { exact: true })).toBeVisible(); await page.getByRole("radio", { name: "Stories heard", exact: true }).click(); await page.getByLabel("Free ad interval").fill("0"); await page.getByLabel("Creator ad interval").fill("1"); await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled();
  await page.getByLabel("Free ad interval").fill("2"); await page.getByLabel("Creator ad interval").fill("2"); await expect(page.getByRole("button", { name: "Save changes", exact: true })).toBeDisabled(); await expect(page.getByText("Creator must be longer than Free.", { exact: true })).toBeVisible();
  await page.getByLabel("Creator ad interval").fill("3"); await expect(page.getByText("Creator must be longer than Free.", { exact: true })).toHaveCount(0); await enabled.click(); await expect(enabled).toBeChecked(); await page.getByRole("button", { name: "Save changes", exact: true }).click(); await expect(page.getByRole("status").filter({ hasText: "Advertising settings saved" })).toBeVisible();
  expect(fixture.adSaves[0].house_creative_id).toBeNull(); expect(fixture.adSaves[0].enabled).toBe(true);
  expect(fixture.adSaves[0].tiers).toEqual({ free: { ad_free: false, interval: 2 }, creator: { ad_free: false, interval: 3 }, studio: { ad_free: true, interval: null } });
  await page.getByRole("radio", { name: "Listening time", exact: true }).click(); await page.getByLabel("Free ad interval").fill("1"); await page.getByLabel("Creator ad interval").fill("2"); await page.getByRole("button", { name: "Save changes", exact: true }).click(); await expect.poll(() => fixture.adSaves.length).toBe(2); expect(fixture.adSaves[1].tiers.free.interval).toBe(60_000); expect(fixture.adSaves[1].tiers.creator.interval).toBe(120_000); expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]);
});

test("sponsor administration creates, records, previews, enables and requires a new read after script edits", async ({ page, context }) => {
  const fixture = await systemFixture(context);
  // Trusted local pages on LAN HTTP have no SubtleCrypto; recording identity is server-owned.
  await page.addInitScript(() => Object.defineProperty(window.crypto, "subtle", { value: undefined, configurable: true }));
  await openAdvertisingEditor(page);
  const form = page.getByRole("form", { name: "Sponsor spot", exact: true });
  await form.getByLabel("Sponsor", { exact: true }).fill("Fictional Harbor Books");
  await form.getByLabel("Script", { exact: true }).fill("A fictional message from Harbor Books. Find your next story today.");
  await expect(form.getByText("11 / 80 words", { exact: false })).toBeVisible();
  await form.getByLabel("Sponsor voice", { exact: true }).click(); await page.getByRole("option", { name: "Puck", exact: true }).click();
  await expect(form.getByRole("switch", { name: "Spot on", exact: true })).toBeDisabled();
  await expect(form.getByText("Record the script before turning this spot on.", { exact: true })).toBeVisible();
  await form.getByRole("button", { name: "Save spot", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "Sponsor spot saved." })).toBeVisible();
  expect(fixture.sponsorSpots).toHaveLength(1); expect(fixture.sponsorSpots[0].enabled).toBe(false); expect(fixture.sponsorSpots[0].voice).toBe("Puck");
  await form.getByRole("button", { name: "Record", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "Sponsor read recorded" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Play preview", exact: true })).toBeEnabled();
  await page.getByRole("button", { name: "Play preview", exact: true }).click();
  await expect.poll(() => page.getByLabel("Sponsor read preview", { exact: true }).evaluate((element: HTMLAudioElement) => !element.paused)).toBe(true);
  await page.getByLabel("Sponsor read preview", { exact: true }).evaluate((element: HTMLAudioElement) => element.pause());
  await expect(page.getByText("12.0 seconds", { exact: true })).toBeVisible();
  await expect(form.getByRole("switch", { name: "Spot on", exact: true })).toBeEnabled();
  await form.getByRole("switch", { name: "Spot on", exact: true }).click(); await form.getByRole("button", { name: "Save spot", exact: true }).click();
  await expect(page.getByRole("list", { name: "Saved sponsor spots", exact: true })).toContainText("Active");
  expect(fixture.sponsorSpots[0].enabled).toBe(true);
  await form.getByLabel("Script", { exact: true }).fill("An edited fictional message from Harbor Books.");
  await expect(form.getByText("Record again to use these changes.", { exact: true })).toBeVisible();
  await expect(form.getByRole("switch", { name: "Spot on", exact: true })).toBeDisabled();
  await form.getByRole("button", { name: "Save spot", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "Sponsor spot saved." })).toBeVisible(); expect(fixture.sponsorSpots[0].enabled).toBe(false); expect(fixture.sponsorSpots[0].recording).not.toBeNull();
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("sponsor reports, current read status, word limit and stale saves keep administrator edits", async ({ page, context }) => {
  const fixture = await systemFixture(context); fixture.sponsorSpots.push(fictionalSponsor()); await openAdvertisingEditor(page);
  const list = page.getByRole("list", { name: "Saved sponsor spots", exact: true });
  await expect(list).toContainText("Fictional sponsor"); await expect(list).toContainText("Active");
  for (const [label, number] of [["Plays", "17"], ["Completed", "12"], ["Listeners", "9"], ["Plays, last 7 days", "8"], ["Completed, last 7 days", "6"]]) await expect(list.locator("dl > div").filter({ has: page.getByText(label, { exact: true }) }).locator("dd")).toHaveText(number);
  await page.getByRole("button", { name: "Edit Fictional sponsor", exact: true }).click();
  const form = page.getByRole("form", { name: "Sponsor spot", exact: true });
  await form.getByLabel("Script", { exact: true }).fill(Array.from({ length: 81 }, () => "word").join(" "));
  await expect(form.getByText("81 / 80 words", { exact: false })).toBeVisible(); await expect(form.getByRole("button", { name: "Save spot", exact: true })).toBeDisabled();
  await form.getByLabel("Script", { exact: true }).fill("My unsaved sponsor script."); fixture.state.sponsorConflict = true;
  await form.getByRole("button", { name: "Save spot", exact: true }).click(); await expect(page.getByRole("alert").filter({ hasText: "Your edits are retained" })).toBeVisible();
  await expect(form.getByLabel("Script", { exact: true })).toHaveValue("My unsaved sponsor script."); await expect(form.getByRole("button", { name: "Save spot", exact: true })).toBeDisabled();
  fixture.state.sponsorConflict = false; await page.getByRole("button", { name: "Reload sponsor spots", exact: true }).click(); await page.getByRole("button", { name: "Edit Fictional sponsor", exact: true }).click(); await expect(form.getByLabel("Script", { exact: true })).toHaveValue(fixture.sponsorSpots[0].script);
  expect(fixture.prepares).toEqual([]); expect(fixture.renders).toEqual([]); expect(fixture.errors).toEqual([]);
});

test("a too-long or failed sponsor read leaves the saved recording unchanged", async ({ page, context }) => {
  const fixture = await systemFixture(context); fixture.sponsorSpots.push(fictionalSponsor()); await openAdvertisingEditor(page); await page.getByRole("button", { name: "Edit Fictional sponsor", exact: true }).click();
  const form = page.getByRole("form", { name: "Sponsor spot", exact: true }), original = { ...fixture.sponsorSpots[0].recording! };
  fixture.state.sponsorRecordingSeconds = 31; await form.getByRole("button", { name: "Record", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("This read runs 31 seconds. Shorten the script to 30 seconds or less."); expect(fixture.sponsorSpots[0].recording).toEqual(original);
  fixture.state.sponsorRecordingSeconds = 12; fixture.state.sponsorRecordingError = "Speech provider is unavailable."; await form.getByRole("button", { name: "Record", exact: true }).click(); await expect(page.getByRole("alert")).toContainText("Speech provider is unavailable."); expect(fixture.sponsorSpots[0].recording).toEqual(original);
});

test("an existing sponsor can be turned off after its saved voice leaves the catalog", async ({ page, context }) => {
  const fixture = await systemFixture(context); fixture.sponsorSpots.push(fictionalSponsor());
  await page.route("**/v1/voices", route => route.fulfill({ contentType: "application/json", body: JSON.stringify({ voices: [{ id: "marin", name: "marin", description: "Current fixture voice" }], auditions_available: true }) }));
  await openAdvertisingEditor(page); await page.getByRole("button", { name: "Edit Fictional sponsor", exact: true }).click();
  const form = page.getByRole("form", { name: "Sponsor spot", exact: true });
  await form.getByRole("switch", { name: "Spot on", exact: true }).click();
  await expect(form.getByRole("button", { name: "Save spot", exact: true })).toBeEnabled();
  await form.getByRole("button", { name: "Save spot", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "Sponsor spot saved." })).toBeVisible();
  expect(fixture.sponsorSpots[0]).toMatchObject({ enabled: false, voice: "Sulafat" });
  await expect(form.getByLabel("Sponsor voice", { exact: true })).toHaveText("Sulafat (saved voice)");
  await expect(form.getByRole("button", { name: "Record", exact: true })).toBeDisabled();
  await form.getByLabel("Sponsor voice", { exact: true }).click(); await page.getByRole("option", { name: "marin", exact: true }).click();
  await expect(form.getByRole("button", { name: "Record", exact: true })).toBeEnabled();
  await form.getByRole("button", { name: "Save spot", exact: true }).click();
  await expect.poll(() => fixture.sponsorSpots[0].voice).toBe("marin");
  expect(fixture.requests.filter(request => request.path.endsWith("/recording"))).toEqual([]);
  expect(fixture.errors).toEqual([]);
});

test("switching device preview to generated speech pins Pause/Resume and changes the next occurrence without reload", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await systemFixture(context, { generated: false, ids: ["a", "b"] }); await openSystemApp(page); await playSystemStory(page); expect(await page.evaluate(() => (window as SystemProbe).systemSpeech.length)).toBe(1);
  await openSystemSettings(page); await pickSetting(page, "Default text model", "Gemini · Fixture writer"); await pickSetting(page, "Host voices model", "Gemini · Fixture voices"); await page.getByRole("button", { name: "Save AI settings", exact: true }).click(); await expect(page.getByRole("status").filter({ hasText: "AI settings saved for new jobs" })).toBeVisible();
  await listen(page); await page.getByRole("button", { name: "Pause", exact: true }).first().click(); await expect.poll(() => page.evaluate(() => (window as SystemProbe).systemPaused)).toBe(true); await page.getByRole("button", { name: "Play preview", exact: true }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); expect(await page.evaluate(() => (window as SystemProbe).systemSpeech.length)).toBe(1);
  await finishSystemStory(page); await expect(lastStory(page)).toHaveText("Fictional story B"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await expect.poll(() => page.evaluate(() => (window as SystemProbe).systemAudio?.src.includes("/v1/segments/b/") || false)).toBe(true); await stop(page); expect(fixture.completed.map(value => value.segment_id)).toEqual(["a"]);
});

test("switching generated speech to none preserves cached Pause/Resume/seek and uses device preview only for an exact attributed preview", async ({ page, context }) => {
  test.setTimeout(60_000);
  const fixture = await systemFixture(context, { ids: ["a"], cached: ["a"] }); await openSystemApp(page); await playSystemStory(page); await openSystemSettings(page); await pickSetting(page, "Default text model", "Source excerpt preview"); await pickSetting(page, "Host voices model", "Device preview · No speech provider"); await page.getByRole("button", { name: "Save AI settings", exact: true }).click(); await expect(page.getByRole("status").filter({ hasText: "AI settings saved for new jobs" })).toBeVisible();
  await listen(page); await page.getByRole("button", { name: "Pause", exact: true }).first().click(); await expect(page.getByRole("slider", { name: "Playback position", exact: true }).first()).toBeEnabled(); await page.getByRole("slider", { name: "Playback position", exact: true }).first().focus(); await page.keyboard.press("ArrowRight"); await page.getByRole("button", { name: "Play", exact: true }).first().click(); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); expect(await page.evaluate(() => (window as SystemProbe).systemSpeech.length)).toBe(0);
  fixture.state.ids = ["b", "a"]; await poll(page); await finishSystemStory(page); await expect(lastStory(page)).toHaveText("Fictional story B"); await expect(page.getByText("Now playing", { exact: true })).toBeVisible(); await expect.poll(() => page.evaluate(() => (window as SystemProbe).systemSpeech.length)).toBe(1); expect(fixture.renders).toEqual([]); expect(fixture.requests.filter(value => value.path === "/v1/segments/b/audio" && value.method === "POST")).toEqual([]); await stop(page);
});

test("real generated dialogue without a speech provider fails locally and never substitutes device preview", async ({ page, context }) => {
  const fixture = await systemFixture(context, { generated: false, ids: ["a"] }); const segment = fixture.segments.get("a")!; segment.writer = "fixture"; segment.review = "model-reviewed"; await openSystemApp(page); await page.getByRole("button", { name: /^(Play|Play preview|Start listening)$/ }).first().click(); await expect(page.getByRole("heading", { name: "Recording unavailable.", exact: true })).toBeVisible(); expect(await page.evaluate(() => (window as SystemProbe).systemSpeech.length)).toBe(0); expect(fixture.completed).toEqual([]); expect(fixture.renders).toEqual([]); await stop(page);
});

for (const viewport of [
  { name: "desktop-light", width: 1440, height: 900, theme: "light" as const }, { name: "desktop-dark", width: 1440, height: 900, theme: "dark" as const },
  { name: "mobile-light", width: 390, height: 844, theme: "light" as const }, { name: "mobile-dark", width: 390, height: 844, theme: "dark" as const },
]) test(`${viewport.name} settings and sponsor form retain internal scrolling without document overflow`, async ({ page, context }) => {
  await page.setViewportSize(viewport); const fixture = await systemFixture(context, { cached: ["a", "b"], theme: viewport.theme }); fixture.enableAds(); fixture.sponsorSpots.push(fictionalSponsor()); await openSystemApp(page); await openSystemSettings(page);
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  const settings = page.locator(".admin-area-panel"); await expect.poll(() => settings.evaluate(element => element.scrollHeight > element.clientHeight && getComputedStyle(element).overflowY === "auto")).toBe(true); await expect(page.getByRole("region", { name: "Operations", exact: true })).toBeVisible();
  const target = process.env.FINALFM_SYSTEM_SETTINGS_CAPTURE_DIR;
  if (target) { await mkdir(target, { recursive: true }); await page.screenshot({ path: join(target, `system-settings-${viewport.name}.png`) }); }
  await adminNavigation(page).getByRole("link", { name: "Advertising", exact: true }).click(); await page.getByRole("region", { name: "Advertising settings", exact: true }).getByRole("heading", { name: "Advertising", exact: true }).scrollIntoViewIfNeeded(); if (target) await page.screenshot({ path: join(target, `advertising-settings-${viewport.name}.png`) });
  await expect(page.getByRole("region", { name: "Sponsor spots", exact: true })).toBeVisible(); await page.getByLabel("Script", { exact: true }).scrollIntoViewIfNeeded();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollHeight <= innerHeight && document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  if (target) await page.screenshot({ path: join(target, `sponsor-settings-${viewport.name}.png`) }); expect(fixture.errors).toEqual([]);
});
