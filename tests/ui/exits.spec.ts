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
