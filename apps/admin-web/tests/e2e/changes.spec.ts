import type { Page } from "@playwright/test";
import { expect, join, noBarriers, PASSWORD, test, type Gateway } from "./gateway";

/** A group with one device, and a path through an exit it can move to. */
async function away(owner: Page, gateway: Gateway): Promise<void> {
  await gateway.ask({ do: "exit" });
  await join(owner, gateway, "Laptop");
  await owner.getByRole("link", { name: "Paths" }).click();
  await owner.getByRole("button", { name: "New path" }).click();
  const form = owner.getByRole("dialog");
  await form.getByRole("radio", { name: /^Through an exit elsewhere/ }).check();
  await form.getByLabel("Name", { exact: true }).fill("Away");
  await form.getByRole("button", { name: "See the change" }).click();
  await apply(owner);
  await expect(owner.getByText("The change is in force.")).toBeVisible();
  await owner.getByRole("button", { name: "Close" }).click();
}

const apply = (owner: Page): Promise<void> => owner.getByRole("dialog").getByRole("button", { name: "Apply" }).click();

async function move(owner: Page, path: string): Promise<void> {
  await owner.getByLabel("Path of Home").selectOption({ label: path });
  await owner.getByRole("button", { name: "See the change" }).click();
}

test("a change shows its effect, waits for a confirmation and stays", async ({ owner, gateway }) => {
  await away(owner, gateway);
  await move(owner, "Away");
  const dialog = owner.getByRole("dialog");
  await expect(dialog).toContainText(/Before\s*Home\s*After\s*Away/);
  await expect(dialog).toContainText("Interrupts connections");
  await expect(dialog).toContainText(/1 active device\.\s*Laptop/);
  await expect(dialog).toContainText("They never go through the house instead.");
  await noBarriers(owner);
  await apply(owner);
  const trial = owner.getByRole("region", { name: "The change is on trial" });
  await expect(trial).toContainText(/[45]\d/);
  await noBarriers(owner);
  await trial.getByRole("button", { name: "Keep the change" }).click();
  await expect(owner.getByText("The change is in force.")).toBeVisible();
  await owner.getByRole("link", { name: "Overview" }).click();
  await expect(owner.getByText("The exit Frankfurt")).toBeVisible();
  await noBarriers(owner);
});

test("another window sees the same trial and can end it", async ({ owner, gateway, context }) => {
  await away(owner, gateway);
  await move(owner, "Away");
  await apply(owner);
  await expect(owner.getByRole("region", { name: "The change is on trial" })).toBeVisible();
  const other = await context.newPage();
  await other.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
  await other.goto(gateway.url);
  await other.getByRole("button", { name: "Go back" }).click();
  await expect(other.getByText("The change was undone.")).toBeVisible();
  await expect(owner.getByText("The change was undone.")).toBeVisible();
  await expect(owner.getByRole("region", { name: "The change is on trial" })).toHaveCount(0);
});

test("without an answer the gateway goes back by itself and the group waits for the owner", async ({ owner, gateway }) => {
  test.setTimeout(110_000);
  await away(owner, gateway);
  await move(owner, "Away");
  await apply(owner);
  await expect(owner.getByRole("region", { name: "The change is on trial" })).toBeVisible();
  await owner.getByRole("link", { name: "Overview" }).click();
  await expect(owner.getByText("The time ran out and the gateway went back")).toBeVisible({ timeout: 75_000 });
  // It hid the address of the house for a moment. Showing it again is the owner's decision.
  await expect(owner.getByText("The group “Home” is waiting for you")).toBeVisible();
  await owner.getByRole("button", { name: /^Open it with the path/ }).click();
  await expect(owner.getByText("The group “Home” is waiting for you")).toHaveCount(0);
});

test("a silent name service is told and closes nothing", async ({ owner, gateway }) => {
  test.setTimeout(110_000); // two regular looks of the gateway
  await away(owner, gateway);
  await move(owner, "Away");
  await apply(owner);
  await owner.getByRole("button", { name: "Keep the change" }).click();
  await expect(owner.getByText("The change is in force.")).toBeVisible();
  await gateway.ask({ do: "provider-silent", on: true });
  await owner.getByRole("link", { name: "Overview" }).click();
  const line = owner.getByRole("listitem").filter({ hasText: "The name service does not answer." });
  await expect(line.first()).toBeVisible({ timeout: 35_000 });
  await expect(line.first().getByText("Open", { exact: true })).toBeVisible();
  await expect(owner.getByRole("heading", { name: "Something needs attention" })).toBeVisible();
  await gateway.ask({ do: "provider-silent", on: false });
  await expect(line).toHaveCount(0, { timeout: 35_000 });
});

