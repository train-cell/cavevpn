import { AxeBuilder, expect, test, type Locator } from "../../apps/desktop/e2e/harness";

const first = ".places [data-row]";

test("finds places in Greek and English, with and without accents", async ({ cave }) => {
  await cave.open({ lang: "el" });
  for (const [query, answer] of [["Αθηνα", "Αθήνα"], ["athens", "Αθήνα"], ["ΙΑΠΩΝΙΑ", "Ιαπωνία"], ["japan", "Ιαπωνία"], ["Φρανκφ", "Φρανκφούρτη"], ["ηπα", "Ηνωμένες Πολιτείες"], ["Τουβαλού", "Τουβαλού"], ["åland", "Νήσοι Όλαντ"]] as const) {
    await cave.find(query);
    await expect(cave.page.locator(first).first(), query).toContainText(answer);
  }
});

test("a place without an exit is found, and says so instead of inventing one", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.find("Portugal");
  await expect(cave.page.locator(first).first()).toContainText("No exit");
  await cave.page.getByRole("radio", { name: "Available" }).check({ force: true });
  await expect(cave.page.locator(".places")).toContainText("No exit is available for this search");
  await cave.page.getByRole("button", { name: "Clear filters" }).click();
  await expect(cave.page.locator(first).first()).toBeVisible();
});

test("an exit that is known not to answer says so in its row, and is not among the available ones", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await expect(cave.row("Reykjavík")).toContainText("Does not answer");
  await expect(cave.row("Reykjavík").locator(".place__side svg")).toBeVisible();
  // Nobody has asked this one yet, and that is no trouble.
  await expect(cave.row("Tokyo")).toContainText("Unknown");
  await expect(cave.row("Tokyo").locator(".place__side svg")).toHaveCount(0);
  await cave.row("Reykjavík").click();
  await expect(cave.page.locator(".card-place__facts")).toContainText(/Does not answer.*Asked 4 min ago/);
  await cave.page.getByRole("radio", { name: "Available" }).check({ force: true });
  await expect(cave.row("Tokyo")).toHaveCount(1);
  await expect(cave.row(/Reykjavík|Sydney/)).toHaveCount(0);

  // With nothing else left, the empty list does not claim that no exit was added.
  await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => ({ ...e, health: "down" as const }))));
  await expect(cave.page.locator(".places__empty")).toContainText("No exit is available now");
  await cave.page.getByRole("button", { name: "All exits" }).click();
  await expect(cave.row("Tokyo")).toContainText("Does not answer");
  expect(await cave.commands()).toEqual([]);
});

test("an empty search leads back to the current choice", async ({ cave }) => {
  await cave.open({ exits: 1000, lang: "en", scene: "OFF" });
  await cave.mapReady();
  const list = (await cave.page.locator(".places__scroll").boundingBox())!;
  const seen = async (row: Locator): Promise<boolean> => {
    const box = await row.boundingBox();
    return box !== null && box.y >= list.y && box.y + box.height <= list.y + list.height + 1;
  };
  // An exit deep in the list. Its country is closed, so its row does not even exist.
  const label = await cave.page.evaluate(async () => {
    const { index, agent } = window.caveDemo!;
    const all = (await agent.call("exits.list", {})).items;
    return all.filter((e) => index.countryOf(e.locationId)?.code === "ZA" && !e.favorite && e.rank === null)[0]!.label;
  });
  const row = cave.page.locator('.places [data-row][aria-current="true"]');
  // The groups are there again when the results are gone.
  const groups = cave.page.locator("#group-available");
  await cave.find(label);
  await cave.row(label).first().click();
  await cave.search.fill("");
  await expect(groups).toBeAttached();
  await expect(row).toContainText(label);
  await expect.poll(() => seen(row)).toBe(true);

  // Looking for something else and giving up changes nothing. Neither does the button beside the field.
  for (const clear of [() => cave.search.press("Escape"), () => cave.page.getByRole("button", { name: "Clear the search" }).click()]) {
    await cave.find("Portugal");
    await expect(cave.page.locator(first).first()).toContainText("Portugal");
    await clear();
    await expect(cave.search).toBeFocused();
    await expect(groups).toBeAttached();
    await expect(row).toContainText(label);
    await expect.poll(() => seen(row)).toBe(true);
  }

  expect(await cave.commands()).toEqual([]);
});

