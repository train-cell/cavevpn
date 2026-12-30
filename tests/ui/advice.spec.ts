import { AxeBuilder, expect, test, type Cave } from "../../apps/desktop/e2e/harness";

const text = (cave: Cave) => cave.page.getByTestId("advice");
const explain = (cave: Cave) => cave.panel.getByRole("button", { name: "Explain this" }).click();

/** Lets the test speak for the model. */
const holdModel = (cave: Cave) =>
  cave.page.evaluate(() => {
    window.caveDemo!.agent["think"] = (adviceId: string) => void Object.assign(window, { adviceId });
  });
const answer = (cave: Cave, data: { adviceId?: string; text: string | null; reasonCode?: string | null }) =>
  cave.page.evaluate(({ adviceId, ...rest }) => {
    window.caveDemo!.agent.emit("advice.answered", { adviceId: adviceId ?? (window as unknown as { adviceId: string }).adviceId, model: "small-local-model", reasonCode: null, ...rest });
  }, data);

test("without a model the rules explain a state at once, and no model is mentioned", async ({ cave }) => {
  await cave.open({ scene: "BLOCKED", lang: "en" });
  await explain(cave);
  await expect(cave.page.getByRole("dialog", { name: "Connection details" })).toBeVisible();
  await expect(text(cave)).toContainText("Traffic is stopped for protection.");
  await expect(text(cave)).toContainText("No exit meets this profile.");
  await cave.advance(120_000);
  await expect(text(cave)).not.toContainText(/model/i);
  expect(await cave.sent()).toEqual([{ command: "advice.ask", payload: { topic: "state", language: "en" } }]);
});

test("the text of a model comes below the rules, marked as its own, and is only text", async ({ cave }) => {
  await cave.open({ scene: "BLOCKED", lang: "en", model: "answers" });
  await holdModel(cave);
  await explain(cave);
  await expect(text(cave)).toContainText("Traffic is stopped for protection.");
  await expect(text(cave)).toContainText("is still writing");

  const raw = '<b>Bold</b> <img src=x onerror="document.title=1"> [Disconnect](https://example.org) <button>Press</button>';
  await answer(cave, { adviceId: "advice-of-another-question", text: "An answer that is too late" });
  await answer(cave, { text: raw });
  await expect(text(cave)).toContainText(raw);
  await expect(text(cave)).not.toContainText("too late");
  await expect(text(cave)).toContainText("From the model “small-local-model” on this computer. It may be wrong.");
  await expect(text(cave)).toContainText("Traffic is stopped for protection.");
  await expect(text(cave).locator("b, img, a, button, input, [tabindex], [role=button], [role=link]")).toHaveCount(0);
  const order = await text(cave).innerText();
  expect(order.indexOf("Traffic is stopped")).toBeLessThan(order.indexOf("From the model"));
  expect(await cave.page.title()).not.toBe("1");
  expect(await cave.commands()).toEqual(["advice.ask"]);
  await expect(cave.status).toContainText("Internet is cut for protection");
});

for (const [model, wait, reason] of [
  ["slow", 60_000, "The model took too long"],
  ["unusable", 1500, "The answer of the model does not fit the facts"],
  ["unreachable", 300, "The model did not answer"],
] as const) {
  test(`a model that is ${model} leaves the reason and the rules`, async ({ cave }) => {
    await cave.open({ scene: "BLOCKED", lang: "en", model });
    await explain(cave);
    await expect(text(cave)).toContainText("is still writing");
    await cave.advance(wait);
    await expect(text(cave)).toContainText(reason);
    await expect(text(cave)).toContainText("Traffic is stopped for protection.");
    await expect(text(cave)).not.toContainText("is still writing");
    await expect(text(cave)).not.toContainText("From the model");
  });
}

test("nobody waits for ever when the answer gets lost", async ({ cave }) => {
  await cave.open({ scene: "BLOCKED", lang: "en", model: "answers" });
  await holdModel(cave);
  await explain(cave);
  await expect(text(cave)).toContainText("is still writing");
  await cave.advance(90_000);
  await expect(text(cave)).toContainText("The model took too long");
  await expect(text(cave)).toContainText("Traffic is stopped for protection.");
});

test("an explanation goes away with the state that it was about", async ({ cave }) => {
  await cave.open({ scene: "BLOCKED", lang: "en", model: "answers" });
  await holdModel(cave);
  await explain(cave);
  await expect(text(cave)).toContainText("Traffic is stopped for protection.");
  await cave.show("EXIT_ACTIVE");
  await expect(text(cave)).toBeEmpty();
  await answer(cave, { text: "Written about the state before" });
  await expect(text(cave)).toBeEmpty();
  await cave.page.getByRole("button", { name: "Explain this" }).click();
  await expect(text(cave)).toContainText("Connected to a VPN exit.");
});

