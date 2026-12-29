import type { Page } from "@playwright/test";
import { expect, noBarriers, PASSWORD, test } from "./gateway";

const setLang = (page: Page, lang: string): Promise<unknown> => page.addInitScript((l) => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: l, theme: "light" })), lang);

test("the first setup needs the code of the console and works once", async ({ page, gateway, browserName }) => {
  await setLang(page, "en");
  await page.goto(gateway.url);
  await expect(page.getByRole("heading", { name: "Set up your gateway" })).toBeVisible();
  await noBarriers(page);
  const { code } = await gateway.ask({ do: "code" });

  await page.getByLabel("One-time code").fill("AAAA-AAAA-AAAA-AAAA");
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByRole("button", { name: "Finish the setup" }).click();
  await expect(page.getByRole("alert")).toContainText("The one-time code is not valid.");

  await page.getByLabel("One-time code").fill(code!.toLowerCase());
  await page.locator('input[name="password"]').fill("short");
  await page.getByRole("button", { name: "Finish the setup" }).click();
  await expect(page.locator('input[name="password"]')).toBeFocused();
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.getByRole("button", { name: "Finish the setup" }).click();
  if (browserName === "webkit") {
    // Safari drops secure cookies on localhost. The panel has to say so, and
    // not that the password was wrong.
    await expect(page.getByRole("alert").or(page.getByRole("navigation"))).toBeVisible();
    if (await page.getByRole("alert").isVisible()) await expect(page.getByRole("alert")).toContainText("This browser does not keep the session");
    return;
  }
  await expect(page.getByRole("heading", { name: "The gateway is ready" })).toBeVisible();
});

// The rest needs a browser that stays signed in on http://localhost.
test("signing out leaves nothing behind, and only the password opens it again", async ({ owner, gateway }) => {
  await owner.getByRole("button", { name: "Sign out" }).click();
  await expect(owner.getByRole("heading", { name: "Sign in to the gateway" })).toBeVisible();
  await expect(owner.getByText("You signed out.")).toBeVisible();
  expect(await owner.evaluate(() => [Object.keys(localStorage), Object.keys(sessionStorage), document.cookie])).toEqual([["cave-panel-look"], [], ""]);
  await noBarriers(owner);
  await owner.locator('input[name="password"]').fill("a wrong password here");
  await owner.locator('input[name="password"]').press("Enter");
  await expect(owner.getByRole("alert")).toContainText("The password is not right.");
  await owner.locator('input[name="password"]').fill(PASSWORD);
  await owner.locator('input[name="password"]').press("Enter");
  await expect(owner.getByRole("navigation")).toBeVisible();
  await owner.reload();
  await expect(owner.getByRole("navigation")).toBeVisible();
  expect(gateway.url).toBeTruthy();
});

test("a forgotten password is replaced with a code from the console, and every open window ends", async ({ owner, gateway, context }) => {
  const { code } = await gateway.ask({ do: "code" });
  await expect(owner.getByText("The session has ended. Sign in again.")).toBeVisible();
  const page = await context.newPage();
  await setLang(page, "en");
  await page.goto(gateway.url);
  await page.getByRole("button", { name: "I forgot the password" }).click();
  await page.getByLabel("One-time code").fill(code!);
  await page.locator('input[name="password"]').fill("another long password");
  await page.getByRole("button", { name: "Change the password" }).click();
  await expect(page.getByRole("navigation")).toBeVisible();
});

test("a gateway that does not answer is not called signed out", async ({ page, gateway }) => {
  await setLang(page, "el");
  await page.route("**/v1/**", (route) => route.abort());
  await page.goto(gateway.url);
  await expect(page.getByRole("heading", { name: "Η πύλη δεν απαντά" })).toBeVisible();
  await noBarriers(page);
  await page.unroute("**/v1/**");
  await page.getByRole("button", { name: "Δοκίμασε ξανά" }).click();
  await expect(page.getByRole("heading", { name: "Ρύθμισε την πύλη σου" })).toBeVisible();
});
