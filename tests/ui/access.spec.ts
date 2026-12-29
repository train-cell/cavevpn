import { AxeBuilder, PAGES, expect, test, type Cave } from "../../apps/desktop/e2e/harness";

const scan = async (cave: Cave, what: string): Promise<void> => {
  // A colour in the middle of a fade is nobody's colour.
  await cave.page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getComputedTiming().iterations !== Infinity).map((a) => a.finished)).then(() => undefined));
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

test("axe finds nothing in the administration of the gateway", async ({ cave }) => {
  await cave.open({ lang: "el", theme: "dark", gateway: "active" }, "devices");
  await cave.page.getByLabel("Κωδικός διαχειριστή").fill("demo");
  await cave.page.keyboard.press("Enter");
  await expect(cave.page.getByRole("rowheader", { name: /Κινητό/ })).toBeVisible();
  await scan(cave, "lists");
  await cave.page.getByRole("button", { name: /^Έγκριση/ }).click();
  const dialog = cave.page.getByRole("dialog");
  await dialog.getByRole("checkbox").check({ force: true });
  await dialog.getByRole("button", { name: "Έγκριση" }).click();
  await expect(dialog.getByLabel("Δημόσιο κλειδί της συσκευής")).toHaveAttribute("aria-invalid", "true");
  await scan(cave, "approval with two mistakes");
  await cave.page.keyboard.press("Escape");
  await cave.advance(5 * 60_000 + 1000);
  await cave.page.getByRole("button", { name: /^Ανάκληση: Φορητός/ }).click();
  await dialog.getByRole("checkbox").check({ force: true });
  await dialog.getByRole("button", { name: "Ανάκληση" }).click();
  await expect(dialog.getByLabel("Κωδικός διαχειριστή")).toBeFocused();
  await scan(cave, "password again");
});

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

/** Zoom in a web view makes the page narrower, so it is tested as a narrower page. */
for (const [zoom, width, height] of [["200%", 720, 466], ["400%", 360, 233]] as const) {
  test(`at ${zoom} nothing is cut off and nothing scrolls sideways`, async ({ cave }) => {
    test.setTimeout(60_000);
    await cave.page.setViewportSize({ width, height });
    for (const view of ["", ...PAGES]) {
      await cave.open({ scene: "EXIT_ACTIVE", lang: "el", gateway: "active", recovery: true, history: true }, view);
      if (view) await expect(cave.page.locator("main .page > *").first()).toBeVisible();
      const cut = await cave.page.evaluate(() => {
        const wide = document.documentElement.scrollWidth - innerWidth;
        const out = [...document.querySelectorAll<HTMLElement>("button, input:not([type=radio]):not([type=checkbox]), select, h1, h2, h3, p, dd, dt")]
          .filter((el) => {
            const box = el.getBoundingClientRect();
            if (box.width === 0 || el.closest(".cv-hidden, .skip, .cv-table")) return false;
            return box.right > innerWidth + 1 || box.left < -1;
          })
          .map((el) => el.outerHTML.slice(0, 100));
        return { wide, out };
      });
      expect(cut, view || "map").toEqual({ wide: 0, out: [] });
    }
    // The main action can still be reached.
    await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
    await cave.main.scrollIntoViewIfNeeded();
    await expect(cave.main).toBeInViewport();
    await cave.main.click();
    expect(await cave.commands()).toEqual(["connection.disconnect"]);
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
});
