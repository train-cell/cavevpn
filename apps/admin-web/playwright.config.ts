import { existsSync } from "node:fs";
import { defineConfig, devices, firefox } from "@playwright/test";

export default defineConfig({
  testDir: "tests/e2e",
  globalSetup: "./tests/e2e/build.ts",
  timeout: 40_000,
  expect: { timeout: 6_000 },
  workers: 3,
  fullyParallel: true,
  forbidOnly: Boolean(process.env["CI"]),
  reporter: "list",
  use: { trace: "retain-on-failure", locale: "el-GR" },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"] } },
    // The panel recommends it, and it has rules of its own for a secure cookie
    // on localhost. Not every computer of a developer has it. CI has to.
    ...(process.env["CI"] || existsSync(firefox.executablePath()) ? [{ name: "firefox", use: { ...devices["Desktop Firefox"] }, testMatch: /(gate|session|devices).spec.ts/ }] : []),
    // Safari refuses secure cookies on localhost, so it only gets as far as the
    // page that says so.
    { name: "webkit", use: { ...devices["Desktop Safari"] }, testMatch: /(gate|session|version).spec.ts/, grep: /first setup|does not answer|another port|before signing in/ },
  ],
});
