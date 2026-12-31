import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  testMatch: ["mapper-reconciliation.spec.ts", "mapper-brief.spec.ts", "mapper-walks.spec.ts", "map-pane-live-room.spec.ts", "desktop-first-run.spec.ts", "update-notice.spec.ts", "log-archive.spec.ts", "scripting.spec.ts", "hotkeys.spec.ts", "mapper-kxwt.spec.ts", "map-knowledge.spec.ts", "mapper-add-room.spec.ts", "mapper-stretch.spec.ts"],
  fullyParallel: false,
  workers: 1,
  timeout: 90_000,
  expect: { timeout: 10_000 },
  outputDir: "../tmp/playwright-results",
  reporter: [["list"]],
  use: {
    headless: true,
    viewport: { width: 1440, height: 1000 },
	// Reconciliation preview/apply tokens are intentionally ephemeral and must
	// not be retained in a shareable Playwright network trace.
	trace: "off",
    screenshot: "only-on-failure",
  },
});
