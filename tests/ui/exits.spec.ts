import { AxeBuilder, expect, test, type Cave, type Locator } from "../../apps/desktop/e2e/harness";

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

/** Not real keys. They only have the length of one. */
const PRIVATE = `${"s3cretPrivate".repeat(3)}abc=`;
const SHARED = `${"s3cretShared0".repeat(3)}abc=`;
const PUBLIC = `${"publicServer1".repeat(3)}abc=`;

test.describe("an exit that is typed by hand", () => {
  const form = async (cave: Cave, query: Parameters<Cave["open"]>[0] = {}): Promise<Locator> => {
    const dialog = await add(cave, query);
    await dialog.locator('input[value="hand"]').check({ force: true });
    // What the program under the window gets, which the page itself may not keep.
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      const inspect = agent.inspectExitText.bind(agent);
      const got: unknown[] = [];
      Object.assign(window, { got: () => got.splice(0) });
      agent.inspectExitText = (...all) => (got.push(all), inspect(...all));
    });
    return dialog;
  };
  const got = (cave: Cave): Promise<[string, string, string?][]> => cave.page.evaluate(() => (window as unknown as { got: () => [string, string, string?][] }).got());
  const check = (dialog: Locator): Locator => dialog.getByRole("button", { name: "Check" });
  const fill = async (dialog: Locator): Promise<void> => {
    await dialog.getByLabel("Server and port").fill("vpn.example.org:51820");
    await dialog.getByLabel("Public key of the server").fill(PUBLIC);
    await dialog.getByLabel("Addresses inside the tunnel").fill("10.8.0.2/32");
    await dialog.getByLabel("DNS (optional)").fill("10.8.0.1");
  };
  const everywhere = (cave: Cave): Promise<string> =>
    cave.page.evaluate(() => {
      const fields = [...document.querySelectorAll("input")].map((input) => `${input.value} ${input.defaultValue}`);
      return JSON.stringify([document.documentElement.outerHTML, fields, { ...localStorage }, { ...sessionStorage }, window.location.href, window.caveDemo!.agent.log]);
    });

  test("goes through the same check as a file, and the page keeps no key", async ({ cave }) => {
    const dialog = await form(cave);
    await fill(dialog);
    const key = dialog.getByLabel("Private key", { exact: true });
    await expect(key).toHaveAttribute("type", "password");
    await expect(key).toHaveAttribute("autocomplete", "off");
    await expect(key).toHaveAttribute("spellcheck", "false");
    await key.fill(PRIVATE);
    await dialog.getByText("More values").click();
    await dialog.getByLabel("Extra shared key").fill(SHARED);
    await check(dialog).click();
    await expect(dialog).toContainText("This is how your values were read");
    await expect(dialog).toContainText("Extra shared keyYes");
    expect(await got(cave)).toEqual([["wireguard", `[Interface]\nPrivateKey = ${PRIVATE}\nAddress = 10.8.0.2/32\nDNS = 10.8.0.1\n[Peer]\nPublicKey = ${PUBLIC}\nPresharedKey = ${SHARED}\nEndpoint = vpn.example.org:51820\nAllowedIPs = 0.0.0.0/0, ::/0\n`]]);
    expect(await everywhere(cave)).not.toContain("s3cret");

    // On the way back everything is there but the keys, and it says so.
    await dialog.getByRole("button", { name: "Back" }).click();
    await expect(dialog.getByLabel("Server and port")).toHaveValue("vpn.example.org:51820");
    for (const name of ["Private key", "Extra shared key (optional)"]) {
      const field = dialog.getByLabel(name, { exact: true });
      await expect(field).toHaveValue("");
      await expect(field).toHaveAccessibleDescription(/For safety it was cleared here/);
    }
    await key.fill(PRIVATE);
    await check(dialog).click();
    await dialog.getByRole("button", { name: "Continue" }).click();
    await expect(dialog.getByLabel("Exit name")).toHaveValue("");
    await dialog.getByLabel("Exit name").fill("Athens");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toBeHidden();
    expect(await cave.commands()).toEqual(["exits.save"]);
    expect(await everywhere(cave)).not.toContain("s3cret");
  });

  test("asks for what is missing before anything is sent, and takes the keyboard there", async ({ cave }) => {
    const dialog = await form(cave);
    const key = dialog.getByLabel("Private key", { exact: true });
    await key.fill(PRIVATE);
    await dialog.getByLabel("Server and port").press("Enter");
    await expect(dialog.getByLabel("Server and port")).toBeFocused();
    await expect(dialog.getByLabel("Server and port")).toHaveAccessibleDescription(/It is missing/);
    await expect(dialog.locator("[aria-invalid=true]")).toHaveCount(3);
    await fill(dialog);
    await dialog.getByLabel("Server and port").fill("vpn.example.org:51820 # mine");
    await check(dialog).click();
    await expect(dialog.getByLabel("Server and port")).toHaveAccessibleDescription(/does not have the right form/);
    expect(await got(cave)).toEqual([]);
    await expect(key).toHaveValue(PRIVATE); // nothing was sent, so nobody has to type it again
  });

  test("shows what the service says at the fields, also at one that was closed", async ({ cave }) => {
    const dialog = await form(cave, { file: "problems" });
    await fill(dialog);
    await dialog.getByLabel("Private key", { exact: true }).fill(PRIVATE);
    await check(dialog).click();
    const server = dialog.getByLabel("Server and port");
    await expect(server).toBeFocused();
    await expect(server).toHaveAccessibleDescription(/not a valid server address with a port/);
    await expect(dialog.getByLabel("Keepalive in seconds")).toBeVisible();
    await expect(dialog.getByLabel("Keepalive in seconds")).toHaveAccessibleDescription(/out of range/);
    await expect(dialog.getByLabel("Private key", { exact: true })).toHaveValue("");
    await expect(dialog.getByLabel("Private key", { exact: true })).toHaveAccessibleDescription(/For safety it was cleared here/);
    expect(await everywhere(cave)).not.toContain("s3cret");
    expect((await new AxeBuilder({ page: cave.page }).include("dialog").analyze()).violations).toEqual([]);
  });

  test("an error of the service repeats no key and leaves none", async ({ cave }) => {
    const dialog = await form(cave, { fail: "exits.inspect:TIMEOUT" });
    await fill(dialog);
    await dialog.getByLabel("Private key", { exact: true }).fill(PRIVATE);
    await check(dialog).click();
    await expect(dialog.getByRole("alert")).toBeVisible();
    expect(await everywhere(cave)).not.toContain("s3cret");
  });

  test("can use a key that never leaves the service", async ({ cave }) => {
    const dialog = await form(cave);
    await fill(dialog);
    await dialog.getByLabel("Private key", { exact: true }).fill(PRIVATE);
    await dialog.locator('input[value="made"]').check({ force: true });
    await expect(dialog.getByLabel("Private key", { exact: true })).toHaveCount(0);
    await expect(dialog.getByLabel("Extra shared key")).toHaveCount(0);
    const mine = await dialog.locator(".command code").innerText();
    await expect(dialog.getByRole("button", { name: "Copy public key" })).toBeVisible();
    await check(dialog).click();
    await expect(dialog).toContainText("This is how your values were read");
    const [[format, text] = ["", ""]] = await got(cave);
    expect(format).toBe("cavevpn-exit");
    expect(JSON.parse(text)).toMatchObject({ role: "exit", endpoint: "vpn.example.org:51820", exitPublicKey: PUBLIC, devicePublicKey: mine });
    expect(text).not.toContain("s3cret");
  });

  test("a problem that belongs to no field is told above them", async ({ cave }) => {
    const dialog = await form(cave, { file: "problems" });
    await fill(dialog);
    await dialog.locator('input[value="made"]').check({ force: true });
    await expect(dialog.locator(".command code")).toBeVisible();
    await check(dialog).click();
    await expect(dialog.getByRole("alert").filter({ hasText: "The values cannot be used" })).toContainText("does not have the right form");
    await expect(dialog.getByLabel("Server and port")).toBeFocused();
  });

  for (const leave of ["Cancel", "Close", "another source"]) {
    test(`leaves no key in the field: ${leave}`, async ({ cave }) => {
      const dialog = await form(cave);
      const key = dialog.getByLabel("Private key", { exact: true });
      await key.fill(PRIVATE);
      const field = await key.elementHandle();
      if (leave === "another source") await dialog.locator('input[value="wireguard"]').check({ force: true });
      else await dialog.getByRole("button", { name: leave }).click();
      await expect(key).toHaveCount(0);
      expect(await field!.evaluate((input) => (input as HTMLInputElement).value)).toBe("");
    });
  }
});

