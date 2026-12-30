import { Cave, PAGES, expect, test, travel } from "../../apps/desktop/e2e/harness";

const button = (cave: Cave, name: string | RegExp) => cave.page.getByRole("button", { name, exact: typeof name === "string" });

test.describe("filters", () => {
  test("a category without a list cannot be switched on, and the list comes only after consent", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const phishing = cave.page.getByTestId("category-phishing");
    await expect(phishing.getByRole("switch")).toBeDisabled();
    await phishing.getByRole("button", { name: "Download list" }).click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("The publisher sees your IP");
    expect(await cave.commands()).toEqual([]);
    await dialog.getByRole("button", { name: "Download list" }).click();
    await expect.poll(() => cave.commands()).toContain("filters.update");
  });

  test("says why a domain is blocked and offers an exception that ends", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const section = cave.page.getByRole("region", { name: "Why is it blocked?" });
    await section.getByLabel("Domain").fill("https://ads.example.org/banner");
    await section.getByRole("button", { name: "Check" }).click();
    const answer = cave.page.getByTestId("why-answer");
    await expect(answer).toContainText("Blocked");
    await expect(answer).toContainText("Cave VPN baseline");
    await answer.getByRole("button", { name: "Temporary exception" }).click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("It will end");
    await dialog.getByRole("button", { name: "Add exception" }).click();
    await expect(dialog).toBeHidden();
    expect((await cave.sent()).at(-1)).toMatchObject({ command: "exceptions.add", payload: { domain: "ads.example.org" } });
    await expect(cave.page.getByRole("rowheader", { name: "ads.example.org" })).toBeVisible();
  });

  test("says that a list is old, and leaves it on", async ({ cave }) => {
    await cave.open({ lang: "en", oldlists: "" }, "filters");
    const ads = cave.page.getByTestId("category-ads");
    await expect(ads).toContainText("Old list");
    await expect(ads).toContainText("This list was last updated: ");
    await expect(ads.getByRole("switch")).toHaveAttribute("aria-checked", "true");
    await expect(ads.getByRole("button", { name: "Update" })).toBeEnabled();
    // It came with the app, so there is no day of a download to name.
    await expect(cave.page.getByTestId("category-trackers")).toContainText("The list that came with the app has become old.");
    await expect(cave.page.getByTestId("category-phishing")).not.toContainText("Old list");
    // Nothing is downloaded before somebody asks for it.
    expect((await cave.sent()).filter((x) => x.command === "filters.update")).toEqual([]);
  });

  test("names your own rule when that one blocks", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    await cave.page.evaluate(() => window.caveDemo!.agent.call("personalRules.add", { domain: "example.net", includeSubdomains: true }));
    const section = cave.page.getByRole("region", { name: "Why is it blocked?" });
    await section.getByLabel("Domain").fill("shop.example.net");
    await section.getByRole("button", { name: "Check" }).click();
    const answer = cave.page.getByTestId("why-answer");
    await expect(answer).toContainText("*.example.net");
    await expect(answer).not.toContainText("Cave VPN baseline");
    await expect(answer.getByRole("button", { name: "Temporary exception" })).toHaveCount(0);
  });

  test("an exception that ends leaves the page by itself, and so does the answer it gave", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const section = cave.page.getByRole("region", { name: "Why is it blocked?" });
    const answer = cave.page.getByTestId("why-answer");
    await section.getByLabel("Domain").fill("ads.example.org");
    await section.getByRole("button", { name: "Check" }).click();
    await answer.getByRole("button", { name: "Temporary exception" }).click();
    await cave.page.getByRole("dialog").getByRole("button", { name: "Add exception" }).click();
    await expect(answer).toContainText("One of your exceptions applies");
    const added = await cave.sent();
    const { minutes } = added.at(-1)!.payload as { minutes: number };
    const row = cave.page.getByRole("row").filter({ hasText: "ads.example.org" });

    await cave.advance(minutes * 60_000 - 1000);
    await expect(row).toContainText("Ends");
    await expect(answer).toContainText("Allowed");
    await cave.advance(1000);
    await expect(row).toHaveCount(0);
    await expect(answer).toContainText("Blocked");
    await expect(answer).not.toContainText("One of your exceptions applies");
    expect(await cave.sent()).toEqual(added);
  });

  test("an exception reads as ended at its very second, also when the service is silent", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const row = cave.page.getByRole("row").filter({ hasText: "cdn.example.org" });
    await cave.advance(3_000_000 - 1000);
    await expect(row).toContainText("Ends");
    await cave.link("unreachable");
    await cave.advance(1000);
    await expect(row).toContainText("Ended");
    await expect(row).not.toContainText("Ends");
  });

  test("setting the clock back makes no exception longer, here or in the time that is left", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const row = cave.page.getByRole("row").filter({ hasText: "cdn.example.org" });
    await expect(row).toContainText("Ends 12:50, in 50:00");
    await cave.advance(1_200_000);
    await cave.page.evaluate(() => window.caveDemo!.clock.turn(-3_600_000));
    await cave.advance(10_000);
    // The service counts the running time, so 29:50 are left and not an hour more.
    await expect(row).toContainText("Ends 11:50, in 29:50");
    await cave.advance(1_790_000);
    await expect(row).toContainText("Ended");
  });

  test("names what was wrong with a domain and asks nobody", async ({ cave }) => {
    await cave.open({ lang: "en" }, "filters");
    const section = cave.page.getByRole("region", { name: "Why is it blocked?" });
    await section.getByLabel("Domain").fill("not a domain");
    await section.getByRole("button", { name: "Check" }).click();
    await expect(section).toContainText("Write a full name, such as example.org.");
    await expect(section.getByLabel("Domain")).toHaveAttribute("aria-invalid", "true");
    expect(await cave.page.evaluate(() => window.caveDemo!.agent.log.some((l) => l.command === "dns.explain"))).toBe(false);
  });
});

