import http from "node:http";
import type { AddressInfo } from "node:net";
import type { Page } from "@playwright/test";
import { expect, PASSWORD, test, type Gateway } from "./gateway";

/** Another program on the computer of the owner, with a web page of its own. */
async function otherPort(): Promise<{ url: string; cookie: () => string; stop: () => void }> {
  let cookie = "";
  const server = http.createServer((q, r) => {
    cookie = q.headers.cookie ?? cookie;
    r.setHeader("Content-Type", "text/html");
    r.end("<script>fetch('/v1/x')</script>");
  });
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  return { url: `http://localhost:${(server.address() as AddressInfo).port}/`, cookie: () => cookie, stop: () => server.close() };
}

/** What that program can send, outside every browser. */
function call(gateway: Gateway, method: string, path: string, headers: Record<string, string>): Promise<{ status: number; body: string }> {
  const { host, origin, port } = new URL(gateway.url);
  return new Promise((done, failed) => {
    const q = http.request({ host: "127.0.0.1", port, method, path, headers: { Host: host, Origin: origin, "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID(), ...headers } }, (r) => {
      let body = "";
      r.on("data", (d) => (body += d));
      r.on("end", () => done({ status: r.statusCode!, body }));
    });
    q.on("error", failed);
    q.end(method !== "POST" ? undefined : JSON.stringify({ name: "Not mine", groupId: "home" }));
  });
}

const PATHS = ["session", "status", "events", "events/next", "devices", "groups", "profiles", "exits", "policy", "filters", "resolvers", "settings", "audit", "metrics/summary", "changes/current"];

test("another port of this computer gets the cookie and can do nothing with it", async ({ page, gateway, context, browserName }) => {
  await page.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
  await page.goto(gateway.url);
  const { code } = await gateway.ask({ do: "code" });
  await page.getByLabel("One-time code").fill(code!);
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByRole("button", { name: "Finish the setup" }).click();
  await expect(page.getByRole("navigation").or(page.getByRole("alert"))).toBeVisible();
  const signedIn = await page.getByRole("navigation").isVisible();

  const other = await otherPort();
  try {
    const visitor = await context.newPage();
    await visitor.goto(other.url);
    await visitor.waitForLoadState("networkidle");
    if (browserName === "chromium") expect(signedIn).toBe(true);
    // A browser that drops the cookie has nothing to give away. The other port
    // then tries it with nothing.
    if (signedIn) expect(other.cookie()).toContain("cavevpn-session=");
    const cookie = other.cookie();
    for (const token of ["", cookie.replace("cavevpn-session=", "")]) {
      const head = { Cookie: cookie, ...(token ? { "X-CSRF-Token": token } : {}) };
      for (const path of PATHS) {
        const { status, body } = await call(gateway, "GET", `/v1/${path}`, head);
        expect([path, status]).toEqual([path, signedIn ? 403 : 401]);
        expect(body).not.toContain("csrfToken");
      }
      expect((await call(gateway, "POST", "/v1/enrollments", head)).status).toBe(signedIn ? 403 : 401);
      expect((await call(gateway, "DELETE", "/v1/session", head)).status).toBe(signedIn ? 403 : 401);
    }
    // Its page cannot find the second secret in the browser either.
    const found = await visitor.evaluate(async () => {
      const heard: unknown[] = [];
      const tabs = new BroadcastChannel("cave-panel-session");
      tabs.onmessage = (e) => heard.push(e.data);
      tabs.postMessage("?");
      await new Promise((done) => setTimeout(done, 500));
      return [Object.keys(sessionStorage), Object.keys(localStorage), heard];
    });
    expect(found).toEqual([[], [], []]);
  } finally {
    other.stop();
  }
  if (!signedIn) return;
  await page.getByRole("link", { name: "Devices" }).click();
  await expect(page.getByRole("heading", { name: "Devices", level: 1 })).toBeVisible();
});

const signedOut = (page: Page): Promise<void> => expect(page.getByRole("heading", { name: "Sign in to the gateway" })).toBeVisible();

test("a second tab goes on with the session of the first, also after the password was given again", async ({ owner, gateway, context }) => {
  const second = await context.newPage();
  await second.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
  await second.goto(gateway.url);
  await expect(second.getByRole("navigation")).toBeVisible();

  // The first tab gives the password again, which replaces both secrets.
  let asked = 0;
  await owner.route("**/v1/audit", (route) =>
    route.request().method() !== "DELETE" || asked++ > 0
      ? route.fallback()
      : route.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ schemaVersion: 1, reasonCode: "PERMISSION_DENIED", safeParams: { detail: "password-again" }, retryable: false, nextAction: null }) }),
  );
  await owner.getByRole("link", { name: "Activity" }).click();
  await owner.getByRole("button", { name: "Delete the log" }).click();
  const before = await owner.evaluate(() => sessionStorage.getItem("cave-panel-session"));
  const dialog = owner.getByRole("dialog", { name: "Confirm that it is you" });
  await dialog.getByLabel("Administrator password").fill(PASSWORD);
  await dialog.getByRole("button", { name: "Continue" }).click();
  await expect(owner.getByRole("rowheader", { name: "Log deleted" })).toBeVisible();
  expect(await owner.evaluate(() => sessionStorage.getItem("cave-panel-session"))).not.toBe(before);

  await second.getByRole("link", { name: "Devices" }).click();
  await expect(second.getByRole("heading", { name: "Devices", level: 1 })).toBeVisible();
  await second.reload();
  await expect(second.getByRole("navigation")).toBeVisible();
});

