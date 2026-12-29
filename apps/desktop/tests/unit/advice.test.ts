import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { EXIT_SENTENCES, STATE_SENTENCES, rulesOf } from "../../src/demo/advice";
import { DEMO_START } from "../../src/demo/clock";
import { SCENES, demoExits, demoProfiles } from "../../src/demo/data";
import { withNames } from "../../src/state/advice";

const exits = demoExits();
const ids = ["exit-fra", "exit-ams"];
const shown = (text: string, exitIds = ids): string => withNames(text, exitIds, exits, "gone").map((p) => p.text + (p.name === undefined ? "" : `[${p.name}]`)).join("");

describe("names behind the numbers of a text", () => {
  it("are put there in both languages and every form of the word", () => {
    expect(shown("Exit 1 and exit 2.")).toBe("Exit 1[Φρανκφούρτη 1] and exit 2[Άμστερνταμ].");
    expect(shown("Η έξοδος 1, της εξόδου 2, την ΕΞΟΔΟ 1.")).toBe("Η έξοδος 1[Φρανκφούρτη 1], της εξόδου 2[Άμστερνταμ], την ΕΞΟΔΟ 1[Φρανκφούρτη 1].");
  });
  it("stay away from other numbers and other words", () => {
    for (const text of ["41 ms", "Exit 0", "Exit 3", "Exit 12", "Exit 100", "brexit 1", "διέξοδος 1", ""]) expect(shown(text), text).toBe(text);
  });
  it("say when an exit is gone", () => {
    expect(shown("Exit 1", ["exit-old"])).toBe("Exit 1[gone]");
  });
  it("lose nothing of the text", () => {
    const text = "Exit 1\n  <b>exit 2</b>  ";
    expect(withNames(text, ids, exits, "").map((p) => p.text).join("")).toBe(text);
  });
});

describe("the advice of the demo", () => {
  const go = (file: string): string => readFileSync(new URL(`../../../../internal/${file}`, import.meta.url), "utf8");
  it("uses the sentences of the service", () => {
    const explain = go("explain/explain.go");
    for (const [state, [el, en]] of Object.entries(STATE_SENTENCES)) expect(explain, state).toMatch(new RegExp(`"${state}":\\s+\\{"${el}", "${en}"\\}`));
    const rules = go("advice/rules.go");
    for (const both of Object.values(EXIT_SENTENCES)) for (const text of both) expect(rules).toContain(`"${text}"`);
  });
  it("compares only what the profile accepts, and names no exit", () => {
    const profile = demoProfiles().find((p) => p.profileId === "prof-exit")!;
    const { rules, exitIds } = rulesOf({ topic: "exits", language: "en" }, SCENES.OFF(), exits, profile, DEMO_START);
    expect(exitIds.slice(0, 2)).toEqual(ids);
    expect(exitIds).not.toContain("exit-syd");
    for (const exit of exits) expect(rules).not.toContain(exit.label);
  });
});
