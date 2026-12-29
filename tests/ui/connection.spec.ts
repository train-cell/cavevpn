import { expect, test } from "../../apps/desktop/e2e/harness";

test("one press from the start connects to the chosen exit", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await expect(cave.main).toHaveText("Connect");
  await cave.main.click();
  await expect(cave.main).toHaveText("Cancel");
  expect(await cave.sent()).toEqual([{ command: "connection.connect", payload: { profileId: "prof-exit", exitId: "exit-fra" } }]);
  await expect(cave.status).toHaveAttribute("data-tone", "wait");
  await cave.advance(10_000);
  await expect(cave.status).toContainText("External exit active");
  await expect(cave.fact("exit")).toContainText("Φρανκφούρτη 1");
});

test("the same press works with the keyboard alone", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.main.focus();
  await cave.page.keyboard.press("Enter");
  expect(await cave.commands()).toEqual(["connection.connect"]);
});

test("a pause has a length, says what it opens, and never reads as protected", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.panel.getByRole("button", { name: "Pause" }).click();
  const choice = cave.page.getByRole("menuitem", { name: /15 minutes/ });
  await expect(choice).toContainText("Traffic will leave without the VPN");
  await choice.click();
  expect(await cave.sent()).toEqual([{ command: "connection.pause", payload: { minutes: 15 } }]);
  await expect(cave.status).toContainText("Paused until");
  await expect(cave.status).toContainText("traffic leaves without the VPN");
  await expect(cave.panel).not.toContainText("Protected");
  await cave.main.click();
  await expect.poll(() => cave.commands()).toEqual(["connection.pause", "connection.resume"]);
});

test("a double click sends one command", async ({ cave }) => {
  await cave.open({ scene: "OFF" });
  await cave.main.dblclick();
  const commands = await cave.commands();
  expect(commands.filter((c) => c === "connection.connect")).toHaveLength(1);
  expect(commands).not.toContain("connection.disconnect");
});

test("a selection changes nothing until the person agrees", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.row("Στοκχόλμη").first().click();
  await expect(cave.panel).toHaveAttribute("data-kind", "change");
  await expect(cave.page.getByTestId("change")).toContainText("Φρανκφούρτη 1");
  await expect(cave.page.getByTestId("change")).toContainText("Στοκχόλμη");
  await expect(cave.fact("exit")).toContainText("Φρανκφούρτη 1");
  expect(await cave.commands()).toEqual([]);
  await cave.main.click();
  expect(await cave.sent()).toEqual([{ command: "connection.switch", payload: expect.objectContaining({ exitId: "exit-sto" }) }]);
});

test("a refused command keeps the old state and says what to do", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en", fail: "connection.connect:PERMISSION_DENIED" });
  await cave.main.click();
  await expect(cave.panel.getByRole("alert")).toContainText(/permission/i);
  await expect(cave.status).toContainText("VPN is off");
  await expect(cave.main).toBeEnabled();
});

test("blocked traffic offers a retry and recovery, and never opens the network by itself", async ({ cave }) => {
  await cave.open({ scene: "BLOCKED", lang: "en" });
  await expect(cave.status).toContainText("Internet is cut for protection");
  await expect(cave.panel).toContainText("Disconnect");
  await cave.advance(120_000);
  await expect(cave.status).toContainText("Internet is cut for protection");
  expect(await cave.commands()).toEqual([]);
});

test("a server that never answered names the missing confirmation first", async ({ cave }) => {
  await cave.open({ scene: "silent", lang: "en" });
  await expect(cave.panel).toContainText("sudo cavectl exit confirm");
  await expect(cave.panel).toContainText("run the first command again with the same key");
});

test("the menu bar action does the main action, and opens the window when a choice is needed", async ({ cave }) => {
  await cave.open({ scene: "OFF" });
  await cave.page.evaluate(() => window.caveDemo!.agent.pressTray());
  await expect.poll(() => cave.commands()).toEqual(["connection.connect"]);
  const tray = await cave.page.evaluate(() => window.caveDemo!.agent.tray.at(-1));
  expect(JSON.stringify(tray)).toContain("Ακύρωση");
});

