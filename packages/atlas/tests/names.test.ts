import fs from "node:fs";
import { describe, expect, it } from "vitest";
import { GeoIndex, parseCities, parseCountries } from "../src/index";

const file = (name: string): string => fs.readFileSync(new URL(`../pack/${name}`, import.meta.url), "utf8");
const countries = parseCountries(file("countries.txt"));
const cities = parseCities(file("cities.txt"));
const index = new GeoIndex(countries);

/** Pixels for one degree of a whole Earth in a window of ordinary size. */
const FAR = 5;

describe("the names on the map", () => {
  it("begin with the countries, before the cities have loaded", () => {
    const names = index.names("el");
    expect(names).toHaveLength(countries.places.length);
    index.addCities(cities);
    expect(index.names("el")).toHaveLength(countries.places.length + cities.places.length);
    expect(index.names("el"), "made once").toBe(index.names("el"));
  });

  it.each(["el", "en"] as const)("are few from far away, and those of the largest countries (%s)", (lang) => {
    const far = index.names(lang).filter((name) => name.from <= FAR);
    expect(far.length).toBeGreaterThan(8);
    expect(far.length).toBeLessThan(25);
    expect(far.every((name) => name.kind === "country")).toBe(true);
    const words = far.map((name) => name.text);
    for (const id of ["country-ru", "country-ca", "country-br", "country-au"]) expect(words).toContain(index.place(id)![lang]);
  });

  it("come one after the other as the map gets closer, and all of them in the end", () => {
    const names = index.names("en");
    let before = 0;
    for (const scale of [5, 10, 15, 20, 30, 40, 60]) {
      const now = names.filter((name) => name.from <= scale).length;
      expect(now, `at ${scale}`).toBeGreaterThan(before);
      before = now;
    }
    expect(before).toBe(names.length);
  });

  it("put a country before its cities, and a capital before a state inside of it", () => {
    const names = index.names("en").map((name) => name.text);
    expect(names.indexOf("Belgium")).toBeLessThan(names.indexOf("Brussels"));
    expect(names.indexOf("Rome")).toBeLessThan(names.indexOf("Vatican City"));
  });
});
