import { defineConfig } from "@playwright/test";

/** One worker and nothing beside it, because these tests measure time. */
export default defineConfig({
  testDir: "bench",
  outputDir: "build/bench-results",
  workers: 1,
  retries: 0,
  timeout: 180_000,
  reporter: [["list"]],
  use: { browserName: "chromium", channel: "chromium", launchOptions: { args: process.platform === "darwin" ? ["--use-angle=metal"] : [] } },
});
