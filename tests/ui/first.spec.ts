import { Cave, expect, flow, test } from "../../apps/desktop/e2e/harness";

const button = (cave: Cave, name: string | RegExp) => cave.page.getByRole("button", { name, exact: typeof name === "string" });

async function toLastStep(cave: Cave, way: "filters" | "wireguard" | "own"): Promise<void> {
  await expect(cave.page.getByText("Step 1 of 4")).toBeVisible();
  await button(cave, "Continue").click();
  await cave.page.locator(`input[value="${way}"]`).check({ force: true });
  await button(cave, "Continue").click();
  await expect(cave.page.getByText("Step 3 of 4")).toBeVisible();
  await expect(cave.page.locator("main")).toContainText("What will change on this computer");
  await button(cave, "Continue").click();
}
async function addFile(cave: Cave): Promise<void> {
  await button(cave, "Add exit").first().click();
  const dialog = cave.page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Choose file" }).click();
  await dialog.getByRole("button", { name: "Continue" }).click();
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
}
/** The clock of the demo stands still. This is longer than any change takes there. */
const later = (cave: Cave): Promise<void> => cave.advance(3000);
async function chooseProvider(cave: Cave): Promise<void> {
  await cave.page.getByLabel("Provider for what is not blocked").selectOption({ label: "Quad9" });
  await button(cave, "Use this provider").click();
  await cave.page.getByRole("dialog").getByRole("button", { name: "Apply" }).click();
  await expect(cave.page.getByRole("dialog")).toHaveCount(0);
}

