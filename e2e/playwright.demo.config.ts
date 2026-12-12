import { defineConfig } from "@playwright/test";

// `make e2e-demo` only: the "map written from scratch" demo, recorded as a
// video. Not part of `make release-check` (see playwright.config.ts).
export default defineConfig({
  testDir: ".",
  testMatch: ["mapper-demo.spec.ts"],
  fullyParallel: false,
  workers: 1,
  timeout: 15 * 60_000,
  expect: { timeout: 10_000 },
  outputDir: "../tmp/e2e-demo/playwright",
  reporter: [["list"]],
  use: {
    headless: true,
    viewport: { width: 1440, height: 900 },
    video: { mode: "on", size: { width: 1440, height: 900 } },
    trace: "off",
    screenshot: "off",
  },
});