const secret = (page: Page): Promise<string | null> => page.evaluate(() => sessionStorage.getItem("cave-panel-session"));

for (const how of ["signing out in one tab", "a new code at the console"]) {
  test(`${how} ends the session in all of them, and none brings it back`, async ({ owner, gateway, context }) => {
    const second = await context.newPage();
    await second.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
    await second.goto(gateway.url);
    await expect(second.getByRole("navigation")).toBeVisible();
    const old = (await secret(owner))!;
    expect(old).toBe(await secret(second));
    const [cookie] = await context.cookies(`${gateway.url}v1/status`.replace("http:", "https:"));

    if (how.startsWith("signing")) await owner.getByRole("button", { name: "Sign out" }).click();
    else await gateway.ask({ do: "code" });
    for (const tab of [owner, second]) {
      await signedOut(tab);
      expect(await secret(tab)).toBeNull();
    }
    expect((await call(gateway, "GET", "/v1/status", { Cookie: `${cookie!.name}=${cookie!.value}`, "X-CSRF-Token": old })).status).toBe(401);

    // A tab that slept through it still knows the old token and offers it.
    const asleep = await context.newPage();
    await asleep.goto(`${gateway.url}v1/identity`);
    await asleep.evaluate((token) => {
      const tabs = new BroadcastChannel("cave-panel-session");
      tabs.onmessage = (e) => e.data === "?" && tabs.postMessage({ token });
      tabs.postMessage({ token });
      Object.assign(window, { tabs });
    }, old);
    for (const tab of [owner, second]) {
      expect(await secret(tab)).toBeNull();
      await tab.reload();
      await signedOut(tab);
      expect(await secret(tab)).toBeNull();
    }
    if (!how.startsWith("signing")) return;

    // A new sign-in belongs to the tab where the password was typed.
    await second.locator('input[name="password"]').fill(PASSWORD);
    await second.locator('input[name="password"]').press("Enter");
    await expect(second.getByRole("navigation")).toBeVisible();
    expect(await secret(second)).not.toBe(old);
    expect(await secret(owner)).toBeNull();
    await signedOut(owner);
  });
}

test("when no tab is left, the cookie alone does not open the panel", async ({ owner, gateway, context }) => {
  const next = await context.newPage();
  await next.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
  await owner.close();
  expect((await context.cookies(`${gateway.url}v1/status`.replace("http:", "https:"))).map((c) => c.name)).toContain("cavevpn-session");
  await next.goto(gateway.url);
  await signedOut(next);
  await next.locator('input[name="password"]').fill(PASSWORD);
  await next.locator('input[name="password"]').press("Enter");
  await expect(next.getByRole("navigation")).toBeVisible();
});
