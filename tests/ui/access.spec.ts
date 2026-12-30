import { AxeBuilder, BANNER, PAGES, expect, test, type Cave, type Locator, type Page } from "../../apps/desktop/e2e/harness";

const scan = async (cave: Cave, what: string): Promise<void> => {
  // A colour in the middle of a fade is nobody's colour. A fade begins with the
  // frame after the change, so there have to be two frames without any.
  await cave.page.evaluate(async () => {
    const frame = (): Promise<unknown> => new Promise((done) => requestAnimationFrame(done));
    for (let still = 0; still < 2; still += 1) {
      await frame();
      const fades = document.getAnimations().filter((a) => a.playState === "running" && a.effect?.getComputedTiming().iterations !== Infinity);
      if (fades.length > 0) still = -1;
      await Promise.allSettled(fades.map((a) => a.finished));
    }
  });
  const { violations } = await new AxeBuilder({ page: cave.page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => `${n.target.join(" ")} ${n.failureSummary?.split("\n")[1] ?? ""}`).join(" | ")}`), what).toEqual([]);
};

for (const [theme, lang] of [["dark", "el"], ["light", "en"], ["high-contrast", "el"]] as const) {
  test(`axe finds nothing on any page (${theme}, ${lang})`, async ({ cave }) => {
    test.setTimeout(4 * test.info().project.timeout);
    await cave.open({ scene: "EXIT_ACTIVE", theme, lang, gateway: "active", history: true, recovery: true });
    await cave.mapReady();
    await scan(cave, "map");
    for (const page of PAGES) {
      await cave.page.evaluate((name) => (window.location.hash = `#/${name}`), page);
      await expect(cave.page.locator("main .page > *").first()).toBeVisible();
      await expect(cave.page.locator("main .cv-skeleton")).toHaveCount(0);
      await scan(cave, page);
    }
    await cave.open({ onboarding: true, theme, lang });
    await expect(cave.page.locator("h1")).toBeVisible();
    await scan(cave, "welcome");
  });
}

test("nothing inside a page can scroll the window around it", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" }, "profiles");
  await expect(cave.page.locator("main .page > *").first()).toBeVisible();
  const moved = await cave.page.evaluate(() => {
    // Stands for a hidden control or an animation that reaches out of the page.
    const far = document.createElement("i");
    far.style.cssText = "position: absolute; top: 3000px; width: 1px; height: 1px";
    const frame = document.querySelector<HTMLElement>(".window")!;
    frame.append(far);
    far.scrollIntoView();
    frame.scrollTop += 50;
    return [frame.scrollTop, document.scrollingElement!.scrollTop];
  });
  expect(moved).toEqual([0, 0]);
});

for (const [theme, lang, width, height] of [["dark", "el", 1440, 932], ["light", "en", 480, 640], ["high-contrast", "el", 960, 640]] as const) {
  test(`axe finds nothing in the administration of the gateway (${theme}, ${width} by ${height})`, async ({ cave }) => {
    test.setTimeout(3 * test.info().project.timeout);
    const say = (el: string, en: string): string => (lang === "el" ? el : en);
    await cave.page.setViewportSize({ width, height });
    await cave.open({ lang, theme, gateway: "active" }, "devices");
    await cave.page.getByLabel(say("Κωδικός διαχειριστή", "Administrator password")).fill("demo");
    await cave.page.keyboard.press("Enter");
    const panel = cave.page.locator("dialog.gateway-window");
    const links = panel.getByRole("navigation").getByRole("link");
    await expect(links).toHaveCount(7);
    for (const link of await links.all()) {
      await link.click();
      await expect(panel.getByRole("heading", { level: 1 })).toBeVisible();
      await expect(panel.locator(".cv-skeleton")).toHaveCount(0);
      await scan(cave, (await link.innerText()).trim());
      // A page may be longer than the window and never wider.
      expect(await panel.evaluate((it) => [...it.querySelectorAll(".gateway-window__body, .gw-panel, .gw-main")].filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.className))).toEqual([]);
    }
    await links.nth(1).click();
    await panel.getByRole("button", { name: say("Κάλεσε συσκευή", "Invite a device") }).click();
    await cave.page.getByLabel(say("Όνομα της συσκευής", "Name of the device")).fill("Tablet");
    await cave.page.keyboard.press("Enter");
    await expect(cave.page.getByText(/^cavevpn-invite:/)).toBeVisible();
    await scan(cave, "invitation");
    await cave.page.keyboard.press("Escape");
    await cave.advance(5 * 60_000 + 1000);
    await panel.getByRole("button", { name: /Φορητός/ }).click();
    await scan(cave, "one device");
    await panel.getByRole("button", { name: say("Ανακάλεσε την πρόσβαση", "Revoke access") }).click();
    const asked = cave.page.getByRole("dialog", { name: /Φορητός/ }).last();
    await scan(cave, "revocation");
    await asked.getByRole("button", { name: say("Ανακάλεσε την πρόσβαση", "Revoke access") }).click();
    await expect(cave.page.locator("input[type=password]")).toBeFocused();
    await scan(cave, "password again");
  });
}