test("a lost exit closes the line and says what is missing", async ({ owner, gateway }) => {
  test.setTimeout(80_000);
  await away(owner, gateway);
  await move(owner, "Away");
  await apply(owner);
  await owner.getByRole("button", { name: "Keep the change" }).click();
  await expect(owner.getByText("The change is in force.")).toBeVisible();
  await gateway.ask({ do: "exit-lost", on: true });
  await owner.getByRole("link", { name: "Overview" }).click();
  await expect(owner.getByText("Missing: Tunnel to the exit")).toBeVisible({ timeout: 35_000 });
  await expect(owner.getByRole("heading", { name: "Something needs attention" })).toBeVisible();
  await noBarriers(owner);
});

test("an exit that arrives while the form is open is chosen for real", async ({ owner, gateway }) => {
  await owner.getByRole("link", { name: "Paths" }).click();
  await owner.getByRole("button", { name: "New path" }).click();
  const form = owner.getByRole("dialog");
  const away = form.getByRole("radio", { name: /^Through an exit elsewhere/ });
  await expect(away).toBeDisabled();
  await gateway.ask({ do: "exit" });
  await expect(away).toBeEnabled({ timeout: 20_000 });
  await away.check();
  await expect(form.getByRole("combobox")).toHaveText("Frankfurt");
  await form.getByLabel("Name", { exact: true }).fill("Away");
  await form.getByRole("button", { name: "See the change" }).click();
  await expect(owner.getByRole("dialog").getByRole("button", { name: "Apply" })).toBeEnabled();
});

test("a change that fails says that the old rules are in force", async ({ owner, gateway }) => {
  await away(owner, gateway);
  await move(owner, "Away");
  await gateway.ask({ do: "refuse", id: "paths", on: true });
  await apply(owner);
  await expect(owner.getByRole("dialog").getByRole("alert")).toBeVisible({ timeout: 20_000 }); // it goes back first
  await expect(owner.getByText("The change is in force.")).toHaveCount(0);
});

test("the password is asked again only for what needs it", async ({ owner, gateway }) => {
  // The setup gave it a moment ago, so the first answer stands for five minutes later.
  let asked = 0;
  await owner.route("**/v1/audit", async (route) => {
    if (route.request().method() !== "DELETE") return route.fallback();
    if (asked++ > 0) return route.fallback();
    await route.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ schemaVersion: 1, reasonCode: "PERMISSION_DENIED", safeParams: { detail: "password-again" }, retryable: false, nextAction: null }) });
  });
  await owner.getByRole("link", { name: "Activity" }).click();
  await expect(owner.getByRole("cell", { name: "Administrator" }).first()).toBeVisible();
  await owner.getByRole("button", { name: "Delete the log" }).click();
  const dialog = owner.getByRole("dialog", { name: "Confirm that it is you" });
  await expect(dialog.getByLabel("Administrator password")).toBeFocused();
  await dialog.getByLabel("Administrator password").fill("not the password");
  await dialog.getByRole("button", { name: "Continue" }).click();
  await expect(dialog.getByRole("alert")).toContainText("The password is not right.");
  await dialog.getByLabel("Administrator password").fill(PASSWORD);
  await dialog.getByRole("button", { name: "Continue" }).click();
  await expect(owner.getByRole("rowheader", { name: "Log deleted" })).toBeVisible();
  expect(gateway.url).toBeTruthy();
});

test("without a line the last picture stays, is called old, and comes back by itself", async ({ owner, gateway }) => {
  await owner.route("**/v1/**", (route) => route.abort());
  await gateway.ask({ do: "exit" }); // an event the page can no longer follow
  await expect(owner.getByText(/^Old data, from/)).toBeVisible({ timeout: 25_000 });
  await expect(owner.getByText("The gateway does not answer.")).toBeVisible();
  await expect(owner.getByRole("heading", { name: "The gateway is ready" })).toBeVisible();
  await owner.unroute("**/v1/**");
  await expect(owner.getByText(/^Old data, from/)).toHaveCount(0, { timeout: 15_000 });
});

test("what is opened at home has an end, or somebody chooses that it has none, and both are said before", async ({ owner }) => {
  await owner.getByRole("link", { name: "Local access" }).click();
  const review = async (choose?: string): Promise<ReturnType<typeof owner.getByRole>> => {
    await owner.getByRole("button", { name: "Open a service" }).click();
    await owner.getByLabel("Address at home").fill("192.168.1.40");
    await owner.getByLabel("Port").fill("631");
    await owner.getByLabel("Why you need it").fill("Printer");
    const time = owner.getByLabel("For how long");
    await expect(time).toHaveValue("1440");
    if (choose) await time.selectOption(choose);
    await owner.getByRole("button", { name: "See the change" }).click();
    return owner.getByRole("dialog", { name: "Access to 192.168.1.40:631" });
  };
  const day = await review();
  await expect(day).toContainText(/Home: 192\.168\.1\.40 tcp\/631, until \d+ \w+,? \d\d:\d\d/);
  await expect(day).not.toContainText("It has no end");
  await day.getByRole("button", { name: "Cancel" }).click();
  const open = await review("Until you close it");
  await expect(open).toContainText("Home: 192.168.1.40 tcp/631, without an end");
  await expect(open).toContainText("It has no end. It stays open until you close it.");
  await noBarriers(owner);
});
