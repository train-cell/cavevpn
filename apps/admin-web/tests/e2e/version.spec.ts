import type { Page } from "@playwright/test";
import { expect, noBarriers, test } from "./gateway";

/**
 * From now on the gateway behaves as one with a contract that this panel does
 * not know. Its first answer can be held back until something else has happened.
 */
async function update(page: Page, first: Promise<void> = Promise.resolve()): Promise<{ changes: string[] }> {
  const changes: string[] = [];
  await page.route("**/v1/**", async (route) => {
    const request = route.request();
    if (request.method() !== "GET") changes.push(`${request.method()} ${new URL(request.url()).pathname}`);
    if (request.url().includes("/v1/events")) return route.abort();
    const answer = await route.fetch();
    await first;
    await route.fulfill({ response: answer, json: { ...((await answer.json()) as object), schemaVersion: 2 } });
  });
  return { changes };
}

const stopped = async (page: Page): Promise<void> => {
  const alert = page.getByRole("alert");
  await expect(alert.getByRole("heading", { name: "The gateway has another version" })).toBeVisible();
  await expect(alert).toContainText("No change is sent again by itself.");
  await expect(page.getByRole("navigation")).toHaveCount(0);
};

test("an open panel stops when the gateway comes back with another version", async ({ owner }) => {
  await owner.getByRole("link", { name: "Settings" }).click();
  await expect(owner.getByRole("heading", { name: "Settings", level: 1 })).toBeVisible();
  const { changes } = await update(owner);
  await owner.getByRole("link", { name: "Overview" }).click();
  await stopped(owner);
  await noBarriers(owner);
  expect(changes).toEqual([]);

  // The page that comes with the new version goes on from there, still signed in.
  await owner.unroute("**/v1/**");
  await owner.getByRole("button", { name: "Load the page again" }).click();
  await expect(owner.getByRole("navigation")).toBeVisible();
});

test("a change that was on its way during the update is not sent into the new version", async ({ owner }) => {
  await owner.getByRole("link", { name: "Devices" }).click();
  await owner.getByRole("button", { name: "Invite a device" }).click();
  const dialog = owner.getByRole("dialog");
  await dialog.getByLabel("Name of the device").fill("Laptop");
  let sent = (): void => {};
  const { changes } = await update(owner, new Promise((done) => (sent = done)));
  // The line breaks before anybody can say whether the first one arrived.
  await owner.route("**/v1/enrollments", (route) => {
    changes.push("POST /v1/enrollments");
    sent();
    return route.abort();
  });
  await dialog.getByRole("button", { name: "Create the invitation" }).click();
  await stopped(owner);
  await expect(dialog).toHaveCount(0);
  await owner.waitForTimeout(3000);
  expect(changes).toEqual(["POST /v1/enrollments"]);
});

test("the version is said before signing in, and no password is asked for", async ({ page, gateway }) => {
  await page.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
  const { changes } = await update(page);
  await page.goto(gateway.url);
  await stopped(page);
  await expect(page.locator("input")).toHaveCount(0);
  expect(changes).toEqual([]);
});
