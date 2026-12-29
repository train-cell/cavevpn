import { defineConfig } from "@playwright/test";

const preview = (port: number, mode: string[]): string => `node node_modules/vite/bin/vite.js preview --port ${port} ${mode.join(" ")}`;

/** The real graphics card where there surely is one, and the software one elsewhere. */
const graphics = process.platform === "darwin" ? ["--use-angle=metal"] : ["--use-angle=swiftshader", "--enable-unsafe-swiftshader"];

/**
 * Runs against finished builds, never against the dev server. The demo build
 * drives the flows and the pictures; the release build proves what ships.
 */
export default defineConfig({
  testDir: "../../tests/ui",
  outputDir: "build/test-results",
  // Text is drawn a little differently on each system, so each has its own pictures.
  snapshotPathTemplate: "{testDir}/goldens/{platform}/{projectName}/{arg}{ext}",
  fullyParallel: true,
  forbidOnly: Boolean(process.env["CI"]),
  retries: 0,
  workers: 4,
  timeout: 30_000,
  reporter: [["list"]],
  expect: { timeout: 5000, toHaveScreenshot: { maxDiffPixelRatio: 0.002, threshold: 0.15, animations: "disabled", scale: "css" } },
  use: { baseURL: "http://127.0.0.1:4173", viewport: { width: 1440, height: 932 }, timezoneId: "Europe/Athens", locale: "el-GR", trace: "retain-on-failure" },
  projects: [
    { name: "chromium", use: { browserName: "chromium", channel: "chromium", launchOptions: { args: graphics } } },
    { name: "webkit", use: { browserName: "webkit" } },
  ],
  webServer: [
    { command: preview(4173, ["--mode", "demo"]), port: 4173, reuseExistingServer: !process.env["CI"] },
    { command: preview(4174, []), port: 4174, reuseExistingServer: !process.env["CI"] },
  ],
});