test.describe("new details for an exit", () => {
  const saves = async (cave: Cave): Promise<unknown[]> => (await cave.sent()).filter((s) => s.command === "exits.save").map((s) => s.payload);
  const row = (dialog: Locator, name: string): Locator => dialog.locator(".pairs > div").filter({ has: dialog.page().getByText(name, { exact: true }) }).locator("dd");

  test("are compared with what is there, and no value is shown", async ({ cave }) => {
    const dialog = await edit(cave, "Στοκχόλμη");
    await dialog.getByRole("button", { name: "Choose file" }).click();
    for (const [name, value] of [["Server address", "Changes"], ["Server key", "Another key"], ["Key of this computer", "The same key"], ["Extra shared key", "Another key"], ["Addresses in the tunnel", "No change"], ["Networks", "No change"]] as const) await expect(row(dialog, name)).toHaveText(value);
    await expect(dialog).not.toContainText("Keepalive");
    await expect(dialog).toContainText("The exit has no IPv6");
    await expect(dialog).not.toContainText("The exit is in use");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(cave.page.locator(".cv-toast")).toContainText("The exit was saved.");
    expect(await saves(cave)).toEqual([expect.objectContaining({ handle: "draft-demo", replaceExitId: "exit-sto" })]);
  });

  test("that are the same change nothing", async ({ cave }) => {
    const dialog = await edit(cave, "Φρανκφούρτη 1", { scene: "EXIT_ACTIVE", file: "same" });
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("There is no difference from what is there now");
    await expect(dialog).not.toContainText("The exit is in use");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toBeHidden();
    expect(await saves(cave)).toEqual([expect.not.objectContaining({ handle: expect.anything() })]);
  });

  test("say so when nobody can compare them", async ({ cave }) => {
    const dialog = await edit(cave, "Στοκχόλμη", { file: "unread" });
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("It cannot be compared with what is there now");
  });

  test("can be typed, and corrected after the comparison", async ({ cave }) => {
    const dialog = await edit(cave, "Στοκχόλμη");
    await dialog.locator('input[value="hand"]').check({ force: true });
    await dialog.getByLabel("Server and port").fill("vpn.example.org:51820");
    await dialog.getByLabel("Public key of the server").fill(PUBLIC);
    await dialog.getByLabel("Private key", { exact: true }).fill(PRIVATE);
    await dialog.getByLabel("Addresses inside the tunnel").fill("10.8.0.2/32");
    await dialog.getByLabel("Addresses inside the tunnel").press("Enter");
    await expect(row(dialog, "Server key")).toHaveText("Another key");
    // The form is gone, and the keyboard is where the answer is.
    expect(await dialog.evaluate((el) => el.contains(document.activeElement) && document.activeElement !== el)).toBe(true);
    await dialog.getByRole("button", { name: "Correct the details" }).click();
    await expect(dialog.getByLabel("Server and port")).toHaveValue("vpn.example.org:51820");
    await expect(dialog.getByLabel("Private key", { exact: true })).toHaveValue("");
  });

  test.describe("while it is in use", () => {
    const change = async (cave: Cave): Promise<void> => {
      const dialog = await edit(cave, "Φρανκφούρτη 1", { scene: "EXIT_ACTIVE" });
      await expect(dialog).not.toContainText("The exit is in use");
      await dialog.getByRole("button", { name: "Choose file" }).click();
      await expect(dialog).toContainText("Then you have one minute to say that it works. Otherwise the earlier ones come back.");
      await dialog.getByLabel("Exit name").fill("Moved");
      await dialog.getByRole("button", { name: "Save" }).click();
      await expect(cave.page.locator(".cv-toast")).toContainText("The new details are being tried");
      await cave.advance(400);
      await expect(cave.page.getByRole("alert").filter({ hasText: "Does your network work?" })).toBeVisible();
      await expect(cave.panel).toContainText("Moved");
    };

    test("are kept only when a person says that they work", async ({ cave }) => {
      await change(cave);
      await button(cave, "Keep the change").click();
      await cave.advance(61_000);
      await expect(cave.panel).toContainText("Moved");
      expect(await cave.commands()).toEqual(["exits.save", "policy.confirm"]);
    });

    test("go away again without a word", async ({ cave }) => {
      await change(cave);
      await cave.advance(61_000);
      await expect(cave.panel).toContainText("Φρανκφούρτη 1");
      await expect(cave.panel).not.toContainText("Moved");
    });
  });

  for (const scene of ["PAUSED", "gone"]) {
    test(`wait when the connection through it is not open: ${scene}`, async ({ cave }) => {
      const dialog = await edit(cave, "Φρανκφούρτη 1", { scene });
      await expect(dialog).toContainText("The exit is in use, but the connection is not open");
      await dialog.getByRole("button", { name: "Choose file" }).click();
      await expect(dialog).not.toContainText("one minute");
      await dialog.getByRole("button", { name: "Save" }).click();
      await expect(dialog.getByRole("alert")).toContainText("The exit is in use");
      await expect(dialog.getByLabel("Exit name")).toHaveValue("Φρανκφούρτη 1");
    });
  }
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

test("a note about the kind of address is kept with the exit and explained in the details", async ({ cave }) => {
  const dialog = await edit(cave, "Φρανκφούρτη 1", { scene: "EXIT_ACTIVE" });
  const kind = dialog.getByLabel("Kind of public IP (optional)");
  await expect(kind).toHaveAccessibleDescription("You note it yourself. The app cannot find it out.");
  await kind.selectOption("Only mine");
  await expect(kind).toHaveAccessibleDescription(/every site that sees it can link it to you/);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  await button(cave, "Details").click();
  await expect(cave.page.locator(".cv-drawer")).toContainText("Your own note about the IP: Only mine. Nobody else uses it, so every site that sees it can link it to you.");
  expect((await cave.sent()).map((s) => s.payload)).toEqual([expect.objectContaining({ addressKind: "dedicated", replaceExitId: "exit-fra" })]);
});
