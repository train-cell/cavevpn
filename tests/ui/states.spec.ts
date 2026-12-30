import { STATE_LABELS } from "../../packages/ui/src/i18n/state";
import { BANNER, PAGES, STATES, expect, test } from "../../apps/desktop/e2e/harness";

const MAIN = {
  OFF: "Σύνδεση",
  LOCAL_FILTERS: "Απενεργοποίηση φίλτρων",
  CONNECTING: "Ακύρωση",
  CHECKING: "Ακύρωση",
  HOME_ACTIVE: "Αποσύνδεση",
  EXIT_ACTIVE: "Αποσύνδεση",
  DEGRADED: "Αποσύνδεση",
  BLOCKED: "Δοκιμή ξανά",
} as const;

for (const state of STATES) {
  test(`${state} says exactly what it is, in both languages`, async ({ cave }) => {
    for (const lang of ["el", "en"] as const) {
      await cave.open({ scene: state, lang });
      const words = STATE_LABELS[lang][state].split("{time}");
      for (const part of words) await expect(cave.status).toContainText(part);
      await expect(cave.page.getByTestId("demo-banner")).toBeVisible();
    }
    // Green belongs to the two confirmed states.
    const tone = await cave.status.getAttribute("data-tone");
    expect(tone === "ok").toBe(state === "EXIT_ACTIVE" || state === "HOME_ACTIVE");
  });
}

test("the demo says that nothing is real, most of all right after connecting", async ({ cave }) => {
  await cave.open({ lang: "en" });
  const banner = cave.page.getByTestId("demo-banner");
  await expect(banner).toContainText("Your IP does not change");
  await cave.main.click();
  await cave.advance(10_000);
  await expect(cave.status).toContainText("External exit active");
  await expect(banner).toContainText("You are not really connected. Websites still see your own IP.");
  const sent = (await cave.commands()).length;
  await banner.getByRole("button", { name: "How to connect for real" }).click();
  const dialog = cave.page.getByRole("dialog", { name: "A real connection" });
  await expect(dialog).toContainText("the exit has to be in Tokyo");
  await dialog.getByRole("button", { name: "Close" }).last().click();
  await expect(dialog).toBeHidden();
  await expect(banner.getByRole("button")).toBeFocused();
  expect(await cave.commands()).toHaveLength(sent);
});

test("the main button says what it will do", async ({ cave }) => {
  for (const [state, label] of Object.entries(MAIN)) {
    await cave.open({ scene: state, lang: "el" });
    await expect(cave.main, state).toHaveText(label);
  }
});

for (const lang of ["el", "en"] as const) {
  test(`no word of the head and the panel is cut in any state, from the smallest window on (${lang})`, async ({ cave }) => {
    const scenes = [...STATES, "restart", "tampered", "changed", "gone", "unproven", "quiet", "recheck", "permission", "silent", "lost", "pending", "last-known"];
    for (const query of [...scenes.map((scene) => ({ scene })), { exits: 0 }]) {
      await cave.open({ ...query, lang });
      for (const [width, height] of [[880, 600], [960, 640], [1100, 700], [1280, 800]] as const) {
        await cave.page.setViewportSize({ width, height: height + BANNER });
        const cut = await cave.page.evaluate(() =>
          [...document.querySelectorAll<HTMLElement>('[data-testid="panel"] *, [data-testid="status"] *')]
            .filter((el) => getComputedStyle(el).overflowX !== "visible" && (el.scrollWidth > el.clientWidth + 1 || el.scrollHeight > el.clientHeight + 1))
            .map((el) => `${el.className}: ${el.textContent}`),
        );
        expect(cut, `${JSON.stringify(query)} at ${width}`).toEqual([]);
      }
    }
  });
}

const PROTECTED = [/Εξωτερική έξοδος ενεργή/, /Οικιακή IP ορατή/, /Προστατευμένο/, /Σε χρήση τώρα/, /Μέσα από την έξοδο/, /External exit active/, /Protected\b/, /In use now/, /Through the exit/];