test.describe("changes with a preview", () => {
  test("a new rule shows its difference first, then waits for a confirmation, and time undoes it", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    await button(cave, "New rule").click();
    const dialog = cave.page.getByRole("dialog");
    // Only what the service can do is offered: it allows from this computer and nothing else.
    await expect(dialog).toContainText("lets this computer use one service on the local network");
    await expect(dialog.getByRole("radio")).toHaveCount(0);
    await expect(dialog.getByLabel("From", { exact: true })).toHaveCount(0);
    await dialog.getByLabel("To", { exact: true }).fill("8.8.8.8");
    await dialog.getByLabel("Reason").fill("Printer");
    await dialog.getByRole("button", { name: "Check" }).click();
    await expect(dialog).toContainText("Write a local address or network");
    expect(await cave.commands()).toEqual([]);
    await dialog.getByLabel("To", { exact: true }).fill("192.168.1.50");
    await dialog.getByRole("button", { name: "Check" }).click();
    await expect.poll(() => cave.commands()).toEqual(["policy.preview"]);
    expect((await cave.sent())[0]!.payload).toMatchObject({ rule: { source: "this-device", action: "allow" } });
    await cave.page.getByRole("dialog").getByRole("button", { name: /Apply/ }).click();
    await expect.poll(() => cave.commands()).toEqual(["policy.preview", "policy.apply"]);
  });

  test("a change that was undone without the person says so until it is read", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    const pending = (changeId: string): Promise<void> =>
      cave.page.evaluate((id) => {
        const { agent } = window.caveDemo!;
        agent.emit("policy.pending", { changeId: id, expiresAt: new Date(Date.now() + 60_000).toISOString(), remainingSeconds: 60 });
      }, changeId);
    const settle = (changeId: string, outcome: "confirmed" | "rolled-back"): Promise<void> => cave.page.evaluate(([id, how]) => window.caveDemo!.agent.emit("policy.settled", { changeId: id, outcome: how }), [changeId, outcome] as const);
    const undone = cave.page.getByRole("alert").filter({ hasText: "The change was undone" });
    await pending("change-1");
    await expect(button(cave, "Keep the change")).toBeVisible();
    await settle("change-1", "rolled-back");
    await expect(undone).toContainText("the earlier settings are in force again");
    // Somebody who was away for an hour, or on another page, reads it as well.
    await cave.advance(3_600_000);
    await cave.page.evaluate(() => (location.hash = "#/filters"));
    await expect(cave.page.getByRole("heading", { level: 1 })).toHaveText("Filters");
    await expect(undone).toBeVisible();
    await undone.getByRole("button", { name: "Dismiss" }).click();
    await expect(undone).toHaveCount(0);
    await expect(cave.page.locator("#main")).toBeFocused();

    // A new question takes the place of an old answer.
    await pending("change-2");
    await settle("change-2", "rolled-back");
    await expect(undone).toBeVisible();
    await pending("change-3");
    await expect(undone).toHaveCount(0);
    // Who takes it back knows it, and who keeps it too.
    await button(cave, "Go back now").click();
    await expect(cave.page.getByText("The earlier settings are back.")).toBeVisible();
    await expect(undone).toHaveCount(0);
    await pending("change-4");
    await settle("change-4", "confirmed");
    await expect(cave.page.getByText("The change was kept.")).toBeVisible();
    await expect(undone).toHaveCount(0);
  });

  test("a rule that was given for another network does not read as if it opened something here", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", moved: true }, "firewall");
    const rules = cave.page.getByRole("region", { name: "Rules", exact: true }).first();
    const [office, television] = [rules.getByRole("row").filter({ hasText: "192.168.1.40" }), rules.getByRole("row").filter({ hasText: "192.168.1.60" })];
    // The reason stands below its rule and belongs to it for a screen reader too.
    await expect(office).toHaveAccessibleDescription(/The rule was given for another network and opens nothing here/);
    await expect(television).toHaveAccessibleDescription(/Remove it and add it again on the network where you need it\./);
    for (const row of [office, television]) {
      await expect(row).toContainText("Not in force now");
      await expect(row).not.toContainText("Allow");
      await expect(row.getByRole("button", { name: /Remove/ })).toBeEnabled();
    }
    // The identity of a network means nothing to a person.
    await expect(cave.page.locator("main")).not.toContainText("net-");
  });

  test("a rule without a network is added again on this one, through the same preview", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", moved: true }, "firewall");
    const again = cave.page.getByRole("button", { name: /Add again here/ });
    await expect(again).toHaveCount(1);
    await again.click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("The old rule stays in the list");
    await expect(dialog).toContainText("Wi-Fi and cable in the same home are two different networks.");
    await expect(dialog.getByLabel("To", { exact: true })).toHaveValue("192.168.1.60");
    await expect(dialog.getByLabel("Service")).toHaveValue("cast");
    expect(await cave.commands()).toEqual([]);
    await dialog.getByRole("button", { name: "Check" }).click();
    await expect(dialog).toContainText("192.168.1.60, Casting to a TV");
    await expect(dialog).toContainText("The rule applies only on the network you are on now");
    await expect(dialog).toContainText("The rule does not end by itself");
    await dialog.getByRole("button", { name: /Apply/ }).click();
    const rows = cave.page.getByRole("row").filter({ hasText: "192.168.1.60" });
    await expect(rows).toHaveCount(2);
    await expect(rows.filter({ hasText: "Allow" })).toHaveCount(1);
    await expect(rows.filter({ hasText: "Not in force now" })).toHaveCount(1);
    expect(await cave.commands()).toEqual(["policy.preview", "policy.apply"]);
  });

  test("a change during a pause says when it begins to count", async ({ cave }) => {
    await cave.open({ scene: "PAUSED", lang: "en" }, "profiles");
    await cave.page.getByLabel("Name").fill("Travel");
    await button(cave, "Check").click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("It applies as soon as the pause is over");
    await expect(dialog).toContainText("Travel");
  });

  test("a rule stops reading as open when the computer moves to another network", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    const office = cave.page.getByRole("row").filter({ hasText: "192.168.1.40" });
    await expect(office).toContainText("Allow");
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      agent["rules"] = agent["rules"].map((rule) => (rule.builtin ? rule : { ...rule, inactiveReason: "RULE_OTHER_NETWORK" }));
    });
    await cave.show("CHECKING");
    await expect(office).toContainText("Not in force now");
    await expect(office).not.toContainText("Allow");
  });

  test("a rule of your own that ends leaves the page by itself", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    const office = cave.page.getByRole("row").filter({ hasText: "192.168.1.40" });
    await cave.advance(3 * 3_600_000 - 1000);
    await expect(office).toContainText("Allow");
    await cave.advance(1000);
    await expect(office).toHaveCount(0);
    await expect(cave.page.getByRole("main")).toContainText("You have not added a rule.");
    expect(await cave.commands()).toEqual([]);
  });

  test("a rule that has ended never reads as open, also when the service is silent", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    const office = cave.page.getByRole("row").filter({ hasText: "192.168.1.40" });
    await cave.advance(3 * 3_600_000 - 1000);
    await cave.link("unreachable");
    await expect(office).toContainText("Allow");
    await cave.advance(1000);
    await expect(office).toContainText("Ended");
    await expect(office).toContainText("Not in force now");
    await expect(office).not.toContainText("Allow");
  });

  test("the basic guarantees are visible and have no switch", async ({ cave }) => {
    await cave.open({ lang: "en" }, "firewall");
    const basic = cave.page.getByRole("region", { name: "Basic guarantees" }).first();
    await expect(basic).toContainText("Traffic to the Internet goes through the VPN only");
    await expect(basic).toContainText("Address from the network (DHCP)");
    await expect(basic.getByRole("button")).toHaveCount(0);
    await expect(basic.getByRole("switch")).toHaveCount(0);
  });

  test("a change that waits is visible on every page and runs out honestly", async ({ cave }) => {
    await cave.open({ scene: "pending", lang: "en" });
    const confirm = cave.page.getByRole("button", { name: /Keep/ });
    await expect(confirm).toBeVisible();
    await cave.page.evaluate(() => (window.location.hash = "#/settings"));
    await expect(confirm).toBeVisible();
    await confirm.click();
    await expect.poll(() => cave.commands()).toEqual(["policy.confirm"]);
  });

  test("a profile keeps its draft over pages, checks it and names problems at their fields", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    await cave.page.getByLabel("Name").fill("");
    await expect(cave.page.getByText("Write a name.")).toBeVisible();
    await cave.page.getByLabel("Name").fill("Travel");
    await cave.page.evaluate(() => (window.location.hash = "#/help"));
    await expect(cave.page.getByRole("heading", { level: 1 })).toHaveText("Help");
    await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
    await expect(cave.page.getByLabel("Name")).toHaveValue("Travel");
    expect(await cave.commands()).toEqual([]);
    await button(cave, "Check").click();
    await expect.poll(() => cave.commands()).toEqual(["policy.preview"]);
  });

  test("the check of a profile says what it does on the network of now", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    await cave.page.getByLabel("Name").fill("Travel");
    await button(cave, "Check").click();
    const here = cave.page.getByRole("dialog").getByRole("region", { name: "On this network" });
    await expect(here.getByRole("listitem")).toHaveText(["On this network it connects only when you ask for it.", /^While you are connected, you do not reach the other devices of this network/]);
    await expect(cave.page.getByRole("dialog")).not.toContainText("cannot connect yet");
  });

  test("a profile says what it stops when the protection is lost, and what stays open", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    const main = cave.page.locator("main");
    const texts = {
      "Εξωτερική έξοδος": "If the tunnel drops, the Internet is cut until it is back or you disconnect. Traffic leaves without the VPN during a pause, after a restart of the computer and when the first connection fails.",
      Ταινία: "Strict protection: the Internet is cut until protection is back.",
      "Τοπικά φίλτρα": "This profile opens no tunnel. Traffic leaves without the VPN, and a pause is allowed.",
    };
    for (const [name, text] of Object.entries(texts)) {
      await main.locator("nav button").filter({ hasText: name }).click();
      // Beside the choice, and once more in the summary.
      await expect(main.getByText(text)).toHaveCount(2);
    }
  });

  for (const [lang, title, text, block, decide] of [
    ["en", "On Windows the block does not hold virtual machines", "What runs in Hyper-V, and perhaps in WSL 2 or Windows Sandbox, can reach the Internet even while it is cut for every other program.", "Block", "I decide"],
    ["el", "Στα Windows ο αποκλεισμός δεν κρατά τις εικονικές μηχανές", "Ό,τι τρέχει στο Hyper-V, και ίσως στο WSL 2 ή στο Windows Sandbox, μπορεί να βγει στο Internet", "Αποκλεισμός", "Απόφαση δική μου"],
  ] as const) {
    test(`on Windows the choice of a block says that virtual machines are not held (${lang})`, async ({ cave }) => {
      await cave.open({ scene: "OFF", lang, platform: "windows-x64" }, "profiles");
      const main = cave.page.locator("main");
      const note = main.locator(".cv-alert").filter({ hasText: title });
      for (const choice of [block, decide]) {
        await main.getByRole("radio", { name: choice, exact: true }).check({ force: true });
        await expect(note, choice).toContainText(text);
      }
      // Without a tunnel there is no block that could promise too much.
      await main.locator('input[value="LOCAL_FILTER"]').check({ force: true });
      await expect(note).toHaveCount(0);
    });
  }

  test("no other system speaks of virtual machines that are not held", async ({ cave }) => {
    for (const platform of ["linux-x64", "macos-arm64"]) {
      await cave.open({ scene: "OFF", lang: "en", platform }, "profiles");
      await expect(cave.page.getByRole("radio", { name: "I decide" })).toBeAttached();
      await expect(cave.page.locator("main")).not.toContainText("Hyper-V");
    }
  });

  test("a trusted network is chosen by its identity and not by its name", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    const automatic = cave.page.getByRole("region", { name: "Automatic connection" }).first();
    for (const choice of await automatic.getByRole("switch").all()) await expect(choice).not.toBeChecked();
    await automatic.getByRole("switch", { name: /Wi-Fi/ }).check({ force: true });
    const trusted = cave.page.getByRole("group", { name: "Networks I trust" });
    await trusted.getByRole("checkbox", { name: /Γραφείο/ }).check({ force: true });
    await button(cave, "Check").click();
    await expect.poll(() => cave.commands()).toEqual(["policy.preview"]);
    const [preview] = await cave.sent();
    expect(preview!.payload).toMatchObject({ kind: "profile", profile: { autoConnect: { onLogin: false, onUntrustedWifi: true, trustedNetworkIds: ["net-1"] } } });
  });

  test("one trusted network in place of another is a change that can be applied", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    await cave.page.getByRole("region", { name: "Automatic connection" }).first().getByRole("switch", { name: /Wi-Fi/ }).check({ force: true });
    const networks = cave.page.getByRole("group", { name: "Networks I trust" }).getByRole("checkbox");
    const review = cave.page.getByRole("dialog");
    await networks.nth(0).check({ force: true });
    await button(cave, "Check").click();
    await review.getByRole("button", { name: "Apply" }).click();
    await expect(review).toHaveCount(0);
    await networks.nth(0).uncheck({ force: true });
    await networks.nth(1).check({ force: true });
    await button(cave, "Check").click();
    // The number is the same, so the line has to say that the networks are not.
    await expect(review.locator(".diff__line")).toHaveCount(1);
    await expect(review.locator(".diff__line")).toContainText("Networks you trust");
    await expect(review.locator(".diff__line")).toContainText("1 (not the same as before)");
    await expect(review.locator(".diff__line")).toContainText("Lowers protection");
    await review.getByRole("button", { name: "Apply" }).click();
    await expect(review).toHaveCount(0);
  });

  test("combined protection locks its safety fields and says so", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "profiles");
    await cave.page.getByRole("radio", { name: "Combined protection" }).check({ force: true });
    await expect(cave.page.getByRole("switch", { name: "Block without a confirmed IP" })).toBeChecked();
    await expect(cave.page.getByRole("switch", { name: "Block without a confirmed IP" })).toBeDisabled();
    await expect(cave.page.getByText("Locked by Combined protection.").first()).toBeVisible();
  });
});