test("axe finds nothing in the states, the drawer and the dialogs", async ({ cave }) => {
  test.setTimeout(4 * test.info().project.timeout);
  for (const scene of ["BLOCKED", "ERROR", "DEGRADED", "PAUSED", "CONNECTING", "permission", "silent", "pending", "last-known"]) {
    for (const theme of ["dark", "light"]) {
      await cave.open({ scene, theme });
      await expect(cave.status).toBeVisible();
      await scan(cave, `${scene} ${theme}`);
    }
  }
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en", moved: true }, "firewall");
  await cave.page.getByRole("button", { name: /Add again here/ }).click();
  await expect(cave.page.getByRole("dialog")).toBeVisible();
  await scan(cave, "rule of another network");
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.page.getByRole("button", { name: "Details" }).click();
  await scan(cave, "details");
  await cave.page.getByRole("button", { name: "Add exit" }).first().click();
  await cave.page.locator('input[value="server"]').check({ force: true });
  await scan(cave, "add exit");
});

/** What the keyboard reaches, in order, until it comes around again. */
async function tabStops(cave: Cave, limit = 160): Promise<{ name: string; ring: boolean; seen: boolean }[]> {
  const stops: { name: string; ring: boolean; seen: boolean }[] = [];
  const key = cave.page.context().browser()!.browserType().name() === "webkit" ? "Alt+Tab" : "Tab";
  await cave.page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  for (let i = 0; i < limit; i++) {
    await cave.page.keyboard.press(key);
    const stop = await cave.page.evaluate(async () => {
      const el = document.activeElement as HTMLElement | null;
      if (!el || el === document.body) return null;
      if (el.dataset["visited"]) return "again" as const;
      el.dataset["visited"] = "1";
      // A hidden radio or switch shows its ring on the part that a person sees.
      const label = el.closest("label");
      const shown = [el, el.nextElementSibling, el.parentElement, label].filter((e): e is HTMLElement => e instanceof Element);
      const ring = (): boolean =>
        shown.some((e) => {
          const style = getComputedStyle(e);
          return (style.outlineStyle !== "none" && parseFloat(style.outlineWidth) >= 2) || style.boxShadow !== "none";
        });
      const seen = (): boolean => {
        const box = (el.getBoundingClientRect().width > 2 ? el : (label ?? el.parentElement!)).getBoundingClientRect();
        const [x, y] = [box.left + box.width / 2, box.top + Math.min(box.height / 2, 20)];
        const top = document.elementFromPoint(x, y);
        return box.width > 0 && top !== null && [el, label, el.parentElement].some((e) => e?.contains(top));
      };
      // Scrolling to the control takes a few pictures on a busy computer.
      for (let i = 0; i < 40 && !(ring() && seen()); i++) await new Promise((done) => requestAnimationFrame(done));
      return { name: el.getAttribute("aria-label") ?? (el.innerText || el.outerHTML).slice(0, 80), ring: ring(), seen: seen() };
    });
    if (stop === "again") break;
    if (stop) stops.push(stop);
  }
  return stops;
}

for (const view of ["", ...PAGES]) {
  test(`every stop of the keyboard is visible: ${view || "map"}`, async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", gateway: "active", recovery: true }, view);
    if (!view) await cave.mapReady();
    else await expect(cave.page.locator("main .page > *").first()).toBeVisible();
    const stops = await tabStops(cave);
    expect(stops.length).toBeGreaterThan(view ? 8 : 15);
    expect(stops.filter((s) => !s.ring).map((s) => s.name), "without a ring").toEqual([]);
    expect(stops.filter((s) => !s.seen).map((s) => s.name), "hidden or covered").toEqual([]);
  });
}

