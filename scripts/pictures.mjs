#!/usr/bin/env node
/**
 * Makes the pictures of the README and of the guides from the demo, so that
 * anybody can make them again after a change of the interface.
 *
 *     pnpm --filter @cavevpn/desktop build:demo && node scripts/pictures.mjs [NAME ...]
 *
 * Names: window, filters, metrics, connect, social, blocked, details. The last
 * two are made in both languages. It needs `cwebp` and `img2webp` of libwebp. Time stands still between two frames, so a slow computer makes
 * the same pictures as a fast one.
 */
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { extname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("..", import.meta.url));
const demo = join(root, "apps/desktop/build/demo");
const out = join(root, "docs/images");
const { webkit } = createRequire(join(root, "apps/desktop/package.json"))("@playwright/test");
if (!existsSync(join(demo, "index.html"))) throw new Error("build the demo first");

const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".woff2": "font/woff2", ".txt": "text/plain", ".svg": "image/svg+xml", ".webp": "image/webp" };
const server = createServer((request, response) => {
  const file = join(demo, decodeURIComponent(new URL(request.url, "http://demo").pathname));
  if (!file.startsWith(demo) || !existsSync(file)) return void response.writeHead(404).end();
  response.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" }).end(readFileSync(file));
});
await new Promise((done) => server.listen(0, "127.0.0.1", done));
const address = (query, page = "map", lang = "en") => `http://127.0.0.1:${server.address().port}/index.html?gateway=active&history&stored&names=${lang}&lang=${lang}&${query}#/${page}`;

const browser = await webkit.launch();
const settled = (page) => page.waitForFunction(() => window.caveDemo.index.hasCities && window.caveDemo.maps.size > 0 && [...window.caveDemo.maps].every((map) => map.settled));

async function still(page, name, clip) {
  const file = join(tmpdir(), `cave-${process.pid}.png`);
  await page.screenshot({ path: file, clip });
  execFileSync("cwebp", ["-quiet", "-q", "86", "-m", "6", file, "-o", join(out, `${name}.webp`)]);
  rmSync(file);
}

