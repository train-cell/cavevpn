import { Cave, expect, inside, test, type Page } from "../../apps/desktop/e2e/harness";
import { antipodes, closeCities } from "./arrangements";

test.use({ globe: true });

type Point = readonly [number, number];
const FRANKFURT: Point = [8.68, 50.11];
const PARIS: Point = [2.4, 47];
const STOCKHOLM: Point = [18.07, 59.33];
const REYKJAVIK: Point = [-21.94, 64.15];
const TOKYO: Point = [139.75, 35.69];

const at = async (cave: Cave, point: Point): Promise<{ x: number; y: number }> => {
  const box = (await cave.page.getByTestId("map").boundingBox())!;
  const spot = await cave.page.evaluate((p) => [...window.caveDemo!.maps][0]!.locate(p as [number, number]), point);
  expect(spot.facing).toBeGreaterThan(0);
  return { x: box.x + spot.x, y: box.y + spot.y };
};
const view = (cave: Cave): Promise<{ centre: number[]; zoom: number; frames: number }> =>
  cave.page.evaluate(() => {
    const map = [...window.caveDemo!.maps][0]!;
    return { centre: [...map.camera.centre], zoom: map.camera.zoom, frames: map.frames };
  });

test("starts at the exit that would be used", async ({ cave }) => {
  await cave.open({ scene: "OFF" });
  await cave.mapReady();
  const { centre } = await view(cave);
  expect(centre[0]).toBeCloseTo(FRANKFURT[0], 0);
  expect(centre[1]).toBeCloseTo(FRANKFURT[1], 0);
});

test("without an exit and a region the view is neutral, whatever the language", async ({ cave }) => {
  const seen: number[][] = [];
  for (const lang of ["el", "en"] as const) {
    await cave.open({ exits: 0, home: "none", lang });
    await cave.mapReady();
    seen.push((await view(cave)).centre);
  }
  expect(seen[0]).toEqual(seen[1]);
});

test("a click chooses a country, a drag turns the globe, and the line between them is five pixels", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  const start = await at(cave, PARIS);
  const before = (await view(cave)).centre;

  // Nine pixels turn the globe and choose nothing.
  await cave.page.mouse.move(start.x, start.y);
  await cave.page.mouse.down();
  await cave.page.mouse.move(start.x + 5, start.y);
  await cave.page.mouse.move(start.x + 9, start.y);
  await cave.page.waitForTimeout(80);
  await cave.page.mouse.up();
  expect((await view(cave)).centre).not.toEqual(before);
  await expect(cave.page.locator(".card-place")).toHaveCount(0);

  // Four pixels are still a click.
  const again = await at(cave, PARIS);
  await cave.page.mouse.move(again.x, again.y);
  await cave.page.mouse.down();
  await cave.page.mouse.move(again.x + 4, again.y);
  await cave.page.mouse.up();
  await expect(cave.page.locator(".card-place")).toContainText("France");
  expect(await cave.commands()).toEqual([]);
});

test("a click on an exit selects it and does not connect", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  const spot = await at(cave, STOCKHOLM);
  await cave.page.mouse.click(spot.x, spot.y);
  await expect(cave.page.locator(".card-place")).toContainText("Στοκχόλμη");
  await expect(cave.panel).toContainText("Στοκχόλμη");
  expect(await cave.commands()).toEqual([]);
});

test("without room for the list a tap on the map shows the card, and not on top of the place", async ({ cave }) => {
  await cave.page.setViewportSize({ width: 960, height: 672 });
  await cave.open({ scene: "OFF", lang: "en", motion: "on" });
  await cave.mapReady();
  const card = cave.page.locator(".card-place");
  await expect(card).toHaveCount(0);
  // It lies on the left, where the card will stand.
  const brazil: Point = [-50, -10];
  const spot = await at(cave, brazil);
  await cave.page.mouse.click(spot.x, spot.y);
  await expect(card).toBeInViewport({ ratio: 1 });
  await expect(card).toContainText("Brazil");
  await expect(card.getByRole("button", { name: "How do I add an exit" })).toBeInViewport();
  await cave.mapReady();
  const [box, now] = [(await card.boundingBox())!, await at(cave, brazil)];
  expect(now.x > box.x + box.width || now.y > box.y + box.height, "the place can be seen beside its card").toBe(true);

  // The list has a card of its own, so there is never a second one.
  await cave.page.getByRole("button", { name: "Places" }).click();
  await expect(card).toHaveCount(1);
  await expect(cave.page.locator(".column--drawer .card-place")).toBeVisible();
  await cave.page.keyboard.press("Escape");
  await expect(cave.page.locator(".map__card .card-place")).toBeVisible();
  // Closed with the keyboard, the map takes over.
  await card.getByRole("button", { name: "Close" }).press("Enter");
  await expect(card).toHaveCount(0);
  await expect(cave.page.getByRole("group", { name: /^Map\. / })).toBeFocused();
  expect(await cave.commands()).toEqual([]);
});

test("an exit behind the Earth takes no click and comes back with the turn", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  const map = (await cave.page.getByTestId("map").boundingBox())!;
  const sydney: Point = [151.21, -33.87];
  const place = (): Promise<{ x: number; y: number; facing: number }> => cave.page.evaluate((p) => [...window.caveDemo!.maps][0]!.locate(p as [number, number]), sydney);
  const hidden = await place();
  expect(hidden.facing).toBeLessThan(0);
  await cave.page.mouse.click(map.x + hidden.x, map.y + hidden.y);
  await expect(cave.panel).not.toContainText("Sydney");
  await expect(cave.page.locator(".card-place")).not.toContainText("Sydney");

  await cave.pick("Sydney");
  await expect(cave.panel).toContainText("Sydney");
  await expect.poll(async () => (await place()).facing).toBeGreaterThan(0.9);
  expect(await cave.commands()).toEqual([]);
});