test("an empty search leads back to a place without an exit, or at least to its country", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const groups = cave.page.locator("#group-countries");
  await cave.find("Lisbon");
  await cave.row("Lisbon").first().click();
  await cave.search.fill("");
  await expect(groups).toBeAttached();
  await expect(cave.page.locator('.places [data-row][aria-current="true"]')).toContainText("Lisbon");
  await expect(cave.row("Lisbon")).toBeInViewport();
  // An open country with exits lists those and not its other cities.
  await cave.find("Munich");
  await cave.row("Munich").first().click();
  await cave.search.fill("");
  await expect(groups).toBeAttached();
  await expect(cave.row("Germany").filter({ hasText: "1 exit" })).toBeInViewport();
});

test("without a choice an empty search leads back to the exit in use", async ({ cave }) => {
  // In a low window, in the last country, and neither recommended nor a favorite, it is not among the first rows.
  await cave.page.setViewportSize({ width: 1440, height: 560 });
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => ({ ...e, favorite: false, rank: null, locationId: e.exitId === "exit-fra" ? "city-us-new-york" : e.locationId }))));
  await expect(cave.row("In use now")).not.toBeInViewport();
  await cave.find("Zimbabwe");
  await cave.search.press("Escape");
  await expect(cave.row("In use now")).toBeInViewport();
});

test("Control or Command and K reaches the field from every page, and Enter only previews", async ({ cave, browserName }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "filters");
  await cave.page.keyboard.press(browserName === "webkit" ? "Meta+K" : "Control+K");
  await expect(cave.search).toBeFocused();
  await cave.page.keyboard.type("Στοκ");
  await cave.page.keyboard.press("Enter");
  await expect(cave.panel).toHaveAttribute("data-kind", "change");
  expect(await cave.commands()).toEqual([]);
  // Escape first clears the text and leaves the field where it is.
  await cave.page.keyboard.press("Escape");
  await expect(cave.search).toHaveValue("");
  await expect(cave.search).toBeFocused();
});

test("arrows walk through the list with one tab stop", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.search.focus();
  await cave.page.keyboard.press("ArrowDown");
  const focused = () => cave.page.evaluate(() => document.activeElement?.textContent ?? "");
  const start = await focused();
  await cave.page.keyboard.press("ArrowDown");
  expect(await focused()).not.toBe(start);
  await cave.page.keyboard.press("Home");
  expect(await focused()).toBe(start);
  await cave.page.keyboard.press("End");
  expect(await focused()).not.toBe(start);
  await expect(cave.page.locator('.places [data-row][tabindex="0"]')).toHaveCount(1);
  expect(await cave.commands()).toEqual([]);
});

test("down right after the last letter enters the list that belongs to it", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.mapReady();
  await cave.search.focus();
  // The key comes before the list has followed the field, as with a person who types fast.
  await cave.search.evaluate(async (field: HTMLInputElement) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "tokyo");
    field.dispatchEvent(new InputEvent("input", { bubbles: true }));
    await Promise.resolve();
    field.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
  });
  await expect(cave.page.locator(first).first()).toContainText("Tokyo");
  await expect(cave.page.locator(first).first()).toBeFocused();
});

test("the keyboard keeps its place when the row under it goes away", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.page.getByRole("radio", { name: "Favorites" }).check({ force: true });
  await cave.search.focus();
  await cave.page.keyboard.press("ArrowDown");
  const focused = cave.page.locator("[data-row]:focus");
  await expect(focused).toContainText("Άμστερνταμ");
  // Another window removes it.
  await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ exits: (all) => all.filter((e) => e.exitId !== "exit-ams") }));
  await expect(cave.row("Άμστερνταμ")).toHaveCount(0);
  await expect(focused).toContainText("Φρανκφούρτη 1");
  // And the last one: the list ends, and the field is what is left.
  await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ exits: (all) => all.filter((e) => !e.favorite) }));
  await expect(cave.page.locator(first)).toHaveCount(0);
  await expect(cave.search).toBeFocused();
  // Nothing of this was a choice.
  await expect(cave.page.locator(".card-place")).toHaveCount(0);

  // A list that changes while the person is elsewhere takes no focus.
  await cave.page.getByRole("radio", { name: "All" }).check({ force: true });
  await cave.main.focus();
  await cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ exits: () => [] }));
  await expect(cave.main).toHaveText("Add exit");
  await expect(cave.main).toBeFocused();
});

test("letters that are still being composed stay whole, and their Enter selects nothing", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.search.focus();
  await cave.search.evaluate((field: HTMLInputElement) => {
    field.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "Αθή");
    field.dispatchEvent(new InputEvent("input", { bubbles: true, isComposing: true }));
    field.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, isComposing: true }));
  });
  await expect(cave.search).toHaveValue("Αθή");
  await expect(cave.page.locator('[aria-current="true"][data-row]')).toHaveCount(0);
  await cave.search.evaluate((field) => field.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true })));
  await cave.page.keyboard.press("Enter");
  await expect(cave.page.locator('[aria-current="true"][data-row]').first()).toBeVisible();
});

