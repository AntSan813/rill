import { expectErrorMessage } from "./helpers/error-message";
import { expect,test } from "@playwright/test";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { usageLimitsFixture } from "./fixtures/usage-limits";
test.setTimeout(120_000);
const scratch = process.env.USAGE_LIMITS_CAPTURE_DIR;
const layouts = [{width:1440,height:1000,name:"desktop"},{width:390,height:844,name:"phone"}];
for (const layout of layouts) {
 test(`timezone stays pending through station and Shared edits on ${layout.name}`,async({page,context})=>{
  const data=await usageLimitsFixture(context,{theme:"light",reset:"2026-10-18T23:00:00Z"});
  await page.clock.setFixedTime(new Date("2026-10-15T12:00:00Z"));
  await page.setViewportSize(layout);await page.emulateMedia({reducedMotion:"reduce"});
  await page.goto("/admin/usage-limits");
  await page.getByRole("combobox",{name:"Timezone",exact:true}).click();
  await page.getByRole("option",{name:"America/New_York",exact:true}).click();
  await page.getByRole("button",{name:"Save settings",exact:true}).click();
  const note=page.getByText("Takes effect after the reset on Oct 19, 2026, 12:00 AM (Europe/Lisbon).",{exact:true});
  await expect(note).toBeVisible();
  await expect(page.getByRole("combobox",{name:"Timezone",exact:true})).toHaveText("America/New_York");
  await expect(page.getByRole("button",{name:"Save settings",exact:true})).toBeDisabled();
  expect(data.usage().timezone).toBe("Europe/Lisbon");expect(data.usage().pending_timezone).toBe("America/New_York");
  if(scratch){await mkdir(scratch,{recursive:true});await note.scrollIntoViewIfNeeded();await page.screenshot({path:join(scratch,`timezone-pending-${layout.name}-light.png`),animations:"disabled"});}
  expect(await page.evaluate(()=>({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual(page.viewportSize());
  const row=page.getByRole("listitem").filter({hasText:"The AI Signal"});
  await row.getByLabel("The AI Signal admin limit (USD)").fill("5");await row.getByRole("button",{name:"Save",exact:true}).click();await expect(page.getByRole("status")).toHaveText("Usage limits saved.");
  expect(data.writes.at(-1)?.body.weekly).toMatchObject({timezone:"America/New_York"});
  await page.getByLabel("Shared limit (USD)").fill("3");await page.locator(".usage-shared").getByRole("button",{name:"Save",exact:true}).click();await expect(page.getByRole("status")).toHaveText("Usage limits saved.");
  expect(data.usage().pending_timezone).toBe("America/New_York");
  await page.reload();await expect(page.getByRole("combobox",{name:"Timezone",exact:true})).toHaveText("America/New_York");await expect(note).toBeVisible();
  await page.goto("/stations/ai-tech/studio/budget");await expect(page.getByText(/Timezone will change to America\/New_York\. Takes effect after the reset on Oct 19/)).toBeVisible();
  await page.goto("/admin/ai");await expect(page.getByRole("region",{name:"Usage limits",exact:true}).getByText("Monday at midnight, Europe/Lisbon",{exact:true})).toBeVisible();
  expect(data.prepares).toEqual([]);expect(data.renders).toEqual([]);expect(data.errors).toEqual([]);
 });
}
for (const layout of layouts) for (const theme of ["light","dark"] as const) {
 test(`usage limits, owner view and AI summary fit ${layout.name} ${theme}`,async({page,context})=>{
  const data=await usageLimitsFixture(context,{theme});
  await page.setViewportSize(layout); await page.emulateMedia({reducedMotion:"reduce"});
  await page.goto("/admin/usage-limits");
  await expect(page.getByRole("heading",{name:"Usage limits",exact:true})).toBeVisible();
  await expect(page.getByRole("link",{name:"Usage limits",exact:true})).toHaveAttribute("aria-current","page");
  await expect(page.locator(".stat dd")).toHaveText(["$1.75","$10.50","3d 5h"]);
  await expect(page.getByText("Owner limit $2.50",{exact:true})).toBeVisible();
  expect(await page.evaluate(()=>({width:document.documentElement.scrollWidth,height:document.documentElement.scrollHeight}))).toEqual(page.viewportSize());
  if(scratch){await mkdir(scratch,{recursive:true});await page.screenshot({path:join(scratch,`admin-${layout.name}-${theme}.png`),animations:"disabled"});await page.getByLabel("Default limit for new stations (USD)").scrollIntoViewIfNeeded();await page.screenshot({path:join(scratch,`settings-${layout.name}-${theme}.png`),animations:"disabled"});}
  const row=page.getByRole("listitem").filter({hasText:"The AI Signal"});
  await row.getByLabel("The AI Signal admin limit (USD)").fill("5");await row.getByRole("button",{name:"Save",exact:true}).click();
  await expect(page.getByRole("status")).toHaveText("Usage limits saved.");expect(data.usage().total_microusd).toBe(9_500_000);
  await page.getByRole("button",{name:"Pause all AI work",exact:true}).click();await expect(page.getByRole("button",{name:"Resume",exact:true})).toBeVisible();expect(data.policy().stopped).toBe(true);
  await page.getByRole("button",{name:"Resume",exact:true}).click();expect(data.policy().stopped).toBe(false);
  await page.goto("/stations/ai-tech/studio/budget");
  const owner=page.getByRole("region",{name:"Station usage limit",exact:true});
  await expect(owner.getByText("Maximum $5.00. Leave blank to use the maximum.",{exact:true})).toBeVisible();
  await owner.scrollIntoViewIfNeeded();
  if(scratch)await page.screenshot({path:join(scratch,`owner-${layout.name}-${theme}.png`),animations:"disabled"});
  await owner.getByLabel("Your weekly limit (USD)").fill("2");await owner.getByRole("button",{name:"Save limit",exact:true}).click();await expect(owner.getByRole("status")).toHaveText("Usage limit saved.");expect(data.usage().stations[0].owner_microusd).toBe(2_000_000);
  await owner.getByLabel("Your weekly limit (USD)").fill("6");await owner.getByRole("button",{name:"Save limit",exact:true}).click();await expectErrorMessage(owner.getByRole("alert"), "The maximum is $5.00.");expect(data.writes.filter(row=>row.path==="owner")).toHaveLength(1);
  await page.goto("/admin/ai");const summary=page.getByRole("region",{name:"Usage limits",exact:true});await expect(summary.locator(".stat dd")).toHaveText(["$1.75","$6.50","3d 5h"]);
  await expect(summary.getByRole("link",{name:"Usage limits",exact:true})).toHaveAttribute("href","/admin/usage-limits");
  if(scratch)await page.screenshot({path:join(scratch,`ai-${layout.name}-${theme}.png`),animations:"disabled"});
  expect(data.prepares).toEqual([]);expect(data.renders).toEqual([]);expect(data.errors).toEqual([]);
 });
}

test("migration is explicit and prefills all limits while preserving Stop and hidden concurrency",async({page,context})=>{
 const data=await usageLimitsFixture(context,{legacy:true});await page.goto("/admin/usage-limits");
 await expect(page.getByLabel("The AI Signal admin limit (USD)")).toHaveValue("6.00");await expect(page.getByLabel("Default limit for new stations (USD)")).toHaveValue("3.00");
 await expect(page.locator(".stat dd").last()).toHaveText("Not set");
 expect(data.writes).toEqual([]);await page.getByRole("button",{name:"Set weekly limits",exact:true}).click();await expect(page.getByRole("status")).toHaveText("Usage limits saved.");
 expect(data.writes[0].body).toEqual({version:22,weekly:{timezone:"Europe/Lisbon",default_station_microusd:3_000_000,shared_microusd:2_000_000,stations:[{station_id:"ai-tech",admin_microusd:6_000_000},{station_id:"makers",admin_microusd:4_000_000}]}});expect(data.policy().stopped).toBe(false);expect(data.policy().limits.concurrent_jobs).toBe(2);
});

test("failed and conflicted saves retain the draft and cannot overwrite a newer policy",async({page,context})=>{
 const data=await usageLimitsFixture(context);await page.goto("/admin/usage-limits");const row=page.getByRole("listitem").filter({hasText:"The AI Signal"});
 await row.getByLabel("The AI Signal admin limit (USD)").fill("7");data.state.failSave=true;await row.getByRole("button",{name:"Save",exact:true}).click();await expect(page.getByRole("alert")).toContainText("Could not save usage limits.");await expect(row.getByLabel("The AI Signal admin limit (USD)")).toHaveValue("7");
 data.state.failSave=false;data.state.conflict=true;await row.getByRole("button",{name:"Save",exact:true}).click();await expect(row.getByRole("button",{name:"Save",exact:true})).toBeDisabled();await expect(row.getByLabel("The AI Signal admin limit (USD)")).toHaveValue("7");expect(data.usage().stations[0].admin_microusd).toBe(6_000_000);
});


test("owner conflicts retain input and an explicit reload clears stale errors",async({page,context})=>{
 const data=await usageLimitsFixture(context,{owner:true});await page.goto("/stations/ai-tech/studio/budget");
 const view=page.getByRole("region",{name:"Station usage limit",exact:true});
 await view.getByLabel("Your weekly limit (USD)").fill("2");data.state.conflict=true;
 await view.getByRole("button",{name:"Save limit",exact:true}).click();await expect(view.getByLabel("Your weekly limit (USD)")).toHaveValue("2");
 await expect(view.getByRole("button",{name:"Save limit",exact:true})).toBeDisabled();data.state.conflict=false;
 await view.getByRole("button",{name:"Load saved limit",exact:true}).click();await expect(view.getByLabel("Your weekly limit (USD)")).toHaveValue("6.00");await expect(view.getByRole("alert")).toHaveCount(0);
 expect(data.requests.some(row=>row.path.startsWith("/v1/admin/"))).toBe(false);
});
