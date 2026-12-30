import { describe, expect, it } from "vitest";
import { DEMO_START } from "../../src/demo/clock";
import { demoBinding, demoExits, manyExits } from "../../src/demo/data";
import { buildSections, rowTarget, troubleOf, type SectionInput } from "../../src/places/sections";
import { fullIndex } from "./helpers";

const index = fullIndex();
const list = (more: Partial<SectionInput> = {}) => {
  const exits = more.exits ?? demoExits();
  index.setExits(exits);
  return buildSections({ exits, index, lang: "el", tab: "all", needs: [], query: "", opened: new Map(), homeLocationId: "city-gr-athens", gateway: null, recents: [], now: DEMO_START, ...more });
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
    // It was asked and gave no answer.
    expect(shown).not.toContain("exit-new");
    expect(sections.some((s) => s.id === "countries")).toBe(false);
  });
  describe("asked for what an exit can do", () => {
    const exitsOf = (more: Partial<SectionInput>): string[] => [...new Set(list(more).flatMap((s) => s.rows.filter((r) => r.kind === "exit").map(rowTarget)))].sort();
    it("keeps the exits that have all of it", () => {
      const all = exitsOf({});
      expect(exitsOf({ needs: ["ipv6"] })).toEqual(all.filter((id) => id !== "exit-sto"));
      expect(exitsOf({ needs: ["dns"] })).toEqual(all.filter((id) => id !== "exit-nyc-2"));
      // An address that was only seen, or never confirmed, is no confirmed one.
      expect(exitsOf({ needs: ["address"] })).toEqual(["exit-ams", "exit-fra", "exit-sto", "exit-syd"]);
      expect(exitsOf({ needs: ["ipv6", "address"], tab: "available" })).toEqual(["exit-ams", "exit-fra"]);
    });
    it("shows nothing that cannot have it: no country without an exit, no gateway and no region", () => {
      const gateway = demoBinding("active");
      expect(list({ needs: ["ipv6"], gateway }).map((s) => s.id)).toEqual(["recommended", "favorites", "available"]);
      expect(list({ needs: ["ipv6"], gateway, tab: "available" }).some((s) => s.id === "home")).toBe(false);
      expect(list({ needs: ["ipv6"], query: "σουηδια" })).toEqual([]);
      expect(targets(list({ needs: ["address"], query: "σουηδια" }), "results")).toEqual(["exit-sto"]);
    });
  });
  it("knows why an exit cannot be used, and takes no missing answer for a refusal", () => {
    const [one] = demoExits();
    const past = "2026-01-01T00:00:00Z";
    expect(troubleOf(one!, DEMO_START)).toBeNull();
    expect(troubleOf({ ...one!, health: "unknown", validUntil: null }, DEMO_START)).toBeNull();
    expect(troubleOf({ ...one!, health: "down" }, DEMO_START)).toBe("silent");
    expect(troubleOf({ ...one!, health: "down", validUntil: past }, DEMO_START)).toBe("expired");
    expect(troubleOf({ ...one!, health: "down", validUntil: past, enabled: false }, DEMO_START)).toBe("off");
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
  describe("the gateway at home", () => {
    const gateway = demoBinding("active");
    const where = (more: Partial<SectionInput>): string[] => list(more).flatMap((s) => s.rows.filter((row) => row.kind === "gateway").map(() => s.id));
    it("stands once, under home, also when it is all there is", () => {
      for (const exits of [[], demoExits()]) expect(where({ exits, gateway })).toEqual(["home"]);
      expect(where({ gateway: null })).toEqual([]);
    });
    it("is not among what is available before the gateway has approved this computer", () => {
      expect(where({ tab: "available", gateway })).toEqual(["home"]);
      for (const status of ["pending", "revoked", "expired"] as const) {
        expect(where({ gateway: demoBinding(status) })).toEqual(["home"]);
        expect(where({ tab: "available", gateway: demoBinding(status) })).toEqual([]);
      }
      expect(where({ tab: "favorites", gateway })).toEqual([]);
    });
    it("is found by its name and by what it is, in both languages", () => {
      for (const query of ["σπίτι", "ΣΠΙΤΙ", "πύλη", "gateway"]) expect(where({ query, gateway }), query).toEqual(["results"]);
      for (const query of ["ιαπωνία", "!"]) expect(where({ query, gateway }), query).toEqual([]);
      expect(list({ query: "gateway", gateway })[0]).toMatchObject({ count: 1 });
    });
  });
  it("gives an empty list, not an invented exit, when nothing fits", () => {
    expect(list({ tab: "favorites", exits: demoExits().map((e) => ({ ...e, favorite: false })) })).toEqual([]);
    expect(list({ query: "zzzzzz" })).toEqual([]);
    expect(list({ query: "Πορτογαλία", tab: "available" })).toEqual([]);
  });
});