// Everything here starts as after an installation: no profile, no exit, nothing chosen.
test.describe("the first run", () => {
  test("a WireGuard file connects from the guide, with exactly what the real service accepts", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    await toLastStep(cave, "wireguard");
    await addFile(cave);
    await cave.page.locator("main").getByRole("button", { name: "Connect", exact: true }).click();
    await expect.poll(() => cave.commands()).toContain("connection.connect");
    await later(cave);
    await expect(cave.page.getByRole("status", { name: "Result" })).toContainText("External exit active");
    await button(cave, "Open the map").click();
    await cave.main.click();
    await expect.poll(() => cave.commands()).toContain("connection.disconnect");
    await later(cave);
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.flow()).toEqual(flow("first-connection"));
  });

  test("without the guide it is one press on Connect after the file", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    await button(cave, "Look around without turning anything on").click();
    await expect(cave.panel).toContainText("VPN");
    await expect(cave.main).toHaveText("Add exit");
    await addFile(cave);
    await expect(cave.main).toHaveText("Connect");
    await cave.main.click();
    await expect.poll(() => cave.commands()).toContain("connection.connect");
    await later(cave);
    await expect(cave.status).toContainText("External exit active");
  });

  test("filters ask first who answers, and then turn on", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    await toLastStep(cave, "filters");
    await expect(button(cave, "Turn filters on")).toBeDisabled();
    expect((await cave.commands()).filter((c) => c.startsWith("connection."))).toEqual([]);
    await chooseProvider(cave);
    await button(cave, "Turn filters on").click();
    await expect.poll(() => cave.commands()).toContain("connection.connect");
    await later(cave);
    await expect(cave.page.getByRole("status", { name: "Result" })).toContainText("Filters on");
    // The service is told that the guide is over, and the map goes on with the same profile.
    await button(cave, "Open the map").click();
    await expect(cave.panel).toContainText("Local filters");
    await cave.main.click();
    await expect.poll(() => cave.commands()).toContain("connection.disconnect");
    await later(cave);
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.flow()).toEqual(flow("first-filters"));
  });

  test("filters without a provider lead to the page where one is chosen", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    await button(cave, "Look around without turning anything on").click();
    await cave.panel.getByRole("button", { name: "Local filters" }).click();
    await cave.panel.getByRole("button", { name: "Open Filters" }).click();
    await expect(cave.page.getByLabel("Provider for what is not blocked")).toBeVisible();
  });

  test("where filters cannot run, the guide says so and nothing offers them", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, platform: "macos-arm64", resolver: "none" });
    await button(cave, "Continue").click();
    await expect(cave.page.locator('input[value="filters"]')).toBeDisabled();
    await expect(cave.page.locator('input[value="wireguard"]')).toBeChecked();
    await expect(cave.page.locator("main")).toContainText("They do not work on this computer");
    await button(cave, "Continue").click();
    await expect(cave.page.getByRole("listitem").filter({ hasText: "Local DNS filters" })).toContainText("The program Unbound is missing");
    await button(cave, "Look around without turning anything on").click();
    await expect(cave.main).toHaveText("Add exit");
    await expect(cave.panel.getByRole("button", { name: "Local filters" })).toHaveCount(0);
    expect((await cave.sent()).filter((s) => s.command === "profiles.save")).toHaveLength(1);
  });

  for (const [lang, next, later, never] of [
    ["en", "Continue", "For phishing and malicious domains you download a list afterwards, on the Filters page.", /dangerous|need nothing else/],
    ["el", "Συνέχεια", "Για phishing και κακόβουλα domains κατεβάζεις μετά μια λίστα, στη σελίδα Φίλτρα.", /επικίνδυνα|τίποτα άλλο/],
  ] as const) {
    test(`the guide promises only the blocking that is there before any download (${lang})`, async ({ cave }) => {
      await cave.open({ lang, fresh: true });
      await button(cave, next).click();
      const way = cave.page.locator("label").filter({ has: cave.page.locator('input[value="filters"]') });
      await expect(way).toContainText(later);
      await expect(way).not.toContainText(never);
    });
  }

  test("the names of the first profiles are in the language that the person chose", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    await cave.page.getByRole("radio", { name: "Ελληνικά" }).check({ force: true });
    await expect(button(cave, "Συνέχεια")).toBeVisible();
    expect(await cave.commands()).not.toContain("profiles.save");
    await button(cave, "Περιήγηση χωρίς ενεργοποίηση").click();
    await expect.poll(async () => JSON.stringify((await cave.sent()).filter((s) => s.command === "profiles.save"))).toContain("Τοπικά φίλτρα");
  });

  for (const [lang, next, text, never] of [
    ["en", "Continue", "so the operating system will not ask you again", /will ask for permission|If you refuse/],
    ["el", "Συνέχεια", "οπότε το λειτουργικό δεν θα σε ρωτήσει ξανά", /θα ζητήσει άδεια|Αν αρνηθείς/],
  ] as const) {
    test(`the guide announces no question of the system, because none comes (${lang})`, async ({ cave }) => {
      await cave.open({ lang, fresh: true });
      for (let step = 1; step < 3; step++) await button(cave, next).click();
      await expect(cave.page.locator("main")).toContainText(text);
      await expect(cave.page.locator("main")).not.toContainText(never);
    });
  }

  test("a refused permission in the last step is explained, and the app stays usable", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, fail: "connection.connect:PERMISSION_DENIED" });
    await toLastStep(cave, "filters");
    await chooseProvider(cave);
    await button(cave, "Turn filters on").click();
    await expect.poll(() => cave.commands()).toContain("connection.connect");
    const problem = cave.page.locator("main").getByRole("alert");
    await expect(problem).toContainText("Network permission was not given");
    // The rights are given once, at the installation. There is nothing to approve now.
    await expect(problem).toContainText("The permission comes with the installation");
    await expect(problem).not.toContainText(/approve/);
    await button(cave, "Look around without turning anything on").click();
    await expect(cave.search).toBeVisible();
    await expect(cave.status).toContainText("VPN is off");
    expect((await cave.commands()).filter((c) => c === "connection.connect")).toHaveLength(1);
  });

  test("can be left at every step without turning anything on, and is offered once", async ({ cave }) => {
    for (const step of [1, 2, 3, 4]) {
      await cave.open({ lang: "en", fresh: true });
      for (let at = 1; at < step; at++) await button(cave, "Continue").click();
      await expect(cave.page.getByText(`Step ${step} of 4`)).toBeVisible();
      await button(cave, "Look around without turning anything on").click();
      await expect(cave.status).toContainText("VPN is off");
      await expect.poll(async () => [...new Set(await cave.commands())].sort()).toEqual(["preferences.patch", "profiles.save"]);
      expect((await cave.sent()).filter((s) => s.command === "preferences.patch").map((s) => s.payload)).toEqual([{ onboardingDone: true }]);
    }
    await cave.open({ lang: "en" });
    await expect(cave.search).toBeVisible();
    await expect(cave.page.getByText("Step 1 of 4")).toHaveCount(0);
  });

  test("the first step asks what this computer may keep, and the answer is a real setting", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true });
    const kept = cave.page.getByRole("region", { name: "What this computer keeps" });
    const history = kept.getByRole("switch", { name: "Local history of measurements" });
    const log = kept.getByRole("switch", { name: "Action log" });
    await expect(kept).toContainText("None of it leaves this computer.");
    // What holds now is shown, not a choice that the guide made up.
    const held = await cave.page.evaluate(async () => (await window.caveDemo!.agent.call("service.status", {})).preferences);
    await expect(history).toHaveAttribute("aria-checked", String(held.historyEnabled));
    await expect(log).toHaveAttribute("aria-checked", String(held.auditLog));
    await history.click();
    await expect(history).toHaveAttribute("aria-checked", String(!held.historyEnabled));
    await log.click();
    await expect(log).toHaveAttribute("aria-checked", String(!held.auditLog));
    expect((await cave.sent()).filter((s) => s.command === "preferences.patch").map((s) => s.payload)).toEqual([{ historyEnabled: !held.historyEnabled }, { auditLog: !held.auditLog }]);
    // It is the setting itself, and not a copy for the guide.
    await button(cave, "Look around without turning anything on").click();
    await cave.page.evaluate(() => (location.hash = "#/settings"));
    await expect(cave.page.getByRole("switch", { name: "Local history of measurements" })).toHaveAttribute("aria-checked", String(!held.historyEnabled));
    await expect(cave.page.getByRole("switch", { name: "Action log" })).toHaveAttribute("aria-checked", String(!held.auditLog));
  });

  test("without the service the guide offers no choice that nobody could keep", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, link: "unreachable" }, "welcome");
    await expect(cave.page.getByText("Step 1 of 4")).toBeVisible();
    await expect(cave.page.getByRole("switch")).toHaveCount(0);
  });

  test("profiles that cannot be stored are a problem with a way on, and not a silent button", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, fail: "profiles.save:INTERNAL" });
    await button(cave, "Look around without turning anything on").click();
    const problem = cave.panel.getByRole("alert");
    await expect(problem).toBeVisible();
    await cave.page.evaluate(() => window.caveDemo!.agent.setFailure("profiles.save", null));
    await problem.getByRole("button", { name: "Try again" }).click();
    await expect(cave.panel).toContainText("VPN");
    await expect(problem).toHaveCount(0);
  });
});

