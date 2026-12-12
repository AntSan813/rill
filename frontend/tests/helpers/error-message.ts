import { expect, type Locator } from "@playwright/test";

// Error copy stays exact even when the alert also offers the shared report action.
// Keep every other action's text in scope so this cannot hide unrelated UI changes.
export async function expectErrorMessage(alert: Locator, expected: string) {
  await expect(alert).toBeVisible();
  await expect.poll(() => alert.evaluate(element => {
    const message = element.cloneNode(true) as HTMLElement;
    message.querySelectorAll("button.report-problem-action").forEach(action => action.remove());
    return (message.textContent || "").replace(/\s+/g, " ").trim();
  })).toBe(expected);
}
