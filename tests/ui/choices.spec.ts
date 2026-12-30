import { expect, test, type Cave } from "../../apps/desktop/e2e/harness";

/** What another window or program does. "unheard" means that this window has not been told yet. */
const removeElsewhere = (cave: Cave, exitId: string, unheard: boolean) =>
  cave.page.evaluate(([id, late]) => window.caveDemo!.agent.elsewhere({ exits: (all) => all.filter((e) => e.exitId !== id) }, late), [exitId, unheard] as const);
const useProfile = async (cave: Cave, name: string): Promise<void> => {
  await cave.panel.getByRole("button", { name: /Profile/ }).click();
  await cave.page.getByRole("menuitemradio", { name: new RegExp(name) }).click();
};
const pickCountry = async (cave: Cave, name: string): Promise<void> => {
  await cave.find(name);
  await cave.row(name).first().click();
};

test.describe("two exits with one name", () => {
  test("can be told apart everywhere, and are chosen and kept by their ID", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.page.evaluate(() =>
      window.caveDemo!.agent.setExits((all) => all.map((e) => (["exit-ams", "exit-sto"].includes(e.exitId) ? { ...e, label: "Server", locationId: "city-nl-amsterdam", rttMs: 46, rank: null, favorite: false } : e))),
    );
    await cave.find("Server");
    const rows = cave.page.locator(".places [data-row] .place__name");
    await expect(rows).toHaveText(["Server (tams)", "Server (tsto)"]);
    await cave.page.getByRole("button", { name: "Add Server (tsto) to favorites" }).click();
    await cave.row("Server (tsto)").click();
    await expect(cave.page.locator(".card-place")).toContainText("Server (tsto)");
    await expect(cave.panel).toContainText("Server (tsto)");
    await expect(cave.panel).not.toContainText("tams");
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.fact("exit")).toContainText("Server (tsto)");
    expect(await cave.sent()).toEqual([
      { command: "favorites.set", payload: { exitId: "exit-sto", favorite: true } },
      { command: "connection.connect", payload: { profileId: "prof-exit", exitId: "exit-sto" } },
    ]);
    expect(await cave.page.evaluate(() => window.caveDemo!.agent.tray.at(-1))).toMatchObject({ exit: "Server (tsto)" });
  });

  test("the name that the service gave is said when the wanted one was taken", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.page.getByRole("button", { name: "Add exit" }).first().click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await dialog.getByRole("button", { name: "Continue" }).click();
    await dialog.getByLabel("Name").fill("Tokyo");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(cave.page.getByText("Saved as “Tokyo (2)”, because an exit named “Tokyo” exists already")).toBeVisible();
    await expect(cave.panel).toContainText("Tokyo (2)");
    await cave.main.click();
    const { payload } = (await cave.sent()).at(-1)!;
    expect(payload).toMatchObject({ exitId: expect.not.stringMatching(/^exit-tyo$/) });
  });
});