test("servers at the same place open as a list instead of an endless zoom", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.locationId === "city-de-frankfurt" || e.exitId === "exit-ams" ? { ...e, locationId: "city-de-frankfurt" } : e))));
  await cave.mapReady();
  const spot = await at(cave, FRANKFURT);
  await cave.page.mouse.click(spot.x, spot.y);
  const group = cave.page.getByRole("dialog");
  await expect(group).toBeVisible();
  await expect(group.getByRole("button", { name: /Φρανκφούρτη 1/ })).toBeVisible();
  await expect(group.getByRole("button", { name: /Άμστερνταμ/ })).toBeVisible();
  await group.getByRole("button", { name: /Άμστερνταμ/ }).click();
  await expect(cave.panel).toContainText("Άμστερνταμ");
});

test("two fingers change the scale around the place between them and choose nothing", async ({ cave, browserName }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  // Between the fingers lies Paris, which a tap would choose.
  const middle = await at(cave, PARIS);
  const before = await view(cave);
  // Fingers on a screen also move together, and take the map with them.
  const aside = browserName === "chromium" ? 30 : 0;
  if (browserName === "chromium") {
    const cdp = await cave.page.context().newCDPSession(cave.page);
    const touch = (type: "touchStart" | "touchMove" | "touchEnd", reach: number[]): Promise<unknown> =>
      cdp.send("Input.dispatchTouchEvent", { type, touchPoints: reach.map((x, id) => ({ x: middle.x + x, y: middle.y, id })) });
    await touch("touchStart", [-40]);
    await touch("touchStart", [-40, 40]);
    for (const reach of [50, 65, 80, 100]) await touch("touchMove", [-reach, reach]);
    for (const step of [10, 20, aside]) await touch("touchMove", [step - 100, step + 100]);
    // One finger leaves first, and the other still moves a little.
    await touch("touchEnd", [aside - 100]);
    await touch("touchMove", [aside - 90]);
    await touch("touchEnd", []);
  } else {
    // The trackpad of a Mac tells WebKit in events of its own.
    await cave.page.evaluate(({ x, y }) => {
      const canvas = [...document.querySelectorAll('[data-testid="map"] canvas')].at(-1)!;
      for (const [name, scale] of [["gesturestart", 1], ["gesturechange", 1.4], ["gesturechange", 2.5], ["gestureend", 2.5]] as const) canvas.dispatchEvent(Object.assign(new Event(name, { bubbles: true, cancelable: true }), { scale, clientX: x, clientY: y }));
    }, middle);
  }
  await cave.mapReady();
  const after = await view(cave);
  expect(after.zoom / before.zoom).toBeCloseTo(2.5, 1);
  const now = await at(cave, PARIS);
  expect(Math.hypot(now.x - middle.x - aside, now.y - middle.y), "the place between the fingers stays there").toBeLessThan(2);
  await expect(cave.page.locator(".card-place")).toHaveCount(0);
  expect(await cave.commands()).toEqual([]);
});

test("the first new gesture stops a moving camera", async ({ cave }) => {
  await cave.open({ scene: "OFF", motion: "off" });
  await cave.mapReady();
  await cave.pick("Στοκχόλμη");
  const box = (await cave.page.getByTestId("map").boundingBox())!;
  await cave.page.mouse.move(box.x + 200, box.y + 300);
  await cave.page.mouse.down();
  expect(await cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.camera.moving)).toBe(false);
  await cave.page.mouse.up();
});

test("nothing is drawn while nothing changes", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE" });
  await cave.mapReady();
  const before = (await view(cave)).frames;
  await cave.page.waitForTimeout(1500);
  // New numbers and new proofs arrive, and still concern the map in no way.
  await cave.advance(30_000);
  await cave.page.waitForTimeout(300);
  expect((await view(cave)).frames).toBe(before);
});

test("reduced motion jumps to the place without a flight", async ({ cave }) => {
  await cave.open({ scene: "OFF", motion: "on" });
  await cave.mapReady();
  await cave.pick("Στοκχόλμη");
  await expect.poll(async () => Math.round((await view(cave)).centre[1]!)).toBe(59);
  expect(await cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.camera.moving)).toBe(false);
});

/**
 * The ring around a sign, seen without colours: how much its brightness stands
 * out from what is inside of it, or 0 where nothing is drawn. The label is on the right
 * and the route goes down, so only the upper left quarter is read.
 */
const ring = (cave: Cave, point: Point, radius: number): Promise<number> =>
  cave.page.evaluate(
    ([place, r]) => {
      const canvas = [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].at(-1)!;
      const copy = document.createElement("canvas");
      [copy.width, copy.height] = [canvas.width, canvas.height];
      const context = copy.getContext("2d", { willReadFrequently: true })!;
      context.drawImage(canvas, 0, 0);
      const { x, y } = [...window.caveDemo!.maps][0]!.locate(place as [number, number]);
      const ratio = canvas.width / canvas.getBoundingClientRect().width;
      const light = (distance: number, angle: number): number | null => {
        const [red, green, blue, alpha] = context.getImageData(Math.round((x + distance * Math.cos(angle)) * ratio), Math.round((y + distance * Math.sin(angle)) * ratio), 1, 1).data as unknown as [number, number, number, number];
        const part = (v: number): number => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4);
        return alpha < 200 ? null : 0.2126 * part(red) + 0.7152 * part(green) + 0.0722 * part(blue);
      };
      return Math.min(
        ...[1.05, 1.15, 1.25, 1.35, 1.45].map((turn) => {
          // The edges are soft, so the best of a few pixels counts.
          const seen = (from: number): number[] => [0, 0.5, 1, 1.5, 2].flatMap((more) => light(r + from + more, turn * Math.PI) ?? []);
          return Math.max(0, ...seen(3).flatMap((line) => seen(1).map((gap) => (Math.max(line, gap) + 0.05) / (Math.min(line, gap) + 0.05))));
        }),
      );
    },
    [point, radius] as const,
  );

