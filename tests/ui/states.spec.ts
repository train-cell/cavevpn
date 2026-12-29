import { STATE_LABELS } from "../../packages/ui/src/i18n/state";
import { STATES, expect, test } from "../../apps/desktop/e2e/harness";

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

test("the main button says what it will do", async ({ cave }) => {
  for (const [state, label] of Object.entries(MAIN)) {
    await cave.open({ scene: state, lang: "el" });
    await expect(cave.main, state).toHaveText(label);
  }
});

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
  for (const link of ["unreachable", "incompatible", "connecting"] as const) {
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