test("recent places are a matter of this window only, and what an earlier version stored goes away", async ({ cave }) => {
  const recent = cave.page.locator(".places").getByText("Recent", { exact: true });
  await cave.open({ lang: "en", exits: 40 });
  await cave.page.evaluate(() => localStorage.setItem("cavevpn.recents", '["exit-0039","exit-0038"]'));
  await cave.open({ lang: "en", exits: 40 });
  await expect(cave.page.locator(".places [data-row]").first()).toBeVisible();
  await expect(recent).toHaveCount(0);
  expect(await cave.page.evaluate(() => localStorage.getItem("cavevpn.recents"))).toBeNull();

  await cave.pick("Server 0040");
  await expect(recent).toHaveCount(1);
  expect(await cave.page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain("exit-0039");
  await cave.open({ lang: "en", exits: 40 });
  await expect(cave.page.locator(".places [data-row]").first()).toBeVisible();
  await expect(recent).toHaveCount(0);
});

test.describe("an exit that another window removes", () => {
  for (const [act, name] of [["Edit", "Save"], ["Remove", "Remove exit"]] as const) {
    test(`while its dialog is open (${act}): the old version is refused, the list is new, and no neighbour takes its place`, async ({ cave }) => {
      await cave.open({ scene: "OFF", lang: "en" });
      await cave.pick("Στοκχόλμη");
      await cave.page.locator(".card-place").getByRole("button", { name: act }).click();
      const dialog = cave.page.getByRole("dialog");
      await expect(dialog.getByRole("button", { name, exact: true })).toBeEnabled();
      const before = (await cave.commands()).length;
      await removeElsewhere(cave, "exit-sto", true);
      await dialog.getByRole("button", { name, exact: true }).click();
      await expect(dialog).toContainText("The new version is loaded");
      await expect(dialog).toContainText("The exit no longer exists");
      await expect(dialog).toContainText("no other exit took its place");
      await expect(dialog.getByRole("button", { name, exact: true })).toHaveCount(0);
      expect((await cave.commands()).length - before).toBe(1);

      await dialog.getByRole("button", { name: "Close" }).first().click();
      await expect(cave.row("Στοκχόλμη")).toHaveCount(0);
      await expect(cave.page.locator('.places [data-row][aria-current="true"]').filter({ hasNotText: "Stockholm" })).toHaveCount(0);
      await expect(cave.panel).toContainText("The exit you selected no longer exists");
      await expect(cave.main).toHaveText("Choose exit");
      await cave.main.click();
      await cave.advance(10_000);
      await expect(cave.status).toContainText("VPN is off");
      expect((await cave.commands()).length - before).toBe(1);
    });
  }

  test("closes the way to save at once when the news comes first", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
    await cave.pick("Στοκχόλμη");
    await cave.page.locator(".card-place").getByRole("button", { name: "Edit" }).click();
    await removeElsewhere(cave, "exit-sto", false);
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("The exit no longer exists");
    await dialog.getByRole("button", { name: "Close" }).first().click();
    await expect(cave.fact("exit")).toContainText("Φρανκφούρτη 1");
    await expect(cave.panel).toContainText("The exit you selected no longer exists");
    await expect(cave.main).toHaveText("Disconnect");
    expect(await cave.commands()).toEqual([]);
  });
});

test.describe("a country together with a strict profile", () => {
  test("says what every exit there lacks, and changes neither the country nor the profile", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.locationId === "city-us-new-york" ? { ...e, providesDns: false } : e))));
    await useProfile(cave, "Ταινία");
    await expect(cave.panel).toContainText("Άμστερνταμ");
    await pickCountry(cave, "United States");

    await expect(cave.panel).toHaveAttribute("data-kind", "choose");
    await expect(cave.panel).toContainText("Selected placeUnited StatesNo exit fits here");
    const notice = cave.panel.getByRole("status");
    await expect(notice).toContainText("No exit here meets the profile “Ταινία”");
    await expect(notice).toContainText("The exit has no DNS inside the tunnel, which the profile asks for.");
    await expect(notice).toContainText("Neither the country nor the profile was changed.");
    await expect(cave.panel).not.toContainText("Άμστερνταμ");
    await expect(cave.main).toHaveText("Choose exit");
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.panel).toContainText("Ταινία");
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.commands()).toEqual([]);
  });

  test("names the reason of its only exit, and offers none where there is none", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await useProfile(cave, "Ταινία");
    await pickCountry(cave, "Australia");
    await expect(cave.panel).toContainText("Sydney");
    await expect(cave.panel).toContainText("The exit is turned off.");
    await expect(cave.main).toBeDisabled();
    await pickCountry(cave, "Portugal");
    await expect(cave.panel).toContainText("PortugalYou have no exit here.");
    await expect(cave.main).toHaveText("Choose exit");
    expect(await cave.commands()).toEqual([]);
  });

  test("connects inside the country when an exit there fits", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await expect(cave.panel).toContainText("Φρανκφούρτη 1");
    await pickCountry(cave, "Netherlands");
    await expect(cave.panel).toContainText("Selected exit");
    await expect(cave.panel).toContainText("Άμστερνταμ");
    await cave.main.click();
    expect(await cave.sent()).toEqual([{ command: "connection.connect", payload: { profileId: "prof-exit", exitId: "exit-ams" } }]);
  });

  test("a preferred exit that is turned off is not replaced by the best one of another country", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.exitId === "exit-ams" ? { ...e, enabled: false } : e))));
    await useProfile(cave, "Ταινία");
    await expect(cave.panel).toContainText("Άμστερνταμ");
    await expect(cave.panel).toContainText("The exit is turned off.");
    await expect(cave.main).toBeDisabled();
  });
});