for (const from of ["the app", "the system"] as const) {
  test(`a new theme and reduced motion from ${from} arrive while the camera is on its way`, async ({ cave }) => {
    // A machine without a graphics card draws each step of the flight by itself.
    test.setTimeout(2 * test.info().project.timeout);
    const system = from === "the system";
    const flight = (): Promise<{ moving: boolean; lat: number; frames: number }> =>
      cave.page.evaluate(() => {
        const { camera, frames } = [...window.caveDemo!.maps][0]!;
        return { moving: camera.moving, lat: camera.centre[1], frames };
      });
    await cave.page.clock.install();
    if (system) await cave.page.emulateMedia({ colorScheme: "dark", reducedMotion: "no-preference" });
    await cave.open({ scene: "OFF", lang: "en", ...(system ? { motion: null } : { theme: "dark" }) });
    /** Another window of this person changed the settings. */
    const settings = (look: { theme?: "light" | "high-contrast" | "system"; reducedMotion?: "on" | "system" }): Promise<void> =>
      cave.page.evaluate(async (changes) => {
        const { agent } = window.caveDemo!;
        agent.emit("preferences.changed", { ...(await agent.call("service.status", {})).preferences, ...changes });
      }, look);
    if (system) await settings({ theme: "system", reducedMotion: "system" });
    await expect(async () => {
      await cave.page.clock.runFor(500);
      await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe", { timeout: 500 });
      const { moving, lat } = await flight();
      expect(moving).toBe(false);
      expect(lat).toBeCloseTo(FRANKFURT[1], 0);
    }).toPass();

    // From here on the page has only the time that this test gives it.
    await cave.page.clock.pauseAt(await cave.page.evaluate(() => Date.now() + 5000));
    const row = cave.row("Στοκχόλμη").first();
    const [start, end] = [FRANKFURT[1], 59.33];
    await row.click();
    await expect.poll(async () => (await flight()).moving).toBe(true);
    await cave.page.clock.runFor(120);
    const during = await flight();
    expect(during).toMatchObject({ moving: true });
    expect(during.lat).toBeGreaterThan(start);
    expect(during.lat).toBeLessThan(end - 0.5);

    // Another theme repaints the map and leaves the flight and the choice alone.
    await (system ? cave.page.emulateMedia({ colorScheme: "light" }) : settings({ theme: "light" }));
    await expect(cave.page.locator("html")).toHaveAttribute("data-theme", "light");
    expect((await flight()).moving).toBe(true);
    await (system ? cave.page.emulateMedia({ contrast: "more" }) : settings({ theme: "high-contrast" }));
    await expect(cave.page.locator("html")).toHaveAttribute("data-theme", "high-contrast");
    expect((await flight()).moving).toBe(true);
    // Reduced motion ends it at once, at the place that was chosen.
    await (system ? cave.page.emulateMedia({ reducedMotion: "reduce" }) : settings({ theme: "high-contrast", reducedMotion: "on" }));
    await expect(cave.page.locator("html")).toHaveAttribute("data-motion", "off");
    await expect.poll(async () => (await flight()).moving).toBe(false);
    expect((await flight()).lat).toBeCloseTo(end, 1);
    await cave.page.clock.runFor(100);
    const { frames } = await flight();
    await cave.page.clock.runFor(2000);
    expect((await flight()).frames).toBe(frames);

    // The choice is still there, and words and shape say so without a colour.
    await expect(row).toHaveAttribute("aria-current", "true");
    await expect(cave.panel).toContainText("Selected exitΣτοκχόλμη");
    await expect(cave.status).toContainText("VPN is off");
    await expect(cave.status.locator("svg").first()).toBeVisible();
    const bar = await cave.page.locator(".place--selected").first().evaluate((el) => {
      const { content, width, display } = getComputedStyle(el, "::before");
      return { drawn: content !== "none" && display !== "none", width: parseFloat(width) };
    });
    expect(bar).toEqual({ drawn: true, width: 3 });
    expect(await ring(cave, STOCKHOLM, 8)).toBeGreaterThan(3);
    expect(await ring(cave, REYKJAVIK, 8)).toBe(0);
    expect(await cave.commands()).toEqual([]);
  });
}

for (const theme of ["dark", "light", "high-contrast"] as const) {
  test(`a ring marks the chosen exit, alone and inside a group (${theme})`, async ({ cave }) => {
    // From far away Frankfurt shares its sign with Amsterdam. The connection goes there.
    await cave.open({ scene: "CONNECTING", theme });
    await cave.mapReady();
    expect(await ring(cave, FRANKFURT, 11)).toBeGreaterThan(3);
    expect(await ring(cave, REYKJAVIK, 8)).toBe(0);
    await cave.open({ theme });
    await cave.mapReady();
    expect(await ring(cave, FRANKFURT, 11), "nothing chosen").toBeLessThan(1.5);
    await cave.pick("Στοκχόλμη");
    await cave.mapReady();
    expect(await ring(cave, STOCKHOLM, 8)).toBeGreaterThan(3);
  });
}

/** What the map shows, as it knows it itself: a sign for each exit or group, and the names on the ground. */
const shown = (cave: Cave) => cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.shown);
const words = async (cave: Cave): Promise<(string | null)[]> => (await shown(cave)).exits.map((sign) => sign.words);

/** How much the middle of a sign stands out from the place between its arms, seen without colours. A full sign gives 1. */
const crossed = (cave: Cave, point: Point): Promise<number> =>
  cave.page.evaluate((place) => {
    const canvas = [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].at(-1)!;
    const copy = document.createElement("canvas");
    [copy.width, copy.height] = [canvas.width, canvas.height];
    const context = copy.getContext("2d", { willReadFrequently: true })!;
    context.drawImage(canvas, 0, 0);
    const { x, y } = [...window.caveDemo!.maps][0]!.locate(place as [number, number]);
    const ratio = canvas.width / canvas.getBoundingClientRect().width;
    const light = (dx: number): number => {
      const [red, green, blue] = context.getImageData(Math.round((x + dx) * ratio), Math.round(y * ratio), 1, 1).data as unknown as [number, number, number];
      const part = (v: number): number => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4);
      return 0.2126 * part(red) + 0.7152 * part(green) + 0.0722 * part(blue) + 0.05;
    };
    const [middle, beside] = [light(0), light(3.4)];
    return Math.max(middle, beside) / Math.min(middle, beside);
  }, point);

