import { defineConfig } from "@playwright/test";
import { availableParallelism } from "node:os";
import { e2eOrigin, e2ePort } from "./tests/fixtures/origin";

export default defineConfig({
  testDir: "./tests",
  fullyParallel: true,
  // Keep local runs within the available CPUs. Hosted shards explicitly use one
  // worker; the CLI can still select fewer workers on a busy development host.
  workers: Math.min(4, availableParallelism()),
  timeout: 30_000,
  expect: { timeout: 7000 },
  reporter: "list",
  use: {
    baseURL: e2eOrigin,
    // Failure screenshots and error context stay automatic. Capture a full trace
    // for diagnosis explicitly with --trace=retain-on-failure.
    trace: "off",
    screenshot: "only-on-failure",
    launchOptions: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH
      ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH }
      : {},
  },
  webServer: {
    command: `npm run dev -- --port ${e2ePort} --strictPort`,
    url: e2eOrigin,
    env: { FINALFM_DEV_API: "http://127.0.0.1:1", VITE_API_URL: "" },
    reuseExistingServer: false,
  },
});