test.describe("the exit that was used last", () => {
  type Cave = import("../../apps/desktop/e2e/harness").Cave;
  const tray = (cave: Cave) => cave.page.evaluate(() => window.caveDemo!.agent.tray.at(-1) as { action: string });
  const connect = (exitId: string) => ({ command: "connection.connect", payload: { profileId: "prof-exit", exitId } });

  /** Several exits, none of them ranked, and a profile that prefers none. Nobody can know which one it should be. */
  async function open(cave: Cave): Promise<void> {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.page.evaluate(() =>
      window.caveDemo!.agent.elsewhere({
        exits: (all) => all.map((e) => ({ ...e, rank: null })),
        profiles: (all) => all.map((p) => (p.profileId === "prof-exit" ? { ...p, preferredExitId: null } : p)),
      }),
    );
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Εξωτερική έξοδος/ }).click();
    await expect(cave.main).toHaveText("Choose exit");
    await expect.poll(async () => (await tray(cave)).action).toBe("Choose exit");
  }

  test("is the choice again after a disconnect, in the window and in the tray", async ({ cave }) => {
    await open(cave);
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.main).toHaveText("Disconnect");
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.status).toContainText("VPN is off");
    await expect(cave.main).toHaveText("Connect");
    await expect(cave.panel).toContainText("Last exitΣτοκχόλμη");
    await expect.poll(async () => (await tray(cave)).action).toBe("Connect");
    await cave.page.evaluate(() => window.caveDemo!.agent.pressTray());
    await expect.poll(() => cave.sent()).toEqual([connect("exit-sto"), { command: "connection.disconnect", payload: {} }, connect("exit-sto")]);
    // It is a history, so it is kept nowhere.
    await cave.advance(10_000);
    expect(await cave.page.evaluate(() => Object.keys(localStorage).filter((key) => /last|exit/i.test(key)))).toEqual([]);
  });

  test("is the choice again after a cancelled attempt, until the person picks another one", async ({ cave }) => {
    await open(cave);
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await expect(cave.main).toHaveText("Cancel");
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.main).toHaveText("Connect");
    await expect(cave.panel).toContainText("Last exitΣτοκχόλμη");
    await cave.pick("Άμστερνταμ");
    await expect(cave.panel).toContainText("Selected exitΆμστερνταμ");
    await cave.main.click();
    expect((await cave.sent()).filter((one) => one.command === "connection.connect")).toEqual([connect("exit-sto"), connect("exit-ams")]);
  });

  test("is no choice any more when it was removed meanwhile", async ({ cave }) => {
    await open(cave);
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.main).toHaveText("Connect");
    await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ exits: (all) => all.filter((e) => e.exitId !== "exit-sto") }));
    await expect(cave.main).toHaveText("Choose exit");
    await expect(cave.panel).not.toContainText("Στοκχόλμη");
    await expect.poll(async () => (await tray(cave)).action).toBe("Choose exit");
  });

  test("is no choice for a profile that does not allow it, and comes back with one that does", async ({ cave }) => {
    await open(cave);
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await cave.main.click();
    await cave.advance(10_000);
    const allow = (ids: string[]) => cave.page.evaluate((allowedExitIds) => window.caveDemo!.agent.elsewhere({ profiles: (all) => all.map((p) => (p.profileId === "prof-exit" ? { ...p, allowedExitIds } : p)) }), ids);
    await allow(["exit-fra", "exit-ams"]);
    await expect(cave.main).toHaveText("Choose exit");
    await expect.poll(async () => (await tray(cave)).action).toBe("Choose exit");
    await allow(["exit-fra", "exit-sto"]);
    await expect(cave.main).toHaveText("Connect");
    await expect(cave.panel).toContainText("Last exitΣτοκχόλμη");
    // Another profile with a gateway of its own cannot use a server.
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Σπίτι/ }).click();
    await expect(cave.panel).toContainText("Πύλη σπιτιού");
    expect(await cave.commands()).toEqual(["connection.connect", "connection.cancel"]);
  });

  test("gives way to a preferred exit that is set afterwards", async ({ cave }) => {
    await open(cave);
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.panel).toContainText("Last exitΣτοκχόλμη");
    await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ profiles: (all) => all.map((p) => (p.profileId === "prof-exit" ? { ...p, preferredExitId: "exit-ams" } : p)) }));
    await expect(cave.panel).toContainText("Preferred exitΆμστερνταμ");
  });
});