/** Presses the key until this has the focus, as a person does who sees where it is. */
async function tabTo(cave: Cave, target: Locator, back = false): Promise<void> {
  const webkit = cave.page.context().browser()!.browserType().name() === "webkit";
  const key = `${back ? "Shift+" : ""}${webkit ? "Alt+" : ""}Tab`;
  const there = (): Promise<boolean> => target.evaluateAll((all) => all.includes(document.activeElement as HTMLElement));
  for (let i = 0; i < 60; i++) {
    await cave.page.keyboard.press(key);
    if (!(await there())) continue;
    const ring = (): Promise<boolean> =>
      cave.page.evaluate(() => {
        const el = document.activeElement!;
        return [el, el.nextElementSibling, el.parentElement].some((e) => e !== null && getComputedStyle(e).outlineStyle !== "none" && parseFloat(getComputedStyle(e).outlineWidth) >= 2);
      });
    await expect.poll(ring, "the focus can be seen").toBe(true);
    return;
  }
  throw new Error("The keyboard does not get there.");
}

for (const [width, height] of [[1440, 900], [960, 640]] as const) {
  test(`the whole way works without a mouse, from the first run to a cancelled connection (${width} by ${height})`, async ({ cave }) => {
    const { page } = cave;
    const named = (name: string, within: Page | Locator = page): Locator => within.getByRole("button", { name, exact: true });
    await page.addInitScript(() => {
      const used: string[] = [];
      (window as unknown as { used: string[] }).used = used;
      for (const name of ["pointerdown", "mousedown", "mousemove", "wheel", "touchstart"]) window.addEventListener(name, () => used.push(name), true);
    });
    await page.setViewportSize({ width, height: height + BANNER });
    await cave.open({ onboarding: true, lang: "en" });

    // The first run. Each step starts at its title, so the next Tab is the first control of the step.
    await expect(page.getByText("Step 1 of 4")).toBeVisible();
    await tabTo(cave, named("Continue"));
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { level: 1 })).toBeFocused();
    await tabTo(cave, page.locator('input[name="way"]'));
    await page.keyboard.press("ArrowDown");
    await expect(page.locator('input[value="wireguard"]')).toBeChecked();
    for (const step of [3, 4]) {
      await tabTo(cave, named("Continue"));
      await page.keyboard.press("Enter");
      await expect(page.getByText(`Step ${step} of 4`)).toBeVisible();
      await expect(page.getByRole("heading", { level: 1 })).toBeFocused();
    }
    await tabTo(cave, named("Open the map"));
    await page.keyboard.press("Enter");
    await expect(cave.status).toContainText("VPN is off");
    await cave.mapReady();

    // The list. In a narrow window it stands in a drawer of its own.
    const narrow = width < 1000;
    if (narrow) {
      await tabTo(cave, named("Places"));
      await page.keyboard.press("Enter");
      await expect(page.getByRole("dialog")).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(named("Places")).toBeFocused();
      await page.keyboard.press("Enter");
    }
    await tabTo(cave, cave.search);
    await page.keyboard.type("Στοκ");
    await page.keyboard.press("ArrowDown");
    await expect(page.locator("[data-row]:focus")).toContainText("Στοκχόλμη");
    await page.keyboard.press("Enter");
    await expect(cave.panel).toContainText("Στοκχόλμη");
    await expect(page.locator('[data-row][aria-current="true"]')).toBeFocused();
    expect((await cave.commands()).filter((c) => c !== "preferences.patch")).toEqual([]);

    // A question that is answered with no. The focus goes back to what asked it.
    const remove = named("Remove");
    await tabTo(cave, remove);
    await page.keyboard.press("Enter");
    const question = page.locator("dialog[open]");
    await expect(question).toContainText("Στοκχόλμη");
    await tabTo(cave, named("Cancel", question));
    await page.keyboard.press("Enter");
    await expect(remove).toBeFocused();
    if (narrow) {
      await page.keyboard.press("Escape");
      await expect(named("Places")).toBeFocused();
    }

    // The agreement and the way back out of it, both on the same button.
    await tabTo(cave, cave.main);
    await page.keyboard.press("Enter");
    await expect(cave.main).toHaveText("Cancel");
    await expect(cave.main).toBeFocused();
    await cave.advance(500);
    await page.keyboard.press("Enter");
    await cave.advance(20_000);
    await expect(cave.status).toContainText("VPN is off");
    await expect(cave.main).toHaveText("Connect");
    await expect(cave.main).toBeFocused();

    // The details.
    const details = named("Details");
    await tabTo(cave, details, true);
    await page.keyboard.press("Enter");
    const drawer = page.locator(".cv-drawer").last();
    await expect(drawer).toBeVisible();
    await expect.poll(() => drawer.evaluate((el) => el.contains(document.activeElement))).toBe(true);
    await page.keyboard.press("Escape");
    await expect(drawer).toHaveCount(0);
    await expect(details).toBeFocused();

    expect((await cave.sent()).filter((s) => s.command !== "preferences.patch")).toMatchObject([{ command: "exits.remove", payload: { dryRun: true } }, { command: "connection.connect", payload: { exitId: "exit-sto" } }, { command: "connection.cancel" }]);
    expect(await page.evaluate(() => (window as unknown as { used: string[] }).used)).toEqual([]);
  });
}