for (const theme of ["dark", "light", "high-contrast"] as const) {
  test(`an exit that does not answer has a crossed sign and words on both maps (${theme})`, async ({ cave }) => {
    await cave.open({ scene: "OFF", theme, lang: "en" });
    await cave.mapReady();
    // Both signs beside it are of exits that can be used. On the flat map Stockholm shares its sign.
    const look = async (map: string, other: Point, name: string): Promise<void> => {
      expect(await crossed(cave, REYKJAVIK), `silent, ${map}`).toBeGreaterThan(3);
      expect(await crossed(cave, other), `not silent, ${map}`).toBeLessThan(1.1);
      expect(await words(cave)).toEqual(expect.arrayContaining(["Reykjavík, Does not answer", name]));
    };
    await look("globe", STOCKHOLM, "Στοκχόλμη");
    await cave.page.getByRole("button", { name: /flat map/i }).click();
    await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
    await cave.mapReady();
    await look("flat map", TOKYO, "Tokyo");
    // It answers again, and the sign follows.
    await cave.page.evaluate(() => window.caveDemo!.agent.setExits((all) => all.map((e) => (e.exitId === "exit-new" ? { ...e, health: "up" as const } : e))));
    await cave.mapReady();
    expect(await crossed(cave, REYKJAVIK)).toBeLessThan(1.1);
    expect(await words(cave)).toContain("Reykjavík");
  });
}

/** Goes to a place at once. */
const go = async (cave: Cave, point: Point, zoom: number): Promise<void> => {
  await cave.page.evaluate(([p, z]) => [...window.caveDemo!.maps][0]!.camera.set(p as [number, number], z), [point, zoom] as const);
  await cave.mapReady();
};

test("a route to the other side of the Earth goes over its edge and not into empty space", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.mapReady();
  await antipodes(cave);
  const box = (await cave.page.getByTestId("map").boundingBox())!;
  const signs = async (): Promise<string[]> => (await shown(cave)).exits.flatMap((sign) => sign.ids);
  // The globe turns to the exit, so the home is behind it.
  expect(await signs()).toContain("exit-fra");
  const [middle, edge] = [await at(cave, [174.78, -41.3]), await at(cave, [174.78, 48.6])];
  const radius = Math.hypot(edge.x - middle.x, edge.y - middle.y);
  const reach = (await shown(cave)).way.map(([x, y]) => Math.hypot(box.x + x + 3 - middle.x, box.y + y + 3 - middle.y) / radius);
  expect(Math.max(...reach), "the line reaches the edge").toBeGreaterThan(0.95);
  expect(Math.max(...reach), "and stays at it").toBeLessThan(1.1);
  await go(cave, [-3.7, 40.4], 1);
  expect(await signs()).not.toContain("exit-fra");
  expect((await shown(cave)).way.length).toBeGreaterThan(0);

  // The flat map has both ends, and the line joins them.
  await cave.page.getByRole("button", { name: "Flat map" }).click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await cave.mapReady();
  expect(await signs()).toContain("exit-fra");
  const { way } = await shown(cave);
  for (const end of [[-3.7, 40.4], [174.78, -41.3]] as Point[]) {
    const spot = await at(cave, end);
    expect(Math.min(...way.map(([x, y]) => Math.hypot(box.x + x + 3 - spot.x, box.y + y + 3 - spot.y)))).toBeLessThan(8);
  }
});

test("exits in close cities share signs, and none is lost or hidden at any scale", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  await closeCities(cave);
  const counts: number[] = [];
  for (const flat of [false, true]) {
    if (flat) await cave.page.getByRole("button", { name: "Flat map" }).click();
    await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", flat ? "flat" : "globe");
    for (const zoom of [1, 4, 12]) {
      await go(cave, [4.7, 51.6], zoom);
      const { exits } = await shown(cave);
      expect(exits.flatMap((sign) => sign.ids).sort(), `zoom ${zoom}`).toEqual(["exit-be-antwerp", "exit-be-brussels", "exit-nl-amsterdam", "exit-nl-rotterdam", "exit-nl-the-hague", "exit-nl-utrecht"]);
      for (const [i, one] of exits.entries()) for (const other of exits.slice(i + 1)) expect(Math.hypot(one.x - other.x, one.y - other.y), `zoom ${zoom}`).toBeGreaterThan(20);
      counts.push(exits.length);
    }
  }
  expect(counts[0], "one sign from far away").toBe(1);
  expect(counts[2], "more of them close up").toBeGreaterThan(1);
});

/** The colour of the drawn ground around a place. The globe is read in the frame that draws it, because its canvas is empty afterwards. */
const ground = (cave: Cave, point: Point): Promise<number[]> =>
  cave.page.evaluate(async (place) => {
    const map = [...window.caveDemo!.maps][0]!;
    const globe = [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].find((canvas) => !canvas.hidden && canvas.getContext("webgl2"))!;
    const { x, y } = map.locate(place as [number, number]);
    const ratio = globe.width / globe.getBoundingClientRect().width;
    const context = Object.assign(document.createElement("canvas"), { width: 7, height: 7 }).getContext("2d", { willReadFrequently: true })!;
    map.invalidate();
    await new Promise((done) => requestAnimationFrame(done));
    context.drawImage(globe, Math.round(x * ratio) - 3, Math.round(y * ratio) - 3, 7, 7, 0, 0, 7, 7);
    const { data } = context.getImageData(0, 0, 7, 7);
    return [0, 1, 2].map((channel) => data.filter((_, i) => i % 4 === channel).reduce((sum, value) => sum + value, 0) / 49);
  }, point);

for (const theme of ["dark", "light", "high-contrast"] as const) {
  test(`a country with an exit, one without and the chosen one have colours of their own on the globe (${theme})`, async ({ cave }) => {
    await cave.open({ scene: "OFF", theme, lang: "en", motion: "on" });
    await cave.mapReady();
    const look = async (): Promise<Record<"sweden" | "finland", number[]>> => {
      await go(cave, [20, 64], 5);
      return { sweden: await ground(cave, [17.5, 65.3]), finland: await ground(cave, [27.5, 65.3]) };
    };
    const apart = (a: number[], b: number[]): number => Math.max(...a.map((value, i) => Math.abs(value - b[i]!)));
    const { sweden, finland } = await look();
    await cave.pick("Στοκχόλμη");
    const { sweden: chosen } = await look();
    expect(apart(sweden, finland), "with an exit and without one").toBeGreaterThan(20);
    expect(apart(sweden, chosen), "with an exit and chosen").toBeGreaterThan(20);
  });
}

