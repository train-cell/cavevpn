import { expect, noBarriers, test } from "./gateway";

const PAGES = [
  ["Overview", "overview"],
  ["Devices", "devices"],
  ["Paths", "paths"],
  ["Filters", "filters"],
  ["Local access", "access"],
  ["Activity", "activity"],
  ["Settings", "settings"],
] as const;

test("every page opens from the address, has one heading and no barriers", async ({ owner, gateway }) => {
  for (const [name, id] of PAGES) {
    await owner.goto(`${gateway.url}#/${id}`);
    await expect(owner.getByRole("heading", { level: 1 })).toHaveCount(1);
    await expect(owner.getByRole("link", { name, exact: true })).toHaveAttribute("aria-current", "page");
    await expect(owner.locator(".cv-skeleton")).toHaveCount(0);
    await noBarriers(owner);
  }
});

test("each page brings only its own code", async ({ owner, gateway }) => {
  const asked: string[] = [];
  owner.on("request", (r) => asked.push(new URL(r.url()).pathname));
  await owner.reload();
  await expect(owner.getByRole("navigation")).toBeVisible();
  await expect(owner.getByRole("heading", { level: 1 })).toBeVisible();
  const scripts = asked.filter((p) => p.endsWith(".js")).join(" ");
  expect(scripts).toContain("Overview");
  for (const other of ["Devices", "Paths", "Filters", "Access", "Activity", "Settings"]) expect(scripts).not.toContain(other);
  expect(asked.filter((p) => !p.startsWith("/v1/") && !p.startsWith("/assets/") && p !== "/")).toEqual([]);
  expect(gateway.url).toContain("localhost");
});

for (const [theme, width, lang] of [
  ["dark", 1280, "el"],
  ["high-contrast", 1280, "en"],
  ["light", 375, "el"],
  ["dark", 768, "en"],
] as const) {
  test(`fits and stays readable: ${theme}, ${width}px, ${lang}`, async ({ owner, gateway }) => {
    await owner.addInitScript((look) => localStorage.setItem("cave-panel-look", JSON.stringify(look)), { lang, theme });
    await owner.setViewportSize({ width, height: 800 });
    for (const [, id] of PAGES) {
      await owner.goto(`${gateway.url}#/${id}`);
      await owner.reload();
      await expect(owner.getByRole("heading", { level: 1 })).toBeVisible();
      await expect(owner.locator(".cv-skeleton")).toHaveCount(0);
      const wider = await owner.evaluate(() => document.querySelector("main")!.scrollWidth - document.querySelector("main")!.clientWidth);
      expect(wider, id).toBeLessThanOrEqual(0);
      await noBarriers(owner);
      if (process.env["SHOTS"]) await owner.screenshot({ path: `${process.env["SHOTS"]}/${id}-${theme}-${width}.png`, fullPage: true });
    }
  });
}

// Its firewall takes devices from private addresses only. Who leaves the house trusting it would be without it.
for (const [lang, inside, add] of [
  ["en", "only inside your home network", "New path"],
  ["el", "μόνο μέσα στο δίκτυο του σπιτιού", "Νέα διαδρομή"],
] as const) {
  test(`says that devices are served inside the house only, ${lang}`, async ({ owner, gateway }) => {
    await owner.addInitScript((look) => localStorage.setItem("cave-panel-look", JSON.stringify(look)), { lang, theme: "dark" });
    await owner.goto(`${gateway.url}#/devices`);
    await owner.reload();
    await expect(owner.getByRole("main")).toContainText(inside);
    await owner.goto(`${gateway.url}#/paths`);
    await owner.getByRole("button", { name: add }).click();
    await expect(owner.getByRole("dialog")).toContainText(inside);
  });
}

test("a page that cannot be loaded leaves the panel standing and comes by itself", async ({ owner }) => {
  await owner.route("**/assets/Devices-*.js", (route) => route.abort());
  await owner.getByRole("link", { name: "Devices" }).click();
  await expect(owner.getByRole("alert")).toContainText("The gateway does not answer.");
  await expect(owner.getByRole("button", { name: "Load the panel again" })).toBeVisible();
  await noBarriers(owner);
  await owner.getByRole("link", { name: "Overview" }).click();
  await expect(owner.getByRole("heading", { level: 1 })).toBeVisible();
  await owner.getByRole("link", { name: "Devices" }).click();
  await expect(owner.getByRole("alert")).toBeVisible();
  await owner.unroute("**/assets/Devices-*.js");
  await expect(owner.getByRole("heading", { name: "Devices", level: 1 })).toBeVisible({ timeout: 10_000 });
});

test("the times on show follow the computer to another zone while the panel is open", async ({ owner, context }) => {
  const cdp = await context.newCDPSession(owner);
  const go = (timezoneId: string): Promise<unknown> => cdp.send("Emulation.setTimezoneOverride", { timezoneId });
  const time = owner.locator(".gw-proof__time").first();
  const minutes = async (): Promise<number> => {
    const [h, m] = (await time.textContent())!.split(":").map(Number) as [number, number];
    return h * 60 + m;
  };
  // Neither of the two has daylight saving, so nine hours lie between them all year.
  await go("UTC");
  await owner.evaluate(() => window.dispatchEvent(new Event("focus")));
  const now = new Date();
  const utc = now.getUTCHours() * 60 + now.getUTCMinutes();
  const apart = async (from: number): Promise<number> => ((await minutes()) - from + 1440) % 1440;
  await expect.poll(async () => Math.min(await apart(utc), 1440 - (await apart(utc)))).toBeLessThan(5);
  const before = await minutes();
  await go("Asia/Tokyo");
  await owner.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect.poll(() => apart(before)).toBeGreaterThanOrEqual(540);
  expect(await apart(before)).toBeLessThan(545);
});

test("an address that only one family confirmed is not called confirmed, and the other one is named", async ({ owner }) => {
  await owner.route("**/v1/status*", async (route) => {
    const response = await route.fetch();
    const status = (await response.json()) as { profiles: { verdict: { checks: unknown[] } | null }[] };
    // Right after its start the gateway has no verdict yet. The page asks again.
    status.profiles[0]!.verdict?.checks.push({ name: "address", result: { status: "unknown", missing: ["ipv6"] }, required: false });
    await route.fulfill({ response, json: status });
  });
  await owner.reload();
  await owner.locator(".gw-proof summary").first().click();
  await expect(owner.getByRole("listitem").filter({ hasText: "Address that websites see" })).toContainText("Not confirmed for IPv6");
  // The page goes on asking until the gateway of this test is gone.
  await owner.unrouteAll({ behavior: "ignoreErrors" });
});

test("switching the history off deletes nothing, and deleting it is a button of its own", async ({ owner }) => {
  await owner.getByRole("link", { name: "Settings" }).click();
  const history = owner.getByRole("switch", { name: "History of measurements" });
  const forget = owner.getByRole("button", { name: "Delete the history" });
  await expect(history).not.toBeChecked();
  await expect(forget).toHaveCount(0);
  await history.click();
  await expect(history).toBeChecked();
  await history.click();
  await expect(history).not.toBeChecked();
  await expect(owner.getByText("Nothing new is written.")).toBeVisible();
  await noBarriers(owner);
  await forget.click();
  await expect(forget).toHaveCount(0);
  await expect(owner.getByText("Nothing new is written.")).toHaveCount(0);
});