/** Everything a screen reader could say, and everything that is drawn as protected. */
async function looksUnprotected(cave: import("../../apps/desktop/e2e/harness").Cave): Promise<void> {
  const spoken = await cave.page.locator("body").ariaSnapshot();
  const shown = await cave.page.locator("body").innerText();
  for (const words of PROTECTED) {
    expect(spoken).not.toMatch(words);
    expect(shown).not.toMatch(words);
  }
  await expect(cave.page.locator('[data-tone="ok"], [data-live]')).toHaveCount(0);
  expect(await cave.status.getAttribute("data-tone")).toBe("unknown");
  // Nothing on the page is painted in the colour of protection.
  const green = await cave.page.evaluate(() => {
    const probe = document.createElement("i");
    probe.className = "cv-tone-probe";
    document.body.append(probe);
    const ok = getComputedStyle(document.documentElement).getPropertyValue("--cv-ok").trim().toLowerCase();
    probe.remove();
    const [r, g, b] = [1, 3, 5].map((i) => parseInt(ok.slice(i, i + 2), 16));
    const wanted = `rgb(${r}, ${g}, ${b})`;
    return [...document.querySelectorAll("body *")].filter((el) => {
      const style = getComputedStyle(el);
      return el.getClientRects().length > 0 && [style.color, style.backgroundColor, style.fill, style.stroke].includes(wanted);
    }).map((el) => el.outerHTML.slice(0, 120));
  });
  expect(green).toEqual([]);
}

for (const lang of ["el", "en"] as const) {
  test(`a last known active exit neither looks nor reads as protected (${lang})`, async ({ cave }) => {
    await cave.open({ scene: "last-known", lang });
    await cave.mapReady();
    await looksUnprotected(cave);
    await cave.page.getByRole("button", { name: lang === "el" ? "Λεπτομέρειες" : "Details" }).click();
    await looksUnprotected(cave);
    await expect(cave.main).toBeDisabled();
  });
}

test("a lost service takes the protected look away at once, and an answer brings it back", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "el" });
  await expect(cave.status).toHaveAttribute("data-tone", "ok");
  for (const link of ["unreachable", "incompatible", "connecting", "denied"] as const) {
    await cave.link(link);
    await expect(cave.status).toHaveAttribute("data-tone", "unknown");
    await looksUnprotected(cave);
    await cave.link("ready");
    await expect(cave.status).toHaveAttribute("data-tone", "ok");
  }
});

test("without a service the window cannot confirm anything and offers a way on", async ({ cave }) => {
  await cave.open({ link: "unreachable", lang: "el" });
  await expect(cave.status).toContainText("Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία");
  await expect(cave.main).toHaveText("Δοκιμή ξανά");
  await looksUnprotected(cave);
  await cave.main.click();
  expect(await cave.commands()).toEqual([]);
});

test("what combined protection lacks is named beside the state and in the details", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.page.evaluate(() => window.caveDemo!.agent.push({ state: "DEGRADED", reasonCode: "FILTERS_INCOMPLETE", missing: ["filter-malware"] }));
  const panel = cave.page.getByTestId("panel");
  await expect(panel).toContainText(/malware/i);
  await expect(panel).not.toContainText("does not know");
  await cave.page.getByRole("button", { name: "Details" }).click();
  await expect(cave.page.locator(".details")).toContainText("Missing from combined protection");
  await expect(cave.page.locator(".details")).toContainText(/malware/i);
});

test("the connection of another account is named before somebody presses a button", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  const panel = cave.page.getByTestId("panel");
  await expect(panel).not.toContainText("account");
  await cave.page.evaluate(() => window.caveDemo!.agent.push({ controlledBy: "other" }));
  await expect(panel).toContainText("Another account that is signed in on this computer controls the connection");
  await cave.page.getByRole("button", { name: "Details" }).click();
  await expect(cave.page.getByTestId("controlled-by")).toHaveText("Another account controls the connection.");
  await cave.page.evaluate(() => window.caveDemo!.agent.push({ controlledBy: "administrator" }));
  await expect(cave.page.getByTestId("controlled-by")).toHaveText("An administrator started the connection.");
  await expect(panel).not.toContainText("Another account");
  await cave.page.evaluate(() => window.caveDemo!.agent.push({ controlledBy: "you" }));
  await expect(cave.page.getByTestId("controlled-by")).toHaveCount(0);
});

