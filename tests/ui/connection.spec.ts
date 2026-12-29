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

test("a connection that opens says where it goes, in the panel and on the map, and looks dashed until it is there", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const legend = cave.page.getByLabel("Legend");
  await expect(legend).toHaveCount(0);
  await cave.main.click();
  await expect(cave.page.getByTestId("stage")).toBeVisible();
  await expect(cave.panel).toContainText("To: Φρανκφούρτη 1");
  await expect(legend).toContainText("Preview");
  await expect(legend).not.toContainText("Active route");
  await expect(cave.page.locator('[data-tone="ok"][data-testid="fact-exit"]')).toHaveCount(0);
  await cave.advance(20_000);
  await expect(cave.status).toContainText("External exit active");
  await expect(cave.panel).not.toContainText("To:");
  await expect(legend).toContainText("Active route");
  await expect(legend).not.toContainText("Preview");
  // A disconnect goes nowhere.
  await cave.main.click();
  await expect(cave.page.getByTestId("stage")).toBeVisible();
  await expect(cave.panel).not.toContainText("To:");
  await expect(legend).toHaveCount(0);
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

test("a block says that it ends by itself only when it does", async ({ cave }) => {
  const promise = { en: "It goes on by itself when the exit answers.", el: "Θα συνεχίσει μόνο του όταν απαντήσει η έξοδος." };
  const block = (reasonCode: string) => cave.page.evaluate((code) => window.caveDemo!.agent.push({ state: "BLOCKED", activeExitId: null, requestedExitId: "exit-fra", reasonCode: code }), reasonCode);
  await cave.page.setViewportSize({ width: 880, height: 632 });
  for (const lang of ["en", "el"] as const) {
    await cave.open({ scene: "EXIT_ACTIVE", lang });
    for (const code of ["NO_HANDSHAKE", "TIMEOUT"]) {
      await block(code);
      await expect(cave.panel.getByRole("alert"), code).toContainText(promise[lang]);
      // Its text leaves the tools of the map free, also in the smallest window.
      for (const tool of await cave.page.locator(".map__tools button").all()) await tool.click({ trial: true });
    }
    await block("NO_SAFE_EXIT");
    await expect(cave.panel).not.toContainText(promise[lang]);
    // The exit answers again. Nobody pressed anything.
    await cave.show("EXIT_ACTIVE");
    await expect(cave.panel.getByRole("alert")).toHaveCount(0);
    expect(await cave.commands()).toEqual([]);
    // Off is off. There nothing happens by itself, also after an attempt without an answer.
    await cave.show("silent");
    await expect(cave.panel).toContainText("sudo cavectl exit confirm");
    await expect(cave.panel).not.toContainText(promise[lang]);
  }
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
    // A way through the gateway takes no server, and here is no gateway. So nothing offers to connect.
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Σπίτι/ }).click();
    await expect(cave.panel).toContainText("You did not join a home gateway");
    await expect(cave.main).toHaveText("Open Devices");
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

test("what another program did is not blamed on the exit", async ({ cave }) => {
  for (const [lang, what, next, wrong] of [
    ["en", "Another program changed the tunnel.", "close other VPN programs", "another exit"],
    ["el", "Κάποιο άλλο πρόγραμμα άλλαξε τη σήραγγα.", "κλείσε άλλα προγράμματα VPN", "άλλη έξοδο"],
  ] as const) {
    await cave.open({ scene: "changed", lang });
    const notice = cave.panel.getByRole("alert");
    await expect(notice).toContainText(what);
    await expect(notice).toContainText(next);
    await expect(notice).not.toContainText(wrong);
    // After its last attempt the service has it as the reason of the state. A tunnel that somebody removed is the same matter.
    for (const reasonCode of ["TUNNEL_CHANGED", "TUNNEL_DOWN"]) {
      await cave.page.evaluate((code) => window.caveDemo!.agent.push({ reasonCode: code }), reasonCode);
      await expect(notice).toContainText(next);
      await expect(notice).not.toContainText(wrong);
    }
  }
});

test("a pause is offered only while there is something to pause", async ({ cave }) => {
  await cave.open({ scene: "gone", lang: "en" });
  await expect(cave.main).toHaveText("Disconnect");
  await expect(cave.panel.getByRole("button", { name: "Pause" })).toHaveCount(0);
  await cave.open({ scene: "DEGRADED", lang: "en" });
  await expect(cave.panel.getByRole("button", { name: "Pause" })).toBeVisible();
});

test("a tunnel that works without a proven guard says both, and what helps", async ({ cave }) => {
  for (const [lang, title, both, what, helps, off, again] of [
    ["en", "Limited protection", "The tunnel works. It is not proven that nothing leaves beside it.", "Some connections of macOS that are older than Cave VPN go around the protection.", "Restart the computer once.", "Disconnect", "Try again"],
    ["el", "Περιορισμένη προστασία", "Η σήραγγα λειτουργεί. Δεν αποδείχθηκε ότι δεν βγαίνει τίποτα δίπλα της.", "Κάποιες συνδέσεις του macOS, παλιότερες από το Cave VPN, περνούν δίπλα από την προστασία.", "Κάνε μία επανεκκίνηση του υπολογιστή.", "Αποσύνδεση", "Δοκιμή ξανά"],
  ] as const) {
    await cave.open({ scene: "unproven", lang });
    await expect(cave.status).toContainText(title);
    await expect(cave.status).toContainText(both);
    await expect(cave.fact("exit")).toContainText("Φρανκφούρτη 1");
    await expect(cave.fact("exit")).toHaveAttribute("data-tone", "warn");
    await expect(cave.panel).toContainText(`${what} ${helps}`);
    // The connection is there, so nothing asks to make it again.
    await expect(cave.main).toHaveText(off);
    await expect(cave.panel.getByRole("button", { name: again })).toHaveCount(0);
  }
});

test("going on without the check of the IP is offered only after the address service was silent", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.panel.getByRole("button", { name: /Profile/ }).click();
  await cave.page.getByRole("menuitemradio", { name: /Συνδυασμένη/ }).click();
  const without = cave.panel.getByRole("button", { name: "Connect without an IP check" });
  await expect(cave.main).toHaveText("Connect");
  await expect(without).toHaveCount(0);
  await cave.page.evaluate(() => window.caveDemo!.agent.attemptsEnd("VERIFIER_UNREACHABLE"));
  await cave.main.click();
  await expect.poll(() => cave.commands()).toEqual(["connection.connect"]);
  await cave.advance(5000);
  await expect(cave.panel).toContainText("Nothing was connected");
  await without.click();
  await expect.poll(async () => (await cave.sent()).map((one) => one.payload)).toEqual([
    { profileId: "prof-combined", exitId: "exit-fra" },
    { profileId: "prof-combined", exitId: "exit-fra", allowUnverifiedExitIp: true },
  ]);
});