test.describe("something changes between choosing and confirming", () => {
  test("an exit that is gone is refused, and nothing else is connected", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.pick("Στοκχόλμη");
    await removeElsewhere(cave, "exit-sto", true);
    await cave.main.click();
    await expect(cave.panel.getByRole("alert")).toContainText("The new version is loaded");
    await expect(cave.row("Στοκχόλμη")).toHaveCount(0);
    await expect(cave.main).toHaveText("Choose exit");
    await cave.advance(10_000);
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.sent()).toEqual([{ command: "connection.connect", payload: { profileId: "prof-exit", exitId: "exit-sto" } }]);
  });

  test("the active exit stays when the next one is gone", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
    await cave.pick("Στοκχόλμη");
    await expect(cave.main).toHaveText("Switch exit");
    await removeElsewhere(cave, "exit-sto", true);
    await cave.main.click();
    await expect(cave.panel.getByRole("alert")).toContainText("The new version is loaded");
    await cave.advance(10_000);
    await expect(cave.status).toContainText("External exit active");
    await expect(cave.fact("exit")).toContainText("Φρανκφούρτη 1");
    await expect(cave.main).toHaveText("Disconnect");
    expect(await cave.commands()).toEqual(["connection.switch"]);
  });

  test("a profile that changed meanwhile is checked again before anything starts", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.pick("Στοκχόλμη");
    await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ profiles: (all) => all.map((p) => (p.profileId === "prof-exit" ? { ...p, allowedExitIds: ["exit-fra"], revision: p.revision + 1 } : p)) }, true));
    await cave.main.click();
    await expect(cave.panel.getByRole("alert")).toContainText("The new version is loaded");
    await cave.panel.getByRole("button", { name: "Dismiss" }).click();
    await expect(cave.panel).toContainText("The profile does not allow this exit.");
    await expect(cave.panel).toContainText("Στοκχόλμη");
    await expect(cave.main).toBeDisabled();
    await cave.advance(10_000);
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.commands()).toEqual(["connection.connect"]);
  });

  test("an old list that arrives late does not bring an exit back", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.pick("Στοκχόλμη");
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      const call = agent.call.bind(agent) as (command: string, payload: unknown) => Promise<unknown>;
      let held = false;
      const slow = async (command: string, payload: unknown): Promise<unknown> => {
        const answer = await call(command, payload);
        if (command === "exits.list" && !held) {
          held = true;
          await new Promise<void>((done) => Object.assign(window, { release: done }));
        }
        return answer;
      };
      Object.assign(agent, { call: slow });
      agent.setExits((all) => all);
    });
    await cave.page.waitForFunction(() => "release" in window);
    await removeElsewhere(cave, "exit-sto", false);
    await expect(cave.main).toHaveText("Choose exit");
    await cave.page.evaluate(() => (window as unknown as { release: () => void }).release());
    await cave.find("Στοκχόλμη");
    await expect(cave.row("Στοκχόλμη")).toHaveCount(0);
    await expect(cave.main).toHaveText("Choose exit");
    await expect(cave.panel).toContainText("The exit you selected no longer exists");
    expect(await cave.commands()).toEqual([]);
  });
});