test("the program that answers DNS is named, and what is wrong with it is said where it matters", async ({ cave }) => {
  const says = { bundled: "Unbound 1.26.3, from Cave VPN", system: "Unbound 1.19.2, from the system", checking: "has not answered yet", broken: "Local filters cannot run", none: "Local filters need it" };
  const warns = { bundled: null, system: null, checking: null, broken: "Unbound does not work", none: "The program Unbound is missing" };
  for (const resolver of ["bundled", "system", "checking", "broken", "none"] as const) {
    await cave.open({ lang: "en", resolver }, "devices");
    await expect(cave.page.locator("main")).toContainText(says[resolver]);
    const ability = cave.page.getByRole("row", { name: /Local DNS filters/ });
    if (resolver === "none") await expect(ability).toContainText("The program Unbound is missing");
    else await expect(ability).not.toContainText("Unbound");
    await cave.open({ lang: "en", resolver }, "filters");
    await expect(cave.page.getByRole("heading", { name: "Categories" })).toBeVisible();
    const alert = cave.page.locator("main .cv-alert").filter({ hasText: "Unbound" });
    if (warns[resolver]) await expect(alert).toContainText(warns[resolver]);
    else await expect(alert).toHaveCount(0);
  }
  await cave.open({ lang: "en", resolver: "broken" }, "filters");
  await cave.page.getByRole("button", { name: "Recovery steps" }).click();
  await expect(cave.page).toHaveURL(/#\/recovery$/);
});

test.describe("a computer without strict protection", () => {
  const mac = { lang: "en", platform: "macos-arm64" } as const;
  const why = "macOS cannot close the network before it opens";

  test("offers neither strict nor combined protection, and says why", async ({ cave }) => {
    await cave.open(mac, "profiles");
    await expect(cave.page.getByRole("radio", { name: "Combined protection" })).toBeDisabled();
    await expect(cave.page.getByRole("radio", { name: "Block", exact: true })).toBeDisabled();
    await expect(cave.page.locator("main")).toContainText(why);
    await cave.open({ lang: "en" }, "profiles");
    await expect(cave.page.getByRole("radio", { name: "Combined protection" })).toBeEnabled();
    await expect(cave.page.getByRole("radio", { name: "Block", exact: true })).toBeEnabled();
    await expect(cave.page.locator("main")).not.toContainText(why);
  });

  test("says it before connecting with a profile that came from elsewhere, and never weakens it", async ({ cave }) => {
    await cave.open(mac);
    await cave.panel.locator(".panel__pick").click();
    await cave.page.getByRole("menuitem", { name: /Ταινία/ }).or(cave.page.getByRole("menuitemradio", { name: /Ταινία/ })).click();
    await expect(cave.main).toBeDisabled();
    await expect(cave.panel).toContainText("The profile asks for strict protection");
    await expect(cave.panel).toContainText(why);
    await cave.panel.getByRole("button", { name: "Open the profile" }).click();
    // The same profile is open, it still asks for strict protection, and only the person can change that.
    await expect(cave.page.getByLabel("Name", { exact: true })).toHaveValue("Ταινία");
    await expect(cave.page.getByRole("radio", { name: "Block", exact: true })).toBeChecked();
    await cave.page.getByLabel("Name", { exact: true }).fill("Movies");
    await cave.page.getByRole("button", { name: "Check", exact: true }).click();
    await expect(cave.page.getByRole("radio", { name: "I decide" })).toBeFocused();
    expect(await cave.commands()).toEqual([]);
    await cave.page.getByRole("radio", { name: "I decide" }).check({ force: true });
    await cave.page.getByRole("button", { name: "Check", exact: true }).click();
    await expect.poll(() => cave.commands()).toContain("policy.preview");
  });
});

test.describe("the gateway administrator", () => {
  const panel = (cave: Cave) => cave.page.locator("dialog.gateway-window");
  const signIn = async (cave: Cave, language: "el" | "en" = "en"): Promise<void> => {
    await cave.open({ lang: language, gateway: "active" }, "devices");
    await cave.page.getByLabel(language === "en" ? "Administrator password" : "Κωδικός διαχειριστή").fill("demo");
    await cave.page.keyboard.press("Enter");
    await expect(panel(cave).getByRole("heading", { level: 1 })).toHaveText(language === "en" ? "Everything works" : "Όλα λειτουργούν");
  };
  const page = async (cave: Cave, name: string): Promise<void> => {
    await panel(cave).getByRole("link", { name }).click();
    await expect(panel(cave).getByRole("heading", { level: 1, name })).toBeVisible();
  };
  type Sent = { method: string; path: string; body?: Record<string, unknown>; idempotencyKey?: string };
  const asked = async (cave: Cave, part: string): Promise<Sent[]> => (await cave.sent()).filter((s) => s.command === "gatewayAdmin.request").map((s) => s.payload as Sent).filter((r) => r.path.includes(part));

  test("signs in, and the password stays nowhere", async ({ cave }) => {
    await cave.open({ lang: "en", gateway: "active" }, "devices");
    const field = cave.page.getByLabel("Administrator password");
    await expect(field).toHaveAttribute("type", "password");
    await field.fill("wrong-one");
    await button(cave, "Administrator sign-in").click();
    await expect(cave.page.getByRole("alert")).toContainText("The password was not accepted");
    await expect(field).toHaveValue("");
    await field.fill("demo");
    await field.press("Enter");
    await expect(panel(cave).getByRole("heading", { level: 1 })).toHaveText("Everything works");
    const left = await cave.page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }) + document.documentElement.outerHTML);
    expect(left).not.toContain("wrong-one");
    expect(left).not.toContain('value="demo"');
  });

  test("closes the window without ending the session, and Escape closes only what is in front", async ({ cave }) => {
    await signIn(cave);
    await page(cave, "Devices");
    await panel(cave).getByRole("button", { name: /Φορητός/ }).click();
    await expect(panel(cave).getByLabel("Name of the device")).toBeVisible();
    await panel(cave).getByLabel("Name of the device").press("Escape");
    await expect(panel(cave).getByLabel("Name of the device")).toHaveCount(0);
    await expect(panel(cave)).toBeVisible();
    await cave.page.keyboard.press("Escape");
    await expect(panel(cave)).toHaveCount(0);
    const open = button(cave, "Open the administration");
    await expect(open).toBeFocused();
    expect(await cave.commands()).not.toContain("gatewayAdmin.close");
    await open.click();
    await expect(panel(cave).getByRole("heading", { level: 1 })).toHaveText("Everything works");
    await panel(cave).getByRole("button", { name: "Sign out" }).click();
    await expect(cave.page.getByLabel("Administrator password")).toBeFocused();
    expect(await cave.commands()).toContain("gatewayAdmin.close");
    expect(await asked(cave, "/v1/session")).toMatchObject([{ method: "POST" }, { method: "DELETE" }]);
  });

  test("invites a device, compares the code and waits for the device itself", async ({ cave }) => {
    await signIn(cave);
    await page(cave, "Devices");
    await panel(cave).getByRole("button", { name: "Invite a device" }).click();
    const dialog = cave.page.getByRole("dialog", { name: "Invite a device" });
    await dialog.getByLabel("Name of the device").fill("Tablet");
    await dialog.getByRole("button", { name: "Create the invitation" }).click();
    const made = cave.page.getByRole("dialog", { name: "Tablet" });
    await expect(made).toContainText("press “Add gateway” and paste it");
    await expect(made.getByText(/^cavevpn-invite:/)).toBeVisible();
    await expect(made).toContainText("ends in 5:00");
    await made.getByLabel("The device's public key").fill("too short");
    await expect(made.getByRole("button", { name: "It matches, accept the device" })).toBeDisabled();
    await made.getByLabel("The device's public key").fill(`${"A".repeat(42)}E=`);
    await made.getByRole("button", { name: "It matches, accept the device" }).click();
    await expect(made).toContainText("3. Confirm on the device");
    expect(await asked(cave, "enrollments")).toMatchObject([
      { method: "POST", path: "/v1/enrollments", body: { name: "Tablet", groupId: "family" } },
      { method: "POST", path: "/v1/enrollments/dev-new-1/confirm", body: { publicKey: `${"A".repeat(42)}E=` } },
    ]);
  });

  test("shows a change before it is made, and it goes back when nobody confirms", async ({ cave }) => {
    await signIn(cave);
    await page(cave, "Paths");
    const group = panel(cave).getByRole("combobox", { name: /Οικογένεια/ });
    const trial = panel(cave).getByRole("region", { name: "The change is on trial" });
    const change = async (): Promise<void> => {
      await group.selectOption({ label: "Μόνο φίλτρα" });
      await panel(cave).getByRole("button", { name: "See the change" }).click();
      const seen = cave.page.getByRole("dialog").filter({ hasText: "What changes" }).last();
      await expect(seen).toContainText("Which devices are affected");
      await seen.getByRole("button", { name: "Apply" }).click();
      await expect(trial).toBeVisible();
    };
    await change();
    await cave.advance(61_000);
    await expect(panel(cave)).toContainText("the gateway went back to the previous settings");
    await change();
    await panel(cave).getByRole("button", { name: "Keep the change" }).click();
    await expect(trial).toHaveCount(0);
    expect((await asked(cave, "changes")).map((r) => r.path.split("/").at(-1))).toEqual(["preview", "apply", "preview", "apply", "confirm"]);
  });

  test("a session that ends by itself says so and asks for the password again", async ({ cave }) => {
    await signIn(cave);
    await cave.advance(30 * 60_000 + 1000);
    await expect(panel(cave)).toHaveCount(0);
    await expect(cave.page.getByRole("region", { name: "Gateway administration" })).toContainText("The session has ended");
    await expect(cave.page.getByLabel("Administrator password")).toBeVisible();
  });

  test("revoking this computer after five minutes asks for the password, does it once and ends here", async ({ cave }) => {
    await signIn(cave);
    await page(cave, "Devices");
    await expect(panel(cave).getByRole("button", { name: /Φορητός/ })).toContainText("This computer");
    await cave.advance(5 * 60_000 + 1000);
    await panel(cave).getByRole("button", { name: /Φορητός/ }).click();
    await panel(cave).getByRole("button", { name: "Revoke access" }).click();
    const dialog = cave.page.getByRole("dialog", { name: /Revoke/ });
    await expect(dialog).toContainText("This is the computer you are using");
    await dialog.getByRole("button", { name: "Revoke access" }).click();
    const again = cave.page.getByRole("dialog").filter({ has: cave.page.locator("input[type=password]") }).last();
    await again.locator("input[type=password]").fill("demo");
    await again.locator("input[type=password]").press("Enter");
    // This computer ended its own access, so there is nothing left to administer from here.
    await expect(panel(cave)).toHaveCount(0);
    await expect(cave.page.locator("main")).toContainText("Access was revoked");
    await expect(cave.page.getByRole("region", { name: "Gateway administration" })).toHaveCount(0);
    expect(await cave.commands()).toContain("gatewayAdmin.close");
    const sent = await asked(cave, "revoke");
    expect(sent).toHaveLength(2);
    expect(sent[0]!.idempotencyKey).toBeTruthy();
    expect(await cave.page.evaluate(() => document.documentElement.outerHTML)).not.toContain('value="demo"');
  });

  test("this computer gets a new key in one go, and not while its connection stands on the old one", async ({ cave }) => {
    await signIn(cave);
    await page(cave, "Devices");
    await panel(cave).getByRole("button", { name: /Φορητός/ }).click();
    await panel(cave).getByRole("button", { name: "New key" }).click();
    const dialog = cave.page.getByRole("dialog", { name: "New key for “Φορητός”" });
    await expect(dialog).toContainText("The old one works until the device has confirmed with the new one");
    await dialog.getByRole("button", { name: "Change the key now" }).click();
    await expect(dialog.getByRole("status")).toContainText("“Φορητός” has a new key");
    await dialog.getByRole("button", { name: "Done" }).click();
    await expect(panel(cave).getByRole("button", { name: /Φορητός/ })).toHaveCount(1);
    await expect(panel(cave).getByRole("button", { name: /Φορητός/ })).toContainText("This computer");
    expect(await asked(cave, "enrollments")).toMatchObject([{ path: "/v1/enrollments", body: { replaces: "dev-laptop" } }, { path: "/v1/enrollments/dev-new-1/confirm", body: { fingerprint: "5C08-E1F4-27BD-903A-6E51-D7C2" } }]);
    expect((await cave.commands()).filter((c) => c.startsWith("gateway.") && c !== "gateway.inspect")).toEqual(["gateway.enroll", "gateway.confirm"]);
    // It is still known as this computer, so revoking it ends the session here.
    await panel(cave).getByRole("button", { name: /Φορητός/ }).click();
    await panel(cave).getByRole("button", { name: "Revoke access" }).click();
    await cave.page.getByRole("dialog", { name: /Revoke/ }).getByRole("button", { name: "Revoke access" }).click();
    await expect(panel(cave)).toHaveCount(0);
    await expect(cave.page.locator("main")).toContainText("Access was revoked");

    await cave.open({ lang: "en", scene: "HOME_ACTIVE", gateway: "active" }, "devices");
    await cave.page.getByLabel("Administrator password").fill("demo");
    await cave.page.keyboard.press("Enter");
    await page(cave, "Devices");
    await panel(cave).getByRole("button", { name: /Φορητός/ }).click();
    await panel(cave).getByRole("button", { name: "New key" }).click();
    await expect(dialog).toContainText("Disconnect first");
    await expect(dialog.getByRole("button", { name: "Change the key now" })).toBeDisabled();
  });

  test("signing in over SSH is explained, and on Windows only the way by hand is offered", async ({ cave }) => {
    await cave.open({ lang: "en", gateway: "active" }, "devices");
    await expect(cave.page.getByLabel("Access over SSH (optional)")).toBeVisible();
    await cave.page.getByText("With your own SSH connection").click();
    await expect(cave.page.getByText("ssh -L 7443:localhost:7443 <user>@<gateway>")).toBeVisible();
    await expect(cave.page.getByText("The SSH field stays empty.")).toBeVisible();
    await cave.open({ lang: "en", gateway: "active", platform: "windows-x64" }, "devices");
    await expect(cave.page.getByText("With your own SSH connection")).toBeVisible();
    await expect(cave.page.getByLabel("Access over SSH (optional)")).toHaveCount(0);
  });
});

