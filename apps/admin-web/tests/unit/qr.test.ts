import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { alignment, correction, formatBits, qr, versionBits } from "../../src/api/qr";

const hex = (text: string): number[] => text.split(" ").map((b) => parseInt(b, 16));
const picture = (text: string): string[] => qr(text).map((row) => row.map((dark) => (dark ? "#" : ".")).join(""));

describe("QR codes", () => {
  // ISO/IEC 18004, Annex I: "01234567" as version 1-M.
  it("computes the correction of the example in the standard", () =>
    expect(correction(hex("10 20 0c 56 61 80 ec 11 ec 11 ec 11 ec 11 ec 11"), 10)).toEqual(hex("a5 24 d4 c1 ed 36 c7 87 2c 55")));

  // ISO/IEC 18004, Annexes C and D, and table E.1.
  it("writes about itself what the standard writes", () => {
    expect(formatBits(5).toString(2).padStart(15, "0")).toBe("100000011001110");
    expect(formatBits(2).toString(2).padStart(15, "0")).toBe("101111001111100");
    expect(versionBits(7).toString(2).padStart(18, "0")).toBe("000111110010010100");
    expect([1, 2, 7, 14, 15, 16, 20].map(alignment)).toEqual([[], [6, 18], [6, 22, 38], [6, 26, 46, 66], [6, 26, 48, 70], [6, 26, 50, 74], [6, 34, 62, 90]]);
  });

  // Both pictures were read back by a reader that is not ours, together with
  // 111 others that covered all twenty versions.
  it("draws the pictures that another program could read", () => {
    expect(picture("cave")).toEqual([
      "#######..#..#.#######",
      "#.....#.#.....#.....#",
      "#.###.#...#...#.###.#",
      "#.###.#...##..#.###.#",
      "#.###.#.#####.#.###.#",
      "#.....#..###..#.....#",
      "#######.#.#.#.#######",
      ".........#...........",
      "#.#.#.#.....#...#..#.",
      "..###...#..#.#.#.#.##",
      "..#...#..#.#.###.####",
      "###..#.##.####.##...#",
      ".#..#.###.##.###.#..#",
      "........#.....#....##",
      "#######...#.#...#..##",
      "#.....#.......#....#.",
      "#.###.#.#.#.#.#.#..##",
      "#.###.#..#.#.#.#...#.",
      "#.###.#.####.###.##.#",
      "#.....#...####.###.#.",
      "#######.#.##.###..###",
    ]);
    const long = picture("Cave VPN ".repeat(14));
    expect(long).toHaveLength(49);
    expect(createHash("sha256").update(long.join("\n")).digest("hex")).toBe("59a3d68223fbc014aed53c45d86b593bb9a1ff9d68f496ac74f16e841d7e4b2f");
  });

  it("says when a text does not fit, instead of losing its end", () => {
    expect(qr("x".repeat(666))).toHaveLength(97);
    expect(() => qr("x".repeat(667))).toThrow(RangeError);
    expect(() => qr("ά".repeat(334))).toThrow(RangeError);
  });
});