const pictures = {
  async window() {
    const page = await browser.newPage({ viewport: { width: 1280, height: 832 }, deviceScaleFactor: 2 });
    await page.goto(address("scene=OFF"));
    await settled(page);
    await connect(page, "Tokyo", () => page.waitForTimeout(100));
    await settled(page);
    await page.mouse.move(700, 60);
    await page.waitForTimeout(400);
    await still(page, "window");
  },
  async filters() {
    const page = await browser.newPage({ viewport: { width: 1280, height: 832 }, deviceScaleFactor: 2 });
    await page.goto(address("scene=EXIT_ACTIVE&theme=light", "filters"));
    for (const list of ["phishing", "malware"]) {
      const category = page.getByTestId(`category-${list}`);
      await category.getByRole("button", { name: "Download list" }).click();
      await page.getByRole("dialog").getByRole("button", { name: "Download list" }).click();
      await category.getByRole("button", { name: "Update" }).waitFor();
      await category.getByRole("switch").click();
    }
    await page.mouse.move(700, 40);
    await page.waitForTimeout(800);
    await still(page, "filters");
  },
  async metrics() {
    const page = await browser.newPage({ viewport: { width: 1280, height: 832 }, deviceScaleFactor: 2 });
    await page.goto(address("scene=EXIT_ACTIVE", "metrics"));
    await page.waitForTimeout(800);
    await still(page, "metrics");
  },
  async connect() {
    const folder = mkdtempSync(join(tmpdir(), "cave-frames-"));
    const page = await browser.newPage({ viewport: { width: 1120, height: 740 } });
    await page.goto(address("scene=OFF"));
    await settled(page);
    await page.clock.install();
    const frames = [];
    /** Lets `step` ms go by in the page for each picture, which is then shown for `shown` ms. */
    const roll = async (ms, step = 40, shown = step) => {
      for (let at = 0; at < ms; at += step) {
        await page.clock.runFor(step);
        const file = join(folder, `${String(frames.length).padStart(4, "0")}.png`);
        await page.screenshot({ path: file });
        frames.push("-d", String(shown), file);
      }
    };
    const hold = (ms) => (frames[frames.length - 2] = String(ms));
    await roll(40);
    hold(900);
    await page.locator(".places [data-row]", { hasText: "Tokyo, Japan" }).first().click();
    await roll(1000);
    hold(700);
    await page.getByRole("button", { name: "Connect", exact: true }).click();
    const open = () => page.evaluate(() => document.querySelector(".legend")?.textContent.includes("Active route") ?? false);
    while (!(await open())) await roll(40);
    await roll(1700);
    hold(2600);
    execFileSync("img2webp", ["-loop", "0", "-lossy", "-q", "72", "-m", "6", ...frames, "-o", join(out, "connect.webp")], { stdio: "inherit" });
    rmSync(folder, { recursive: true });
  },
  async social() {
    const page = await browser.newPage({ viewport: { width: 1280, height: 860 }, deviceScaleFactor: 2 });
    await page.goto(address("scene=OFF"));
    await settled(page);
    await connect(page, "Tokyo", () => page.waitForTimeout(100));
    await settled(page);
    await page.evaluate(() => document.querySelectorAll(".map__tools, .legend, .map__readout").forEach((e) => (e.style.visibility = "hidden")));
    const earth = (await page.getByTestId("map").screenshot()).toString("base64");
    const icon = readFileSync(join(root, "packages/ui/src/brand/mark.svg"), "utf8");
    const card = await browser.newPage({ viewport: { width: 1280, height: 640 } });
    await card.setContent(`<style>
      body { margin: 0; width: 1280px; height: 640px; overflow: hidden; background: #071424; color: #fff; font: 500 30px/1.4 "Inter", system-ui, sans-serif; position: relative }
      img { position: absolute; right: -40px; top: 0; height: 640px }
      main { position: absolute; left: 72px; top: 150px; width: 520px }
      svg { width: 84px; height: 84px; color: #fff }
      h1 { margin: 18px 0 10px; font-size: 76px; line-height: 1.05; letter-spacing: -0.02em }
      p { margin: 0; color: #b6c6d8 }
    </style><img src="data:image/png;base64,${earth}"><main>${icon}<h1>Cave VPN</h1><p>Your own WireGuard VPN.<br>No account. No central server.<br>Open source.</p></main>`);
    await card.screenshot({ path: join(out, "social.png") });
  },
  async blocked() {
    for (const lang of ["en", "el"]) {
      const page = await browser.newPage({ viewport: { width: 1280, height: 832 }, deviceScaleFactor: 2 });
      await page.goto(address("scene=lost", "map", lang));
      await settled(page);
      await page.mouse.move(700, 60);
      await page.waitForTimeout(400);
      await still(page, `blocked-${lang}`, { x: 432, y: 32, width: 848, height: 800 });
    }
  },
  async details() {
    for (const lang of ["en", "el"]) {
      const page = await browser.newPage({ viewport: { width: 1280, height: 832 }, deviceScaleFactor: 2 });
      await page.goto(address("scene=EXIT_ACTIVE", "map", lang));
      await settled(page);
      await page.getByRole("button", { name: { en: "Details", el: "Λεπτομέρειες" }[lang], exact: true }).click();
      const drawer = page.getByRole("dialog");
      await drawer.waitFor();
      await page.waitForTimeout(600);
      await still(page, `details-${lang}`, await drawer.boundingBox());
    }
  },
};

async function connect(page, city, wait) {
  await page.locator(".places [data-row]", { hasText: `${city}, ` }).first().click();
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  while (!(await page.locator(".legend", { hasText: "Active route" }).count())) await wait();
}

const wanted = process.argv.slice(2);
for (const [name, make] of Object.entries(pictures)) {
  if (wanted.length && !wanted.includes(name)) continue;
  await make();
  console.log(`docs/images/${name}`);
}
await browser.close();
server.close();
