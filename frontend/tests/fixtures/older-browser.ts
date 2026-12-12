import type { Page } from "@playwright/test";

export async function withoutModernAbortSignals(page: Page) {
  await page.addInitScript(() => {
    for (const method of ["any", "timeout"]) Object.defineProperty(AbortSignal, method, { configurable: true, value: undefined });
  });
}
