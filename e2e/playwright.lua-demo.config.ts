import { defineConfig } from "@playwright/test";

// scripts/e2e_lua_demo only: the Lua scripting prototype demo, recorded as a
// video. Not part of `make release-check`.
export default defineConfig({
  testDir: ".",
  testMatch: ["lua-demo.spec.ts"],
  fullyParallel: false,
  workers: 1,
  timeout: 10 * 60_000,
  expect: { timeout: 10_000 },
  outputDir: "../tmp/e2e-lua-demo/playwright",
  reporter: [["list"]],
  use: {
    headless: true,
    viewport: { width: 1440, height: 900 },
    video: { mode: "on", size: { width: 1440, height: 900 } },
    trace: "off",
    screenshot: "off",
  },
});