test.describe("joining a gateway", () => {
  test("the name is the one for the gateway, and it starts with what the gateway calls itself", async ({ cave }) => {
    await cave.open({ lang: "en" }, "devices");
    await button(cave, "Add gateway").click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.getByLabel("Or paste the text").fill("cavevpn-invite:example");
    await dialog.getByRole("button", { name: "Continue" }).click();
    await expect(dialog.getByLabel("What to call the gateway here")).toHaveValue("Σπίτι");
    await expect(dialog.getByRole("button", { name: "Register" })).toBeDisabled();
    await dialog.getByRole("checkbox").check({ force: true });
    await dialog.getByLabel("What to call the gateway here").fill("Home");
    await dialog.getByRole("button", { name: "Register" }).click();
    await expect(dialog).toBeHidden();
    expect((await cave.sent()).find((s) => s.command === "gateway.enroll")!.payload).toEqual({ invite: "cavevpn-invite:example", label: "Home" });
    await expect(cave.page.getByRole("heading", { name: "Home", exact: true })).toBeVisible();
  });

  // Its firewall takes devices from private addresses only. Who leaves the house trusting it would be without it.
  for (const [lang, inside, pick] of [["en", /only (inside your home network|while you are on the home network)/, "First to the home gateway"], ["el", /μόνο (μέσα στο δίκτυο του σπιτιού|όσο είσαι στο δίκτυ)/, "Πρώτα στην πύλη"]] as const) {
    test(`every place that offers a gateway says that it serves the house only, ${lang}`, async ({ cave }) => {
      await cave.open({ lang }, "devices");
      await expect(cave.page.locator("main")).toContainText(inside);
      await cave.open({ lang, onboarding: true });
      await button(cave, lang === "el" ? "Συνέχεια" : "Continue").click();
      await expect(cave.page.locator(".welcome")).toContainText(inside);
      await cave.open({ lang }, "profiles");
      const routes = cave.page.locator("label").filter({ hasText: pick }).or(cave.page.locator("label").filter({ hasText: inside }));
      await expect(routes).toHaveCount(2);
      for (const route of await routes.all()) await expect(route).toContainText(inside);
    });
  }

  test("a gateway that waits shows both steps, and its silence is a step and not an error", async ({ cave }) => {
    await cave.open({ lang: "en", gateway: "pending" }, "devices");
    const main = cave.page.locator("main");
    await expect(main).toContainText("Registration is not complete");
    await expect(cave.page.getByText("DEMO0000000000000000000000000000000000000000=")).toBeVisible();
    await expect(cave.page.getByRole("group", { name: "Gateway fingerprint" })).toBeVisible();
    await expect(cave.page.getByRole("group", { name: "Fingerprint of this computer" })).toBeVisible();
    await expect(cave.page.getByLabel("Administrator password")).toHaveCount(0);
    await button(cave, "The fingerprints match").click();
    await expect(main.getByRole("status").filter({ hasText: "The gateway has not approved this computer yet" })).toBeVisible();
    await expect(main.getByRole("alert")).toHaveCount(0);
    // It waits. Nothing on the page says that the computer has joined.
    await expect(main).toContainText("Registration is not complete");
    await button(cave, "Try again").click();
    await expect(main).toContainText("Linked gateway");
    await expect(cave.page.getByLabel("Administrator password")).toBeVisible();
  });
});