test("the ground has few names from far away and more from near, in the language of the window", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "el", motion: "on" });
  await cave.mapReady();
  const names = async (): Promise<string[]> => (await shown(cave)).names.map((name) => name.text);
  const far = await names();
  expect(far).toEqual(expect.arrayContaining(["Ρωσία", "Καναδάς"]));
  expect(far.length).toBeLessThan(16);
  await go(cave, [15, 48], 3);
  const near = await names();
  expect(near.length).toBeGreaterThan(far.length + 8);
  expect(near).toEqual(expect.arrayContaining(["Ισπανία", "Παρίσι"]));
  // Rome is not lost behind the Vatican, which has the same place.
  expect(near).toContain("Ρώμη");
  expect(near).not.toContain("Βατικανό");
  expect(near).not.toContain("Πάτρα");
  await go(cave, [23, 39], 11);
  expect(await names()).toEqual(expect.arrayContaining(["Πάτρα", "Θεσσαλονίκη"]));

  // Another language changes the words at once.
  await cave.page.evaluate(async () => {
    const { agent } = window.caveDemo!;
    agent.emit("preferences.changed", { ...(await agent.call("service.status", {})).preferences, language: "en" });
  });
  await expect.poll(names).toEqual(expect.arrayContaining(["Patras", "Thessaloniki"]));
});

test("no name on the ground touches an exit, the route, another name or what stands above the map", async ({ cave }) => {
  type Box = readonly [number, number, number, number];
  const meet = (a: Box, b: Box): boolean => a[0] < b[2] && a[2] > b[0] && a[1] < b[3] && a[3] > b[1];
  await cave.open({ scene: "EXIT_ACTIVE", lang: "el", motion: "on" });
  await cave.mapReady();
  const map = (await cave.page.getByTestId("map").boundingBox())!;
  const look = async (): Promise<number> => {
    const { exits, names, way } = await shown(cave);
    expect(way.length, "the route is there").toBeGreaterThan(3);
    const above = await cave.page.locator("[data-above-map]").evaluateAll((all) => all.map((one) => one.getBoundingClientRect()).map((b) => [b.left, b.top, b.right, b.bottom]));
    const others: Box[] = [
      ...way,
      ...exits.flatMap(({ x, y, box }): Box[] => [[x - 10, y - 10, x + 10, y + 10], ...(box ? [box] : [])]),
      ...above.map(([left, top, right, bottom]): Box => [left! - map.x, top! - map.y, right! - map.x, bottom! - map.y]),
    ];
    for (const [i, name] of names.entries()) {
      const [left, top, right, bottom] = name.box;
      expect(left >= 0 && top >= 0 && right <= map.width && bottom <= map.height, name.text).toBe(true);
      expect(others.filter((other) => meet(name.box, other)), name.text).toEqual([]);
      expect(names.slice(i + 1).filter((other) => meet(name.box, other.box)).map((other) => other.text), name.text).toEqual([]);
    }
    return names.length;
  };
  let seen = 0;
  for (const zoom of [1, 1.7, 3, 6, 12]) {
    await go(cave, [12, 48], zoom);
    seen += await look();
  }
  await cave.page.getByRole("button", { name: "Επίπεδος χάρτης" }).click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  for (const zoom of [1, 3, 9]) {
    await go(cave, [12, 48], zoom);
    seen += await look();
  }
  expect(seen, "there was something to look at").toBeGreaterThan(150);
});

test("the system setting for reduced motion counts too", async ({ cave }) => {
  await cave.page.emulateMedia({ reducedMotion: "reduce" });
  await cave.open({ scene: "OFF", motion: null });
  await cave.mapReady();
  expect(await cave.page.evaluate(() => [...window.caveDemo!.maps][0]!.camera.still)).toBe(true);
});

test("a lost graphics card shows the list at once and the flat map after it", async ({ cave }) => {
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await cave.mapReady();
  const states = await cave.page.evaluate(async () => {
    const map = document.querySelector<HTMLElement>('[data-testid="map"]')!;
    const seen: string[] = [];
    const watch = new MutationObserver(() => seen.push(map.dataset["status"]!));
    watch.observe(map, { attributes: true, attributeFilter: ["data-status"] });
    const canvas = [...map.querySelectorAll("canvas")].find((c) => c.getContext("webgl2"))!;
    canvas.getContext("webgl2")!.getExtension("WEBGL_lose_context")!.loseContext();
    await new Promise((done) => setTimeout(done, 1500));
    return seen;
  });
  expect(states).toEqual(["lost", "flat"]);
  // Everything but the globe goes on as before.
  await expect(cave.search).toBeVisible();
  await expect(cave.status).toContainText("External exit active");
  await cave.pick("Στοκχόλμη");
  await expect(cave.panel).toHaveAttribute("data-kind", "change");
});

test("the flat map has the same places and the same choices", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  await cave.page.getByRole("button", { name: /flat map/i }).click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await cave.mapReady();
  const spot = await at(cave, [139.69, 35.69]);
  await cave.page.mouse.click(spot.x, spot.y);
  await expect(cave.panel).toContainText("Tokyo");
});

test("the keyboard turns, zooms and centres the map", async ({ cave }) => {
  await cave.open({ scene: "OFF", lang: "en" });
  await cave.mapReady();
  const before = await view(cave);
  await cave.page.getByRole("button", { name: "Zoom in" }).press("Enter");
  await expect.poll(async () => (await view(cave)).zoom).toBeGreaterThan(before.zoom);
  await cave.page.getByRole("button", { name: /centre|center/i }).press("Enter");
  await expect.poll(async () => (await view(cave)).zoom).toBeCloseTo(before.zoom, 2);
});