test.describe("through the home gateway", () => {
  test("a joined gateway gets a profile, and both ways through it connect with what the real service accepts", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, gateway: "active" });
    await button(cave, "Look around without turning anything on").click();
    await expect(cave.panel).toContainText("VPN");
    await cave.page.getByRole("button", { name: "Devices" }).click();
    await button(cave, "Make a profile for the gateway").click();
    // Nothing connects before the person says so, and what would be used is on the screen.
    await expect(cave.panel).toContainText("Σπίτι");
    await expect(cave.main).toHaveText("Connect");
    expect(await cave.commands()).not.toContain("connection.connect");
    const connectAndLeave = async (): Promise<void> => {
      await cave.main.click();
      await expect.poll(async () => (await cave.commands()).at(-1)).toBe("connection.connect");
      await later(cave);
      await expect(cave.main).toHaveText("Disconnect");
      await cave.main.click();
      await expect.poll(async () => (await cave.commands()).at(-1)).toBe("connection.disconnect");
      await later(cave);
      await expect(cave.status).toContainText("VPN is off");
    };
    await connectAndLeave();
    await cave.page.getByRole("button", { name: "Profiles" }).click();
    await cave.page.locator('input[value="GATEWAY_EXIT"]').check({ force: true });
    await button(cave, "Check").click();
    await cave.page.getByRole("dialog").getByRole("button", { name: "Apply" }).click();
    await expect(cave.page.getByRole("dialog")).toHaveCount(0);
    await cave.page.getByRole("button", { name: "Connection", exact: true }).first().click();
    await connectAndLeave();
    expect(await cave.flow()).toEqual(flow("home-gateway"));
  });

  test("without a gateway, or with one that has not approved this computer, nothing offers to connect", async ({ cave }) => {
    for (const [gateway, words] of [["none", "You did not join a home gateway"], ["pending", "has not approved this computer yet"]] as const) {
      await cave.open({ lang: "en", gateway });
      await cave.panel.getByRole("button", { name: /Profile/ }).click();
      await cave.page.getByRole("menuitemradio", { name: /Σπίτι/ }).click();
      await expect(cave.panel).toContainText(words);
      await expect(cave.main).toHaveText("Open Devices");
      await cave.main.click();
      await expect(cave.page.getByRole("heading", { level: 1 })).toHaveText("Devices and gateway");
      expect(await cave.commands()).toEqual([]);
    }
  });

  test("a gateway that gives another path says so, and leads to the profile", async ({ cave }) => {
    await cave.open({ lang: "en", gateway: "active" });
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Σπίτι/ }).click();
    await cave.page.evaluate(() => window.caveDemo!.agent.attemptsEnd("GATEWAY_OTHER_ROUTE"));
    await cave.main.click();
    await expect.poll(() => cave.commands()).toContain("connection.connect");
    await later(cave);
    await expect(cave.status).toContainText("VPN is off");
    await expect(cave.panel).toContainText("another path");
    await cave.panel.getByRole("button", { name: "Open the profile" }).click();
    await expect(cave.page.locator('input[value="HOME_GATEWAY"]')).toBeChecked();
  });
});

test.describe("a new profile", () => {
  test("begins from the safe values, and is the one that is open afterwards", async ({ cave }) => {
    await cave.open({ lang: "en" }, "profiles");
    await button(cave, "New profile").click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog.getByRole("button", { name: "Create" })).toBeDisabled();
    await dialog.getByLabel("Name").fill("Travel");
    await dialog.getByRole("button", { name: "Create" }).click();
    await expect(dialog).toBeHidden();
    await expect(cave.page.locator('.picker__item[aria-current="true"]')).toContainText("Travel");
    const { profile } = (await cave.sent())[0]!.payload as { profile: Record<string, unknown> };
    expect(profile["profileId"]).toMatch(/^profile-[0-9a-f]{16}$/);
    expect(profile).toMatchObject({ displayName: "Travel", revision: 0, routingMode: "DIRECT", lanAccess: false, autoConnect: { onLogin: false, onUntrustedWifi: false } });
  });
});
