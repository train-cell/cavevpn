import type { Cave } from "../../apps/desktop/e2e/harness";

/** The home is in Madrid and the exit in use on the other side of the Earth. */
export async function antipodes(cave: Cave): Promise<void> {
  await cave.page.evaluate(async () => {
    const { agent } = window.caveDemo!;
    agent["emit"]("preferences.changed", await agent.call("preferences.patch", { homeLocationId: "city-es-madrid" }));
    agent.setExits((all) => all.map((e) => (e.exitId === "exit-fra" ? { ...e, label: "Wellington", locationId: "city-nz-wellington" } : e)));
  });
  await cave.mapReady();
}

/** Six exits in cities with less than 80 km from each one to the next. */
export async function closeCities(cave: Cave): Promise<void> {
  await cave.page.evaluate(() => {
    const cities = { Amsterdam: "nl-amsterdam", Rotterdam: "nl-rotterdam", "The Hague": "nl-the-hague", Utrecht: "nl-utrecht", Antwerp: "be-antwerp", Brussels: "be-brussels" };
    window.caveDemo!.agent.setExits((all) => Object.entries(cities).map(([label, id]) => ({ ...all[0]!, exitId: `exit-${id}`, label, locationId: `city-${id}` })));
  });
  await cave.mapReady();
}
