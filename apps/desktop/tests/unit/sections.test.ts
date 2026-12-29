import { describe, expect, it } from "vitest";
import { DEMO_START } from "../../src/demo/clock";
import { demoExits, manyExits } from "../../src/demo/data";
import { buildSections, rowTarget, type SectionInput } from "../../src/places/sections";
import { fullIndex } from "./helpers";

const index = fullIndex();
const list = (more: Partial<SectionInput> = {}) => {
  const exits = more.exits ?? demoExits();
  index.setExits(exits);
  return buildSections({ exits, index, lang: "el", tab: "all", query: "", opened: new Map(), homeLocationId: "city-gr-athens", recents: [], now: DEMO_START, ...more });
};
const targets = (sections: ReturnType<typeof list>, id: string): string[] => sections.find((s) => s.id === id)?.rows.map(rowTarget) ?? [];

describe("the list of places", () => {
  it("has the groups in their order", () => {
    expect(list().map((s) => s.id)).toEqual(["recommended", "home", "favorites", "available", "countries"]);
  });
  it("names every country exactly once, with or without an exit", () => {
    const sections = list({ opened: new Map() });
    const countries = sections.flatMap((s) => (s.id === "available" || s.id === "countries" ? s.rows.filter((r) => r.kind === "country").map(rowTarget) : []));
    expect(new Set(countries).size).toBe(countries.length);
    expect(countries).toHaveLength(index.countries("el").length);
  });
  it("never recommends on its own", () => {
    expect(targets(list({ exits: demoExits().map((e) => ({ ...e, rank: null })) }), "recommended")).toEqual([]);
  });
  it("shows only usable exits under available", () => {
    const sections = list({ tab: "available", exits: [...demoExits(), { ...demoExits()[1]!, exitId: "exit-old", validUntil: "2026-01-01T00:00:00Z" }] });
    const shown = sections.flatMap((s) => s.rows.filter((r) => r.kind === "exit").map(rowTarget));
    expect(shown).not.toContain("exit-syd");
    expect(shown).not.toContain("exit-old");
    expect(sections.some((s) => s.id === "countries")).toBe(false);
  });
  it("finds a country in Greek and English, with and without accents", () => {
    for (const query of ["Ιαπωνία", "ιαπωνια", "ΙΑΠΩΝ", "japan", "Japan"]) expect(targets(list({ query }), "results").slice(0, 2)).toEqual(["country-jp", "exit-tyo"]);
  });
  it("keeps its order when latency changes", () => {
    const exits = manyExits(300, index.countries("en"));
    const before = list({ exits, query: "server" }).flatMap((s) => s.rows.map(rowTarget));
    const after = list({ exits: [...exits].reverse().map((e) => ({ ...e, rttMs: 5 })), query: "server" }).flatMap((s) => s.rows.map(rowTarget));
    expect(after).toEqual(before);
  });
  it("counts what the search found and not what it could show", () => {
    const [results] = list({ exits: manyExits(1000, index.countries("en")), query: "server" });
    expect(results!.count).toBe(1000);
    expect(results!.rows.length).toBeLessThanOrEqual(300);
  });
  it("puts exits without a place in a group of their own", () => {
    expect(targets(list({ exits: [{ ...demoExits()[1]!, locationId: null }] }), "unplaced")).toEqual(["exit-ams"]);
  });
  it("shows the gateway at home once, under home, also when it is all there is", () => {
    const gateway = demoExits().filter((e) => e.kind === "home-gateway");
    for (const exits of [gateway, demoExits()]) {
      const rows = list({ exits }).flatMap((s) => s.rows.map((row) => [s.id, rowTarget(row)]));
      expect(rows.filter(([, id]) => id === gateway[0]!.exitId)).toEqual([["home", gateway[0]!.exitId]]);
    }
  });
  it("gives an empty list, not an invented exit, when nothing fits", () => {
    expect(list({ tab: "favorites", exits: demoExits().map((e) => ({ ...e, favorite: false })) })).toEqual([]);
    expect(list({ query: "zzzzzz" })).toEqual([]);
    expect(list({ query: "Πορτογαλία", tab: "available" })).toEqual([]);
  });
});
