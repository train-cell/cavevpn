import { AxeBuilder, expect, test, type Cave, type Locator } from "../../apps/desktop/e2e/harness";

/** A connected window that has chosen its server. The numbers are the invented ones of the demo. */
const READY = { scene: "EXIT_ACTIVE", lang: "en", names: "en", speedserver: "cloudflare" } as const;

const button = (cave: Cave, name: string | RegExp): Locator => cave.page.getByRole("button", { name, exact: typeof name === "string" });
const main = (cave: Cave): Locator => cave.page.getByTestId("speed-main");
const stage = (cave: Cave): Locator => cave.page.getByTestId("speed-stage");
const direct = (cave: Cave): Locator => cave.page.getByTestId("speed-direct");
const frankfurt = (cave: Cave): Locator => cave.page.getByTestId("speed-exit-fra");
const comparison = (cave: Cave): Locator => cave.page.getByTestId("speed-compare");
const pressCompare = (cave: Cave): Promise<void> => comparison(cave).getByRole("button", { name: "Compare", exact: true }).click();

/** Time goes by in pieces, because a page that hears of everything at once shows only the end. */
async function pass(cave: Cave, ms: number, piece = 1000): Promise<void> {
  for (let left = ms; left > 0; left -= piece) await cave.advance(Math.min(piece, left));
}
async function passUntil(cave: Cave, target: Locator, ms = 60_000): Promise<void> {
  for (let left = ms; left > 0 && !(await target.isVisible()); left -= 500) await cave.advance(500);
  await expect(target).toBeVisible();
}
const step = (cave: Cave, name: string, mark: string): Locator => comparison(cave).getByRole("listitem").filter({ hasText: `${name}, ${mark}` });

test.describe("the first speed test", () => {
  test("asks for a server first, says what each one sees and sends nothing by itself", async ({ cave }) => {
    await cave.open({ scene: "OFF", lang: "en" }, "metrics");
    const form = cave.page.locator("form.speed__choice");
    await expect(form).toContainText("nothing is sent");
    await expect(form).toContainText("The company sees the time, how much data passed and the IP address you come from.");
    await expect(form).toContainText("seen only by whoever runs it");
    // No choice is made for the person, and there is nothing to press before it.
    await expect(form.getByRole("radio", { checked: true })).toHaveCount(0);
    await expect(main(cave)).toHaveCount(0);
    await expect(stage(cave)).toContainText("No server");
    const save = button(cave, "Use this server");
    await expect(save).toHaveAttribute("aria-disabled", "true");
    await save.click({ force: true });
    await pass(cave, 60_000);
    expect(await cave.commands()).toEqual([]);

    await form.getByRole("radio", { name: /Cloudflare/ }).check({ force: true });
    await save.click();
    await expect(main(cave)).toHaveText("Measure");
    await expect(stage(cave)).toContainText("speed.cloudflare.com");
    await pass(cave, 60_000);
    // To choose is not to measure.
    expect(await cave.sent()).toEqual([{ command: "preferences.patch", payload: { speedServer: { kind: "cloudflare", url: "https://speed.cloudflare.com" } } }]);
    await main(cave).click();
    await expect.poll(() => cave.commands()).toEqual(["preferences.patch", "speed.run"]);
  });

  test("takes an own server only with an address that can work", async ({ cave }) => {
    await cave.open({ ...READY, speedserver: null }, "metrics");
    await cave.page.getByRole("radio", { name: /A server of my own/ }).check({ force: true });
    const field = cave.page.getByRole("textbox", { name: "Address" });
    for (const [text, problem] of [["", "Type the address"], ["http://speed.example.org/backend/", "must begin with https://"], ["https://me:word@speed.example.org/", "without a user name"], ["speed", "not the address of a server"]] as const) {
      await field.fill(text);
      await button(cave, "Use this server").click();
      await expect(field).toHaveAttribute("aria-invalid", "true");
      await expect(field).toHaveAccessibleDescription(new RegExp(problem));
      await expect(field).toBeFocused();
    }
    expect(await cave.commands()).toEqual([]);
    await field.fill("speed.example.org/backend/garbage.php");
    await cave.page.keyboard.press("Enter");
    await expect(stage(cave)).toContainText("Server: speed.example.org");
    expect(await cave.sent()).toEqual([{ command: "preferences.patch", payload: { speedServer: { kind: "librespeed", url: "https://speed.example.org/backend/" } } }]);

    // The same place changes it later, and to look is not to change.
    await button(cave, "Change the server").click();
    await expect(cave.page.getByRole("heading", { name: "Change the server" })).toBeFocused();
    await expect(field).toHaveValue("https://speed.example.org/backend/");
    await expect(main(cave)).toHaveAttribute("aria-disabled", "true");
    await button(cave, "Cancel").click();
    await expect(button(cave, "Change the server")).toBeFocused();
    expect(await cave.commands()).toHaveLength(1);
  });

  test("says it when the choice could not be kept, and asks again", async ({ cave }) => {
    await cave.open({ ...READY, speedserver: null, fail: "preferences.patch:STORAGE_FAILED" }, "metrics");
    await cave.page.getByRole("radio", { name: /Cloudflare/ }).check({ force: true });
    await button(cave, "Use this server").click();
    await expect(cave.page.locator("form.speed__choice").getByRole("alert")).toBeVisible();
    await expect(cave.page.getByRole("radio", { name: /Cloudflare/ })).toBeChecked();
    await expect(main(cave)).toHaveCount(0);
  });
});