test.describe("a new key from another administrator", () => {
  test("keeps the old one until the gateway has taken the new one", async ({ cave }) => {
    await cave.open({ lang: "en", gateway: "active" }, "devices");
    const part = cave.page.getByRole("region", { name: "New key" });
    await part.getByText("I have an invitation for a new key").click();
    await part.getByLabel("Invitation").fill(`cavevpn-invite:${"x".repeat(100)}`);
    await part.getByRole("button", { name: "Make a new key" }).click();
    await expect(part.getByText("NEXT0000000000000000000000000000000000000000=")).toBeVisible();
    await expect(part.getByRole("group", { name: "Fingerprint of the new key" })).toBeVisible();
    // Nothing changed so far.
    const linked = cave.page.getByRole("region", { name: "Home gateway" });
    await expect(linked).toContainText("Linked gateway");
    await expect(linked.getByRole("group", { name: "Fingerprint of this computer" })).toContainText("A17F");
    await part.getByRole("button", { name: "Use the new key" }).click();
    await expect(part.getByRole("status").filter({ hasText: "The old one is in force" })).toBeVisible();
    await expect(cave.page.getByRole("alert")).toHaveCount(0);
    await part.getByRole("button", { name: "Try again" }).click();
    await expect(linked.getByRole("group", { name: "Fingerprint of this computer" })).toContainText("5C08");
    await expect(part.getByText("I have an invitation for a new key")).toBeVisible();
  });
});

test.describe("metrics", () => {
  test("the table has the numbers of the chart, with a gap where a sample is missing", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "metrics");
    await button(cave, "Show table").click();
    const table = cave.page.getByRole("table", { name: /Values as a table|last \d+ values/ });
    await expect(table).toBeVisible();
    await expect(table).toContainText("No sample");
    await expect(table).toContainText("Mbps");
    // The line is broken in the picture as well.
    const paths = await cave.page.locator('[role="img"] path, svg path').evaluateAll((all) => all.map((p) => p.getAttribute("d") ?? "").filter((d) => (d.match(/M/g) ?? []).length > 1).length);
    expect(paths).toBeGreaterThan(0);
  });

  test("in the night when the clock goes back each time stands once, in the table and at the chart", async ({ cave }) => {
    // In Athens 04:00 becomes 03:00 at 01:00 UTC, so 03:30 comes twice.
    await cave.open({ lang: "en", stored: true, start: "2026-10-25T02:10:00Z" }, "metrics");
    for (const [span, steps] of [["7 days", 10], ["24 hours", 20]] as const) {
      await cave.page.getByRole("radio", { name: span }).check({ force: true });
      const show = button(cave, "Show table");
      if (await show.isVisible()) await show.click();
      const table = cave.page.getByRole("table", { name: /Values as a table|last \d+ values/ });
      await expect(table).toContainText("03:10 (UTC+3)");
      // One browser writes "25 Oct 2026, 03:10" and another one "25 Oct 2026 at 03:10".
      const times = (await table.getByRole("rowheader").allTextContents()).map((time) => time.replace(" at ", ", "));
      expect(times.length).toBeGreaterThan(30);
      expect(new Set(times).size).toBe(times.length);
      expect(times.filter((time) => time.includes("UTC")).every((time) => time.includes("25 Oct 2026, 03:"))).toBe(true);
      expect(times).toEqual(expect.arrayContaining(["25 Oct 2026, 02:10", "25 Oct 2026, 03:10 (UTC+3)", "25 Oct 2026, 03:10 (UTC+2)"]));

      await cave.page.locator(".chart svg").focus();
      const read: string[] = [];
      for (let i = 0; i < steps; i++) {
        await cave.page.keyboard.press("ArrowLeft");
        read.push((await cave.page.locator(".chart__tip strong").textContent())!);
      }
      expect(new Set(read).size).toBe(steps);
      expect(read.some((time) => time.endsWith("(UTC+2)"))).toBe(true);
    }
  });

  test("the times on show follow the computer to another zone while the window is open", async ({ browser, browserName, baseURL }) => {
    const page = await (await browser.newContext({ baseURL: baseURL!, timezoneId: undefined })).newPage();
    const cave = new Cave(page);
    await page.clock.install();
    const go = await travel(page, browserName);
    await go("Europe/Athens");
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", stored: true }, "metrics");
    await page.getByRole("radio", { name: "24 hours" }).check({ force: true });
    await button(cave, "Show table").click();
    const first = page.getByRole("table", { name: /last \d+ values/ }).getByRole("rowheader").first();
    const event = page.getByRole("table", { name: "Events" }).getByRole("row").last();
    const strip = page.locator(".strip__proof");
    const axis = page.locator('.chart svg text[text-anchor="end"]').last();
    await expect(first).toHaveText(/^29 Dec 2026(,| at) 11:55$/);
    await expect(event).toContainText("11:54");
    await expect(axis).toHaveText("11:55");
    await expect(strip).toContainText(/ 1[12]:\d\d:/);

    // A person comes back to the window after a journey.
    await go("Asia/Tokyo");
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(first).toHaveText(/^29 Dec 2026(,| at) 18:55$/);
    await expect(event).toContainText("18:54");
    await expect(axis).toHaveText("18:55");
    await expect(strip).toContainText(/ 1[89]:\d\d:/);

    // The window was in front all the time.
    await go("America/New_York");
    await page.clock.fastForward(61_000);
    await expect(first).toHaveText(/^29 Dec 2026(,| at) 04:55$/);
    await expect(axis).toHaveText("04:55");
    await expect(strip).toContainText(/ 0[45]:\d\d:/);
    expect(await cave.sent()).toEqual([]);
    expect(cave.problems).toEqual([]);
    await page.context().close();
  });

  test("without a connection it says that there is nothing to measure", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "metrics");
    await expect(cave.page.locator("main")).not.toContainText(/\d+(\.\d+)? Mbps/);
    await expect(cave.page.locator("main")).toContainText("There is no open connection");
  });

  test("stopping and deleting are two different things", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", history: true }, "metrics");
    await button(cave, "Stop storing").click();
    await expect.poll(() => cave.commands()).toEqual(["preferences.patch"]);
    await expect(cave.page.locator("main")).toContainText("Storing is off");
    await button(cave, "Delete history").click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("This cannot be undone");
    expect(await cave.commands()).toEqual(["preferences.patch"]);
    await dialog.getByRole("button", { name: /Delete/ }).click();
    await expect.poll(() => cave.commands()).toEqual(["preferences.patch", "history.clear"]);
  });

  test("the diagnostics file shows every field before it is saved", async ({ cave }) => {
    await cave.open({ lang: "en" }, "metrics");
    await button(cave, "Preview diagnostics").click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog.getByRole("table")).toBeVisible();
    await expect(dialog).toContainText("Not included");
  });
});

test.describe("adding an exit", () => {
  test("a file is explained before it is saved, and saving does not connect", async ({ cave }) => {
    await cave.open({ lang: "en" });
    await button(cave, "Add exit").first().click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("This is what the file holds");
    await expect(dialog).toContainText("The exit has no IPv6");
    await dialog.getByRole("button", { name: "Continue" }).click();
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toBeHidden();
    expect(await cave.commands()).toEqual(["exits.save"]);
    await expect(cave.status).toContainText("VPN is off");
  });

  test("a file that runs commands is refused with the reason and the line", async ({ cave }) => {
    await cave.open({ lang: "en", file: "problems" });
    await button(cave, "Add exit").first().click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.getByRole("button", { name: "Choose file" }).click();
    await expect(dialog).toContainText("The file cannot be used");
    await expect(dialog).toContainText(/PostUp.*not allowed.*line 6/s);
    await expect(dialog.getByRole("button", { name: "Continue" })).toHaveCount(0);
  });

  test("the guide for an own server installs, makes, confirms and only then copies", async ({ cave }) => {
    await cave.open({ lang: "en" });
    await button(cave, "Add exit").first().click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.locator('input[value="server"]').check({ force: true });
    const steps = await dialog.locator(".guide code").allInnerTexts();
    expect(steps.map((s) => s.replace(/\s+/g, " "))).toEqual(["sudo apt install ./cavevpn-gateway_<version>_<arch>.deb", expect.stringMatching(/^sudo cavectl exit init --device-key \S+$/), "sudo cavectl exit confirm"]);
    // Nobody offers the package for download, so the first step says who builds it and where the command is.
    const install = dialog.locator(".guide li").first();
    await expect(install).toContainText("There is no package to download yet. You build it on your own computer from the source of the project");
    await expect(install).toContainText("the guide “My own exit server” in Help");
    await expect(install).not.toContainText("releases");
    await expect(dialog.locator(".guide li").last()).toContainText("cavevpn-exit.json");
    await dialog.locator('input[value="another"]').check({ force: true });
    await expect(dialog.locator(".guide code").first()).toContainText("sudo cavectl exit add --device-key");
  });

  test("a copy that fails is told beside the command, also inside a dialog, and stays until the next try", async ({ cave }) => {
    await cave.open({ lang: "en" });
    // A clipboard of the test, so that the one of this computer stays as it is.
    await cave.page.evaluate(() => {
      const clip = { works: false, text: "", writeText: (text: string) => (clip.works ? Promise.resolve(void (clip.text = text)) : Promise.reject(new Error("no"))) };
      Object.defineProperty(navigator, "clipboard", { configurable: true, value: clip });
    });
    await button(cave, "Add exit").first().click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.locator('input[value="server"]').check({ force: true });
    const command = dialog.locator(".command").first();
    const told = command.getByRole("status");
    await expect(told).toBeEmpty();
    await command.getByRole("button", { name: "Copy" }).click();
    await expect(told).toHaveText("Nothing was copied. Select the text and copy it.");
    await cave.advance(60_000);
    await expect(told).toBeVisible();
    // Only the one that failed speaks.
    await expect(dialog.locator(".command").last().getByRole("status")).toBeEmpty();
    await cave.page.evaluate(() => Object.assign(navigator.clipboard, { works: true }));
    await command.getByRole("button", { name: "Copy" }).click();
    await expect(told).toHaveText("Copied.");
    expect(await cave.page.evaluate(() => (navigator.clipboard as unknown as { text: string }).text)).toContain("sudo apt install");
    await cave.advance(6000);
    await expect(told).toBeEmpty();
  });

  test("removing an exit names the profiles that lose it", async ({ cave }) => {
    await cave.open({ lang: "en" });
    await cave.pick("Φρανκφούρτη 1");
    await cave.page.locator(".card-place").getByRole("button", { name: "Remove" }).click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("These profiles are affected");
    await expect(dialog).toContainText("Εξωτερική έξοδος");
    const removals = (await cave.sent()).filter((s) => s.command === "exits.remove");
    expect(removals.every((r) => (r.payload as { dryRun?: boolean }).dryRun === true)).toBe(true);
  });
});