test.describe("window, tray and details speak about the same action", () => {
  type Cave = import("../../apps/desktop/e2e/harness").Cave;
  /** Everything on the screen and in the tray that says what is going on, read at one moment. */
  const seen = (cave: Cave) =>
    cave.page.evaluate(async () => {
      const { agent } = window.caveDemo!;
      const { state, operation } = await agent.call("core.snapshot", {});
      const text = (selector: string): string | null => document.querySelector(selector)?.textContent ?? null;
      const tray = agent.tray.at(-1) as { state: string; action: string; exit: string | null };
      const id = operation?.operationId ?? null;
      const of = (selector: string): boolean => document.querySelector(selector)?.getAttribute("data-operation") === id;
      return {
        state,
        step: text('[data-testid="operation-stage"]'),
        progress: text('[data-testid="stage"]'),
        // The same words and the same ID, or not.
        same: {
          title: text('[data-testid="status"]')!.includes(tray.state),
          action: text('[data-testid="main-action"]') === tray.action,
          panel: of('[data-testid="panel"]'),
          details: of(".details [data-operation]") && (text(".details [data-operation]") ?? "").includes(id!),
        },
        tray: { state: tray.state, action: tray.action, exit: tray.exit },
        id,
      };
    });
  const same = { title: true, action: true, panel: true, details: true };

  async function start(cave: Cave, scene: "OFF" | "EXIT_ACTIVE"): Promise<void> {
    await cave.page.setViewportSize({ width: 1440, height: 900 });
    await cave.open({ scene, lang: "en" });
    await cave.page.getByRole("button", { name: "Details" }).click();
    await expect(cave.page.locator(".details h3").first()).toBeVisible();
  }

  test("at every step of a connection", async ({ cave }) => {
    await start(cave, "OFF");
    await cave.main.click();
    const steps = [
      ["CONNECTING", "Checking before the change", "Creating a secure connection"],
      ["CONNECTING", "Turning the leak block on", "Creating a secure connection"],
      ["CONNECTING", "Opening the tunnel", "Creating a secure connection"],
      ["CHECKING", "Checking the exit and DNS", "Checking the exit and DNS"],
    ] as const;
    const ids = new Set<string | null>();
    for (const [state, step, title] of steps) {
      await expect.poll(() => seen(cave), step).toMatchObject({ state, step, progress: step, same, tray: { state: title, action: "Cancel", exit: null } });
      ids.add((await seen(cave)).id);
      await cave.advance(350);
    }
    await expect.poll(() => seen(cave)).toMatchObject({ state: "EXIT_ACTIVE", step: "Done", progress: null, same, tray: { state: "External exit active", action: "Disconnect", exit: "Φρανκφούρτη 1" } });
    ids.add((await seen(cave)).id);
    expect(ids.size).toBe(1);
  });

  test("while an attempt is cancelled, and when a change goes back to the connection before it", async ({ cave }) => {
    await start(cave, "OFF");
    await cave.main.click();
    await cave.advance(700);
    const { id } = await seen(cave);
    await cave.main.click();
    await expect.poll(() => seen(cave)).toMatchObject({ id, state: "DISCONNECTING", step: "Cancelled", progress: null, same, tray: { state: "Disconnecting and checking settings", exit: null } });
    await cave.advance(350);
    await expect.poll(() => seen(cave)).toMatchObject({ id, state: "OFF", step: "Cancelled", same, tray: { state: "VPN is off", action: "Connect", exit: null } });

    await start(cave, "EXIT_ACTIVE");
    await cave.pick("Στοκχόλμη");
    await cave.main.click();
    await cave.advance(350);
    await expect.poll(() => seen(cave)).toMatchObject({ state: "CONNECTING", same, tray: { action: "Cancel", exit: null } });
    const change = (await seen(cave)).id;
    await cave.main.click();
    await cave.advance(350);
    await expect.poll(() => seen(cave)).toMatchObject({ id: change, state: "EXIT_ACTIVE", step: "Cancelled", same, tray: { state: "External exit active", action: "Disconnect", exit: "Φρανκφούρτη 1" } });
  });

  test("when the connection is lost, blocked and tried again", async ({ cave }) => {
    await start(cave, "OFF");
    await cave.main.click();
    await cave.advance(2000);
    await expect.poll(() => seen(cave)).toMatchObject({ state: "EXIT_ACTIVE", same });
    const { id } = await seen(cave);
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      agent.push({ state: "BLOCKED", activeExitId: null, reasonCode: "TUNNEL_LOST" });
    });
    // The action that led here is over. The block is a state and no new action, so nobody invents one.
    await expect.poll(() => seen(cave)).toMatchObject({ id, state: "BLOCKED", step: "Done", progress: null, same, tray: { state: "Internet is cut for protection", action: "Try again", exit: null } });
    await cave.main.click();
    await expect.poll(() => seen(cave)).toMatchObject({ state: "CONNECTING", step: "Checking before the change", progress: "Checking before the change", same, tray: { action: "Cancel" } });
    expect((await seen(cave)).id).not.toBe(id);
  });
});