test.describe("a speed test", () => {
  test("shows each phase and the numbers one by one, and at the end what was measured", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "direct" }, "metrics");
    await expect(frankfurt(cave)).toContainText("This way is missing");
    await main(cave).click();
    await expect(main(cave)).toHaveText("Cancel");
    await cave.advance(1000);
    await expect(stage(cave)).toContainText("Measured now");
    await expect(stage(cave)).toContainText("Through Frankfurt 1");
    const bar = cave.page.getByRole("progressbar", { name: "Progress of the measurement" });
    await expect(bar).toHaveAttribute("aria-valuetext", /^Response, [0-9]%$/);
    await expect(frankfurt(cave)).not.toContainText("so far");
    // Data that nobody counted yet is not a speed of zero.
    await cave.advance(800);
    await expect(stage(cave).locator(".dial__number")).toHaveText("…");
    await expect(frankfurt(cave).locator(".speed__meter").nth(2)).toContainText(/4\d ms\s*so far/);
    await expect(frankfurt(cave).locator(".speed__meter").nth(0)).not.toContainText("Mbps");
    await pass(cave, 5000);
    await expect(bar).toHaveAttribute("aria-valuetext", /^Download, \d\d%$/);
    await expect(stage(cave).locator(".dial__number")).toHaveText(/^1[67]\d$/);
    await expect(stage(cave)).toContainText(/\d\d% · \d+ MB/);
    await pass(cave, 6000);
    await expect(bar).toHaveAttribute("aria-valuetext", /^Upload, \d\d%$/);
    await expect(frankfurt(cave).locator(".speed__meter").nth(0)).toContainText(/1[67]\d\.\d Mbps\s*so far/);
    await expect(frankfurt(cave).locator(".speed__meter").nth(1)).not.toContainText("Mbps");
    // Both arcs: what came in stays while what goes out is measured.
    for (const series of ["rx", "tx"]) await expect(stage(cave).locator(`.dial__arc[data-series="${series}"]`)).toHaveAttribute("d", /^M/);
    await pass(cave, 12_000);

    await expect(main(cave)).toHaveText("Measure");
    await expect(frankfurt(cave)).not.toContainText("so far");
    await expect(frankfurt(cave).locator(".speed__meter").nth(0)).toContainText("174.3 Mbps");
    await expect(frankfurt(cave).locator(".speed__meter").nth(1)).toContainText("38.6 Mbps");
    await expect(frankfurt(cave).locator(".speed__meter").nth(2)).toContainText("43 ms");
    for (const [name, value] of [["Response in download", /^\d\d ms$/], ["Response in upload", /^\d\d ms$/], ["Jitter", /^\d\.\d ms$/], ["Data used", /^\d+ MB$/], ["Measured", /^12:00$/], ["Server", /^speed\.cloudflare\.com$/]] as const) {
      await expect(frankfurt(cave).locator(".speed__more > div").filter({ hasText: name }).locator("dd")).toHaveText(value);
    }
    await expect(stage(cave).locator(".dial__result")).toContainText("174.3");
    expect(await cave.commands()).toEqual(["speed.run"]);
  });

  test("warns first while a movie may be playing, also before the comparison", async ({ cave }) => {
    const warning = stage(cave).locator(".cv-alert").filter({ hasText: "The active profile is of the type Movie" });
    await cave.open(READY, "metrics");
    await expect(main(cave)).toHaveText("Measure");
    await expect(warning).toHaveCount(0);
    // The profile in use becomes one for movies. It is not strict, because only such a one can be compared.
    await cave.page.evaluate(() => {
      const { agent } = window.caveDemo!;
      agent.elsewhere({ profiles: (all) => all.map((p) => (p.profileId === "prof-exit" ? { ...p, preset: "movie" as const } : p)) });
    });
    await expect(warning).toContainText("so the movie may freeze");
    await pressCompare(cave);
    await expect(cave.page.getByRole("dialog")).toContainText("The movie may freeze, and in between its service sees your own IP.");
    await cave.page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
    // It is a warning and no lock.
    expect(await cave.commands()).toEqual([]);
    await main(cave).click();
    await expect.poll(() => cave.commands()).toEqual(["speed.run"]);
    await expect(warning).toBeVisible();
  });

  test("moves nothing on the page when it starts, runs and ends", async ({ cave }) => {
    for (const width of [1440, 960]) {
      await cave.page.setViewportSize({ width, height: 932 });
      for (const lang of ["el", "en"]) {
        await cave.open({ ...READY, lang, speedpast: "direct", motion: "on" }, "metrics");
        const boxes = (): Promise<unknown> =>
          cave.page.locator(".dial, .speed__main, .speed__stage, .speed__card, .speed__compare, .page__part").evaluateAll((all) => all.map((el) => [el.className.split(" ").at(-1), ...Object.values(el.getBoundingClientRect().toJSON() as Record<string, number>).map(Math.round)]));
        await expect(cave.page.locator(".speed__card")).toHaveCount(2);
        const before = await boxes();
        await main(cave).click();
        await cave.advance(5000);
        await expect(cave.page.getByRole("progressbar")).toBeVisible();
        expect(await boxes(), `running ${width} ${lang}`).toEqual(before);
        await pass(cave, 20_000);
        await expect(cave.page.getByRole("progressbar")).toHaveCount(0);
        expect(await boxes(), `over ${width} ${lang}`).toEqual(before);
      }
    }
  });

  test("can be cancelled, leaves the old result and does not take a double click for a second wish", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    await main(cave).dblclick();
    await expect(main(cave)).toHaveText("Cancel");
    await pass(cave, 6000);
    expect(await cave.commands()).toEqual(["speed.run"]);
    await main(cave).click();
    await expect(main(cave)).toHaveText("Measure");
    await expect(stage(cave).getByRole("status").filter({ hasText: "cancelled" })).toHaveText("The measurement was cancelled. There is no result.");
    await expect(frankfurt(cave)).toContainText("174.3 Mbps");
    await expect(frankfurt(cave)).toContainText("11:50");
    expect(await cave.commands()).toEqual(["speed.run", "speed.cancel"]);
  });

  const ENDS = {
    busy: "takes no more requests for now",
    failed: "did not answer as it should",
    limit: "data limit of the test was reached",
    changed: "changed during the test",
  } as const;
  for (const [end, text] of Object.entries(ENDS)) {
    test(`says why there is no result: ${end}`, async ({ cave }) => {
      await cave.open({ ...READY, speedpast: "both", speedend: end }, "metrics");
      await main(cave).click();
      await pass(cave, 9000);
      const alert = stage(cave).getByRole("alert");
      await expect(alert).toContainText(text);
      await expect(alert).not.toContainText(/SPEED_|INTERNAL/);
      await expect(main(cave)).toHaveText("Measure");
      // What was measured before is still what was measured before.
      await expect(frankfurt(cave)).toContainText("174.3 Mbps");
      await alert.getByRole("button", { name: "Close" }).click();
      await expect(alert).toHaveCount(0);
      await expect(stage(cave)).toContainText("half a minute");
    });
  }

  test("says at once that there is no network, and an old problem goes with the next test", async ({ cave }) => {
    await cave.open({ ...READY, speedend: "offline" }, "metrics");
    await main(cave).click();
    const alert = stage(cave).getByRole("alert");
    await expect(alert).toContainText(/network/i);
    await cave.page.evaluate(() => (window.caveDemo!.agent.speed.end.how = "ok"));
    await main(cave).click();
    await expect(main(cave)).toHaveText("Cancel");
    await expect(alert).toHaveCount(0);
  });

  test("of another account is not shown as one of this window", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    await cave.page.evaluate(() => window.caveDemo!.agent.speed.someoneElse(9000, true, "cancelled"));
    await cave.advance(1000);
    await expect(main(cave)).toHaveText("Measure");
    await expect(stage(cave)).toContainText("Will be measured");
    await expect(cave.page.getByRole("progressbar")).toHaveCount(0);
    await expect(frankfurt(cave)).toContainText("174.3 Mbps");
    // The service does one test at a time, and says no more than that.
    await main(cave).click();
    await expect(stage(cave).getByRole("alert")).toContainText("Something else is in progress");
    await pass(cave, 10_000);
    await expect(stage(cave)).not.toContainText("cancelled");
    await main(cave).click();
    await pass(cave, 23_000);
    await expect(frankfurt(cave)).toContainText("12:00");
  });

  test("says that it goes on when it could not be stopped, and lets one try again", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both", fail: "speed.cancel:BUSY" }, "metrics");
    await main(cave).click();
    await pass(cave, 3000);
    await expect(stage(cave).getByRole("alert")).toHaveCount(0);
    await main(cave).click();
    const alert = stage(cave).getByRole("alert");
    await expect(alert).toHaveText("The measurement goes on, because it could not be stopped. Something else is in progress. Wait a moment and try again.");
    await expect(cave.page.getByRole("progressbar")).toBeVisible();
    await expect(main(cave)).toHaveText("Cancel");
    await cave.page.evaluate(() => window.caveDemo!.agent.setFailure("speed.cancel", null));
    await main(cave).click();
    await expect(main(cave)).toHaveText("Measure");
    await expect(alert).toHaveCount(0);
    await expect(stage(cave)).toContainText("The measurement was cancelled");
  });

  test("ends without a result when the connection changes under it", async ({ cave }) => {
    await cave.open({ ...READY }, "metrics");
    await main(cave).click();
    await pass(cave, 3000);
    await cave.show("OFF");
    await cave.advance(1000);
    await expect(stage(cave).getByRole("alert")).toContainText("changed during the test");
    await expect(stage(cave)).toContainText("Without a VPN");
    await expect(cave.page.locator("main")).not.toContainText("so far");
  });

  test("a part that was not measured says so and why, and is never a zero", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "partial" }, "metrics");
    const upload = frankfurt(cave).locator(".speed__meter").nth(1);
    await expect(upload).toContainText("Not measured");
    await expect(upload).not.toContainText(/\d/);
    await expect(frankfurt(cave)).toContainText("did not answer as it should");
    await expect(frankfurt(cave).locator(".speed__meter").nth(0)).toContainText("\u221218%");
    await expect(stage(cave).locator(".dial__result")).toContainText("Not measured");
  });

  test("is not offered while nothing can be measured, with the reason", async ({ cave }) => {
    const cases = {
      BLOCKED: "not measured while the connection has a problem or traffic is stopped",
      ERROR: "not measured while the connection has a problem or traffic is stopped",
      CONNECTING: /in progress|busy|finish/i,
    };
    for (const [scene, reason] of Object.entries(cases)) {
      await cave.open({ ...READY, scene, speedpast: "both" }, "metrics");
      await expect(main(cave), scene).toHaveAttribute("aria-disabled", "true");
      await expect(stage(cave), scene).toContainText(reason);
      await expect(stage(cave), scene).toContainText("Nothing at the moment");
      await main(cave).click({ force: true });
      expect(await cave.commands(), scene).toEqual([]);
      // The numbers from before are not about now, but they are still true.
      await expect(direct(cave), scene).toContainText("212.6 Mbps");
      await expect(cave.page.locator(".speed__card .cv-badge"), scene).toHaveCount(0);
    }
  });

  test("counts as one without a VPN while the VPN is paused", async ({ cave }) => {
    await cave.open({ ...READY, scene: "PAUSED" }, "metrics");
    await expect(stage(cave)).toContainText("Without a VPN");
    await expect(stage(cave)).toContainText("The VPN is paused");
    await expect(direct(cave).locator(".cv-badge")).toHaveText("In use");
    await expect(cave.page.getByTestId("speed-none")).toContainText("Once the VPN is on again");
    await main(cave).click();
    await pass(cave, 23_000);
    await expect(direct(cave)).toContainText("212.6 Mbps");
    // To measure does not touch the pause.
    await expect(cave.status).toContainText("Paused until");
    expect(await cave.commands()).toEqual(["speed.run"]);
  });

  test("without the service or the right to use it, nothing looks as if it could be measured", async ({ cave }) => {
    for (const link of ["unreachable", "denied"]) {
      await cave.open({ ...READY, link }, "metrics");
      await expect(cave.page.locator("main").getByRole("alert").or(cave.page.locator("main .access")).first()).toBeVisible();
      await expect(cave.page.locator('[data-testid="speed-main"]:not([aria-disabled="true"])')).toHaveCount(0);
      expect(await cave.commands()).toEqual([]);
    }
    // It goes away in the middle of a test: the running numbers do not stay on the dial.
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    await main(cave).click();
    await pass(cave, 6000);
    await cave.link("unreachable");
    await expect(cave.page.getByRole("progressbar")).toHaveCount(0);
    await expect(main(cave)).toHaveAttribute("aria-disabled", "true");
    await expect(frankfurt(cave)).toContainText("174.3 Mbps");
  });

  test("a service that cannot do it yet says so instead of showing numbers", async ({ cave }) => {
    await cave.open({ ...READY, fail: "speed.results:NOT_IMPLEMENTED" }, "metrics");
    await expect(cave.page.getByRole("region", { name: "Speed test" }).getByRole("alert")).toBeVisible();
    await expect(cave.page.locator(".speed__card, .dial")).toHaveCount(0);
  });
});