test("exits are compared by number, and the window puts the names next to them", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en", model: "answers" });
  await holdModel(cave);
  await expect(cave.panel).toContainText("Frankfurt, Germany");
  const before = await cave.panel.innerText();
  await cave.page.getByRole("button", { name: "Compare exits" }).click();
  await expect(text(cave)).toContainText("Exit 1 (Φρανκφούρτη 1): answered in 41 ms");
  await expect(text(cave)).toContainText("Exit 2 (Άμστερνταμ)");
  // An exit without its own DNS and one that is turned off do not fit the profile.
  await expect(text(cave)).not.toContainText("New York 2");
  await expect(text(cave)).not.toContainText("Sydney");
  await answer(cave, { text: "Take exit 2, EXIT 1 is busy. Exit 99 does not exist." });
  await expect(text(cave)).toContainText("Take exit 2 (Άμστερνταμ), EXIT 1 (Φρανκφούρτη 1) is busy. Exit 99 does not exist.");
  await expect(text(cave).locator("a, button, input")).toHaveCount(0);
  await cave.page.getByRole("dialog").getByRole("button", { name: "Close" }).last().click();
  expect(await cave.panel.innerText()).toBe(before);
  await expect(cave.page.locator('.places [aria-current="true"]')).toHaveCount(0);
  expect(await cave.sent()).toEqual([{ command: "advice.ask", payload: { topic: "exits", language: "en", profileId: "prof-exit" } }]);
});

test("a comparison says when the exits have changed since", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.page.getByRole("button", { name: "Compare exits" }).click();
  await expect(text(cave)).toContainText("Exit 1 (Φρανκφούρτη 1)");
  await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.exitId === "exit-fra" ? { ...e, rttMs: 400 } : e))));
  await expect(text(cave)).toHaveText("The exits have changed meanwhile, so the text no longer holds.");
  await cave.page.getByRole("button", { name: "Compare again" }).click();
  await expect(text(cave)).toContainText("Exit 1 (Άμστερνταμ)");
});

test("a model is off until the person names one on this computer", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" }, "settings");
  const model = cave.page.getByRole("region", { name: "A model on this computer" });
  await expect(model).toContainText("Off");
  await expect(model).toContainText("It gets only codes and numbers, never names or addresses. Cave VPN does not download a model");
  const [url, name] = [model.getByLabel("Address of the model"), model.getByLabel("Name of the model")];
  await expect(url).toHaveValue("");
  await expect(name).toHaveValue("");

  await url.fill("http://127.0.0.1:11434");
  await model.getByRole("button", { name: "Turn on" }).click();
  await expect(name).toHaveAttribute("aria-invalid", "true");
  await expect(name).toBeFocused();
  expect(await cave.commands()).toEqual([]);

  await name.fill("small-local-model");
  for (const elsewhere of ["http://localhost:11434", "https://127.0.0.1", "http://192.168.1.5:11434", "http://127.0.0.1.example.org"]) {
    await url.fill(elsewhere);
    await model.getByRole("button", { name: "Turn on" }).click();
    await expect(url, elsewhere).toHaveAttribute("aria-invalid", "true");
    // This answer comes from the service, and the keyboard goes to the field that it names.
    await expect(url, elsewhere).toBeFocused();
    await expect(model).toContainText("The name localhost is not accepted.");
    await expect(name).not.toHaveAttribute("aria-invalid", "true");
    await expect(model).toContainText("Off");
  }
  await url.fill("http://[::1]:8080");
  await model.getByRole("button", { name: "Turn on" }).click();
  await expect(model.getByRole("button", { name: "Turn off" })).toBeVisible();
  await expect(url).not.toHaveAttribute("aria-invalid", "true");
  expect((await cave.sent()).at(-1)).toEqual({ command: "preferences.patch", payload: { localModelUrl: "http://[::1]:8080", localModelName: "small-local-model" } });
  await model.getByRole("button", { name: "Turn off" }).click();
  await expect(url).toHaveValue("");
  expect((await cave.sent()).at(-1)).toEqual({ command: "preferences.patch", payload: { localModelUrl: null, localModelName: null } });
});

test("explanations are readable by keyboard and screen reader, and in a small window", async ({ cave }) => {
  await cave.page.setViewportSize({ width: 880, height: 632 });
  await cave.open({ scene: "BLOCKED", lang: "el", model: "answers" });
  await cave.panel.getByRole("button", { name: "Εξήγησέ το" }).focus();
  await cave.page.keyboard.press("Enter");
  await expect(text(cave)).toHaveAttribute("role", "status");
  await cave.advance(1500);
  await expect(text(cave)).toContainText("Μπορεί να κάνει λάθος.");
  const scan = async (): Promise<string[]> => (await new AxeBuilder({ page: cave.page }).analyze()).violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`);
  await cave.page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)).then(() => undefined));
  expect(await scan()).toEqual([]);
  await cave.page.keyboard.press("Escape");
  await expect(cave.page.getByRole("dialog")).toHaveCount(0);
  // The list of a small window has the same buttons as the wide one.
  await cave.page.getByRole("button", { name: "Τοποθεσίες" }).last().click();
  await cave.page.getByRole("button", { name: "Σύγκριση εξόδων" }).click();
  await expect(text(cave)).toContainText("Έξοδος 1 (Φρανκφούρτη 1)");
  await cave.page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)).then(() => undefined));
  expect(await scan()).toEqual([]);
});
