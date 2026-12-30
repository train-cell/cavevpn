import { BANNER, PAGES, STATES, expect, test, type Cave } from "../../apps/desktop/e2e/harness";
import { antipodes, closeCities } from "./arrangements";

const LOOKS = [
  { theme: "dark", lang: "el" },
  { theme: "light", lang: "en" },
  { theme: "dark", lang: "en" },
  { theme: "light", lang: "el" },
] as const;

/**
 * Graphics cards round edges differently, so the drawn Earth has pictures of its
 * own, with a little more room. The smallest sign on it is larger than this room.
 */
const EARTH = { maxDiffPixels: 60 };

const ready = async (cave: Cave, view: string): Promise<void> => {
  if (!view) return cave.mapReady();
  await expect(cave.page.locator("main .page > *").first()).toBeVisible();
  await expect(cave.page.locator("main .cv-skeleton")).toHaveCount(0);
};

const both = async (cave: Cave, name: string, look: string): Promise<void> => {
  await expect(cave.status).toBeVisible();
  await cave.picture(cave.status, `status-${name}-${look}`);
  await cave.picture(cave.panel, `panel-${name}-${look}`);
};

for (const { theme, lang } of LOOKS) {
  const look = `${theme}-${lang}`;

  test(`main window ${look}`, async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", theme, lang });
    await ready(cave, "");
    await cave.withoutGlobe();
    await cave.picture(cave.page, `map-${look}`);
  });

  test(`states ${look}`, async ({ cave }) => {
    // The head and the panel of every state. The map behind them has its own pictures.
    for (const state of STATES) {
      await cave.open({ scene: state, theme, lang });
      await both(cave, state.toLowerCase().replace("_", "-"), look);
    }
  });

  test(`moments that must not look protected ${look}`, async ({ cave }) => {
    const moments = {
      restart: { scene: "restart" },
      tampered: { scene: "tampered" },
      unproven: { scene: "unproven" },
      quiet: { scene: "quiet" },
      "last-known": { scene: "last-known" },
      unreachable: { scene: "EXIT_ACTIVE", link: "unreachable" },
      denied: { scene: "EXIT_ACTIVE", link: "denied" },
    };
    for (const [name, query] of Object.entries(moments)) {
      await cave.open({ ...query, theme, lang }, "settings");
      await cave.page.locator(".rail button").first().click();
      await both(cave, name, look);
    }
    await cave.open({ platform: "macos-arm64", theme, lang });
    await cave.panel.locator(".panel__pick").click();
    await cave.panel.getByRole("menuitemradio", { name: /Συνδυασμένη/ }).click();
    await both(cave, "no-strict", look);
  });
}