test.describe("when nothing can be saved", () => {
  const full = "There is not enough space for a safe change";

  test("every page says so before somebody fills it in, with what helps", async ({ cave }) => {
    for (const view of ["", "profiles", "filters", "firewall", "devices", "measurements", "settings"]) {
      await cave.open({ lang: "en", storage: "full" }, view);
      const notice = cave.page.locator("main .notice");
      await expect(notice, view || "map").toHaveCount(1);
      await expect(notice).toContainText(full);
      await expect(notice).toContainText("Free some disk space");
    }
    await cave.open({ lang: "en" }, "settings");
    await expect(cave.page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(cave.page.locator("main .notice")).toHaveCount(0);
  });

  test("a disk that gets full is known on every page after the first refusal, and one with room again after the first success", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    const notice = cave.page.locator("main .notice");
    const theme = (name: string): Promise<void> => cave.page.getByRole("radio", { name, exact: true }).click({ force: true });
    await cave.page.evaluate(() => window.caveDemo!.agent.setStorage("full"));
    await theme("Light");
    await expect(notice).toContainText(full);
    await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
    await expect(notice).toContainText(full);
    await cave.page.evaluate(() => (window.location.hash = "#/settings"));
    await cave.page.evaluate(() => window.caveDemo!.agent.setStorage("ok"));
    await theme("Light");
    await expect(notice).toHaveCount(0);
  });

  test("storage that can only be read leads to recovery", async ({ cave }) => {
    await cave.open({ lang: "en", storage: "read-only" }, "filters");
    const notice = cave.page.locator("main .notice");
    await expect(notice).toContainText("Settings cannot be saved");
    await notice.getByRole("button", { name: "Open recovery" }).click();
    await expect(cave.page).toHaveURL(/#\/recovery$/);
    await expect(notice).toHaveCount(1);
    await expect(notice.getByRole("button")).toHaveCount(0);
  });

  test("a full disk does not lock the way to the first profile", async ({ cave }) => {
    await cave.open({ lang: "en", fresh: true, storage: "full" });
    await expect(cave.page.locator("main .cv-alert").filter({ hasText: full })).toBeVisible();
    await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
    await button(cave, "New profile").click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.getByLabel("Name").fill("Mine");
    await dialog.getByRole("button", { name: "Create" }).click();
    await expect(dialog).toContainText(full);
    await cave.page.evaluate(() => window.caveDemo!.agent.setStorage("ok"));
    await dialog.getByRole("button", { name: "Create" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(cave.page.locator("main .notice")).toHaveCount(0);
  });
});

test.describe("recovery", () => {
  test("restores only what was selected and leaves the settings of others alone", async ({ cave }) => {
    await cave.open({ lang: "en", recovery: true }, "recovery");
    await expect(cave.page.getByRole("checkbox", { name: "Firewall rules" })).toBeChecked();
    await expect(cave.page.getByRole("checkbox", { name: "DNS setting" })).not.toBeChecked();
    await button(cave, "Restore selected").click();
    await expect.poll(async () => (await cave.commands()).includes("recovery.restore")).toBe(true);
    const sent = (await cave.sent()).find((s) => s.command === "recovery.restore");
    expect(JSON.stringify(sent!.payload)).not.toContain("resolver-link-wlan0");
  });

  test("the way out is readable without the service", async ({ cave }) => {
    await cave.open({ lang: "en", link: "unreachable" }, "recovery");
    await expect(cave.page.locator("main")).toContainText("cavevpn recover");
    await expect(cave.page.locator("main")).toContainText("Afterwards traffic will leave without the VPN");
    await cave.page.getByRole("radio", { name: "Windows" }).check({ force: true });
    await expect(cave.page.locator("main")).toContainText('& "$env:ProgramFiles\\Cave VPN\\cavevpn.exe" recover');
    expect(await cave.commands()).toEqual([]);
  });
});

test.describe("settings and help", () => {
  test("language and theme change at once and stay after a restart", async ({ cave }) => {
    await cave.open({ lang: "el" }, "settings");
    await cave.page.getByRole("radio", { name: "English" }).check({ force: true });
    await expect(cave.page.getByRole("heading", { level: 1 })).toHaveText("Settings");
    await expect(cave.page.locator("html")).toHaveAttribute("lang", "en");
    await cave.page.getByRole("radio", { name: "Light" }).check({ force: true });
    await expect(cave.page.locator("html")).toHaveAttribute("data-theme", "light");
    expect(await cave.page.evaluate(() => localStorage.getItem("cavevpn.look"))).toContain('"light"');
  });

  test("closing without a tray is told as it happens", async ({ cave }) => {
    // What the shell does is in window.rs, and it says the same the first time somebody closes the window.
    for (const [lang, name, text, never] of [
      ["en", "Closing the window keeps the app in the tray", "or if this computer has no tray, the app closes completely and protection goes on without it.", /minimi/],
      ["el", "Το κλείσιμο του παραθύρου κρατά την εφαρμογή στη γραμμή συστήματος", "ή αν ο υπολογιστής δεν έχει γραμμή συστήματος, η εφαρμογή κλείνει εντελώς και η προστασία συνεχίζει χωρίς αυτήν.", /ελαχιστοποι/],
    ] as const) {
      await cave.open({ lang }, "settings");
      const choice = cave.page.getByRole("switch", { name });
      await expect(choice).toHaveAccessibleDescription(new RegExp(text));
      await expect(choice).not.toHaveAccessibleDescription(never);
    }
  });

  test("a refused setting goes back to what the service holds", async ({ cave }) => {
    await cave.open({ lang: "en", fail: "preferences.patch:PERMISSION_DENIED" }, "settings");
    const toggle = cave.page.getByRole("switch", { name: "Notifications" });
    await toggle.click({ force: true });
    await expect(cave.page.getByRole("alert")).toContainText(/permission/i);
    await expect(toggle).toBeChecked();
  });

  test("the address of a check service must be a full one", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    const field = cave.page.getByLabel("Public IP check service");
    await field.fill("http://example.org");
    await button(cave, "Save").click();
    await expect(field).toBeFocused();
    await expect(cave.page.getByText("Write a full address that starts with https://.")).toBeVisible();
    expect(await cave.commands()).toEqual([]);
  });

  test("help is searched without the Internet and without the service", async ({ cave }) => {
    await cave.open({ lang: "en", link: "unreachable" }, "help");
    await cave.page.getByLabel("Search help").fill("does not answer");
    await expect(cave.page.locator("main")).toContainText("cavectl exit confirm");
    await cave.page.getByLabel("Search help").fill("qqqq");
    await expect(cave.page.locator("main")).toContainText("No topic for");
  });

  // Each of these once promised more than the service does.
  const honest: Record<string, { topic: [string, string]; en: string[]; el: string[]; never?: RegExp }> = {
    "what the profile for movies does and what it does not": {
      topic: ["Movies and streaming services", "Ταινίες και υπηρεσίες streaming"],
      en: ["it is asked every 30 minutes instead of every 5", "It does not stop a speed test"],
      el: ["τη ρωτά κάθε 30 λεπτά αντί για κάθε 5", "Το τεστ ταχύτητας δεν το σταματά"],
      never: /heavy measurements|βαριές μετρήσεις/,
    },
    "where the keys are": {
      topic: ["What is stored", "Τι αποθηκεύεται"],
      en: ["Keys are encrypted files, and what opens them is kept by the operating system."],
      el: ["Τα κλειδιά είναι κρυπτογραφημένα αρχεία, και αυτό που τα ανοίγει το φυλάει το λειτουργικό."],
      never: /secure storage|ασφαλή αποθήκη/,
    },
    "what the provider of an exit sees": {
      topic: ["What it protects and what it does not", "Τι προστατεύει και τι όχι"],
      en: ["sees the connections that leave it: to which addresses, often with the name of the site, when, and how much data. It also knows who pays."],
      el: ["βλέπει τις συνδέσεις που βγαίνουν από αυτόν: προς ποιες διευθύνσεις, συχνά με το όνομα της σελίδας, πότε και πόσα δεδομένα. Ξέρει και ποιος πληρώνει."],
      never: /can see that there is traffic|βλέπει ότι υπάρχει κίνηση/,
    },
    "which filters need a list first": {
      topic: ["What it protects and what it does not", "Τι προστατεύει και τι όχι"],
      en: ["For phishing and malicious domains you first have to download a list, on the Filters page."],
      el: ["Για phishing και κακόβουλα domains πρέπει πρώτα να κατεβάσεις μια λίστα, στη σελίδα Φίλτρα."],
      never: /dangerous sites|επικίνδυν/,
    },
    "that the block on Windows does not hold virtual machines": {
      topic: ["What it protects and what it does not", "Τι προστατεύει και τι όχι"],
      en: ["On Windows the block does not hold what runs in Hyper-V, and perhaps not WSL 2 and Windows Sandbox either."],
      el: ["Στα Windows ο αποκλεισμός δεν κρατά όσα τρέχουν στο Hyper-V, και ίσως ούτε το WSL 2 και το Windows Sandbox."],
    },
    "what becomes of a pause during sleep and after a restart": {
      topic: ["Pause and automatic connection", "Παύση και αυτόματη σύνδεση"],
      en: ["the pause goes on and traffic leaves without the VPN until the time that the state shows", "If it wakes up later, the VPN connects again by itself", "After a restart of the computer there is no pause any more, but the VPN is off"],
      el: ["η παύση συνεχίζεται και η κίνηση βγαίνει χωρίς VPN μέχρι την ώρα που γράφει η κατάσταση", "Αν ξυπνήσει αργότερα, το VPN συνδέεται ξανά μόνο του", "δεν υπάρχει πια παύση, αλλά το VPN είναι κλειστό"],
      never: /pause is cancelled|παύση ακυρώνεται/,
    },
  };
  for (const [what, { topic: [english, greek], en, el, never }] of Object.entries(honest)) {
    test(`help says ${what}`, async ({ cave }) => {
      for (const [lang, title, texts] of [["en", english, en], ["el", greek, el]] as const) {
        await cave.open({ lang }, "help");
        const topic = cave.page.locator("details").filter({ hasText: title });
        await topic.locator("summary").click();
        for (const text of texts) await expect(topic, lang).toContainText(text);
        if (never) await expect(topic, lang).not.toContainText(never);
      }
    });
  }
});

test("every page says honestly that the service is away", async ({ cave }) => {
  for (const page of ["profiles", "filters", "firewall", "devices", "metrics"]) {
    await cave.open({ lang: "en", link: "unreachable" }, page);
    await expect(cave.page.locator("main"), page).toContainText(/service/i);
    await expect(cave.page.getByRole("switch", { checked: true }), page).toHaveCount(0);
  }
});

test.describe("the action log", () => {
  test("shows what changed, how it ended and by whom, and nothing that names a server", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    expect(await cave.commands()).not.toContain("audit.list");
    await cave.page.getByRole("button", { name: "Show the action log" }).click();
    const dialog = cave.page.getByRole("dialog", { name: "Action log" });
    const row = (name: string) => dialog.getByRole("row").filter({ hasText: name });
    await expect(row("Change of rules or of a profile")).toContainText("Taken back");
    await expect(row("Network given back")).toContainText("Administrator");
    await expect(row("Disconnection")).toContainText("Done");
    // The reason of a failure stands below its row.
    await expect(dialog).toContainText("The exit did not answer");
    await expect(dialog).not.toContainText("Frankfurt");
  });

  test("is deleted only after a second question, and then it is empty", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    const show = cave.page.getByRole("button", { name: "Show the action log" });
    await show.click();
    const dialog = cave.page.getByRole("dialog", { name: "Action log" });
    await dialog.getByRole("button", { name: "Delete the log" }).click();
    await expect(dialog).toContainText("This cannot be undone.");
    expect(await cave.commands()).not.toContain("history.clear");
    await dialog.getByRole("button", { name: "Yes, delete it" }).click();
    await expect(dialog).toBeHidden();
    expect((await cave.sent()).at(-1)).toMatchObject({ command: "history.clear", payload: { scope: "audit" } });
    await show.click();
    await expect(dialog).toContainText("There is no action");
    await expect(dialog.getByRole("button", { name: "Delete the log" })).toHaveCount(0);
  });

  test("loads older entries one page at a time", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    await cave.page.evaluate(() => {
      const agent = window.caveDemo!.agent;
      const call = agent.call.bind(agent);
      agent.call = ((command: "audit.list", payload: object) => call(command, command === "audit.list" ? { ...payload, limit: 5 } : payload)) as typeof agent.call;
    });
    await cave.page.getByRole("button", { name: "Show the action log" }).click();
    const dialog = cave.page.getByRole("dialog", { name: "Action log" });
    await expect(dialog.getByRole("row")).toHaveCount(1 + 5 + 1);
    await dialog.getByRole("button", { name: "Older ones" }).click();
    await expect(dialog.getByRole("row", { name: "Network given back" })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Older ones" })).toHaveCount(0);
  });
});