test("the packet size is looked for only when somebody asks, until there is a result", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.page.getByRole("button", { name: "Details" }).click();
  const size = cave.page.getByRole("region", { name: "Packet size" });
  await expect(size).toContainText("The check asks only the exit.");
  const asked = async (): Promise<number> => (await cave.sent()).filter((x) => x.command === "health.run").length;
  expect(await asked()).toBe(0);
  await cave.page.evaluate(() => {
    window.caveDemo!.agent.sizes = [{ status: "pending" }, { status: "pending" }, { status: "fail", reasonCode: "PATH_SIZE_TOO_LARGE", largest: 1280, tunnel: 1420 }];
  });
  await size.getByRole("button", { name: "Check the size" }).click();
  await expect.poll(asked).toBe(1);
  await cave.advance(1000);
  await expect.poll(asked).toBe(2);
  await cave.advance(1000);
  await expect(size.getByTestId("path-size")).toContainText("Large packets get lost on the way to the exit");
  await expect(size).toContainText("Up to 1280 bytes get through, and the tunnel sends up to 1420");
  await cave.advance(5000);
  expect(await asked()).toBe(3);
  await cave.page.evaluate(() => window.caveDemo!.agent.push({ state: "OFF", activeExitId: null }));
  await expect(size).toHaveCount(0);
});

test("a check that passed with a note is not green, and the details say why", async ({ cave }) => {
  await cave.open({ scene: "quiet", lang: "en" });
  await expect(cave.status).toHaveAttribute("data-tone", "ok");
  await expect(cave.fact("ipv6")).toHaveAttribute("data-tone", "neutral");
  await expect(cave.fact("ipv6")).toContainText("Inside the tunnel, no answer yet");
  await cave.page.getByRole("button", { name: "Details" }).click();
  const line = cave.page.locator(".proof").filter({ hasText: "Inside the tunnel, no answer yet" });
  await expect(line).toHaveCount(1);
  await expect(line).toContainText("The exit has not answered for this address family yet");
  await expect(line.locator(".status-icon--neutral")).toHaveCount(1);
});

test.describe("an account without access", () => {
  const command = "sudo cavevpn-demo allow this-account";

  test("sees the line that lets it in on the map and once on every page", async ({ cave }) => {
    await cave.open({ link: "denied", scene: "EXIT_ACTIVE", lang: "en" }, "settings");
    await cave.page.getByRole("button", { name: "Connection", exact: true }).click();
    await expect(cave.status).toContainText("You may not use Cave VPN yet");
    await expect(cave.panel.locator(".command code")).toHaveText(command);
    await looksUnprotected(cave);
    for (const page of PAGES) {
      await cave.open({ link: "denied", scene: "EXIT_ACTIVE", lang: "en" }, page);
      await expect(cave.page.locator(".access .command code"), page).toHaveText(command);
      await expect(cave.page.locator("main"), page).toContainText("The app then connects by itself");
      await expect(cave.page.locator("main"), page).not.toContainText("I cannot confirm the current protection");
      await expect(cave.status, page).toHaveAttribute("data-tone", "unknown");
    }
    expect(await cave.commands()).toEqual([]);
  });

  test("starts at the welcome page with the way in, and goes on when it is let in", async ({ cave }) => {
    await cave.open({ link: "denied", onboarding: true, lang: "el" });
    await expect(cave.page.locator(".welcome")).toBeVisible();
    await expect(cave.page.locator(".access")).toContainText("Εκτέλεσε μία φορά αυτή τη γραμμή σε τερματικό.");
    await expect(cave.page.locator(".command code")).toHaveText(command);
    await cave.link("ready");
    await expect(cave.page.locator(".access")).toHaveCount(0);
    await expect(cave.page.locator(".welcome")).toBeVisible();
  });

  test("comes back to the map when it knows the app already", async ({ cave }) => {
    await cave.open({ link: "denied", lang: "el" });
    await expect(cave.page.locator(".welcome")).toBeVisible();
    await cave.link("ready");
    await expect(cave.panel).toBeVisible();
  });

  test("is sent to the administrator when no line is known, and none is made up", async ({ cave }) => {
    await cave.open({ link: "denied", nocommand: true, lang: "en" }, "devices");
    await expect(cave.page.locator(".access")).toContainText("Ask whoever manages this computer");
    await expect(cave.page.locator(".access code")).toHaveCount(0);
  });
});

test("a proof that runs out stops being green without any event", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await expect(cave.fact("dns")).toHaveAttribute("data-tone", "ok");
  // Only the clock moves. The scripted agent is told to stay silent.
  await cave.page.evaluate(() => {
    const { agent, clock } = window.caveDemo!;
    agent.push = () => undefined;
    clock.advance(200_000);
  });
  await expect(cave.status).toHaveAttribute("data-tone", "warn");
  await expect(cave.fact("dns")).toHaveAttribute("data-tone", "warn");
  await expect(cave.fact("exit")).toHaveAttribute("data-tone", "warn");
});