test("Enter waits for the city names when it comes before them", async ({ cave }) => {
  let release: () => void = () => undefined;
  const held = new Promise<void>((done) => (release = done));
  await cave.page.route("**/cities-*.txt", async (route) => {
    await held;
    await route.continue();
  });
  await cave.open({ lang: "en" });
  await cave.find("Porto");
  await cave.page.keyboard.press("Enter");
  await expect(cave.page.locator(".card-place")).toHaveCount(0);
  release();
  await expect(cave.page.locator(".card-place")).toContainText("Porto");
});

test("the star changes the favorite and nothing else", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.page.getByRole("button", { name: "Add Στοκχόλμη to favorites" }).first().click();
  await expect(cave.page.getByRole("button", { name: "Remove Στοκχόλμη from favorites" }).first()).toHaveAttribute("aria-pressed", "true");
  expect(await cave.sent()).toEqual([{ command: "favorites.set", payload: { exitId: "exit-sto", favorite: true } }]);
  await expect(cave.page.locator('[aria-current="true"][data-row]')).toHaveCount(0);
});

test("a thousand exits keep their order and only the visible ones are in the page", async ({ cave }) => {
  await cave.open({ exits: 1000, lang: "en" });
  await cave.find("server");
  await expect(cave.page.locator(".places")).toContainText("300 of 1,000");
  const names = (): Promise<string[]> => cave.page.locator(`${first} .place__name`).allInnerTexts();
  const before = await names();
  expect(before.length).toBeLessThan(60);
  await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => [...all].reverse().map((e) => ({ ...e, rttMs: 3 }))));
  await expect(cave.page.locator(first).first()).toContainText("3");
  expect(await names()).toEqual(before);
});

test("the list can be asked for exits with an ability, says how many fit, and never hides a filter that is on", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const open = cave.page.getByRole("button", { name: "Exit abilities" });
  const needs = cave.page.getByRole("group", { name: "Exit abilities" });
  const said = cave.page.locator(".places__tools [role=status]");
  await expect(needs).toBeHidden();
  await open.click();
  await expect(open).toHaveAttribute("aria-expanded", "true");
  await expect(needs).toHaveAccessibleDescription("From their settings and their last check.");
  // Only Stockholm has no IPv6, and only the second of New York no names inside the tunnel.
  await needs.getByRole("checkbox", { name: "IPv6" }).focus();
  await cave.page.keyboard.press("Space");
  await expect(said).toHaveText("7 exits fit");
  await expect(cave.row("Στοκχόλμη")).toHaveCount(0);
  await expect(cave.row("New York 2")).toHaveCount(1);
  await needs.getByRole("checkbox", { name: "DNS in the tunnel" }).check({ force: true });
  await expect(cave.row("New York 2")).toHaveCount(0);
  // A country without an exit has nothing that was asked for.
  await expect(cave.page.locator("#group-countries")).toHaveCount(0);

  // Another page and back: the filter is still on, and still to be seen.
  await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
  await cave.page.evaluate(() => (window.location.hash = "#/map"));
  await expect(needs.getByRole("checkbox", { name: "IPv6" })).toBeChecked();
  await needs.getByRole("checkbox", { name: "Confirmed IP" }).check({ force: true });
  await cave.find("Tokyo");
  await expect(cave.page.locator(".places__empty")).toContainText("No exit has all of these");
  await cave.page.getByRole("button", { name: "Clear filters" }).click();
  await expect(needs.getByRole("checkbox", { checked: true })).toHaveCount(0);
  await expect(cave.page.locator("#group-countries")).toBeAttached();
  await open.click();
  await expect(needs).toBeHidden();
  expect(await cave.commands()).toEqual([]);
});

test("a failed refresh keeps the old list and says how old it is", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await expect(cave.row("Στοκχόλμη").first()).toBeVisible();
  await cave.page.evaluate(() => {
    window.caveDemo!.agent.setFailure("exits.list", "TIMEOUT");
    window.caveDemo!.agent.setExits((all) => all);
  });
  await expect(cave.page.locator(".places__notice")).toContainText("The list was not refreshed");
  await expect(cave.row("Στοκχόλμη").first()).toBeVisible();
});

test("no exit at all explains what is needed", async ({ cave }) => {
  await cave.open({ exits: 0, lang: "en" });
  await expect(cave.panel).toHaveAttribute("data-kind", "empty");
  await expect(cave.main).toHaveText("Add exit");
  await cave.main.click();
  await expect(cave.page.getByRole("dialog")).toBeVisible();
});

