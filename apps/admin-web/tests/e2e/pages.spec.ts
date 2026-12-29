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