for (const motion of ["off", "on"] as const) {
  test(`a new connection is seen from end to end, ${motion === "off" ? "draws its way once and then rests" : "at once when movement is turned off"}`, async ({ cave }) => {
    const [athens, tokyo]: Point[] = [[23.7, 38], [139.7, 35.7]];
    const map = (point: Point): Promise<{ x: number; y: number; facing: number }> => cave.page.evaluate((p) => [...window.caveDemo!.maps][0]!.locate(p as [number, number]), point);
    await cave.open({ scene: "OFF", lang: "en", motion });
    await cave.mapReady();
    await cave.pick("Tokyo");
    await cave.mapReady();
    const box = (await cave.page.getByTestId("map").boundingBox())!;
    const seen = async (point: Point): Promise<boolean> => {
      const { x, y, facing } = await map(point);
      return facing > 0 && x > 0 && y > 0 && x < box.width && y < box.height;
    };
    expect(await seen(athens!), "the start is out of sight before").toBe(false);
    await cave.main.click();
    await cave.advance(20_000);
    await expect(cave.page.getByLabel("Legend")).toContainText("Active route");
    const from = (await view(cave)).frames;
    await cave.mapReady();
    expect([await seen(athens!), await seen(tokyo!)]).toEqual([true, true]);
    const { frames } = await view(cave);
    if (motion === "on") expect(frames - from, "no frames in between").toBeLessThan(8);
    await cave.page.waitForTimeout(600);
    expect((await view(cave)).frames).toBe(frames);

    // Looking at another page is not a new connection.
    await cave.page.evaluate(() => (window.location.hash = "#/filters"));
    await expect(cave.page.getByTestId("map")).toHaveCount(0);
    await cave.page.evaluate(() => (window.location.hash = "#/map"));
    await cave.mapReady();
    expect((await view(cave)).frames, "nothing draws itself again").toBeLessThan(12);
  });
}

/** Remembers every graphics context that the page asks for. */
const countContexts = (page: Page): Promise<unknown> =>
  page.addInitScript(() => {
    const made: WebGL2RenderingContext[] = [];
    (window as unknown as { made: typeof made }).made = made;
    const original = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, ...args: Parameters<typeof original>) {
      const context = original.apply(this, args);
      if (context instanceof WebGL2RenderingContext && !made.includes(context)) made.push(context);
      return context;
    } as typeof original;
  });
const contexts = (page: Page): Promise<{ made: number; alive: number; maps: number; canvases: number }> =>
  page.evaluate(() => {
    const { made } = window as unknown as { made: WebGL2RenderingContext[] };
    return { made: made.length, alive: made.filter((c) => !c.isContextLost()).length, maps: window.caveDemo!.maps.size, canvases: document.querySelectorAll("canvas").length };
  });

/**
 * Counts what a map could leave behind: listeners on things that live longer
 * than it, such as the window, objects on the graphics card, and frames.
 */
const countLeftovers = (page: Page): Promise<unknown> =>
  page.addInitScript(() => {
    const count = { listeners: 0, objects: 0, frames: 0, draws: 0, measurements: 0 };
    (window as unknown as { count: typeof count }).count = count;

    const { addEventListener, removeEventListener } = EventTarget.prototype;
    const held = new Map<EventTarget, Map<string, Set<unknown>>>();
    const drop = (target: EventTarget, key: string, run: unknown): void => void (held.get(target)?.get(key)?.delete(run) && count.listeners--);
    const keyOf = (name: string, options: unknown): string => `${name} ${typeof options === "object" ? !!(options as AddEventListenerOptions | null)?.capture : !!options}`;
    EventTarget.prototype.addEventListener = function (this: EventTarget | undefined, name: string, run: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) {
      const target = this ?? window;
      addEventListener.call(target, name, run, options);
      const { once, signal } = typeof options === "object" ? options : {};
      // An element goes away together with its listeners.
      if (!run || signal?.aborted || target instanceof Element) return;
      const key = keyOf(name, options);
      const names = held.get(target) ?? held.set(target, new Map()).get(target)!;
      const runs = names.get(key) ?? names.set(key, new Set()).get(key)!;
      if (runs.has(run)) return;
      runs.add(run);
      count.listeners++;
      if (once) addEventListener.call(target, name, () => drop(target, key, run), { once: true });
      if (signal) addEventListener.call(signal, "abort", () => drop(target, key, run), { once: true });
    };
    EventTarget.prototype.removeEventListener = function (this: EventTarget | undefined, name: string, run: EventListenerOrEventListenerObject | null, options?: boolean | EventListenerOptions) {
      removeEventListener.call(this ?? window, name, run, options);
      drop(this ?? window, keyOf(name, options), run);
    };

    const card = WebGL2RenderingContext.prototype as unknown as Record<string, (...args: unknown[]) => unknown>;
    const spy = (name: string, run: (args: unknown[]) => void): void => {
      const original = card[name]!;
      card[name] = function (this: unknown, ...args) {
        run(args);
        return original.apply(this, args);
      };
    };
    for (const kind of ["Buffer", "Framebuffer", "Program", "Renderbuffer", "Shader", "Texture", "VertexArray"]) {
      spy(`create${kind}`, () => count.objects++);
      spy(`delete${kind}`, ([object]) => object && count.objects--);
    }
    for (const name of ["drawArrays", "drawElements"]) spy(name, () => count.draws++);
    const { requestAnimationFrame } = window;
    window.requestAnimationFrame = (run) => {
      count.frames++;
      return requestAnimationFrame.call(window, run);
    };
  });