test.describe("the results beside each other", () => {
  test("differ in per cent and in words, only against the line without a VPN", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "many" }, "metrics");
    await expect(direct(cave)).not.toContainText("%");
    const [down, up, idle] = [0, 1, 2].map((i) => frankfurt(cave).locator(".speed__meter").nth(i));
    await expect(down!).toContainText("\u221218%");
    await expect(down!).toContainText("18% less than without a VPN");
    await expect(up!).toContainText("12% less than without a VPN");
    await expect(idle!).toContainText("+29 ms");
    await expect(idle!).toContainText("29 ms more than without a VPN");
    await expect(cave.page.getByTestId("speed-exit-nyc")).toContainText("119 ms");
    await expect(cave.page.getByTestId("speed-exit-removed")).toContainText("An exit that no longer exists");
    await expect(cave.page.getByTestId("speed-exit-ams")).toContainText("Profile Movie");
    await expect(cave.page.locator("main")).not.toContainText(/\b(fast|slow|good|bad|excellent)\b/i);
  });

  for (const [past, why] of [["old", "older than 24 hours"], ["elsewhere", "different networks"]] as const) {
    test(`have no difference when they cannot be compared: ${past}`, async ({ cave }) => {
      await cave.open({ ...READY, speedpast: past }, "metrics");
      await expect(cave.page.locator(".speed__cards")).not.toContainText(/%|than without/);
      await expect(cave.page.locator(".speed__foot")).toContainText(why);
    });
  }

  test("from another network say so, and are not what is in use now", async ({ cave }) => {
    await cave.open({ ...READY, scene: "OFF", speedpast: "elsewhere" }, "metrics");
    await expect(direct(cave)).toContainText("212.6 Mbps");
    await expect(direct(cave)).toContainText("Measured on another network, 11:45.");
    await expect(direct(cave).locator(".cv-badge")).toHaveCount(0);
    await expect(stage(cave).locator(".dial__result")).toHaveCount(0);
    await expect(stage(cave)).toContainText("Ready");
    await expect(frankfurt(cave)).not.toContainText("another network");
    // Back at the office it is the last measurement of the line in use, and the other one is from elsewhere.
    await cave.page.evaluate(() => window.caveDemo!.agent.moveTo("net-1"));
    await expect(direct(cave).locator(".cv-badge")).toHaveText("In use");
    await expect(direct(cave)).not.toContainText("another network");
    await expect(stage(cave).locator(".dial__result")).toContainText("Last measurement");
    await expect(frankfurt(cave)).toContainText("Measured on another network, 11:50.");
    // A new one is of this network again.
    await cave.page.evaluate(() => window.caveDemo!.agent.moveTo("net-2"));
    await expect(direct(cave).locator(".cv-badge")).toHaveCount(0);
    await main(cave).click();
    await pass(cave, 23_000);
    await expect(direct(cave).locator(".cv-badge")).toHaveText("In use");
    await expect(direct(cave)).not.toContainText("another network");
  });

  test("of days ago have their day on the dial too", async ({ cave }) => {
    await cave.open({ ...READY, scene: "OFF", speedpast: "old" }, "metrics");
    await expect(stage(cave).locator(".dial__result")).toContainText("Measured 28 Dec 2026");
    await expect(stage(cave).locator(".dial__result")).not.toContainText("Last measurement");
  });

  test("claim no network that nobody knows", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both", fail: "networks.list:STORAGE_FAILED" }, "metrics");
    await expect(frankfurt(cave)).toContainText("174.3 Mbps");
    await expect(frankfurt(cave)).toContainText("It is not known whether this was measured on the network you are on now.");
    await expect(frankfurt(cave)).not.toContainText("another network");
  });

  test("have the name of the gateway where a gateway carries the traffic", async ({ cave }) => {
    await cave.open({ ...READY, scene: "HOME_ACTIVE", gateway: "active", speedpast: "gateway" }, "metrics");
    const home = cave.page.getByTestId("speed-HOME_GATEWAY");
    await expect(home.getByRole("heading")).toHaveText("Gateway “Home”");
    await expect(home.locator(".cv-badge")).toHaveText("In use");
    await expect(stage(cave)).toContainText("Will be measuredGateway “Home”");
    await expect(cave.page.locator("main")).not.toContainText("no longer exists");
    await pressCompare(cave);
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog.getByRole("listitem").first()).toHaveText("Measure with the VPN: Gateway “Home”");
    // The house has one address, with this VPN and without it.
    await expect(dialog).not.toContainText("belong to the same person");
    await button(cave, "Start the comparison").click();
    await passUntil(cave, comparison(cave).getByText("The comparison is complete"));
    await expect(cave.page.getByTestId("speed-says")).toContainText("Without a VPN");
    // While its name cannot be read it is still the gateway and not an exit that is gone.
    await cave.open({ ...READY, scene: "HOME_ACTIVE", gateway: "active", speedpast: "gateway", fail: "gateway.inspect:INTERNAL" }, "metrics");
    await expect(home.getByRole("heading")).toHaveText("Home gateway");
  });

  test("have one place for each way through the same gateway", async ({ cave }) => {
    // The same gateway and the same profile, also from the time when it led to an exit. Only one of the two is in use.
    await cave.open({ ...READY, scene: "HOME_ACTIVE", gateway: "active", speedpast: "modes" }, "metrics");
    const cards = cave.page.locator(".speed__card");
    await expect(cards.getByRole("heading")).toHaveText(["Without a VPN", "Gateway “Home”", "Gateway “Home”, then an exit"]);
    await expect(cards.locator(".cv-badge")).toHaveCount(1);
    await expect(cave.page.getByTestId("speed-HOME_GATEWAY").locator(".cv-badge")).toHaveText("In use");
    await main(cave).click();
    await pass(cave, 23_000);
    await expect(cave.page.getByTestId("speed-HOME_GATEWAY")).toContainText("12:00");
    await expect(cards).toHaveCount(3);
  });

  test("stand side by side from 960 pixels and one below the other on a narrow window", async ({ cave }) => {
    for (const [width, height, beside] of [[960, 672, true], [1100, 732, true], [1440, 932, true], [390, 844, false]] as const) {
      await cave.page.setViewportSize({ width, height });
      await cave.open({ ...READY, speedpast: "both" }, "metrics");
      const [a, b] = [(await direct(cave).boundingBox())!, (await frankfurt(cave).boundingBox())!];
      expect(a.y === b.y && a.x + a.width <= b.x, String(width)).toBe(beside);
      if (beside) {
        expect(b.x + b.width).toBeLessThanOrEqual(width);
        // Both are on the screen together with the main numbers, before anybody scrolls.
        await expect(frankfurt(cave).locator(".speed__meter").nth(2)).toBeInViewport({ ratio: 1 });
      } else expect(b.y).toBeGreaterThan(a.y + a.height);
    }
  });

  test("say which way is missing and lead to it", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "tunnel" }, "metrics");
    await expect(direct(cave)).toContainText("The measurement without a VPN is missing");
    await direct(cave).getByRole("button", { name: "Compare" }).click();
    await expect(cave.page.getByRole("dialog")).toContainText("You will be without a VPN for a while");
    // The administrator of the demo asks for strict protection, so the comparison cannot do it.
    await cave.open({ ...READY, speedpast: "tunnel", managed: true }, "metrics");
    await expect(direct(cave)).toContainText("Once you have disconnected");
    await expect(direct(cave).getByRole("button")).toHaveCount(0);
    await cave.open({ ...READY, scene: "OFF", speedpast: "direct" }, "metrics");
    await cave.page.getByTestId("speed-none").getByRole("button", { name: "Choose an exit" }).click();
    await expect(cave.panel).toBeVisible();
    expect(await cave.commands()).toEqual([]);
  });

  test("say where they are kept, and it is true for old ones too after the history was turned on or off", async ({ cave }) => {
    for (const history of [true, null] as const) {
      await cave.open({ ...READY, speedpast: "both", history }, "metrics");
      await expect(cave.page.locator(".speed__foot")).toContainText("stored on this computer if the history was on when it was measured, otherwise in its memory.");
    }
  });

  test("go away with the history", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both", history: true }, "metrics");
    await button(cave, "Delete history").click();
    await cave.page.getByRole("dialog").getByRole("button", { name: /Delete/ }).click();
    await expect(cave.page.locator(".speed__cards")).not.toContainText("Mbps");
    await expect(frankfurt(cave)).toContainText("This way is missing");
  });
});