test("below 1000 pixels the list opens in a drawer and Escape closes it", async ({ cave }) => {
  await cave.page.setViewportSize({ width: 880, height: 632 });
  await cave.open({ lang: "el" });
  await expect(cave.search).toBeHidden();
  const button = cave.page.getByRole("button", { name: "Τοποθεσίες" });
  await button.click();
  await expect(cave.search).toBeVisible();
  await cave.page.keyboard.press("Escape");
  await expect(cave.search).toBeHidden();
  await expect(button).toBeFocused();
});

test("the card of a country has its exits and cities, and choosing one asks nothing of the network", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const card = cave.page.locator(".card-place");
  await cave.row("United States").first().click();
  await expect(card.getByRole("heading", { name: "2 exits in this country" })).toBeVisible();
  await expect(card.locator(".card-place__exits button")).toHaveText([/^New York118 ms$/, /^New York 2New York121 ms$/]);
  await expect(card.locator(".card-place__cities button").first()).toHaveText("Washington, D.C.");
  // With the keyboard the card goes on from its new title.
  await card.getByRole("button", { name: "New York 2" }).press("Enter");
  await expect(card.getByRole("heading", { name: "New York 2" })).toBeFocused();
  await expect(cave.panel).toContainText("New York 2");

  // One that cannot be used says why, also here.
  await cave.row("Iceland").first().click();
  await expect(card.locator(".card-place__exits button")).toHaveText(/Reykjavík.*Does not answer/);
  // A city of a country without any exit is where a new one can be added.
  await cave.find("Portugal");
  await cave.row("Portugal").first().click();
  await card.getByRole("button", { name: "Porto", exact: true }).click();
  await expect(card.getByRole("heading", { name: "Porto" })).toBeVisible();
  await expect(card).toContainText("You have no exit here");
  expect(await cave.commands()).toEqual([]);
});

for (const theme of ["dark", "light", "high-contrast"] as const) {
  test(`the card of a country is accessible under the list and on the map (${theme})`, async ({ cave }) => {
    for (const width of [1440, 700]) {
      await cave.page.setViewportSize({ width, height: 932 });
      await cave.open({ theme, lang: "el", motion: "on" });
      if (width < 1000) await cave.page.getByRole("button", { name: "Τοποθεσίες" }).click();
      await cave.row("Ηνωμένες Πολιτείες").first().click();
      if (width < 1000) await cave.page.keyboard.press("Escape");
      await expect(cave.page.locator(".card-place__cities button").first()).toBeVisible();
      const { violations } = await new AxeBuilder({ page: cave.page }).include(".card-place").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
      expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`), `${width}`).toEqual([]);
      const box = (await cave.page.locator(".card-place").boundingBox())!;
      expect(box.x >= 0 && box.x + box.width <= width, "nothing sticks out").toBe(true);
    }
  });
}

test("while the exits are not known, the card of a country does not say that it has none", async ({ cave }) => {
  await cave.open({ lang: "en", link: "connecting" });
  await cave.find("Germany");
  await cave.row("Germany").first().click();
  const card = cave.page.locator(".card-place");
  await expect(card).toContainText("Your exits are not shown yet.");
  await expect(card).not.toContainText("no exit");
});

test("a country without an exit leads to the two ways of adding one", async ({ cave }) => {
  await cave.open({ lang: "en" });
  // With the page of the help already here, its topic and the title compete for the focus.
  await cave.page.waitForFunction(() => performance.getEntriesByType("resource").some((r) => r.name.includes("/Recovery-")));
  await cave.page.getByLabel("Search", { exact: true }).fill("Portugal");
  await cave.page.locator('.places [data-row]').filter({ hasText: "Portugal" }).first().click();
  const card = cave.page.locator(".card-place");
  await expect(card).toContainText("You have no exit here");
  await card.getByRole("button", { name: "How do I add an exit" }).click();
  const topic = cave.page.locator("details").filter({ hasText: "How do I add an exit" });
  await expect(topic).toHaveAttribute("open", "");
  await expect(topic).toContainText("A server of your own");
  await expect(topic).toContainText("A WireGuard connection you already have");
  await expect(topic.locator("summary")).toBeFocused();
  expect(await cave.commands()).toEqual([]);
  // The next visit starts with everything closed.
  await cave.page.evaluate(() => (window.location.hash = "#/map"));
  await cave.page.evaluate(() => (window.location.hash = "#/help"));
  await expect(cave.page.locator("details[open]")).toHaveCount(0);
});