test("fifty openings of the map while measurements arrive leave nothing behind", async ({ cave }) => {
  test.setTimeout(90_000);
  const { page } = cave;
  await countContexts(page);
  await countLeftovers(page);
  await cave.open({ scene: "EXIT_ACTIVE" });
  await cave.mapReady();
  type Count = Record<"listeners" | "objects" | "frames" | "draws" | "measurements", number>;
  await page.evaluate(() => window.caveDemo!.agent.onEvent(({ event }) => void (event === "metrics.tick" && (window as unknown as { count: Count }).count.measurements++)));
  const count = (): Promise<Count> => page.evaluate(() => (window as unknown as { count: Count }).count);
  /** One measurement comes while the map is away, and one as soon as it is back. */
  const reopen = async (): Promise<void> => {
    await page.evaluate(() => (window.location.hash = "#/profiles"));
    await expect(page.getByTestId("map")).toHaveCount(0);
    await cave.advance(5000);
    await page.evaluate(() => (window.location.hash = "#/map"));
    await expect(page.getByTestId("map")).toHaveAttribute("data-status", "globe");
    await cave.advance(5000);
  };
  /** What stays, and what the same work costs: the map moves to a place, and three measurements arrive while it rests. */
  const look = async (): Promise<Record<"moving" | "resting", { frames: number; draws: number }> & { stays: object }> => {
    const step = async (run: () => Promise<unknown>): Promise<{ frames: number; draws: number }> => {
      await cave.mapReady();
      const from = await count();
      await run();
      await page.evaluate(() => new Promise((done) => setTimeout(done)));
      // Without a time of its own the wait would ask for frames as well.
      await page.waitForFunction(() => [...window.caveDemo!.maps].every((map) => map.settled), undefined, { polling: 20 });
      const to = await count();
      return { frames: to.frames - from.frames, draws: to.draws - from.draws };
    };
    const moving = await step(() => page.evaluate(() => {
      window.dispatchEvent(new Event("resize"));
      for (const map of window.caveDemo!.maps) map.camera.set([20, 40], 2);
    }));
    const resting = await step(() => cave.advance(15_000));
    const { listeners, objects } = await count();
    return { stays: { listeners, objects, ...(await contexts(page)) }, moving, resting };
  };

  // The first visits load code and fill what is kept for the next one. That is no leak.
  for (let i = 0; i < 3; i++) await reopen();
  const [before, measured] = [await look(), (await count()).measurements];
  expect(before.stays).toMatchObject({ made: 1, alive: 1, maps: 1, canvases: 3 });
  expect(before.moving.draws).toBeGreaterThan(0);
  expect(before.resting, "a measurement alone draws nothing").toEqual({ frames: 0, draws: 0 });
  for (let i = 0; i < 50; i++) await reopen();
  expect((await count()).measurements - measured, "measurements really arrive").toBe(100);
  expect(await look()).toEqual(before);
});

const WINDOW = { width: 1440, height: 1000 };

/**
 * Moves the window to a screen with another density. The size in pixels of the
 * page stays, and in WebKit then neither "resize" nor a ResizeObserver says
 * anything. Chromium moves a real window between invented screens, and there
 * the Mac knows only whole numbers. WebKit has no such screens, so its test
 * build is told directly.
 */
async function screens(page: Page, browserName: string): Promise<{ ratios: number[]; move(ratio: number): Promise<void> }> {
  if (browserName === "chromium") {
    const cdp = await page.context().newCDPSession(page);
    const { windowId } = await cdp.send("Browser.getWindowForTarget");
    return {
      ratios: [2, 1, 2, 1],
      async move(ratio) {
        await cdp.send("Browser.setWindowBounds", { windowId, bounds: { left: ratio === 1 ? 20 : 1620, top: 20 } });
        // Linux keeps the real pixels, which halves the window. The list would go into its drawer.
        await cdp.send("Browser.setWindowBounds", { windowId, bounds: WINDOW });
      },
    };
  }
  return {
    ratios: [1.5, 2, 1, 1.5],
    move: (deviceScaleFactor) => inside(page)._pageProxySession.send("Emulation.setDeviceMetricsOverride", { ...page.viewportSize()!, fixedLayout: false, deviceScaleFactor }),
  };
}

test("a screen with another density gets a sharp map, the same choice and no second graphics context", async ({ playwright, browserName, launchOptions, contextOptions, baseURL }) => {
  const chromium = browserName === "chromium";
  const browser = await playwright[browserName].launch({
    ...launchOptions,
    ...(chromium ? { channel: "chromium", args: [...(launchOptions.args ?? []), `--window-size=${WINDOW.width},${WINDOW.height}`, "--screen-info={1600x1200}{3200x2400 devicePixelRatio=2}"] } : {}),
  });
  try {
    // An invented density would hide the one of the screen.
    const context = await browser.newContext({ ...contextOptions, ...(baseURL ? { baseURL } : {}), viewport: chromium ? null : { width: 1440, height: 932 } });
    const page = await context.newPage();
    const cave = new Cave(page);
    await countContexts(page);
    await cave.open({ scene: "OFF", lang: "en" });
    await cave.mapReady();
    const { ratios, move } = await screens(page, browserName);
    /** Stored pixels for each pixel of the page, of the canvases on show. */
    const sharpness = (): Promise<number[]> =>
      page.evaluate(() => [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].filter((c) => !c.hidden).map((c) => Math.round((c.width / c.getBoundingClientRect().width) * 100) / 100));
    const chosen = page.locator('.places [data-row][aria-current="true"]').first();
    const choose = async ([point, name]: (typeof places)[number]): Promise<void> => {
      const spot = await at(cave, point);
      await page.mouse.click(spot.x, spot.y);
      await expect(page.locator(".card-place")).toContainText(name);
      await expect(chosen).toContainText(name);
      await cave.mapReady();
    };
    const places = [
      [STOCKHOLM, "Στοκχόλμη"],
      [REYKJAVIK, "Reykjavík"],
    ] as const;

    expect(await sharpness()).toEqual([1, 1]);
    await choose(places[0]);
    // A sign takes the click at every density, and the choice stays through the next change.
    let last = 0;
    for (const ratio of ratios.slice(0, 3)) {
      await move(ratio);
      await expect.poll(sharpness, `stored pixels at a density of ${ratio}`).toEqual([ratio, ratio]);
      await expect(chosen).toContainText(places[last]![1]);
      last = 1 - last;
      await choose(places[last]!);
    }

    // The map is closed while the window moves, and the same globe comes back.
    await page.evaluate(() => (window.location.hash = "#/profiles"));
    await expect(page.getByTestId("map")).toHaveCount(0);
    await move(ratios[3]!);
    await page.evaluate(() => (window.location.hash = "#/map"));
    await cave.mapReady();
    expect(await sharpness()).toEqual([ratios[3], ratios[3]]);
    await expect(chosen).toContainText(places[last]![1]);
    expect(await contexts(page)).toEqual({ made: 1, alive: 1, maps: 1, canvases: 3 });
    expect(await cave.commands()).toEqual([]);
    expect(cave.problems).toEqual([]);
  } finally {
    await browser.close();
  }
});