test.describe("updates", () => {
  test("names the version of the window and of the map itself, because the service cannot see them", async ({ cave }) => {
    await cave.open({ lang: "en" }, "settings");
    const updates = cave.page.getByRole("region", { name: "Updates" });
    await expect(updates).toContainText(/App\s*Version \d+\.\d+\.\d+/);
    await expect(updates).toContainText(/Map\s*Version \d{4}\.\d+\.\d+/);
    await expect(updates).toContainText(/Lists that came with the app\s*Version \d{4}/);
    await expect(updates).not.toContainText("unknown");
  });

  const service = (cave: import("../../apps/desktop/e2e/harness").Cave) => cave.page.getByTestId("update-service");

  test("an installation that would interrupt the connection is a choice, and waiting changes nothing now", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", updates: "ready" }, "settings");
    await service(cave).getByRole("button", { name: "Install" }).click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog.getByRole("radio", { name: /Install when I disconnect/ })).toBeChecked();
    // The active profile of the demo lets traffic go on, so the sentence says that.
    await expect(dialog).toContainText("Traffic leaves without the VPN, with your usual IP");
    await dialog.getByRole("button", { name: "OK" }).click();
    await expect(service(cave)).toContainText("will be installed as soon as you disconnect");
    expect(await cave.commands()).toEqual([]);
    await cave.page.evaluate(() => (window.location.hash = "#/map"));
    await cave.main.click();
    await cave.advance(5000);
    await expect(cave.status).toContainText("VPN is off");
    await expect.poll(async () => (await cave.sent()).at(-1)).toEqual({ command: "updates.install", payload: { channel: "service", version: "0.2.0", allowDisconnect: false } });
  });

  test("installing now is said and sent as what it is", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", updates: "ready" }, "settings");
    await service(cave).getByRole("button", { name: "Install" }).click();
    const dialog = cave.page.getByRole("dialog");
    await dialog.locator('input[value="now"]').check({ force: true });
    await dialog.getByRole("button", { name: "Install" }).click();
    await expect(dialog).toBeHidden();
    expect(await cave.sent()).toEqual([{ command: "updates.install", payload: { channel: "service", version: "0.2.0", allowDisconnect: true } }]);
  });

  test("the person can take the wish back", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", updates: "ready" }, "settings");
    await service(cave).getByRole("button", { name: "Install" }).click();
    await cave.page.getByRole("dialog").getByRole("button", { name: "OK" }).click();
    await service(cave).getByRole("button", { name: "Do not install it" }).click();
    await expect(service(cave).getByRole("button", { name: "Install" })).toBeVisible();
  });

  test("a check says that it runs, and its result arrives on its own", async ({ cave }) => {
    await cave.open({ lang: "en", updates: "idle" }, "settings");
    const atlas = cave.page.getByTestId("update-atlas");
    await atlas.getByRole("button", { name: "Check now" }).click();
    await expect(atlas).toContainText("Checking…");
    await expect(atlas.getByRole("button")).toHaveCount(0);
    await cave.advance(1000);
    await expect(atlas).toContainText("0.2.0 is available");
    await atlas.getByRole("button", { name: "Download and check" }).click();
    await expect(atlas).toContainText("Downloading and checking the signature…");
    await cave.advance(1000);
    await expect(atlas.getByRole("button", { name: "Install" })).toBeVisible();
  });

  test("a build without a key, and a system that updates by itself, say so and offer no button", async ({ cave }) => {
    await cave.open({ lang: "en", updates: "nokey" }, "settings");
    const section = cave.page.getByRole("region", { name: "Updates" });
    await expect(section).toContainText("This build does not update itself");
    await expect(section.getByRole("button")).toHaveCount(0);
    await expect(section.getByRole("switch")).toHaveCount(0);
    await expect(section.getByRole("alert")).toHaveCount(0);
    await expect(section.locator('[data-tone="bad"], .cv-badge--bad')).toHaveCount(0);
    await cave.open({ lang: "en", updates: "system" }, "settings");
    await expect(section).toContainText("The package manager of your computer installed it");
    await expect(section.getByRole("button")).toHaveCount(0);
  });
});