for (const { theme, lang } of LOOKS.slice(0, 2)) {
  const look = `${theme}-${lang}`;
  for (const view of PAGES) {
    test(`${view} ${look}`, async ({ cave }) => {
      await cave.open({ scene: "EXIT_ACTIVE", theme, lang, gateway: "active", history: true, recovery: true }, view);
      await ready(cave, view);
      await cave.picture(cave.page, `${view}-${look}`);
    });
  }
  test(`rules of another network ${look}`, async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", theme, lang, moved: true }, "firewall");
    await ready(cave, "firewall");
    await cave.picture(cave.page, `firewall-moved-${look}`);
  });
  // The three arrangements of the window and a large screen. Everything else is taken at 1440 by 900.
  for (const [width, height] of [[960, 640], [1100, 700], [1280, 800], [1920, 1080]] as const) {
    test(`main window ${width} by ${height} ${look}`, async ({ cave }) => {
      await cave.page.setViewportSize({ width, height: height + BANNER });
      await cave.open({ scene: "EXIT_ACTIVE", theme, lang });
      await ready(cave, "");
      await cave.withoutGlobe();
      await cave.picture(cave.page, `map-${width}-${look}`);
    });
  }
  test(`a country, beside the list and on the map ${look}`, async ({ cave }) => {
    const usa = lang === "el" ? "Ηνωμένες Πολιτείες" : "United States";
    await cave.open({ theme, lang });
    await ready(cave, "");
    await cave.page.getByRole("button", { name: lang === "el" ? "Δυνατότητες εξόδου" : "Exit abilities" }).click();
    await cave.page.getByRole("checkbox", { name: "IPv6" }).check({ force: true });
    await cave.row(usa).first().click();
    await cave.page.mouse.move(0, 0);
    await cave.picture(cave.page.locator(".column"), `country-${look}`);
    await cave.page.setViewportSize({ width: 960, height: 640 + BANNER });
    await expect(cave.page.locator(".map__card")).toBeVisible();
    await ready(cave, "");
    await cave.withoutGlobe();
    await cave.picture(cave.page, `country-960-${look}`);
  });
  test(`details, search and dialogs ${look}`, async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", theme, lang });
    await ready(cave, "");
    await cave.page.getByRole("button", { name: lang === "el" ? "Λεπτομέρειες" : "Details" }).click();
    await cave.picture(cave.page.locator(".cv-drawer"), `details-${look}`);
    await cave.open({ theme, lang });
    await ready(cave, "");
    await cave.find("Γερμ");
    await expect(cave.page.locator(".places")).toContainText(lang === "el" ? "Γερμανία" : "Germany");
    await cave.picture(cave.page.locator(".column"), `search-${look}`);
    await cave.page.getByRole("button", { name: lang === "el" ? "Προσθήκη εξόδου" : "Add exit" }).first().click();
    await cave.page.locator('input[value="server"]').check({ force: true });
    await expect(cave.page.locator(".guide code").first()).toBeVisible();
    await cave.picture(cave.page.locator("dialog"), `add-exit-${look}`);
  });
  test(`explanations and the profile of the administrator ${look}`, async ({ cave }) => {
    const say = (el: string, en: string): string => (lang === "el" ? el : en);
    await cave.open({ scene: "BLOCKED", theme, lang, model: "answers" });
    await cave.panel.getByRole("button", { name: say("Εξήγησέ το", "Explain this") }).click();
    await cave.page.mouse.move(0, 0); // The drawer opened under the pointer.
    await expect(cave.page.getByTestId("advice")).not.toBeEmpty();
    await cave.advance(2000);
    await expect(cave.page.getByTestId("advice").locator(".advice__model")).toBeVisible();
    await cave.picture(cave.page.locator(".cv-drawer"), `explained-${look}`);
    await cave.open({ theme, lang });
    await ready(cave, "");
    await cave.page.getByRole("button", { name: say("Σύγκριση εξόδων", "Compare exits") }).first().click();
    await expect(cave.page.locator("dialog .advice")).toBeVisible();
    await cave.picture(cave.page.locator("dialog"), `compare-${look}`);
    await cave.open({ theme, lang, managed: true }, "profiles");
    await cave.page.locator("main nav button").filter({ hasText: "Γραφείο" }).click();
    await cave.picture(cave.page, `managed-${look}`);
  });
  test(`speed test ${look}`, async ({ cave }) => {
    const say = (el: string, en: string): string => (lang === "el" ? el : en);
    // Without movement, because a picture of something that moves is another one each time.
    const query = { scene: "EXIT_ACTIVE", theme, lang, speedserver: "cloudflare", motion: "on" };
    const speed = cave.page.locator(".speed");
    const main = cave.page.getByTestId("speed-main");
    await cave.open({ ...query, speedpast: "both" }, "metrics");
    await ready(cave, "metrics");
    await cave.picture(cave.page, `speed-results-${look}`);
    await cave.open({ ...query, speedpast: "direct" }, "metrics");
    await main.click();
    // One phase after the other, as the messages of the service come.
    for (const ms of [1000, 800, 10_000, 4000]) {
      await cave.advance(ms);
      await expect(cave.page.getByRole("progressbar")).toBeVisible();
    }
    await cave.page.mouse.move(0, 0);
    await cave.picture(speed, `speed-running-${look}`);
    await cave.open({ ...query, speedpast: "tunnel" }, "metrics");
    await cave.page.getByTestId("speed-compare").getByRole("button").click();
    await cave.picture(cave.page.getByRole("dialog"), `speed-question-${look}`);

    await cave.page.setViewportSize({ width: 960, height: 1000 });
    await cave.open({ ...query, speedend: "failed", fail: "connection.resume:BUSY", speedpast: "partial" }, "metrics");
    await main.click();
    await cave.advance(7000);
    await expect(cave.page.getByTestId("speed-stage").getByRole("alert")).toBeVisible();
    await cave.page.mouse.move(0, 0);
    await cave.picture(speed, `speed-failed-${look}`);
    await cave.page.evaluate(() => (window.caveDemo!.agent.speed.end.how = "ok"));
    await cave.page.getByTestId("speed-compare").getByRole("button").click();
    await cave.page.getByRole("button", { name: say("Έναρξη σύγκρισης", "Start the comparison") }).click();
    const end = cave.page.getByTestId("speed-compare").getByRole("alert");
    for (let i = 0; i < 100 && !(await end.isVisible()); i++) await cave.advance(500);
    await cave.page.mouse.move(0, 0);
    await cave.picture(speed, `speed-left-paused-${look}`);

    // Taller than a phone, so that the line of the demo, which stays at the top, covers nothing in the picture.
    await cave.page.setViewportSize({ width: 390, height: 2600 });
    await cave.open({ ...query, speedpast: "both" }, "metrics");
    await ready(cave, "metrics");
    await cave.picture(speed, `speed-narrow-${look}`);
  });
  test(`components ${look}`, async ({ cave }) => {
    await cave.page.goto(`/gallery.html?theme=${theme}&lang=${lang}`);
    await expect(cave.page.locator("h1")).toBeVisible();
    await cave.page.evaluate(() => document.fonts.ready.then(() => undefined));
    await cave.picture(cave.page, `components-${look}`, { fullPage: true });
  });
  test(`first run ${look}`, async ({ cave }) => {
    await cave.open({ onboarding: true, theme, lang });
    await expect(cave.page.locator("h1")).toBeVisible();
    await cave.picture(cave.page, `welcome-${look}`);
    await cave.open({ onboarding: true, link: "denied", theme, lang });
    await expect(cave.page.locator(".access")).toBeVisible();
    await cave.picture(cave.page, `welcome-denied-${look}`);
    // The last step for somebody who has only just installed it, and has to choose who answers.
    await cave.open({ fresh: true, theme, lang });
    for (let step = 1; step < 4; step++) await cave.page.getByRole("button", { name: lang === "el" ? "Συνέχεια" : "Continue", exact: true }).click();
    await expect(cave.page.locator(".welcome select")).toBeVisible();
    await cave.picture(cave.page, `welcome-filters-${look}`);
  });
}