test("the graphics memory goes back when the map stays closed", async ({ cave }) => {
  await cave.page.clock.install();
  await cave.open({ scene: "OFF" });
  // The files arrive in real time and the page waits in its own, so both have to go on.
  await expect(async () => {
    await cave.page.clock.runFor(500);
    await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe", { timeout: 500 });
  }).toPass();
  const canvas = await cave.page.evaluateHandle(() => [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].find((c) => c.getContext("webgl2"))!);
  const lost = (): Promise<boolean> => canvas.evaluate((c) => c.getContext("webgl2")!.isContextLost());
  await cave.page.evaluate(() => (window.location.hash = "#/profiles"));
  await expect(cave.page.getByTestId("map")).toHaveCount(0);
  await cave.page.clock.runFor(50_000);
  expect(await lost()).toBe(false);
  await cave.page.clock.runFor(15_000);
  await expect.poll(lost).toBe(true);
  await cave.page.evaluate(() => (window.location.hash = "#/map"));
  await expect(async () => {
    await cave.page.clock.runFor(500);
    await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe", { timeout: 500 });
  }).toPass();
});

test("losing the graphics card while it connects leaves the attempt and the choice alone", async ({ cave }) => {
  await cave.open({ scene: "CONNECTING", lang: "en" });
  await cave.mapReady();
  const now = (): Promise<unknown> =>
    cave.page.evaluate(async () => {
      const s = await window.caveDemo!.agent.call("core.snapshot", {});
      return { state: s.state, operation: s.operation?.operationId, profile: s.requestedProfileId, exit: s.requestedExitId, generation: s.generation };
    });
  const [before, words] = [await now(), await cave.panel.innerText()];
  await cave.page.evaluate(() => {
    const canvas = [...document.querySelectorAll<HTMLCanvasElement>('[data-testid="map"] canvas')].find((c) => c.getContext("webgl2"))!;
    canvas.getContext("webgl2")!.getExtension("WEBGL_lose_context")!.loseContext();
  });
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await expect(cave.search).toBeVisible();
  expect(await now()).toEqual(before);
  expect(await cave.panel.innerText()).toBe(words);
  expect(await cave.commands()).toEqual([]);
});

test("a damaged map file takes the map away and nothing else", async ({ cave }) => {
  await cave.page.route(/geo-(110|50)m/, async (route) => {
    const whole = await (await route.fetch()).body();
    await route.fulfill({ body: whole.subarray(0, 4000), contentType: "application/octet-stream" });
  });
  await cave.open({ scene: "EXIT_ACTIVE", lang: "en" });
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "none");
  await expect(cave.page.locator(".map__message")).toBeVisible();
  await expect(cave.status).toContainText("External exit active");
  await cave.pick("Στοκχόλμη");
  await expect(cave.panel).toHaveAttribute("data-kind", "change");
  expect(await cave.commands()).toEqual([]);
});

for (const count of [1, 25, 1000]) {
  test(`with ${count} exits the map and the list choose the same one, and the network stays as it is`, async ({ cave }) => {
    await cave.open({ exits: count, lang: "en" });
    await cave.mapReady();
    const exit = await cave.page.evaluate(async () => {
      const { index, agent } = window.caveDemo!;
      const all = (await agent.call("exits.list", {})).items;
      // Not the recommended one if there is a choice: the panel names that before anybody has chosen.
      const usable = all.filter((e) => e.enabled && index.place(e.locationId)?.point);
      const found = usable.find((e) => e.rank === null) ?? usable[0]!;
      return { label: found.label, point: [...index.place(found.locationId)!.point] as [number, number] };
    });
    await cave.pick(exit.label);
    await expect(cave.panel).toContainText(exit.label);
    const byList = await cave.panel.innerText();

    // Again without any choice, and this time by a click on the Earth.
    await cave.open({ exits: count, lang: "en" });
    await cave.mapReady();
    await cave.page.evaluate((p) => [...window.caveDemo!.maps][0]!.centre(p), exit.point);
    await cave.mapReady();
    const inGroup = cave.page.getByRole("dialog").getByRole("button", { name: exit.label });
    const found = inGroup.or(cave.panel.getByText("Selected exit"));
    // A sign that stands for a wide group brings the map closer, so a person clicks again.
    for (let clicks = 0; clicks < 6 && !(await found.isVisible()); clicks++) {
      const spot = await at(cave, exit.point);
      await cave.page.mouse.click(spot.x, spot.y);
      await cave.mapReady();
    }
    await expect(found).toBeVisible();
    if (await inGroup.isVisible()) await inGroup.click();
    await expect(cave.panel).toContainText(exit.label);
    expect(await cave.panel.innerText()).toBe(byList);
    expect(await cave.commands()).toEqual([]);
  });
}

test("a computer that says it has little memory starts with the flat map, and the person can still have the globe", async ({ cave }) => {
  const asked: string[] = [];
  cave.page.on("request", (request) => asked.push(request.url()));
  await cave.page.addInitScript(() => Object.defineProperty(navigator, "deviceMemory", { value: 2 }));
  await cave.open({ scene: "OFF", lang: "en" });
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  await cave.mapReady();
  expect(asked.filter((url) => /GlobeRenderer|relief/.test(url)), "nothing of the globe is loaded").toEqual([]);
  await cave.page.getByRole("button", { name: "Globe" }).click();
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe");
  // From here on it is the choice of the person.
  await cave.open({ scene: "OFF", lang: "en" });
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "globe");
});

test("a computer without 3D graphics gets the flat map and every place", async ({ cave }) => {
  await cave.page.addInitScript(() => {
    const real = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string, ...rest: unknown[]) {
      return kind.startsWith("webgl") ? null : (real as (...all: unknown[]) => unknown).call(this, kind, ...rest);
    } as typeof real;
  });
  await cave.open({ scene: "OFF", exits: 0, lang: "en" });
  await expect(cave.page.getByTestId("map")).toHaveAttribute("data-status", "flat");
  for (const [typed, place] of [["ελλαδα", "Greece"], ["Tuvalu", "Tuvalu"], ["Reykjavik", "Reykjavík"]] as const) {
    await cave.find(typed);
    await expect(cave.page.locator(".places [data-row]").first()).toContainText(place);
    await cave.search.press("Enter");
    await expect(cave.page.locator(".card-place__name")).toHaveText(place);
  }
  expect(await cave.commands()).toEqual([]);
  // The 3D library says once that it cannot start. Nothing else is wrong.
  expect(cave.problems).toEqual(["error: THREE.WebGLRenderer: Error creating WebGL context."]);
  cave.problems.length = 0;
});