test.describe("a profile of the administrator", () => {
  test("can be read, used and copied, and is locked with its reason", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en", managed: true }, "profiles");
    const list = cave.page.getByRole("navigation", { name: "Profile list" });
    await expect(list.getByRole("button", { name: /Γραφείο/ })).toContainText("Of the administrator");
    await list.getByRole("button", { name: /Γραφείο/ }).click();
    const page = cave.page.getByRole("main");
    await expect(page).toContainText("Set by the administrator of this computer");
    await expect(page).toContainText("It cannot be changed or deleted here.");
    await expect(page.getByRole("img", { name: "Locked by the administrator" })).toHaveCount(5);
    const form = page.locator("form.stack");
    for (const field of await form.locator("input, select, textarea").all()) await expect(field).toBeDisabled();
    for (const name of ["Check", "Discard changes", "Delete profile"]) await expect(button(cave, name)).toHaveCount(0);

    await button(cave, "Copy").click();
    await cave.page.getByRole("dialog").getByRole("button", { name: "Create" }).click();
    await expect(list.getByRole("button", { name: /Γραφείο, copy/ })).toHaveAttribute("aria-current", "true");
    await expect(cave.page.getByLabel("Name", { exact: true })).toBeEnabled();
    expect(await cave.commands()).toEqual(["profiles.clone"]);
  });

  test("is a limit for the others: a draft that protects less is refused at its field", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en", managed: true }, "profiles");
    await expect(cave.page.getByRole("main")).toContainText("The administrator has set the minimum with the profile “Γραφείο”.");
    await cave.page.getByLabel("Name", { exact: true }).fill("Travel");
    await button(cave, "Check").click();
    const failure = cave.page.getByRole("group", { name: "If protection is lost" }).locator("..");
    await expect(failure).toContainText("The administrator asks for: Block");
    await expect(cave.page.getByRole("alert").last()).toContainText("The setting in the way is “If protection is lost” of this profile. In the administrator's profile “Γραφείο” it is “Block”.");
    // The person changes it. Nothing does that by itself.
    await expect(cave.page.getByRole("radio", { name: "Block", exact: true })).not.toBeChecked();
    await cave.page.getByRole("radio", { name: "Block", exact: true }).check({ force: true });
    await expect(failure).not.toContainText("The administrator asks for");
    await cave.page.getByRole("switch", { name: "Access to the local network" }).check({ force: true });
    await button(cave, "Check").click();
    await expect(cave.page.getByText("The administrator asks for: Off")).toBeVisible();
    await cave.page.getByRole("switch", { name: "Access to the local network" }).uncheck({ force: true });
    await button(cave, "Check").click();
    await expect(cave.page.getByRole("dialog")).toContainText("Travel");
    expect(await cave.commands()).toEqual(["policy.preview", "policy.preview", "policy.preview"]);
  });

  test("refuses to connect with less, says why, and chooses nothing else", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en", managed: true });
    await cave.main.click();
    const alert = cave.panel.getByRole("alert");
    await expect(alert).toContainText("The administrator asks for more protection");
    await expect(alert).toContainText("“If protection is lost”");
    await expect(cave.panel).toContainText("Εξωτερική έξοδος");
    await cave.advance(10_000);
    await expect(cave.status).toContainText("VPN is off");
    expect(await cave.commands()).toEqual(["connection.connect"]);
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Γραφείο.*of the administrator/ }).click();
    await cave.panel.getByRole("button", { name: "Dismiss" }).click();
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.status).toContainText("External exit active");
  });
});

/** What is chosen and in force, read from the service and not from the page. */
const inForce = (cave: import("../../apps/desktop/e2e/harness").Cave): Promise<unknown> =>
  cave.page.evaluate(async () => {
    const { agent } = window.caveDemo!;
    const [snapshot, profiles, exits] = await Promise.all([agent.call("core.snapshot", {}), agent.call("profiles.list", {}), agent.call("exits.list", {})]);
    return { state: snapshot.state, profile: snapshot.activeProfileId, exit: snapshot.activeExitId, checks: snapshot.checks, profiles, exits };
  });

test.describe("a video service that refuses VPN connections", () => {
  test("changes nothing by itself, and the help says what the person can do", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.panel.getByRole("button", { name: /Profile/ }).click();
    await cave.page.getByRole("menuitemradio", { name: /Ταινία/ }).click();
    await cave.main.click();
    await cave.advance(10_000);
    await expect(cave.status).toContainText("External exit active");
    const before = await inForce(cave);
    const sent = await cave.commands();

    // The refusal is on the page of the service, which this app does not see. The person comes back for help.
    await cave.page.evaluate(() => (window.location.hash = "#/help"));
    await cave.page.getByLabel("Search help").fill("streaming");
    const topic = cave.page.locator("details").filter({ hasText: "Movies and streaming services" });
    await expect(topic).toContainText("A service may refuse VPN connections");
    await expect(topic).toContainText("choose another exit of yours, or disconnect");
    await expect(topic).toContainText("does not go around such limits");
    await expect(topic.getByRole("button")).toHaveCount(0);
    await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
    await cave.page.getByRole("button", { name: /^Ταινία/ }).click();
    await expect(cave.page.getByRole("main")).toContainText("If a service refuses VPN connections, nothing changes by itself");
    await expect(cave.page.getByRole("main")).toContainText("Keeps the exit that is in use.");
    await expect(cave.page.getByRole("main")).not.toContainText("heavy measurements");
    for (let minute = 0; minute < 10; minute++) await cave.advance(60_000);
    expect(await inForce(cave)).toEqual(before);
    expect(await cave.commands()).toEqual(sent);

    // Another exit is one press of the person, and the profile stays.
    await cave.page.evaluate(() => (window.location.hash = "#/map"));
    await cave.pick("Στοκχόλμη");
    expect(await cave.commands()).toEqual(sent);
    await cave.main.click();
    await cave.advance(10_000);
    expect(await inForce(cave)).toMatchObject({ state: "EXIT_ACTIVE", profile: "prof-movie", exit: "exit-sto" });
  });
});

test.describe("casting to a TV", () => {
  test("needs one rule for one device, and the way in to the rest of the network stays closed", async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "firewall");
    const before = await inForce(cave);
    await button(cave, "New rule").click();
    const dialog = cave.page.getByRole("dialog");
    const service = dialog.getByLabel("Service", { exact: true });
    await expect(dialog).not.toContainText("the control of this TV");
    await service.selectOption({ label: "Casting to a TV" });
    await expect(service).toHaveAccessibleDescription("Opens only the control of this TV. It usually fetches the video itself, with the home IP and without the VPN of this computer.");
    await expect(dialog.getByLabel("Duration")).toHaveValue("60");
    await dialog.getByLabel("To", { exact: true }).fill("192.168.1.60");
    await dialog.getByLabel("Reason").fill("TV");
    await dialog.getByRole("button", { name: "Check" }).click();
    await cave.page.getByRole("dialog").getByRole("button", { name: /Apply/ }).click();
    await expect.poll(() => cave.commands()).toEqual(["policy.preview", "policy.apply"]);
    expect((await cave.sent())[0]!.payload).toMatchObject({ rule: { destination: "192.168.1.60", service: "cast", minutes: 60 } });
    expect(await inForce(cave)).toEqual(before);
  });

  test("the help says what the VPN covers, and does not send anybody to the general permission", async ({ cave }) => {
    for (const [lang, title, own, mirror, not, rule] of [
      ["en", "TV, printer and casting", "The VPN of this computer does not cover it, and the service sees the home IP.", "With screen mirroring the video comes to this computer first, through its exit.", "Casting does not need “Access to the local network” of the profile", "add a rule in Firewall"],
      ["el", "Τηλεόραση, εκτυπωτής και casting", "Το VPN αυτού του υπολογιστή δεν την καλύπτει και η υπηρεσία βλέπει την οικιακή IP.", "Με αντιγραφή οθόνης το βίντεο έρχεται πρώτα σε αυτόν τον υπολογιστή, από την έξοδό του.", "Το casting δεν χρειάζεται την «Πρόσβαση στο τοπικό δίκτυο» του προφίλ", "πρόσθεσε κανόνα στο Firewall"],
    ] as const) {
      await cave.open({ scene: "EXIT_ACTIVE", lang }, "help");
      const topic = cave.page.locator("details").filter({ hasText: title });
      await topic.locator("summary").click();
      for (const text of [own, mirror, not, rule]) await expect(topic, lang).toContainText(text);
      expect(await cave.commands()).toEqual([]);
    }
  });
});

test("with English names no Greek is left in the English window", async ({ cave }) => {
  const greek = async (where: string): Promise<void> => {
    const text = await cave.page.locator("body").innerText();
    // The language that a person can choose is written in itself.
    expect((text.match(/.*[\u0370-\u03ff\u1f00-\u1fff].*/g) ?? []).filter((line) => line.trim() !== "Ελληνικά"), where).toEqual([]);
  };
  for (const view of ["", ...PAGES]) {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", names: "en", gateway: "active", history: true, moved: true, managed: true }, view);
    await expect(cave.page.locator("main")).toBeVisible();
    await expect(cave.page.locator("main .cv-skeleton")).toHaveCount(0);
    if (!view) await expect(cave.panel).toContainText("Frankfurt 1");
    await greek(view || "map");
  }
  await cave.open({ lang: "en", names: "en" });
  await cave.main.click();
  await expect(cave.panel).toContainText("To: Frankfurt 1");
  await greek("connecting");
});
