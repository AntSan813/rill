import { expect, type Locator, type Page } from "@playwright/test";

// Browser-level paths through the routed app, shared so specs describe
// intent ("open Preferences") rather than the shell's current markup.

const mobile = (page: Page) => (page.viewportSize()?.width ?? 1280) <= 700;

/** A main section, from the desktop header or the mobile tab bar. */
export async function openSection(page: Page, name: "Listen" | "Stories" | "Stations" | "Sources") {
  const navigation = page.getByRole("navigation", { name: mobile(page) ? "Mobile navigation" : "Main navigation", exact: true });
  await navigation.getByRole("link", { name: new RegExp(`^${name}`) }).click();
}

/** A destination in the account menu. */
export async function openAccountPage(page: Page, name: "Your listening" | "Preferences" | "Admin") {
  await page.getByRole("button", { name: /^Account: / }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

export type AdminArea = "Overview" | "Usage limits" | "Production" | "AI" | "Sources & topics" | "Pipeline" | "Accounts" | "Reports" | "Insights" | "Advertising";

/** An admin area, through the account menu and the admin navigation. */
export async function openAdmin(page: Page, area: AdminArea = "Overview") {
  await openAccountPage(page, "Admin");
  if (area !== "Overview") await adminNavigation(page).getByRole("link", { name: area, exact: true }).click();
}

export const adminNavigation = (page: Page) => page.getByRole("navigation", { name: "Administration", exact: true });

/** A station page from the station directory. */
export async function openStation(page: Page, name: string) {
  await page.getByRole("link", { name: `Open ${name}`, exact: true }).click();
}

export type StudioSection = "Drafts" | "Hosts & voices" | "Sources" | "Selection rules" | "Details" | "Player style" | "Between stories" | "Audience";

/** The open station's Studio, optionally at one section. */
export async function openStudio(page: Page, section?: StudioSection) {
  await page.getByRole("navigation", { name: "Station sections", exact: true }).getByRole("link", { name: "Studio", exact: true }).click();
  if (section) await page.getByRole("navigation", { name: "Studio sections", exact: true }).getByRole("link", { name: section, exact: true }).click();
}

/** Whichever player is on screen: the stage on Listen, otherwise the persistent bar. */
export const player = (page: Page): Locator => page.locator('section[aria-label="Now playing"], footer[aria-label="Persistent player"]');

/** The account menu offers no Admin destination to this account. */
export async function expectNoAdminEntry(page: Page) {
  await page.getByRole("button", { name: /^Account: / }).click();
  await expect(page.getByRole("menuitem", { name: "Your listening", exact: true })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Admin", exact: true })).toHaveCount(0);
  await page.keyboard.press("Escape");
}
