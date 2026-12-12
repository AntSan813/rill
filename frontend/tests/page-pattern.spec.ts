import { expect, test, type Page } from "@playwright/test";
import { fixture } from "./fixtures/creator";
import { openAccountPage, openSection, openStudio } from "./fixtures/navigation";

// Every listener and creator page opens with the one shared header: a single
// title, an optional status line and its actions on the right.
async function expectPageHeader(page: Page, title: string) {
  const header = page.locator(".page-header");
  await expect(header).toHaveCount(1);
  await expect(header.getByRole("heading", { level: 1 })).toHaveText(title);
}

test("Stories, Stations, a station, its Studio and You share one page header and section heading", async ({ page }) => {
  test.setTimeout(90_000);
  await fixture(page, { seedDraft: true, seedPublications: 1 });
  await page.route("**/v1/voices", route => route.fulfill({ json: { voices: [], auditions_available: false } }));
  await page.goto("/");
  await openSection(page, "Stories"); await expectPageHeader(page, "Stories");
  await openSection(page, "Stations"); await expectPageHeader(page, "Stations");
  await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click(); await expectPageHeader(page, "Fixture Creator Desk");
  const studio = page.locator(".studio-panel");
  for (const [section, title] of [["Drafts", "Drafts"], ["Hosts & voices", "Hosts"], ["Sources", "Sources"], ["Selection rules", "What airs"], ["Details", "Details"]] as const) {
    await openStudio(page, section);
    await expect(studio.locator(".section-heading h2").first()).toHaveText(title);
    await expectPageHeader(page, "Fixture Creator Desk");
  }
  await openAccountPage(page, "Your listening"); await expectPageHeader(page, "Your listening");
  await expect(page.locator(".page-header .page-actions").getByRole("button", { name: "7 days", exact: true })).toBeVisible();
  await openAccountPage(page, "Preferences"); await expectPageHeader(page, "Preferences");
  await expect(page.locator(".listener-preferences .section-heading h2").first()).toHaveText("Playback");
});

test("a story keeps the same generated cover in Stories and in its station's story list", async ({ page }) => {
  await fixture(page, { seedPublications: 2 });
  await page.goto("/");
  await openSection(page, "Stories");
  const row = page.locator(".library-story").filter({ hasText: "Fictional programme two" });
  const cover = await row.locator(".story-cover").getAttribute("data-cover");
  expect(cover).toBeTruthy();
  await openSection(page, "Stations");
  await page.getByRole("link", { name: "Open Fixture Creator Desk", exact: true }).click();
  await page.getByRole("navigation", { name: "Station sections", exact: true }).getByRole("link", { name: "Stories", exact: true }).click();
  const publication = page.locator(".publication-list > article").filter({ hasText: "Fictional programme two" });
  await expect(publication.locator(".story-cover")).toHaveAttribute("data-cover", cover!);
  // Different stories draw different covers.
  const other = await page.locator(".publication-list > article").filter({ hasText: "Fictional programme one" }).locator(".story-cover").getAttribute("data-cover");
  expect(other).not.toBe(cover);
});

test("on a phone, Resume station setup lines up with the Stations heading", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await fixture(page);
  await page.goto("/stations");
  const heading = page.getByRole("heading", { name: "Stations", level: 1, exact: true });
  const resume = page.getByRole("button", { name: "Resume station setup", exact: true });
  await expect(resume).toBeVisible();
  // A button's visible left edge is its border or fill; a bare (ghost) button shows only its text.
  const edge = await resume.evaluate(element => {
    const style = getComputedStyle(element), box = element.getBoundingClientRect();
    const framed = parseFloat(style.borderLeftWidth) > 0 && style.borderLeftColor !== "rgba(0, 0, 0, 0)" || style.backgroundColor !== "rgba(0, 0, 0, 0)";
    if (framed) return box.left;
    const range = document.createRange(); range.selectNodeContents(element); return range.getBoundingClientRect().left;
  });
  const title = await heading.evaluate(element => { const range = document.createRange(); range.selectNodeContents(element); return range.getBoundingClientRect().left; });
  expect(Math.abs(edge - title)).toBeLessThanOrEqual(1.5);
});
