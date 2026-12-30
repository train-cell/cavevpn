import { expect, test, type Cave, type Locator } from "../../apps/desktop/e2e/harness";

const button = (cave: Cave, name: string | RegExp): Locator => cave.page.getByRole("button", { name });
const dialogOf = (cave: Cave): Locator => cave.page.getByRole("dialog");

async function add(cave: Cave, query: Parameters<Cave["open"]>[0] = {}): Promise<Locator> {
  await cave.open({ lang: "en", ...query });
  await button(cave, "Add exit").first().click();
  return dialogOf(cave);
}

async function edit(cave: Cave, name: string, query: Parameters<Cave["open"]>[0] = {}): Promise<Locator> {
  await cave.open({ lang: "en", ...query });
  await cave.pick(name);
  await cave.page.locator(".card-place").getByRole("button", { name: "Edit" }).click();
  return dialogOf(cave);
}

test.describe("a name that is missing", () => {
  const wrong = async (dialog: Locator): Promise<void> => {
    const name = dialog.getByLabel("Exit name");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toContainText("Write a name.");
    await expect(name).toBeFocused();
    await expect(name).toHaveAccessibleDescription(/Write a name\./);
  };

  test("takes the keyboard to its field when an exit is added", async ({ cave }) => {
    const dialog = await add(cave);
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await dialog.getByRole("button", { name: "Continue" }).click();
    await dialog.getByLabel("Exit name").fill(" ");
    await wrong(dialog);
    expect(await cave.commands()).toEqual([]);
  });

  test("takes the keyboard to its field when an exit is edited", async ({ cave }) => {
    const dialog = await edit(cave, "Στοκχόλμη");
    await dialog.getByLabel("Exit name").fill("");
    await wrong(dialog);
    expect(await cave.commands()).toEqual([]);
  });

  test("is told at the field too when only the service sees that it is empty", async ({ cave }) => {
    const dialog = await edit(cave, "Στοκχόλμη");
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      const call = agent.call.bind(agent);
      agent.call = ((command: never, payload: never) => (command === "exits.save" ? Promise.reject({ reasonCode: "INVALID_REQUEST", retryable: false, nextAction: null, safeParams: { field: "label" } }) : call(command, payload))) as typeof agent.call;
    });
    await dialog.getByLabel("Exit name").fill("\u200b");
    await wrong(dialog);
    await expect(dialog.getByRole("alert")).toHaveCount(0);
  });
});

test("a copy that did not work is told beside the command, inside the dialog", async ({ cave }) => {
  const dialog = await add(cave);
  await dialog.locator('input[value="server"]').check({ force: true });
  const step = dialog.locator(".guide li").first();
  for (const [works, text] of [[false, "Nothing was copied. Select the text and copy it."], [true, "The command was copied."]] as const) {
    await cave.page.evaluate((ok) => {
      Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: () => (ok ? Promise.resolve() : Promise.reject(new Error("no"))) } });
    }, works);
    await step.getByRole("button", { name: "Copy command" }).click();
    await expect(step.getByRole("status")).toHaveText(text);
  }
  await expect(cave.page.locator(".cv-toast")).toHaveCount(0);
});

test.describe("the public address of an exit", () => {
  const details = async (cave: Cave): Promise<Locator> => {
    await button(cave, "Details").click();
    return cave.page.locator(".cv-drawer");
  };
  const service = (cave: Cave, exitIpVerifierUrl: string | null): Promise<void> =>
    cave.page.evaluate(async (url) => {
      const { agent } = window.caveDemo!;
      await agent.call("preferences.patch", { exitIpVerifierUrl: url });
      agent.push({ exitIp: { status: "not-configured", checkedAt: null } });
      agent.setLink("connecting");
      agent.setLink("ready");
    }, exitIpVerifierUrl);

  test("says who is asked for it, how often and what they see", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
    const drawer = await details(cave);
    await expect(drawer).toContainText("asked when the connection opens and then about every 5 minutes, or every 30 with the type Movie. It sees the public IP of the exit.");
    await expect(drawer.getByRole("button", { name: "Show IP" })).toBeVisible();
  });

  for (const [status, text] of [["stale", "The exit has an expected IP."], ["not-configured", "The exit has no expected IP."]] as const) {
    test(`is not checked without a service, and the expected one is told apart: ${status}`, async ({ cave }) => {
      await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
      await cave.page.evaluate((exitIpStatus) => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.exitId === "exit-fra" ? { ...e, exitIpStatus } : e))), status);
      await service(cave, null);
      const drawer = await details(cave);
      await expect(drawer).toContainText("Not checked now");
      await expect(drawer).toContainText(text);
      await expect(drawer).toContainText("because you have set no check service");
      await expect(drawer.getByRole("button", { name: "Show IP" })).toHaveCount(0);
      await drawer.getByRole("button", { name: "Open settings" }).click();
      await expect(cave.page).toHaveURL(/#\/settings$/);
      await expect(cave.page.getByLabel("Public IP check service")).toBeVisible();
    });
  }

  test("is told in the same words when a file is added", async ({ cave }) => {
    const dialog = await add(cave);
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("It sees the public IP of the exit.");
    await dialog.getByRole("button", { name: "Cancel" }).or(dialog.getByRole("button", { name: "Close" })).first().click();
    await service(cave, null);
    await button(cave, "Add exit").first().click();
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("because you have set no check service");
  });

  test("is confirmed only for the family that was seen", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      agent.push({ exitIp: { status: "observed", checkedAt: null } });
      const call = agent.call.bind(agent);
      agent.call = (async (command: never, payload: never) => {
        const answer: object = await call(command, payload);
        return command === "health.run" ? { ...answer, exitIpV6: null } : answer;
      }) as typeof agent.call;
    });
    const drawer = await details(cave);
    await expect(drawer).toContainText("Seen, not fully confirmed");
    await drawer.getByRole("button", { name: "Show IP" }).click();
    await expect(drawer).toContainText("You confirm only what is shown here. No IPv6 was seen");
  });
});