test("the focus goes to the next useful control when the pressed button goes away", async ({ cave }) => {
  const { page } = cave;
  const named = (name: string): Locator => page.getByRole("button", { name, exact: true });
  const press = async (button: Locator): Promise<void> => {
    await button.focus();
    await page.keyboard.press("Enter");
  };
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.pick("Στοκχόλμη");
  await press(named("Clear selection"));
  await expect(cave.main).toHaveText("Disconnect");
  await expect(cave.main).toBeFocused();

  await press(named("Pause"));
  await page.keyboard.press("Enter");
  await expect(cave.main).toHaveText("Resume protection");
  await expect(cave.main).toBeFocused();

  await cave.open({ scene: "BLOCKED", lang: "en" });
  await press(named("Disconnect"));
  await cave.advance(20_000);
  await expect(cave.main).toHaveText("Connect");
  await expect(cave.main).toBeFocused();

  await cave.open({ lang: "en", fail: "connection.connect:PERMISSION_DENIED" });
  await press(cave.main);
  await press(named("Dismiss"));
  await expect(cave.panel.getByRole("alert")).toHaveCount(0);
  await expect(cave.main).toBeFocused();

  // The card of a place gives the focus back to the row that opened it.
  await cave.search.focus();
  await page.keyboard.type("Στοκ");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await press(page.locator(".card-place").getByRole("button", { name: "Close", exact: true }));
  await expect(page.locator(".card-place")).toHaveCount(0);
  await expect(page.locator("[data-row]:focus")).toContainText("Στοκχόλμη");

  // With the mouse nobody sees a ring appear somewhere else.
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.pick("Στοκχόλμη");
  await named("Clear selection").click();
  await expect(cave.main).toHaveText("Disconnect");
  expect(await cave.main.evaluate((el) => el.matches(":focus-visible"))).toBe(false);
});

test("a dialog keeps the keyboard, Escape closes it, and the focus goes back", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const add = cave.page.getByRole("button", { name: "Add exit" }).first();
  await add.focus();
  await cave.page.keyboard.press("Enter");
  const dialog = cave.page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  for (let i = 0; i < 12; i++) {
    await cave.page.keyboard.press("Tab");
    expect(await cave.page.evaluate(() => document.activeElement === document.body || document.querySelector("dialog")!.contains(document.activeElement))).toBe(true);
  }
  await cave.page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(add).toBeFocused();
});

test("a new page starts at its title", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.page.getByRole("button", { name: "Filters", exact: true }).or(cave.page.getByRole("link", { name: "Filters", exact: true })).first().click();
  await expect(cave.page.getByRole("heading", { level: 1 })).toBeFocused();
});

