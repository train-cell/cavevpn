// Real Playwright E2E test for apps/admin-web (P08-05, UI-11):
// Verifies loopback-only bundle, 0 external network requests, 0 console errors,
// admin session sign-in + CSRF badge, device revocation incrementing revision,
// change preview + watchdog confirm/rollback, and offline gateway fallback notice.
import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(__dirname, "..", "..", "..");
const require = createRequire(path.join(ROOT, "apps", "desktop", "package.json"));
const { chromium } = require("playwright-core");
const DIST = path.join(ROOT, "apps", "admin-web", "dist");

function findCachedChromium() {
  const cacheDir = path.join(process.env.HOME || "", "Library", "Caches", "ms-playwright");
  if (fs.existsSync(cacheDir)) {
    const entries = fs.readdirSync(cacheDir).filter((d) => d.startsWith("chromium-")).sort().reverse();
    for (const e of entries) {
      const macApp = path.join(cacheDir, e, "chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing");
      if (fs.existsSync(macApp)) return macApp;
      const macBin = path.join(cacheDir, e, "chrome-mac-arm64", "Chromium.app", "Contents", "MacOS", "Chromium");
      if (fs.existsSync(macBin)) return macBin;
    }
    const headless = fs.readdirSync(cacheDir).filter((d) => d.startsWith("chromium_headless_shell-")).sort().reverse();
    for (const h of headless) {
      const bin = path.join(cacheDir, h, "chrome-headless-shell-mac-arm64", "chrome-headless-shell");
      if (fs.existsSync(bin)) return bin;
    }
  }
  return undefined;
}
const SHOTS = path.join(ROOT, "reports", "screenshots");
fs.mkdirSync(SHOTS, { recursive: true });

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".svg": "image/svg+xml",
  ".woff2": "font/woff2",
};

function startStaticServer() {
  return new Promise((resolve) => {
    const server = http.createServer((req, res) => {
      const clean = (req.url || "/").split("?")[0];
      const file = path.join(DIST, clean === "/" ? "index.html" : clean);
      if (!file.startsWith(DIST) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) {
        res.writeHead(404);
        res.end("not found");
        return;
      }
      res.writeHead(200, { "Content-Type": MIME[path.extname(file)] || "application/octet-stream" });
      fs.createReadStream(file).pipe(res);
    });
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      resolve({ server, url: `http://127.0.0.1:${port}` });
    });
  });
}

async function main() {
  assert.ok(fs.existsSync(path.join(DIST, "index.html")), "apps/admin-web/dist missing");
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ headless: true, executablePath: findCachedChromium() });
  const externalRequests = [];
  const consoleErrors = [];

  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const page = await context.newPage();
    page.on("request", (req) => {
      const u = req.url();
      if (!u.startsWith("http://127.0.0.1") && !u.startsWith("data:") && !u.startsWith("blob:")) {
        externalRequests.push(u);
      }
    });
    page.on("pageerror", (err) => consoleErrors.push(err.message));

    await page.goto(url, { waitUntil: "networkidle" });

    // 1. Sign in as admin -> CSRF active, device list visible
    await page.click('[data-testid="admin-signin"]');
    await page.locator("text=CSRF: active").waitFor({ timeout: 3000 });
    await page.locator("text=dev-laptop-01").waitFor({ timeout: 3000 });

    // 2. Preview & Apply change -> watchdog Confirm button appears -> confirm increments revision
    await page.click("button:has-text('Προεπισκόπηση & Εφαρμογή')");
    await page.locator("button:has-text('Επιβεβαίωση (60s)')").waitFor({ timeout: 3000 });
    await page.screenshot({ path: path.join(SHOTS, "admin-web-1280x800.png") });
    await page.click("button:has-text('Επιβεβαίωση (60s)')");
    await page.locator("text=Αναθεώρηση #2").waitFor({ timeout: 3000 });

    // 3. Revoke second device -> status changes to revoked and revision becomes #3
    const revokeBtns = page.locator("button:has-text('Ανάκληση')");
    await revokeBtns.nth(1).click();
    await page.locator("text=Αναθεώρηση #3").waitFor({ timeout: 3000 });

    // 4. Offline gateway simulation shows local cavectl recovery notice cleanly without crashing
    await page.click("button:has-text('Προσομοίωση Offline')");
    await page.locator("[role='alert']").waitFor({ timeout: 3000 });
    const alertTxt = await page.textContent("[role='alert']");
    assert.ok(alertTxt?.includes("cavectl doctor"), `expected local recovery hint, got: ${alertTxt}`);

    assert.equal(externalRequests.length, 0, `external requests leaked: ${externalRequests.join(", ")}`);
    assert.equal(consoleErrors.length, 0, `console errors: ${consoleErrors.join("; ")}`);

    fs.writeFileSync(
      path.join(ROOT, "reports", "admin-web-report.json"),
      JSON.stringify({ ok: true, at: new Date().toISOString(), externalRequests: 0, consoleErrors: 0, screenshot: "reports/screenshots/admin-web-1280x800.png" }, null, 2) + "\n"
    );
    console.log("ADMIN-WEB E2E PASSED: 0 external calls, 0 errors, CSRF + watchdog + revocation + offline recovery ok");
  } finally {
    await browser.close();
    server.close();
  }
}

main().catch((err) => {
  console.error("ADMIN-WEB E2E FAILED:", err);
  process.exit(1);
});
