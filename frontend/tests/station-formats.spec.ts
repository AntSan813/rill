import { expect, test } from "@playwright/test";
import { fixture } from "./fixtures/creator";

for (const layout of [
  {name:"desktop-dark",width:1440,height:900,theme:"dark" as const},
  {name:"desktop-light",width:1440,height:900,theme:"light" as const},
  {name:"phone-light",width:390,height:844,theme:"light" as const},
  {name:"phone-dark",width:390,height:844,theme:"dark" as const},
]) test(`station format and depth settings ${layout.name}`,async({page})=>{
  test.setTimeout(120_000);
  await page.setViewportSize(layout);await page.emulateMedia({reducedMotion:"reduce"});
  const state=await fixture(page,{theme:layout.theme});
  await page.goto("/stations/creator-desk/studio/rules");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("checkbox",{name:/Conversation/})).toBeChecked();
  const narrator=page.getByRole("combobox",{name:"Narrator for one-voice formats",exact:true});
  await expect(narrator).toHaveCount(0);
  await expect(page.getByLabel("Story length limit (minutes)",{exact:true})).toHaveCount(0);
  await expect(page.getByLabel("Long-form limit (minutes)",{exact:true})).toHaveCount(0);
  await expect(page.getByText("The writer decides from the reporting. A story never runs longer than its sources support, and one recording is at most 10 minutes.",{exact:true})).toBeVisible();
  await expect(page.locator("#curation-depth-help")).toHaveText("Follows each story: quick takes for light items, long-form when the reporting is rich.");
  await page.getByRole("checkbox",{name:/Conversation/}).uncheck();
  await expect(page.getByRole("button",{name:"Save preferences",exact:true})).toBeDisabled();
  await page.getByRole("checkbox",{name:/Explainer/}).check();
  await expect(narrator).toHaveText("Mara");
  await page.getByRole("checkbox",{name:/Quick take/}).check();
  await page.getByRole("checkbox",{name:/Explainer/}).uncheck();
  await expect(narrator).toBeVisible();
  await page.getByRole("checkbox",{name:/Quick take/}).uncheck();
  await expect(narrator).toHaveCount(0);
  await page.getByRole("checkbox",{name:/Conversation/}).check();
  await page.getByRole("checkbox",{name:/Explainer/}).check();
  await page.getByRole("checkbox",{name:/Quick take/}).check();
  await narrator.click();
  await page.getByRole("option",{name:"Jules",exact:true}).click();
  await page.getByRole("combobox",{name:"Explanation depth",exact:true}).click();
  await page.getByRole("option",{name:"Deep",exact:true}).click();
  await expect(page.locator("#curation-depth-help")).toHaveText("Fuller treatments: long-form whenever the reporting is rich enough.");
  await page.getByRole("checkbox",{name:/Explainer/}).scrollIntoViewIfNeeded();
  expect(await page.evaluate(()=>({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual({width:layout.width,height:layout.height});
  if(process.env.STATION_FORMAT_CAPTURE_DIR) {
    await page.evaluate(()=>document.fonts.ready);
    await page.getByRole("heading",{name:/^Formats/}).evaluate(element=>element.scrollIntoView({block:"start",behavior:"instant"}));
    await page.screenshot({path:`${process.env.STATION_FORMAT_CAPTURE_DIR}/station-formats-${layout.name}.png`,animations:"disabled"});
    if(layout.name.startsWith("phone")) {
      await narrator.evaluate(element=>element.scrollIntoView({block:"start",behavior:"instant"}));
      await page.screenshot({path:`${process.env.STATION_FORMAT_CAPTURE_DIR}/station-narrator-${layout.name}.png`,animations:"disabled"});
    }
  }
  await page.getByRole("button",{name:"Save preferences",exact:true}).click();
  await expect.poll(()=>state.scopes.length).toBe(1);
  expect(state.scopes[0]).toMatchObject({settings_version:1,curation:{allowed_formats:["two_host","solo_reporter","quick_take"],narrator_host_id:"jules",preferred_depth:"deep",max_segment_seconds:60}});
  expect((state.scopes[0].curation as Record<string,unknown>).long_form_seconds).toBeUndefined();
  await expect(page.getByRole("status")).toContainText("Preferences saved.");
  await page.reload();
  await expect(page.locator(".curation-summary")).toContainText("Conversation · Explainer · Quick take · Deep depth");
  await expect(page.locator(".curation-summary")).toContainText("Length follows the reporting");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("checkbox",{name:/Quick take/})).toBeChecked();
  await expect(narrator).toHaveText("Jules");
  await expect(page.getByLabel("Story length limit (minutes)",{exact:true})).toHaveCount(0);
  await expect(page.getByLabel("Long-form limit (minutes)",{exact:true})).toHaveCount(0);
  expect(state.audio).toEqual([]);expect(state.production).toEqual([]);expect(state.errors).toEqual([]);
});

 test("station curation preserves legacy limits and keeps canceled changes local",async({page})=>{
  const state=await fixture(page);
  state.owner.curation={...state.owner.curation!,allowed_formats:["solo_reporter"],preferred_depth:"deep",max_segment_seconds:240,long_form_seconds:540};
  await page.goto("/stations/creator-desk/studio/rules");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("checkbox",{name:/Explainer/})).toBeChecked();
  await expect(page.getByRole("combobox",{name:"Explanation depth",exact:true})).toHaveText("Deep");
  const save=page.getByRole("button",{name:"Save preferences",exact:true});
  await expect(page.getByLabel("Long-form limit (minutes)",{exact:true})).toHaveCount(0);
  await expect(save).toBeEnabled();
  await page.getByRole("combobox",{name:"Explanation depth",exact:true}).click();
  await page.getByRole("option",{name:"Brief",exact:true}).click();
  await expect(page.locator("#curation-depth-help")).toHaveText("Short: quick takes and short explainers. Never long-form.");
  await page.getByRole("checkbox",{name:/Explainer/}).uncheck();
  await expect(page.getByRole("combobox",{name:"Narrator for one-voice formats",exact:true})).toHaveCount(0);
  await expect(page.getByRole("button",{name:"Save preferences",exact:true})).toBeDisabled();
  await page.getByRole("button",{name:"Cancel",exact:true}).click();
  await expect(page.locator(".curation-summary")).toContainText("Explainer · Deep depth");
  await page.getByRole("button",{name:"Edit curation",exact:true}).click();
  await expect(page.getByRole("combobox",{name:"Explanation depth",exact:true})).toHaveText("Deep");
  await expect(page.getByRole("checkbox",{name:/Explainer/})).toBeChecked();
  await save.click();
  await expect.poll(()=>state.scopes.length).toBe(1);
  expect(state.scopes[0]).toMatchObject({curation:{max_segment_seconds:240,long_form_seconds:540}});
  expect(state.audio).toEqual([]);expect(state.production).toEqual([]);expect(state.errors).toEqual([]);
 });

 test("saved solo draft can publish unchanged",async({page})=>{
  const state=await fixture(page,{seedDraft:true});
  state.drafts[0].content.turns[1].host_id="mara";
  const original=JSON.stringify(state.drafts[0].content.turns);
  await page.goto("/stations/creator-desk/studio/drafts");
  await page.getByRole("button",{name:/^Open draft /}).click();
  await expect(page.getByRole("button",{name:"Review & publish",exact:true})).toBeEnabled();
  await page.getByRole("button",{name:"Review & publish",exact:true}).click();
  await page.getByRole("button",{name:"Publish transcript",exact:true}).click();
  await expect(page.getByRole("status")).toContainText("Published as a saved transcript");
  expect(JSON.stringify(state.publications[0].segment.turns)).toBe(original);
  expect(state.saves).toEqual([]);expect(state.publishes).toHaveLength(1);expect(state.audio).toEqual([]);expect(state.production).toEqual([]);expect(state.errors).toEqual([]);
 });

test("curation round-trips quick takes, the saved narrator and legacy limits", async ({ page }) => {
  const state = await fixture(page);
  state.owner.curation = { ...state.owner.curation!, allowed_formats: ["quick_take", "two_host"], narrator_host_id: "jules", max_segment_seconds: 240, long_form_seconds: 540 };
  await page.goto("/stations/creator-desk/studio/rules");
  await page.getByRole("button", { name: "Edit curation", exact: true }).click();
  await expect(page.getByRole("checkbox", { name: /Quick take/ })).toBeChecked();
  await expect(page.getByRole("combobox", { name: "Narrator for one-voice formats", exact: true })).toHaveText("Jules");
  await page.getByRole("checkbox", { name: /Explainer/ }).check();
  await page.getByRole("button", { name: "Save preferences", exact: true }).click();
  await expect.poll(() => state.scopes.length).toBe(1);
  expect(state.scopes[0]).toMatchObject({ curation: { allowed_formats: ["quick_take", "two_host", "solo_reporter"], narrator_host_id: "jules", max_segment_seconds: 240, long_form_seconds: 540 } });
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});


test("a quick-take-only policy saves without adding another format", async ({ page }) => {
  const state = await fixture(page);
  state.owner.curation = { ...state.owner.curation!, allowed_formats: ["quick_take"] };
  await page.goto("/stations/creator-desk/studio/rules");
  await page.getByRole("button", { name: "Edit curation", exact: true }).click();
  await expect(page.getByRole("checkbox", { name: /Quick take/ })).toBeChecked();
  await expect(page.getByRole("combobox", { name: "Narrator for one-voice formats", exact: true })).toHaveText("Mara");
  await expect(page.getByRole("button", { name: "Save preferences", exact: true })).toBeEnabled();
  await page.getByRole("button", { name: "Save preferences", exact: true }).click();
  await expect.poll(() => state.scopes.length).toBe(1);
  expect(state.scopes[0]).toMatchObject({ curation: { allowed_formats: ["quick_take"] } });
  expect(state.audio).toEqual([]); expect(state.production).toEqual([]); expect(state.errors).toEqual([]);
});