test.describe("the comparison with and without the VPN", () => {
  test("asks first, shows its steps and ends connected with both results", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await pressCompare(cave);
    const dialog = cave.page.getByRole("dialog");
    await expect(dialog).toContainText("for about half a minute, every program reaches the Internet without the VPN");
    await expect(dialog).toContainText("The VPN comes back by itself after 5 minutes at the latest, even if the app is closed. If it cannot connect then, traffic stops. Only after a restart of the computer you connect yourself.");
    await expect(dialog.getByRole("listitem")).toHaveText(["Measure with the VPN: Frankfurt 1", "Pause the VPN", "Measure without the VPN", "Resume the VPN as before, with the profile External exit"]);
    // One server sees both addresses. That is said before anything is sent.
    await expect(dialog).toContainText("Within a minute the server speed.cloudflare.com sees both your own IP and that of the exit. So it can tell that they belong to the same person.");
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await pass(cave, 5000);
    expect(await cave.commands()).toEqual([]);

    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await expect(step(cave, "Measure with the VPN", "in progress")).toHaveAttribute("aria-current", "step");
    await expect(main(cave)).toHaveText("Stop");
    await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
    // In the middle nothing looks protected, and the end of the pause is on the page.
    await expect(cave.status).toContainText("Paused until 12:05");
    await expect(cave.status).toHaveAttribute("data-tone", "warn");
    await expect(stage(cave)).toContainText("The VPN is paused");
    await expect(comparison(cave)).toContainText("comes back by itself at 12:05 at the latest");
    await passUntil(cave, comparison(cave).getByText("The comparison is complete"));
    await expect(comparison(cave)).toContainText("State now: External exit active");
    await expect(comparison(cave)).not.toContainText("comes back by itself");
    await expect(frankfurt(cave)).toContainText("\u221218%");
    await expect(direct(cave)).toContainText("212.6 Mbps");
    expect((await cave.sent()).map((s) => [s.command, s.payload])).toEqual([["speed.run", {}], ["connection.pause", { minutes: 5 }], ["speed.run", {}], ["connection.resume", {}]]);
  });

  test("goes on while another page is open, and the panel says that it runs", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await pass(cave, 3000);
    await cave.page.locator(".rail button").first().click();
    await expect(cave.panel.getByRole("button", { name: "Speed test, in progress" })).toBeVisible();
    for (let i = 0; i < 100 && !(await cave.commands()).includes("connection.resume"); i++) await cave.advance(500);
    await pass(cave, 5000);
    await expect(cave.status).toContainText("External exit active");
    await cave.panel.getByRole("button", { name: "Speed test", exact: true }).click();
    await expect(comparison(cave)).toContainText("The comparison is complete");
  });

  test("resumes when it is stopped in the middle", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
    await pass(cave, 2000);
    await main(cave).click();
    await passUntil(cave, comparison(cave).getByText("The comparison was stopped"));
    await expect(comparison(cave)).toContainText("State now: External exit active");
    await expect(step(cave, "Resume the VPN", "done")).toBeVisible();
    expect(await cave.commands()).toEqual(["speed.run", "connection.pause", "speed.run", "speed.cancel", "connection.resume"]);
  });

  test("waits for the test of somebody else, and starts none after it was stopped", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await cave.page.evaluate(() => window.caveDemo!.agent.speed.someoneElse(60_000));
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await cave.advance(1500);
    await expect(stage(cave)).toContainText("Preparing");
    await expect(main(cave)).toHaveText("Stop");
    const before = (await cave.commands()).filter((c) => c === "speed.run").length;
    await main(cave).click();
    await passUntil(cave, comparison(cave).getByText("The comparison was stopped"));
    await pass(cave, 5000);
    const commands = await cave.commands();
    expect(commands.filter((c) => c === "speed.run")).toHaveLength(before);
    expect(commands).not.toContain("connection.pause");
  });

  test("says that it could not be stopped, and can be asked again", async ({ cave }) => {
    await cave.open({ ...READY, fail: "speed.cancel:BUSY" }, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
    await pass(cave, 2000);
    await main(cave).click();
    await expect(stage(cave).getByRole("alert")).toContainText("could not be stopped");
    await cave.page.evaluate(() => window.caveDemo!.agent.setFailure("speed.cancel", null));
    await expect(main(cave)).toHaveText("Stop");
    await main(cave).click();
    await passUntil(cave, comparison(cave).getByText("The comparison was stopped"));
    await expect(comparison(cave)).toContainText("State now: External exit active");
  });

  test("says that the Internet is cut when nobody answers after the pause", async ({ cave }) => {
    await cave.open({ ...READY, pauseend: "away" }, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    const alert = comparison(cave).getByRole("alert");
    await passUntil(cave, alert);
    await expect(alert).toContainText("The VPN did not resume at once");
    await expect(alert).toContainText("State now: Internet is cut for protection");
    await expect(alert).not.toContainText("comes back by itself");
    await expect(alert.getByRole("button")).toHaveText(["Connect again", "Close"]);
    // The service goes on trying. When it succeeds, nothing is wrong any more.
    await cave.page.evaluate(() => window.caveDemo!.agent.answerAgain());
    await pass(cave, 5000, 400);
    await expect(cave.status).toContainText("External exit active");
    await expect(comparison(cave)).toContainText("The comparison is complete");
    await expect(alert).toHaveCount(0);
  });

  /** A comparison that stays in the pause, because the service refuses to end it. */
  const leftPaused = async (cave: Cave): Promise<Locator> => {
    await cave.open({ ...READY, fail: "connection.resume:BUSY" }, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
    await cave.page.getByRole("heading", { name: "Speed test" }).evaluate((el) => el.scrollIntoView());
    const alert = comparison(cave).getByRole("alert");
    await passUntil(cave, alert);
    return alert;
  };

  test("says when the VPN comes back if it does not resume at once, and offers to do it now", async ({ cave }) => {
    // Small enough that the end of the comparison is below what the window shows.
    await cave.page.setViewportSize({ width: 960, height: 672 });
    const alert = await leftPaused(cave);
    await expect(alert).toContainText("The VPN did not resume at once");
    await expect(alert).toBeInViewport({ ratio: 1 });
    await expect(alert).toContainText("State now: Paused until 12:05");
    await expect(alert).toContainText("comes back by itself at 12:05 at the latest");
    await expect(step(cave, "Resume the VPN", "not finished")).toBeVisible();
    await expect(alert.getByRole("button")).toHaveText(["Resume now", "Close"]);
    // It fails once more, and the way out stays.
    await alert.getByRole("button", { name: "Resume now" }).click();
    await expect(alert).toContainText("Something else is in progress");
    await expect(alert.getByRole("button", { name: "Resume now" })).toBeEnabled();
    await cave.page.evaluate(() => window.caveDemo!.agent.setFailure("connection.resume", null));
    await alert.getByRole("button", { name: "Resume now" }).click();
    await pass(cave, 5000, 400);
    await expect(alert).toHaveCount(0);
    await expect(cave.status).toContainText("External exit active");
    expect((await cave.commands()).filter((c) => c === "connection.connect")).toEqual([]);
  });

  test("follows the pause to its end when nobody presses anything", async ({ cave }) => {
    await leftPaused(cave);
    await pass(cave, 5 * 60_000, 5000);
    await expect(cave.status).toContainText("External exit active");
    // Both ways were measured and the VPN is back. Nothing is wrong any more.
    await expect(comparison(cave)).toContainText("The comparison is complete");
    await expect(comparison(cave)).toContainText("State now: External exit active");
    await expect(comparison(cave).getByRole("alert")).toHaveCount(0);
    await expect(comparison(cave).getByRole("button", { name: /Resume now|Connect again/ })).toHaveCount(0);
  });

  test("offers to connect again when the VPN is off or closed for another reason", async ({ cave }) => {
    for (const [scene, state] of [["OFF", "VPN is off"], ["BLOCKED", "Internet is cut for protection"]] as const) {
      // The name in the address makes it a new page each time, and not a step inside the old one.
      await cave.open({ ...READY, round: scene }, "metrics");
      await pressCompare(cave);
      await button(cave, "Start the comparison").click();
      await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
      await cave.show(scene);
      const alert = comparison(cave).getByRole("alert");
      await passUntil(cave, alert);
      await expect(alert).toContainText("the connection was changed from elsewhere");
      await expect(alert).toContainText(state);
      await expect(alert).not.toContainText("comes back by itself");
      await expect(alert.getByRole("button")).toHaveText(["Connect again", "Close"]);
      await alert.getByRole("button", { name: "Connect again" }).click();
      await pass(cave, 5000, 400);
      await expect(alert).toHaveCount(0);
      await expect(cave.status).toContainText("External exit active");
      expect((await cave.sent()).at(-1)).toMatchObject({ command: "connection.connect", payload: { profileId: "prof-exit", exitId: "exit-fra" } });
    }
  });

  test("a window that opens in the pause shows the pause and no broken steps", async ({ cave }) => {
    await cave.open({ ...READY, scene: "PAUSED", speedpast: "tunnel" }, "metrics");
    await expect(cave.status).toContainText("Paused until 12:04");
    await expect(comparison(cave)).toContainText("The VPN is paused already");
    await expect(comparison(cave).locator("[data-mark], [aria-current]")).toHaveCount(0);
    await expect(comparison(cave).getByRole("listitem")).toHaveText(["1Measure with the VPN", "2Pause the VPN", "3Measure without the VPN", "4Resume the VPN"]);
    await expect(comparison(cave).getByRole("alert")).toHaveCount(0);
    // What the whole app offers in a pause is still there.
    await cave.page.locator(".rail button").first().click();
    await expect(cave.main).toHaveText("Resume protection");
  });

  test("touches nothing when the first test fails", async ({ cave }) => {
    await cave.open({ ...READY, speedend: "busy" }, "metrics");
    await pressCompare(cave);
    await button(cave, "Start the comparison").click();
    await passUntil(cave, comparison(cave).getByRole("alert"));
    await expect(comparison(cave).getByRole("alert")).toContainText("takes no more requests for now");
    await expect(comparison(cave).getByRole("alert")).toContainText("State now: External exit active");
    await expect(step(cave, "Pause the VPN", "not done")).toBeVisible();
    // One problem is said once.
    await expect(stage(cave).getByRole("alert")).toHaveCount(0);
    expect(await cave.commands()).toEqual(["speed.run"]);
  });

  test("is not offered where there can be no pause, with the reason", async ({ cave }) => {
    for (const [query, reason] of [[{ managed: true }, "The administrator of this computer"], [{ scene: "PAUSED" }, "The VPN is paused already"], [{ scene: "OFF" }, "It needs an open VPN"], [{ scene: "CONNECTING" }, "changing now"]] as const) {
      await cave.open({ ...READY, ...query }, "metrics");
      await expect(comparison(cave)).toContainText(reason);
      await expect(comparison(cave).getByRole("button")).toHaveCount(0);
    }
    for (const part of ["failureMode", "blockWithoutExitIp"] as const) {
      await cave.open({ ...READY, round: part }, "metrics");
      await expect(comparison(cave).getByRole("button")).toHaveCount(1);
      await cave.page.evaluate((name) => window.caveDemo!.agent.elsewhere({ profiles: (all) => all.map((p) => ({ ...p, ...(name === "failureMode" ? { failureMode: "strict" as const } : { blockWithoutExitIp: true }) })) }), part);
      await expect(comparison(cave)).toContainText("Your profile allows no pause");
      await expect(comparison(cave).getByRole("button")).toHaveCount(0);
      // The panel offers no pause either.
      await cave.page.locator(".rail button").first().click();
      await expect(cave.main).toHaveText("Disconnect");
      await expect(cave.panel.getByRole("button", { name: "Pause" })).toHaveCount(0);
    }
  });

  test("the question closes when somebody else disconnects meanwhile", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await pressCompare(cave);
    await expect(cave.page.getByRole("dialog")).toBeVisible();
    await cave.show("OFF");
    await expect(cave.page.getByRole("dialog")).toHaveCount(0);
    expect(await cave.commands()).toEqual([]);
  });
});