test("the change of a state is announced once and politely", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await expect(cave.status).toHaveAttribute("role", "status");
  await expect(cave.status).toHaveText(/^VPN is off/);
  await cave.show("EXIT_ACTIVE");
  await expect(cave.status).toHaveText(/^External exit active/);
  // A new proof every few seconds must not be read aloud again and again.
  await expect(cave.status).not.toContainText(/\d\d:\d\d/);
});

test("an open permission prompt is named and can be cancelled", async ({ cave }) => {
  await cave.open({ scene: "permission", lang: "el" });
  await expect(cave.panel).toHaveAttribute("data-kind", "permission");
  await expect(cave.panel).toContainText(/άδεια/i);
  await cave.main.click();
  expect(await cave.commands()).toEqual(["connection.cancel"]);
});

test("nothing looks protected in a state that protects nothing", async ({ cave }) => {
  for (const [scene, dns, block] of [["BLOCKED", "No traffic", "On"], ["ERROR", null, null], ["PAUSED", null, null], ["OFF", null, null], ["last-known", "Unknown", "Unknown"]] as const) {
    await cave.open({ scene, lang: "en" });
    await expect(cave.panel).toBeVisible();
    await expect(cave.page.locator('.window [data-tone="ok"]'), scene).toHaveCount(0);
    if (dns) await expect(cave.fact("dns"), scene).toContainText(dns);
    if (block) await expect(cave.fact("block"), scene).toContainText(block);
    // The same in the details, where each check has its own line.
    if (scene === "last-known") continue;
    await cave.page.getByRole("button", { name: "Details" }).click();
    await expect(cave.page.locator(".proofs").first()).toBeVisible();
    await expect(cave.page.locator('.window [data-tone="ok"]'), `${scene}, details`).toHaveCount(0);
  }
});

for (const [width, height] of [[1440, 900], [1100, 700], [880, 600]] as const) {
  test(`the Earth stays where it is while the state changes (${width}x${height})`, async ({ cave }) => {
    await cave.page.setViewportSize({ width, height });
    await cave.open({ scene: "OFF", motion: "on" });
    await cave.mapReady();
    const where = () => cave.page.locator(".map__canvas").first().evaluate((canvas) => JSON.stringify([canvas.getBoundingClientRect(), window.caveDemo!.maps.size]));
    const before = await where();
    for (const scene of ["CONNECTING", "CHECKING", "EXIT_ACTIVE", "DEGRADED", "BLOCKED", "ERROR", "DISCONNECTING", "OFF"] as const) {
      await cave.show(scene);
      await expect(cave.panel).toBeVisible();
      expect(await where(), scene).toBe(before);
    }
    // The panel at rest covers nothing of the map, and at its tallest it leaves the tools free.
    const [map, panel] = [(await cave.page.getByTestId("map").boundingBox())!, (await cave.panel.boundingBox())!];
    expect(panel.y).toBeGreaterThanOrEqual(map.y + map.height);
    await cave.show("BLOCKED");
    for (const tool of await cave.page.locator(".map__tools button").all()) {
      expect(await tool.evaluate((button) => {
        const box = button.getBoundingClientRect();
        return button.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
      })).toBe(true);
    }
  });
}

test("a page that was never open before opens at once", async ({ cave }) => {
  await cave.open({ lang: "en" });
  await cave.page.waitForFunction(() => performance.getEntriesByType("resource").some((r) => r.name.includes("/Recovery-")));
  await cave.page.waitForTimeout(100);
  const grey = await cave.page.evaluate(async () => {
    let seen = 0;
    const watch = new MutationObserver(() => (seen += document.querySelectorAll("main .cv-skeleton").length));
    watch.observe(document.querySelector("main")!, { childList: true, subtree: true });
    for (const page of ["help", "settings"]) {
      window.location.hash = `#/${page}`;
      await new Promise((done) => setTimeout(done, 120));
    }
    watch.disconnect();
    return seen;
  });
  expect(grey).toBe(0);
  await expect(cave.page.getByRole("group", { name: "Language" })).toBeVisible();
});
