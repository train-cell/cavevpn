import { readFileSync, readdirSync } from "node:fs";
import { DIST as dist, expect, plain } from "../../apps/desktop/e2e/harness";

const files = readdirSync(dist, { recursive: true, encoding: "utf8" }).filter((name) => /\.(html|js|css)$/.test(name));
const read = (name: string): string => readFileSync(dist + name, "utf8");

// The release stands beside the demo, one port further.
const test = plain.extend({ baseURL: async ({ baseURL }, use) => use(baseURL!.replace(/\d+$/, (port) => String(Number(port) + 1))) });

test("the release holds nothing of the demo", () => {
  expect(files.length).toBeGreaterThan(10);
  expect(files).not.toContain("gallery.html");
  for (const word of ["caveDemo", "demo-banner", "exit-fra", "Προσομοίωση", "adm-1", "prof-combined", "speed-demo"]) {
    expect(files.filter((name) => read(name).includes(word)), word).toEqual([]);
  }
});

test("the release loads only its own files and runs no text as code", () => {
  const html = read("index.html");
  const policy = html.match(/Content-Security-Policy"\s+content="([^"]+)"/)![1]!;
  expect(policy).toContain("default-src 'none'");
  expect(policy).toContain("script-src 'self'");
  expect(policy).not.toContain("unsafe");
  expect(html).not.toMatch(/(?:src|href)="(?:https?:)?\/\//);
  expect(html).not.toMatch(/<script(?![^>]*src=)/);
  for (const name of files.filter((f) => f.endsWith(".js"))) expect(read(name), name).not.toMatch(/\beval\(|new Function\(/);
  for (const name of files.filter((f) => f.endsWith(".css"))) expect(read(name), name).not.toMatch(/url\(["']?(?:https?:)?\/\//);
});

test("without the shell the window confirms nothing", async ({ page }) => {
  const problems: string[] = [];
  page.on("pageerror", (error) => problems.push(error.message));
  await page.goto("/");
  await expect(page.getByTestId("status")).toHaveAttribute("data-tone", "unknown");
  await expect(page.getByTestId("status")).toContainText(/Δεν μπορώ να επιβεβαιώσω|cannot confirm/);
  await expect(page.getByTestId("demo-banner")).toHaveCount(0);
  await expect(page.locator('[data-tone="ok"]')).toHaveCount(0);
  expect(problems).toEqual([]);
});

test("the first picture already has the right look, before the app has loaded", async ({ page }) => {
  // The code of the app never arrives, so whatever is on the document came from the small script in the head.
  await page.route(/assets\/.*\.js$/, (route) => route.abort());
  const look = () => page.evaluate(() => [document.documentElement.dataset["theme"], getComputedStyle(document.body).backgroundColor]);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  const light = await look();
  expect(light[0]).toBe("light");
  await page.emulateMedia({ colorScheme: "dark" });
  await page.reload();
  const dark = await look();
  expect(dark[0]).toBe("dark");
  expect(dark[1]).not.toBe(light[1]);
  await page.evaluate(() => localStorage.setItem("cavevpn.look", JSON.stringify({ language: "en", theme: "light", reducedMotion: "on" })));
  await page.reload();
  expect(await look()).toEqual(light);
  expect(await page.evaluate(() => [document.documentElement.lang, document.documentElement.dataset["motion"]])).toEqual(["en", "off"]);
});

test.describe("with the shell", () => {
  /** What the shell puts into the window, reduced to what the page calls. */
  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => {
      const handlers = new Map<number, (message: unknown) => void>();
      const listeners = new Map<string, number[]>();
      const calls: { name: string; args: Record<string, unknown> }[] = [];
      let next = 1;
      const at = (seconds: number): string => new Date(Date.now() + seconds * 1000).toISOString();
      const check = { route: "pass", block: "pass", dns: "pass", egressV4: "pass", egressV6: "pass", exitIp: "pass", tunnel: "pass" };
      const snapshot = {
        schemaVersion: 1, streamId: "s1", sequence: 1, revision: 4, generation: 2, state: "EXIT_ACTIVE", mode: "DIRECT",
        activeProfileId: "p1", requestedProfileId: "p1", activeExitId: "e1", requestedExitId: "e1",
        checks: check, evidence: Object.keys(check).map((name) => ({ check: name, status: "pass", method: "test", checkedAt: at(-2), expiresAt: at(90), generation: 2, reasonCode: null })),
        exitIp: { status: "verified", checkedAt: at(-2) }, operation: null, pendingConfirmation: null, pausedUntil: null, reasonCode: null, stateSince: at(-60),
      };
      const exit = { exitId: "e1", label: "Test exit", kind: "own-server", locationId: "country-pt", locationKind: "declared", families: ["ipv4"], health: "up", rttMs: 20, measuredAt: at(-5), rank: 1, rankReason: "MEASURED", favorite: false, validUntil: null, enabled: true, providesDns: true, exitIpStatus: "verified", costNote: null, usedByProfileIds: ["p1"], compatibleModes: ["DIRECT"] };
      const answers: Record<string, unknown> = { "core.snapshot": snapshot, "exits.list": { items: [exit], nextCursor: null }, "profiles.list": { items: [], nextCursor: null } };
      const shell = {
        calls,
        fire(event: string, payload: unknown) {
          for (const id of listeners.get(event) ?? []) handlers.get(id)?.({ event, id, payload });
        },
        snapshot,
      };
      Object.assign(window, {
        isTauri: true,
        shellForTest: shell,
        __TAURI_EVENT_PLUGIN_INTERNALS__: { unregisterListener: () => undefined },
        __TAURI_INTERNALS__: {
          transformCallback(callback: (message: unknown) => void) {
            handlers.set(next, callback);
            return next++;
          },
          unregisterCallback: (id: number) => handlers.delete(id),
          async invoke(name: string, args: Record<string, unknown> = {}) {
            calls.push({ name, args });
            if (name === "plugin:event|listen") {
              const event = String(args["event"]);
              listeners.set(event, [...(listeners.get(event) ?? []), Number(args["handler"])]);
              return args["handler"];
            }
            if (name === "agent_call") {
              const command = String(args["command"]);
              if (command === "core.snapshot") queueMicrotask(() => shell.fire("agent://link", "ready"));
              if (command in answers) return answers[command];
              // The shell answers with a plain object, also when it refuses.
              throw { schemaVersion: 1, requestId: "r", reasonCode: "NOT_IMPLEMENTED", messageKey: "x", retryable: false, details: "dial /var/run/secret.sock" };
            }
            return null;
          },
        },
      });
      // The shell freezes the prototype, so nothing on the page may rely on changing it.
      Object.freeze(Object.prototype);
    });
  });

  test("listens before it asks, and shows what the service confirmed", async ({ page }) => {
    const problems: string[] = [];
    page.on("pageerror", (error) => problems.push(error.message));
    await page.goto("/");
    await expect(page.getByTestId("status")).toHaveAttribute("data-tone", "ok");
    const order = await page.evaluate(() => (window as unknown as { shellForTest: { calls: { name: string; args: { event?: string; command?: string } }[] } }).shellForTest.calls.map((c) => c.args.event ?? c.args.command ?? c.name));
    const first = order.indexOf("core.snapshot");
    expect(order.indexOf("agent://event")).toBeLessThan(first);
    expect(order.indexOf("agent://link")).toBeLessThan(first);
    expect(problems).toEqual([]);
  });

  test("every page opens with a frozen prototype, and no system text is shown", async ({ page }) => {
    const problems: string[] = [];
    page.on("pageerror", (error) => problems.push(error.message));
    await page.goto("/");
    await expect(page.getByTestId("map")).toHaveAttribute("data-status", "globe", { timeout: 15_000 });
    for (const view of ["profiles", "filters", "firewall", "devices", "metrics", "settings", "help", "recovery", "map"]) {
      await page.evaluate((name) => (window.location.hash = `#/${name}`), view);
      await expect(page.locator(view === "map" ? ".scene" : "main .page > *").first()).toBeVisible();
      await expect(page.locator("body")).not.toContainText("secret.sock");
      await expect(page.locator("body")).not.toContainText(/Αυτή η σελίδα δεν άνοιξε|This page did not open/);
    }
    expect(problems).toEqual([]);
  });

  test("an unknown word from the shell counts as no confirmation", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByTestId("status")).toHaveAttribute("data-tone", "ok");
    await page.evaluate(() => (window as unknown as { shellForTest: { fire: (event: string, payload: unknown) => void } }).shellForTest.fire("agent://link", "sort-of-ready"));
    await expect(page.getByTestId("status")).toHaveAttribute("data-tone", "unknown");
  });
});