test.describe("for everybody", () => {
  test("a screen reader hears each phase once and the result once", async ({ cave }) => {
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    await cave.page.getByTestId("speed-says").evaluate((el) => {
      const said: string[] = [];
      (window as unknown as { said: string[] }).said = said;
      new MutationObserver(() => said.push(el.textContent ?? "")).observe(el, { childList: true, characterData: true, subtree: true });
    });
    await main(cave).click();
    await pass(cave, 23_000, 200);
    await expect(cave.page.getByRole("progressbar")).toHaveCount(0);
    const said = await cave.page.evaluate(() => (window as unknown as { said: string[] }).said.filter(Boolean));
    expect(said).toEqual(["Measuring: Response.", "Measuring: Download.", "Measuring: Upload.", expect.stringMatching(/^The measurement is over\. Frankfurt 1: download 1\d\d\.\d Mbps, upload 38\.6 Mbps, response time 43 ms\.$/)]);
    // The number that runs on the dial is for eyes only.
    await expect(stage(cave).locator(".dial__middle > :not([aria-hidden='true'])")).toHaveCount(0);
  });

  test("draws only while something runs, not at rest, not hidden and not with less motion", async ({ cave }) => {
    await cave.page.addInitScript(() => {
      const count = { frames: 0, hidden: false };
      (window as unknown as { count: typeof count }).count = count;
      const ask = window.requestAnimationFrame.bind(window);
      window.requestAnimationFrame = (run) => {
        count.frames++;
        return ask(run);
      };
      Object.defineProperty(document, "hidden", { get: () => count.hidden });
    });
    const frames = async (): Promise<number> => {
      const read = (): Promise<number> => cave.page.evaluate(() => (window as unknown as { count: { frames: number } }).count.frames);
      const before = await read();
      await cave.page.waitForTimeout(400);
      return (await read()) - before;
    };
    const hide = (hidden: boolean): Promise<void> =>
      cave.page.evaluate((value) => {
        (window as unknown as { count: { hidden: boolean } }).count.hidden = value;
        document.dispatchEvent(new Event("visibilitychange"));
      }, hidden);
    const ring = (): Promise<string | null> => cave.page.locator(".dial__ring").nth(4).getAttribute("d");

    await cave.open({ ...READY, speedpast: "both", motion: "off" }, "metrics");
    await expect.poll(frames, { timeout: 10_000 }).toBe(0);
    await main(cave).click();
    await pass(cave, 6000);
    // The ring has to move. How many pictures a second a computer paints is not the question.
    const moves = async (): Promise<void> => {
      const from = await ring();
      await expect.poll(ring, { timeout: 10_000 }).not.toBe(from);
    };
    await moves();
    await hide(true);
    // The test goes on and its numbers come in, but nobody sees them.
    await pass(cave, 1000);
    expect(await frames()).toBe(0);
    await hide(false);
    await moves();
    await pass(cave, 20_000);
    await expect.poll(frames, { timeout: 10_000 }).toBe(0);

    await cave.open({ ...READY, speedpast: "both", motion: "on" }, "metrics");
    await expect.poll(frames, { timeout: 10_000 }).toBe(0);
    const still = await ring();
    await main(cave).click();
    await pass(cave, 6000);
    expect(await frames()).toBe(0);
    // The information is the same: the number, the arc and the bar.
    await expect(stage(cave).locator(".dial__number")).toHaveText(/^1[67]\d$/);
    await expect(stage(cave).locator('.dial__arc[data-series="rx"]')).toHaveAttribute("d", /^M/);
    expect(await ring()).toBe(still);
  });

  test("the keyboard starts and cancels on the same button", async ({ cave }) => {
    await cave.open(READY, "metrics");
    await main(cave).focus();
    await cave.page.keyboard.press("Enter");
    await expect(main(cave)).toHaveText("Cancel");
    await expect(main(cave)).toBeFocused();
    await pass(cave, 2000);
    await cave.page.keyboard.press("Enter");
    await expect(main(cave)).toHaveText("Measure");
    await expect(main(cave)).toBeFocused();
    expect(await cave.commands()).toEqual(["speed.run", "speed.cancel"]);
  });

  test("everything that can be pressed is at least 44 pixels", async ({ cave }) => {
    const small = (): Promise<string[]> =>
      cave.page.locator(".speed").evaluate((speed) => {
        const all = [...speed.querySelectorAll<HTMLElement>("button, input"), document.querySelector<HTMLElement>(".speed__help")!];
        return all
          .map((el) => {
            const box = (el.closest("label") ?? el).getBoundingClientRect();
            const more = el.matches(".speed__help") ? parseFloat(getComputedStyle(el, "::before").height) : 0;
            return { name: el.getAttribute("aria-label") ?? el.textContent ?? el.outerHTML, width: box.width, height: Math.max(box.height, more) };
          })
          .filter(({ width, height }) => width > 0 && (width < 44 || height < 44))
          .map(({ name, width, height }) => `${name} ${width}x${height}`);
      });
    await cave.open({ ...READY, speedserver: null }, "metrics");
    await cave.page.getByRole("radio", { name: /A server of my own/ }).check({ force: true });
    expect(await small()).toEqual([]);
    await cave.open({ ...READY, speedpast: "tunnel", speedend: "busy" }, "metrics");
    await main(cave).click();
    await pass(cave, 2000);
    await expect(stage(cave).getByRole("alert")).toBeVisible();
    expect(await small()).toEqual([]);
    // The way from the panel is a small sign with a large place to press.
    await cave.page.locator(".rail button").first().click();
    const place = await cave.panel.getByRole("button", { name: "Speed test", exact: true }).evaluate((el) => {
      const { width, height } = getComputedStyle(el, "::before");
      return [parseFloat(width), parseFloat(height)];
    });
    expect(Math.min(...place)).toBeGreaterThanOrEqual(44);
  });

  test("at 200% and 400% nothing is cut off in any moment of a test", async ({ cave }) => {
    test.setTimeout(3 * test.info().project.timeout);
    const cut = (): Promise<unknown> =>
      cave.page.evaluate(() => ({
        wide: document.documentElement.scrollWidth - innerWidth,
        out: [...document.querySelectorAll<HTMLElement>(".speed :is(button, input:not([type=radio]), h3, p, dd, dt, li, strong)")]
          .filter((el) => el.getBoundingClientRect().width > 0 && !el.closest(".cv-hidden"))
          .filter((el) => el.getBoundingClientRect().right > innerWidth + 1 || el.getBoundingClientRect().left < -1 || (el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).display !== "inline"))
          .map((el) => el.outerHTML.slice(0, 120)),
        // Words on the dial that lie on each other cannot be read.
        over: (() => {
          const [button, middle] = [document.querySelector(".speed__main"), document.querySelector(".dial__middle > :last-child")];
          return button && middle ? middle.getBoundingClientRect().bottom - button.getBoundingClientRect().top > 6 : false;
        })(),
      }));
    const fine = { wide: 0, out: [], over: false };
    for (const [width, height] of [[720, 466], [360, 420]] as const) {
      await cave.page.setViewportSize({ width, height });
      await cave.open({ ...READY, lang: "el", names: null, speedserver: null }, "metrics");
      await cave.page.getByRole("radio", { name: /Δικός μου/ }).check({ force: true });
      expect(await cut(), `${width} choice`).toEqual(fine);
      await cave.open({ ...READY, lang: "el", names: null, speedpast: "both", motion: "on" }, "metrics");
      expect(await cut(), `${width} results`).toEqual(fine);
      await main(cave).click();
      await pass(cave, 14_000);
      expect(await cut(), `${width} running`).toEqual(fine);
      await main(cave).click();
      await comparison(cave).getByRole("button", { name: "Σύγκριση" }).click();
      await button(cave, "Έναρξη σύγκρισης").click();
      await passUntil(cave, comparison(cave).getByText("ολοκληρώθηκε"));
      expect(await cut(), `${width} compared`).toEqual(fine);
    }
  });

  for (const [theme, lang] of [["dark", "en"], ["light", "en"], ["high-contrast", "en"]] as const) {
    test(`axe finds nothing in any moment of a test (${theme})`, async ({ cave }) => {
      test.setTimeout(4 * test.info().project.timeout);
      const scan = async (what: string): Promise<void> => {
        await cave.page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getComputedTiming().iterations !== Infinity).map((a) => a.finished)).then(() => undefined));
        const { violations } = await new AxeBuilder({ page: cave.page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
        expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => `${n.target.join(" ")} ${n.failureSummary?.split("\n")[1] ?? ""}`).join(" | ")}`), what).toEqual([]);
      };
      const look = { ...READY, theme, lang, motion: "on" } as const;
      await cave.open({ ...look, speedserver: null }, "metrics");
      await cave.page.getByRole("radio", { name: /A server of my own/ }).check({ force: true });
      await button(cave, "Use this server").click();
      await scan("choice with a mistake");
      await cave.open({ ...look, speedpast: "partial", speedend: "failed" }, "metrics");
      await scan("a part is missing");
      await main(cave).click();
      await pass(cave, 4000);
      await scan("running");
      await pass(cave, 4000);
      await expect(stage(cave).getByRole("alert")).toBeVisible();
      await scan("failed");
      await cave.open({ ...look, scene: "OFF", speedpast: "direct" }, "metrics");
      await scan("a way is missing");
      await cave.open({ ...look, scene: "PAUSED", speedpast: "many" }, "metrics");
      await scan("paused, many results");
      await cave.open({ ...look, scene: "HOME_ACTIVE", gateway: "active", speedpast: "gateway", fail: "speed.cancel:BUSY" }, "metrics");
      await scan("a gateway, and another network");
      await main(cave).click();
      await pass(cave, 3000);
      await main(cave).click();
      await expect(stage(cave).getByRole("alert")).toBeVisible();
      await scan("could not be stopped");
      await cave.open({ ...look, speedend: "busy" }, "metrics");
      await pressCompare(cave);
      await scan("question");
      await button(cave, "Start the comparison").click();
      await scan("comparison");
      await passUntil(cave, comparison(cave).getByRole("alert"));
      await scan("comparison ended early");
      await cave.page.evaluate(() => (window.caveDemo!.agent.speed.end.how = "ok"));
      await cave.page.evaluate(() => window.caveDemo!.agent.setFailure("connection.resume", "BUSY"));
      await comparison(cave).getByRole("alert").getByRole("button", { name: "Close" }).click();
      await pressCompare(cave);
      await button(cave, "Start the comparison").click();
      await passUntil(cave, step(cave, "Measure without the VPN", "in progress"));
      await scan("paused by the comparison");
      await passUntil(cave, comparison(cave).getByRole("button", { name: "Resume now" }));
      await scan("left in the pause");
    });
  }

  test("forced colours keep the arcs, the bars and the cards", async ({ cave, browserName }) => {
    test.skip(browserName === "webkit", "WebKit has no forced colours");
    await cave.page.emulateMedia({ forcedColors: "active" });
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    const seen = await cave.page.locator(".speed").evaluate((speed) => {
      const style = (query: string): CSSStyleDeclaration => getComputedStyle(speed.querySelector(query)!);
      const back = getComputedStyle(speed.querySelector(".speed__card")!).backgroundColor;
      return { arc: style('.dial__arc[data-series="rx"]').stroke !== back, bar: style(".speed__track > i").backgroundColor !== back, card: style(".speed__card").borderTopStyle, track: style(".speed__track").borderTopStyle };
    });
    expect(seen).toEqual({ arc: true, bar: true, card: "solid", track: "solid" });
    const own = await cave.page.locator(".speed svg:visible").evaluateAll((all) => all.filter((svg) => getComputedStyle(svg).color !== getComputedStyle(svg.parentElement!).color).map((svg) => svg.parentElement!.className));
    expect(own).toEqual([]);
  });
});

test("the panel and the help know the way, and going there measures nothing", async ({ cave }) => {
  await cave.open(READY);
  await cave.panel.getByRole("button", { name: "Speed test", exact: true }).click();
  await expect(cave.page.getByRole("heading", { level: 1 })).toHaveText("Metrics");
  await expect(main(cave)).toHaveText("Measure");
  await button(cave, "What the numbers mean").click();
  const topic = cave.page.locator("details[open]");
  await expect(topic.locator("summary")).toHaveText("What the numbers of the speed test mean");
  await expect(topic.locator("summary")).toBeFocused();
  await expect(topic.getByText("Mbps are millions of bits in a second")).toBeInViewport();
  await pass(cave, 60_000);
  expect(await cave.commands()).toEqual([]);
});

test("the demo says on this page that its numbers are invented, also after scrolling", async ({ cave }) => {
  const banner = cave.page.getByTestId("demo-banner");
  for (const [width, height] of [[1440, 932], [390, 844]] as const) {
    await cave.page.setViewportSize({ width, height });
    await cave.open({ ...READY, speedpast: "both" }, "metrics");
    await expect(banner).toContainText("The numbers on this page are invented.");
    await comparison(cave).scrollIntoViewIfNeeded();
    await cave.page.mouse.move(width / 2, height / 2);
    await cave.page.mouse.wheel(0, 900);
    await expect(banner).toBeInViewport({ ratio: 0.99 });
  }
});