test.describe("the public address", () => {
  const open = async (cave: import("../../apps/desktop/e2e/harness").Cave): Promise<void> => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
    await cave.page.getByRole("button", { name: "Details" }).click();
    await expect(cave.page.getByTestId("ip")).toHaveCount(0);
    await cave.page.getByRole("button", { name: "Show IP" }).click();
    await expect(cave.page.getByTestId("ip")).toContainText("203.0.113.24");
  };
  test("hides again after thirty seconds", async ({ cave }) => {
    await open(cave);
    await cave.advance(29_000);
    await expect(cave.page.getByTestId("ip")).toContainText("203.0.113.24");
    await cave.advance(1500);
    await expect(cave.page.getByTestId("ip")).toHaveCount(0);
  });
  test("hides when the window loses focus", async ({ cave }) => {
    await open(cave);
    await cave.page.evaluate(() => window.caveDemo!.agent.blur());
    await expect(cave.page.getByTestId("ip")).toHaveCount(0);
  });
  test("never reaches the storage of the page", async ({ cave }) => {
    await open(cave);
    expect(await cave.page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain("203.0.113");
  });
});

test("after a restart it says that the Internet stays closed, and the way out is open", async ({ cave }) => {
  await cave.open({ scene: "restart", lang: "en" });
  await expect(cave.panel).toContainText("Strict protection keeps the Internet closed");
  await expect(cave.main).toHaveText("Disconnect");
  await cave.main.click();
  await cave.advance(2000);
  await expect(cave.status).toContainText("VPN is off");
  expect(await cave.commands()).toEqual(["connection.disconnect"]);
});

test("a check that the service began itself can be left as well", async ({ cave }) => {
  await cave.open({ scene: "recheck", lang: "en" });
  await expect(cave.status).toContainText("The tunnel sends, but no answer comes back");
  await expect(cave.main).toHaveText("Disconnect");
  await expect(cave.main).toBeEnabled();
});

test("the moment without a guard is told, and never looks protected", async ({ cave }) => {
  await cave.open({ scene: "tampered", lang: "en" });
  await expect(cave.status).toContainText("Protection not confirmed");
  await expect(cave.panel).toContainText("Somebody removed the protection rule");
  await expect(cave.panel.locator('[data-tone="ok"]')).toHaveCount(0);
  await cave.show("EXIT_ACTIVE");
  await expect(cave.status).toContainText("External exit active");
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "metrics");
  await expect(cave.page.locator("main")).toContainText("Another program removed the leak block for a moment, and Cave VPN put it back");
});

for (const [width, height] of [[1440, 900], [1100, 700], [880, 600]] as const) {
  test(`the menus of the panel lie in front of the map at ${width} by ${height}`, async ({ cave }) => {
    await cave.page.setViewportSize({ width, height });
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
    for (const open of [".panel__pick", ".panel__actions .cv-menu > .cv-button"]) {
      await cave.panel.locator(open).click();
      const entries = cave.panel.locator('[role^="menuitem"]');
      await expect(entries.first()).toBeVisible();
      // What a click would really reach at the middle of each entry.
      const reached = await entries.evaluateAll((all) =>
        all.map((entry) => {
          const { x, y, width: w, height: h } = entry.getBoundingClientRect();
          return entry.contains(document.elementFromPoint(x + w / 2, y + h / 2));
        }),
      );
      expect(reached.length).toBeGreaterThan(1);
      expect(reached).not.toContain(false);
      await cave.page.keyboard.press("Escape");
    }
  });
}