test("every target is at least 24 pixels, or has that much room", async ({ cave }) => {
  for (const view of ["", ...PAGES]) {
    await cave.open({ scene: "EXIT_ACTIVE", lang: "en", gateway: "active", recovery: true, history: true }, view);
    if (view) await expect(cave.page.locator("main .page > *").first()).toBeVisible();
    const small = await cave.page.evaluate(() => {
      const boxes = [...document.querySelectorAll<HTMLElement>("button, a[href], input, select, textarea, summary, [role=button]")]
        .map((el) => ({ el, box: (el.closest("label") ?? el).getBoundingClientRect() }))
        .filter(({ el, box }) => box.width > 0 && getComputedStyle(el).visibility !== "hidden" && !el.closest(".skip"));
      return boxes
        .filter(({ box }) => box.width < 24 || box.height < 24)
        .filter(({ el, box }) => {
          const [x, y] = [box.left + box.width / 2, box.top + box.height / 2];
          return boxes.some((o) => o.el !== el && !(o.el.closest("label") && o.el.closest("label") === el.closest("label")) && x + 12 > o.box.left && x - 12 < o.box.right && y + 12 > o.box.top && y - 12 < o.box.bottom);
        })
        .map(({ el }) => el.outerHTML.slice(0, 120));
    });
    expect(small, view || "map").toEqual([]);
  }
});

/** What sticks out at a side, and words that stand in a column of single letters. */
const cutOff = (cave: Cave): Promise<unknown> =>
  cave.page.evaluate(() => {
    const wide = document.documentElement.scrollWidth - innerWidth;
    const out = [...document.querySelectorAll<HTMLElement>("button, input:not([type=radio]):not([type=checkbox]), select, h1, h2, h3, p, dd, dt")]
      .filter((el) => {
        const box = el.getBoundingClientRect();
        if (box.width === 0 || el.closest(".cv-hidden, .skip, .cv-table")) return false;
        return box.right > innerWidth + 1 || box.left < -1 || (box.width < 40 && box.height > 80);
      })
      .map((el) => el.outerHTML.slice(0, 100));
    return { wide, out };
  });
const WHOLE = { wide: 0, out: [] };

/** Zoom in a web view makes the page narrower, so it is tested as a narrower page. */
for (const [zoom, width, height] of [["200%", 720, 466], ["400%", 360, 233]] as const) {
  test(`at ${zoom} nothing is cut off and nothing scrolls sideways`, async ({ cave }) => {
    test.setTimeout(60_000);
    await cave.page.setViewportSize({ width, height });
    for (const view of ["", ...PAGES]) {
      await cave.open({ scene: "EXIT_ACTIVE", lang: "el", gateway: "active", recovery: true, history: true, storage: "read-only" }, view);
      if (view) await expect(cave.page.locator("main .page > *").first()).toBeVisible();
      expect(await cutOff(cave), view || "map").toEqual(WHOLE);
    }
    // The main action can still be reached.
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
    await cave.main.scrollIntoViewIfNeeded();
    await expect(cave.main).toBeInViewport();
    await cave.main.click();
    expect(await cave.commands()).toEqual(["connection.disconnect"]);
  });
}

/** The sizes that the settings offer, in the smallest window that the app allows. */
for (const percent of [125, 150, 175, 200]) {
  test(`with text at ${percent}% the smallest window still shows everything`, async ({ cave }) => {
    test.setTimeout(2 * test.info().project.timeout);
    await cave.page.setViewportSize({ width: Math.floor((880 * 100) / percent), height: Math.floor((600 * 100) / percent) });
    for (const view of ["", ...PAGES]) {
      await cave.open({ scene: "EXIT_ACTIVE", lang: "el", gateway: "active", history: true }, view);
      if (view) await expect(cave.page.locator("main .page > *").first()).toBeVisible();
      expect(await cutOff(cave), view || "map").toEqual(WHOLE);
    }
    // The guide, where somebody chooses this size, up to its last step.
    await cave.open({ lang: "el", fresh: true });
    for (const step of [1, 2, 3, 4]) {
      await expect(cave.page.getByText(`Βήμα ${step} από 4`)).toBeVisible();
      expect(await cutOff(cave), `step ${step}`).toEqual(WHOLE);
      const on = cave.page.getByRole("button", { name: step < 4 ? "Συνέχεια" : "Άνοιγμα χάρτη" });
      await on.click();
    }
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
    await cave.page.getByRole("button", { name: "Λεπτομέρειες" }).click();
    await expect(cave.page.locator(".details")).toBeVisible();
    // It slides in, so it is measured where it comes to rest.
    await expect.poll(() => cutOff(cave), "details").toEqual(WHOLE);
    // A dialog, with the longest text that one has, can be used to its end.
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" }, "profiles");
    await cave.page.locator("main").getByRole("button", { name: /Νέο προφίλ|Προσθήκη/ }).first().click();
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect.poll(() => cutOff(cave), "dialog").toEqual(WHOLE);
    const last = dialog.getByRole("button").last();
    await last.scrollIntoViewIfNeeded();
    await expect(last).toBeInViewport({ ratio: 1 });
  });
}

