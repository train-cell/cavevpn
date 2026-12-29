import { describe, expect, it } from "vitest";
import { demoExits } from "../../src/demo/data";
import { tellApart } from "../../src/state/names";

const named = (names: Record<string, string>) => Object.entries(names).map(([exitId, label]) => ({ ...demoExits()[0]!, exitId, label }));
const labels = (names: Record<string, string>): string[] => tellApart(named(names)).map((exit) => exit.label);

describe("names of exits", () => {
  it("stay as they are while each one is different", () => {
    const exits = demoExits();
    expect(tellApart(exits)).toEqual(exits);
  });
  it("that are equal get the end of their own ID", () => {
    expect(labels({ exit_9k2p7f3a: "Tokyo", exit_1b8c44d0: " Tokyo", exit_5: "Oslo" })).toEqual(["Tokyo (7f3a)", "Tokyo (44d0)", "Oslo"]);
  });
  it("get as much of the ID as it takes", () => {
    expect(labels({ exit_1aaaa: "Tokyo", exit_2aaaa: "Tokyo" })).toEqual(["Tokyo (1aaaa)", "Tokyo (2aaaa)"]);
  });
  it("that only look equal because of how accents are stored count as equal", () => {
    expect(labels({ exit_1111: "Αθήνα", exit_2222: "Αθη\u0301να" })[1]).toBe("Αθήνα (2222)");
  });
});
