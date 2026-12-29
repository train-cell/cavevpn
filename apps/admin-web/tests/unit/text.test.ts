import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { formats, pick } from "../../src/text/text";

const src = new URL("../../src/", import.meta.url);
const files = (readdirSync(src, { recursive: true }) as string[]).filter((f) => /\.tsx?$/.test(f) && !f.endsWith("types.ts"));
const literal = String.raw`"((?:[^"\\]|\\.)*)"`;
const pairs = files.flatMap((file) =>
  [...readFileSync(new URL(file, src), "utf8").matchAll(new RegExp(String.raw`\[\s*${literal},\s*${literal},?\s*\]`, "g"))].map((m) => ({ file, el: m[1]!, en: m[2]! })).filter((p) => /[Α-Ωα-ωάέήίόύώ]/.test(p.el + p.en)),
);
const holes = (s: string): string[] => [...new Set([...s.matchAll(/\{(\w+)[|}]/g)].map((m) => m[1]!))].sort();

describe("texts", () => {
  it("are found", () => expect(pairs.length).toBeGreaterThan(300));

  it.each(["—", "–", "!", "…", ";;"])("never use %s", (sign) => {
    expect(pairs.filter((p) => p.el.includes(sign) || p.en.includes(sign))).toEqual([]);
  });

  it("name the same values in both languages", () => {
    expect(pairs.filter((p) => holes(p.el).join() !== holes(p.en).join())).toEqual([]);
  });

  it("choose the right form of a number", () => {
    const pair = ["{n} {n|συσκευή|συσκευές}", "{n} {n|device|devices}"] as const;
    expect([pick(pair, "el", { n: 1 }), pick(pair, "el", { n: 3 }), pick(pair, "en", { n: 1 }), pick(pair, "en", { n: 0 })]).toEqual(["1 συσκευή", "3 συσκευές", "1 device", "0 devices"]);
  });
});

describe("numbers", () => {
  it("are short and in the reader's language", () => {
    expect(formats("en").bytes(0)).toBe("0 B");
    expect(formats("en").bytes(1_540_000)).toBe("1.5 MB");
    expect(formats("el").bytes(1_540_000)).toBe("1,5 MB");
    expect(formats("en").away(0, 61_000)).toBe("1 minute ago");
  });
});