test("very long Greek names stay inside their places", async ({ cave }) => {
  const long = "Εξαιρετικά μακρύ όνομα εξόδου που γράφτηκε χωρίς καμία σκέψη για τον χώρο της οθόνης, με <b>σήμανση</b> στη μέση";
  for (const [width, height] of [[1440, 932], [1100, 732], [880, 632]] as const) {
    await cave.page.setViewportSize({ width, height });
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
    await cave.page.evaluate((name) => window.caveDemo!.agent.setExits((all) => all.map((e) => ({ ...e, label: `${name} ${e.exitId}` }))), long);
    await expect(cave.panel).toContainText(long);
    const panel = (await cave.panel.boundingBox())!;
    const main = (await cave.main.boundingBox())!;
    expect(main.x + main.width).toBeLessThanOrEqual(panel.x + panel.width);
    expect(main.width).toBeGreaterThanOrEqual(120);
    expect(await cave.panel.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
    expect(await cave.page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBe(0);
  }
  // A screen reader gets the whole name, and the marks in it are only text.
  await cave.page.setViewportSize({ width: 1440, height: 932 });
  const whole = `${long} exit-ams`;
  expect(whole.length).toBeGreaterThanOrEqual(120);
  await expect(cave.page.getByRole("button", { name: whole }).first()).toBeAttached();
  expect(await cave.page.locator(".places b, .panel b").count()).toBe(0);
});

test("a word without a text breaks no page and is never shown as it came", async ({ cave }) => {
  for (const [lang, details, known, missing] of [["en", "Details", "Malware", "Text missing"], ["el", "Λεπτομέρειες", "Κακόβουλα", "Το κείμενο λείπει"]] as const) {
    await cave.open({ scene: "EXIT_ACTIVE", lang });
    // A newer service knows a filter that this app has no words for.
    await cave.page.evaluate(() => window.caveDemo!.agent.push({ filtersActive: ["malware", "newer_filter.kind<b>"] as never }));
    await cave.page.getByRole("button", { name: details, exact: true }).click();
    const drawer = cave.page.locator(".details");
    await expect(drawer).toContainText(`${known}, ${missing}`);
    // Neither the eye nor a screen reader gets the raw word.
    expect(await cave.page.locator("body").ariaSnapshot()).not.toContain("newer_filter");
    await expect(cave.page.locator("body")).not.toContainText("newer_filter");
    await expect(cave.status).toHaveAttribute("data-tone", "ok");
  }
});

test("forced colours keep every state and choice readable without our palette", async ({ cave, browserName }) => {
  test.skip(browserName === "webkit", "WebKit has no forced colours");
  await cave.page.emulateMedia({ forcedColors: "active" });
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "settings");
  const styles = await cave.page.getByRole("switch", { name: "Notifications" }).evaluate((el) => {
    const track = (el.nextElementSibling ?? el) as HTMLElement;
    const style = getComputedStyle(track);
    return { border: style.borderTopStyle, width: parseFloat(style.borderTopWidth) };
  });
  expect(styles.border).not.toBe("none");
  expect(styles.width).toBeGreaterThanOrEqual(1);
  // The system does not recolour icons, so each one has to follow the text beside it.
  for (const [scene, view] of [["BLOCKED", ""], ["EXIT_ACTIVE", ""], ["EXIT_ACTIVE", "settings"], ["EXIT_ACTIVE", "firewall"]] as const) {
    await cave.open({ scene, lang: "en" }, view);
    await expect(cave.page.locator("svg").first()).toBeVisible();
    const own = await cave.page.locator("svg:visible").evaluateAll((all) =>
      all.filter((svg) => getComputedStyle(svg).color !== getComputedStyle(svg.parentElement!).color).map((svg) => svg.parentElement!.className));
    expect(own, `${scene} ${view}`).toEqual([]);
  }
});