test("the situations that a person meets", async ({ cave }) => {
  const onlyHome = (): Promise<void> =>
    cave.page.evaluate(() => window.caveDemo!.agent.elsewhere({ exits: () => [], profiles: (all) => all.filter((p) => p.routingMode === "HOME_GATEWAY" || p.routingMode === "LOCAL_FILTER") }));
  const situations = {
    "no-exit": { exits: 0 },
    "only-home": { scene: "HOME_ACTIVE", then: onlyHome },
    many: { exits: 1000 },
    // Long enough for the panel to say so.
    slow: { scene: "CONNECTING", then: () => cave.advance(32_000) },
    lost: { scene: "lost" },
  } as Record<string, { scene?: string; exits?: number; then?: () => Promise<void> }>;
  for (const [name, { then, ...query }] of Object.entries(situations)) {
    await cave.open({ ...query, theme: "dark", lang: "el" });
    await then?.();
    await ready(cave, "");
    if (name === "many" || name === "slow") await cave.picture(cave.page.getByTestId("map"), `earth-${name}`, EARTH);
    await cave.withoutGlobe();
    await cave.picture(cave.page, `situation-${name}`);
  }
});

test("close up, with two routes", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", theme: "dark", lang: "el" });
  await ready(cave, "");
  await cave.pick("Στοκχόλμη");
  await ready(cave, "");
  await cave.picture(cave.page.getByTestId("map"), "earth-close", EARTH);
});

test("opposite places and close cities", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", theme: "dark", lang: "el" });
  await ready(cave, "");
  await antipodes(cave);
  await cave.picture(cave.page.getByTestId("map"), "earth-opposite", EARTH);
  await cave.page.locator(".map__tools button").last().click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await ready(cave, "");
  await cave.picture(cave.page.getByTestId("map"), "earth-opposite-flat", EARTH);

  // The window keeps this choice, so it is taken back before the next picture.
  await cave.page.locator(".map__tools button").last().click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe");
  await cave.open({ scene: "OFF", theme: "light", lang: "en" });
  await ready(cave, "");
  await closeCities(cave);
  await cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.camera.set([4.7, 51.6], 12));
  await ready(cave, "");
  await cave.picture(cave.page.getByTestId("map"), "earth-close-cities", EARTH);
});

test("high contrast", async ({ cave }) => {
  await cave.open({ scene: "DEGRADED", theme: "high-contrast", lang: "el" });
  await ready(cave, "");
  await cave.picture(cave.page.getByTestId("map"), "earth-high-contrast", EARTH);
  await cave.withoutGlobe();
  await cave.picture(cave.page, "map-high-contrast-el");
  await cave.open({ scene: "EXIT_ACTIVE", theme: "high-contrast", lang: "el", speedserver: "cloudflare", speedpast: "both", motion: "on" }, "metrics");
  await ready(cave, "metrics");
  await cave.picture(cave.page.locator(".speed"), "speed-high-contrast-el");
});

