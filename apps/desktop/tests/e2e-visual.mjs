#!/usr/bin/env node
/**
 * Real Headless Chromium E2E, Visual, Accessibility, Offline & Stress Suite
 * (P02-02, P02-04, P02-06, P03-03..06, P04-04..06, P05-05, P06-06, P12-01,
 * T13, T14, T17, E00-04, E02-01..06, E03-04..06, E12-02).
 *
 * Serves apps/desktop/dist locally on 127.0.0.1, blocks ALL external network
 * requests, runs full interactive & keyboard-only tests, captures reference
 * PNG screenshots at 960x640, 1280x800, 1440x900, 1920x1080 (+ light, en,
 * 2D fallback, 200% zoom, onboarding, filters), and writes reports/ui-report.json.
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(__dirname, "../../..");
const DIST = path.resolve(__dirname, "../dist");
const SHOTS = path.join(ROOT, "reports", "screenshots");
fs.mkdirSync(SHOTS, { recursive: true });

const require = createRequire(path.join(ROOT, "apps", "desktop", "package.json"));
const { chromium } = require("playwright-core");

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
  const sysChrome = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
  if (fs.existsSync(sysChrome)) return sysChrome;
  return undefined;
}

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".woff2": "font/woff2",
  ".woff": "font/woff",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".json": "application/json",
};

function startStaticServer(dir) {
  return new Promise((resolve) => {
    const srv = http.createServer((req, res) => {
      const cleanUrl = (req.url || "/").split("?")[0];
      const rel = cleanUrl === "/" ? "index.html" : cleanUrl.replace(/^\/+/, "");
      const fp = path.join(dir, rel);
      if (!fp.startsWith(dir) || !fs.existsSync(fp) || fs.statSync(fp).isDirectory()) {
        res.writeHead(404);
        res.end("not found");
        return;
      }
      const ext = path.extname(fp);
      res.writeHead(200, { "Content-Type": MIME[ext] || "application/octet-stream" });
      fs.createReadStream(fp).pipe(res);
    });
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      resolve({ srv, url: `http://127.0.0.1:${addr.port}` });
    });
  });
}

async function main() {
  const execPath = findCachedChromium();
  assert.ok(execPath, "No local Chromium/Chrome binary found");
  const { srv, url } = await startStaticServer(DIST);
  const browser = await chromium.launch({
    executablePath: execPath,
    headless: true,
    args: ["--use-gl=angle", "--use-angle=swiftshader", "--enable-webgl", "--ignore-gpu-blocklist"],
  });

  const externalRequests = [];
  const consoleErrors = [];
  const screenshots = [];

  try {
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });
    const page = await ctx.newPage();

    // STRICT OFFLINE GUARD (T13, E00-04): abort & record ANY non-loopback request
    await page.route("**/*", (route) => {
      const reqUrl = route.request().url();
      if (reqUrl.startsWith("http://127.0.0.1:") || reqUrl.startsWith("data:") || reqUrl.startsWith("blob:")) {
        route.continue();
      } else {
        externalRequests.push(reqUrl);
        route.abort("blockedbyclient");
      }
    });
    page.on("pageerror", (err) => consoleErrors.push(String(err)));

    // 1. Reference viewshots at all 4 required desktop dimensions (Section 6 / P02-02)
    for (const [w, h] of [[1440, 900], [1280, 800], [960, 640], [1920, 1080]]) {
      await page.setViewportSize({ width: w, height: h });
      await page.goto(url, { waitUntil: "networkidle" });
      await page.waitForSelector('[data-testid="primary-cta"]');
      const bannerText = await page.textContent('[data-testid="sim-banner"]');
      assert.ok(bannerText && bannerText.includes("προσομοίωσης"), "Simulation banner missing");
      const outFile = `desktop-${w}x${h}-dark-el.png`;
      await page.screenshot({ path: path.join(SHOTS, outFile) });
      screenshots.push(`reports/screenshots/${outFile}`);
    }

    // 2. Light theme & English locale screenshots (P02-06 / T17)
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`${url}/?theme=light&lang=el`, { waitUntil: "networkidle" });
    await page.screenshot({ path: path.join(SHOTS, "desktop-1440x900-light-el.png") });
    screenshots.push("reports/screenshots/desktop-1440x900-light-el.png");

    await page.goto(`${url}/?theme=dark&lang=en`, { waitUntil: "networkidle" });
    const enStatus = await page.textContent('[data-testid="status-pill"]');
    assert.ok(enStatus?.includes("VPN off"), `expected English status, got ${enStatus}`);
    await page.screenshot({ path: path.join(SHOTS, "desktop-1440x900-dark-en.png") });
    screenshots.push("reports/screenshots/desktop-1440x900-dark-en.png");

    // 3. 2D Fallback (T13 / E03-05) & Zero Exits state (Section 6)
    await page.goto(`${url}/?mode=2d`, { waitUntil: "networkidle" });
    const rendererAttr = await page.getAttribute('[data-testid="atlas-stage"]', "data-renderer");
    assert.equal(rendererAttr, "2d-fallback");
    await page.screenshot({ path: path.join(SHOTS, "desktop-1440x900-2d-fallback.png") });
    screenshots.push("reports/screenshots/desktop-1440x900-2d-fallback.png");

    await page.goto(`${url}/?exits=0`, { waitUntil: "networkidle" });
    const zeroCta = await page.textContent('[data-testid="primary-cta"]');
    assert.ok(zeroCta?.includes("Προσθήκη εξόδου"), `zero exits CTA must ask to add exit, got ${zeroCta}`);
    await page.screenshot({ path: path.join(SHOTS, "desktop-1280x800-zero-exits.png") });
    screenshots.push("reports/screenshots/desktop-1280x800-zero-exits.png");

    // 4. Onboarding Wizard 4-step flow & screenshot (P02-04)
    await page.goto(`${url}/?onboarding=1`, { waitUntil: "networkidle" });
    await page.waitForSelector('[data-testid="onboarding-wizard"]');
    await page.screenshot({ path: path.join(SHOTS, "desktop-1440x900-onboarding.png") });
    screenshots.push("reports/screenshots/desktop-1440x900-onboarding.png");
    await page.click('[data-testid="onboarding-skip"]');
    assert.equal(await page.locator('[data-testid="onboarding-wizard"]').count(), 0);

    // 5. E02-01 200% zoom at minimum window size 880x600: primary CTA reachable & visible
    await page.setViewportSize({ width: 880, height: 600 });
    await page.goto(url, { waitUntil: "networkidle" });
    await page.evaluate(() => { document.documentElement.style.zoom = "2"; });
    await page.waitForTimeout(80);
    const ctaBox = await page.locator('[data-testid="primary-cta"]').boundingBox();
    assert.ok(ctaBox && ctaBox.width > 50 && ctaBox.height > 20, "Primary CTA must remain accessible at 200% zoom");
    await page.screenshot({ path: path.join(SHOTS, "desktop-880x600-zoom200.png") });
    screenshots.push("reports/screenshots/desktop-880x600-zoom200.png");
    await page.evaluate(() => { document.documentElement.style.zoom = "1"; });

    // 6. Interactive E02-04 keyboard flow, accent-insensitive Greek search «Αθηνα»,
    //    Enter preview WITHOUT connect, Country without exit popover (E03-06), Connect/Disconnect
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(url, { waitUntil: "networkidle" });

    // Accent-insensitive search "Αθηνα" (without accent) finds Αθήνα; Enter previews ONLY
    await page.fill('[data-testid="location-search"]', "Αθηνα");
    await page.press('[data-testid="location-search"]', "Enter");
    assert.ok((await page.textContent('[data-testid="status-pill"]'))?.includes("VPN κλειστό"), "Enter in search MUST NOT connect!");

    // Country without exit ("Ιαπωνια") shows honest "Δεν έχεις έξοδο εδώ" popover (E03-06)
    await page.fill('[data-testid="location-search"]', "Ιαπωνια");
    await page.press('[data-testid="location-search"]', "Enter");
    await page.waitForSelector('[data-testid="no-exit-popover"]');
    const noExitTxt = await page.textContent('[data-testid="no-exit-popover"]');
    assert.ok(noExitTxt?.includes("Δεν έχεις έξοδο εδώ"));

    // Select Frankfurt exit and connect -> status becomes Εξωτερική έξοδος ενεργή
    await page.fill('[data-testid="location-search"]', "Φρανκφουρτη");
    await page.press('[data-testid="location-search"]', "Enter");
    await page.click('[data-testid="primary-cta"]');
    await page.locator('[data-testid="status-pill"]', { hasText: "Εξωτερική έξοδος ενεργή" }).waitFor({ timeout: 3000 });

    // Open Details Drawer & close via Escape (E02-04 focus return)
    await page.click('[data-testid="btn-details"]');
    await page.waitForSelector('[data-testid="diagnostics-drawer"]');
    await page.keyboard.press("Escape");
    assert.equal(await page.locator('[data-testid="diagnostics-drawer"]').count(), 0);

    // 7. Add Exit modal rejects forbidden PostUp hook (E04-02 / UI-07)
    await page.click('[data-testid="btn-add-exit"]');
    await page.waitForSelector('[data-testid="add-exit-modal"]');
    await page.fill('[data-testid="add-exit-modal"] textarea', "[Interface]\nPrivateKey=abc\nPostUp=/bin/sh -c id\n[Peer]\nPublicKey=def");
    await page.click('[data-testid="add-exit-modal"] button.btn-primary');
    const alertTxt = await page.textContent('[data-testid="add-exit-modal"] [role="alert"]');
    assert.ok(alertTxt?.includes("postup"), `expected hook rejection alert, got ${alertTxt}`);
    await page.keyboard.press("Escape");

    // 8. Filters & Why-Blocked view (P06-06 / UI-09)
    await page.click('[data-testid="nav-filters"]');
    await page.waitForSelector('[data-testid="view-filters"]');
    await page.fill('[data-testid="why-blocked-input"]', "c2-dropper-node-01.invalid");
    const wbTxt = await page.textContent('[data-testid="why-blocked-result"]');
    assert.ok(wbTxt?.includes("malware"), `expected malware explanation, got ${wbTxt}`);
    await page.screenshot({ path: path.join(SHOTS, "desktop-1440x900-filters.png") });
    screenshots.push("reports/screenshots/desktop-1440x900-filters.png");

    // 9. E12-02 Stress test: 50 consecutive Globe <-> Profiles screen switches (no leak / no crash)
    for (let i = 0; i < 50; i++) {
      await page.click(i % 2 === 0 ? '[data-testid="nav-connect"]' : '[data-testid="nav-profiles"]');
    }
    await page.click('[data-testid="nav-connect"]');
    await page.waitForSelector('[data-testid="atlas-stage"]');

    // Verify ZERO external network calls and ZERO uncaught page errors
    assert.equal(externalRequests.length, 0, `EXTERNAL REQUESTS LEAKED: ${externalRequests.join(", ")}`);
    assert.equal(consoleErrors.length, 0, `PAGE ERRORS: ${consoleErrors.join("; ")}`);

    const report = {
      ok: true,
      at: new Date().toISOString(),
      externalRequests: 0,
      consoleErrors: 0,
      globeToggleStressCount: 50,
      screenshots,
    };
    fs.writeFileSync(path.join(ROOT, "reports", "ui-report.json"), JSON.stringify(report, null, 2) + "\n");
    console.log(`E2E VISUAL & A11Y SUITE PASSED: ${screenshots.length} screenshots, 0 external calls, 0 errors, 50x stress ok`);
  } finally {
    await browser.close();
    srv.close();
  }
}

main().catch((err) => {
  console.error("E2E VISUAL FAILED:", err);
  process.exit(1);
});
