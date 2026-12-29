import { defineConfig } from "@playwright/test";

const preview = (port: number, mode: string[]): string => `node node_modules/vite/bin/vite.js preview --port ${port} ${mode.join(" ")}`;

/** Several working copies can test at the same moment, each at two ports of its own: this one and the next. */
const PORT = Number(process.env["CAVE_UI_PORT"] ?? 4173);

/**
 * The Macs of the project have a graphics card, a machine for checks often has
 * none. CAVE_GRAPHICS=software shows on a Mac what such a machine sees.
 *
 * No test needs a real card. Without one the processor draws the Earth,
 * so fewer browsers share it, each test may take longer, and only the tests of
 * the globe draw it.
 */
const software = process.platform !== "darwin" || process.env["CAVE_GRAPHICS"] === "software";
const graphics = software ? ["--use-angle=swiftshader", "--enable-unsafe-swiftshader"] : ["--use-angle=metal"];

/**
 * Runs against finished builds, never against the dev server. The demo build
 * drives the flows and the pictures; the release build proves what ships.
 */
export default defineConfig<{ globe: boolean }>({
  testDir: "../../tests/ui",
  outputDir: "build/test-results",
  // Text is drawn a little differently on each system, so each has its own pictures.
  snapshotPathTemplate: "{testDir}/goldens/{platform}/{projectName}/{arg}{ext}",
  fullyParallel: true,
  forbidOnly: Boolean(process.env["CI"]),
  retries: 0,
  workers: software ? 2 : 4,
  timeout: software ? 120_000 : 30_000,
  reporter: [["list"]],
  expect: { timeout: software ? 20_000 : 5000, toHaveScreenshot: { maxDiffPixels: 10, threshold: 0.15, animations: "disabled", scale: "css" } },
  use: { globe: !software, baseURL: `http://127.0.0.1:${PORT}`, viewport: { width: 1440, height: 932 }, timezoneId: "Europe/Athens", locale: "el-GR", trace: "retain-on-failure" },
  projects: [
    { name: "chromium", use: { browserName: "chromium", channel: "chromium", launchOptions: { args: graphics } } },
    { name: "webkit", use: { browserName: "webkit" } },
  ],
  webServer: [
    { command: preview(PORT, ["--mode", "demo"]), port: PORT, reuseExistingServer: !process.env["CI"] },
    { command: preview(PORT + 1, []), port: PORT + 1, reuseExistingServer: !process.env["CI"] },
  ],
});