test("forced colours", async ({ cave, browserName }) => {
  test.skip(browserName === "webkit", "WebKit has no forced colours");
  await cave.page.emulateMedia({ forcedColors: "active" });
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" }, "settings");
  await ready(cave, "settings");
  await cave.picture(cave.page, "forced-colors-settings");
  await cave.open({ scene: "BLOCKED", lang: "en" });
  await ready(cave, "");
  await cave.withoutGlobe();
  await cave.picture(cave.page, "forced-colors-blocked");
  await cave.open({ scene: "OFF", lang: "en" });
  await ready(cave, "");
  await cave.page.getByRole("button", { name: "Exit abilities" }).click();
  await cave.page.getByRole("checkbox", { name: "IPv6" }).check({ force: true });
  await cave.row("United States").first().click();
  await cave.page.mouse.move(0, 0);
  await cave.picture(cave.page.locator(".column"), "forced-colors-country");
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en", speedserver: "cloudflare", speedpast: "both", motion: "on" }, "metrics");
  await ready(cave, "metrics");
  await cave.picture(cave.page.locator(".speed"), "forced-colors-speed");
});

test("flat map", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
  await ready(cave, "");
  await cave.page.locator(".map__tools button").last().click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await ready(cave, "");
  await cave.picture(cave.page.getByTestId("map"), "earth-flat", EARTH);
});

for (const theme of ["dark", "light"] as const) {
  test(`globe ${theme}`, async ({ cave }) => {
    await cave.open({ scene: "EXIT_ACTIVE", theme, lang: "el" });
    await ready(cave, "");
    await cave.picture(cave.page.getByTestId("map"), `earth-${theme}`, EARTH);
  });
}

/** A comparison that cannot fail proves nothing, so each kind of damage must be noticed. */
test.describe("the comparison notices", () => {
  test.beforeEach(() => {
    // Recording must never write a damaged picture.
    test.skip(["all", "changed"].includes(test.info().config.updateSnapshots));
  });
  const damage = {
    "a changed word": () => {
      document.querySelector(".panel__main")!.lastChild!.textContent = "Σύνδεση";
    },
    "a control that moved by four pixels": () => {
      document.querySelector<HTMLElement>(".panel__main")!.style.transform = "translateX(4px)";
    },
    "a protected look that is not true": () => {
      const fact = document.querySelector<HTMLElement>('[data-testid="fact-exit"]')!;
      if (fact.dataset["tone"] === "ok") throw new Error("This fact is already green, so the test would prove nothing.");
      // Only the small sign turns green. The word beside it stays as it was.
      fact.querySelector("svg")!.style.color = getComputedStyle(document.documentElement).getPropertyValue("--cv-ok");
    },
  };
  for (const [name, spoil] of Object.entries(damage)) {
    test(name, async ({ cave }) => {
      await cave.open({ scene: "BLOCKED", theme: "dark", lang: "el" });
      await expect(cave.status).toBeVisible();
      await cave.picture(cave.panel, "panel-blocked-dark-el");
      await cave.page.evaluate(spoil);
      await expect(cave.picture(cave.panel, "panel-blocked-dark-el", { timeout: 1500 })).rejects.toThrow(/pixels|ratio/);
    });
  }

  // Each of these is one sign among many on a large picture, and nothing else of the page changes the view.
  const lost = {
    "an exit that is gone from the map": () => window.caveDemo!.agent.setExits((all) => all.filter((e) => e.exitId !== "exit-sto")),
    "an exit that lost the sign of not answering": () => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.exitId === "exit-new" ? { ...e, health: "up" as const } : e))),
  };
  for (const [name, spoil] of Object.entries(lost)) {
    test(name, async ({ cave }) => {
      await cave.open({ scene: "EXIT_ACTIVE", theme: "dark", lang: "el" });
      await cave.mapReady();
      const map = cave.page.getByTestId("map");
      await cave.picture(map, "earth-dark", EARTH);
      const centre = (): Promise<unknown> => cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.camera.centre);
      const before = await centre();
      await cave.page.evaluate(spoil);
      await cave.mapReady();
      expect(await centre()).toEqual(before);
      await expect(cave.picture(map, "earth-dark", { ...EARTH, timeout: 1500 })).rejects.toThrow(/pixels|ratio/);
    });
  }
});
