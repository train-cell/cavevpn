import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { MAP_PALETTE, PALETTE, contrastRatio } from "@cavevpn/ui";
import { nameColour } from "../../src/atlas/NameLayer";

const root = fileURLToPath(new URL("../../../../", import.meta.url));
const files = (dir: string, types: RegExp): string[] =>
  readdirSync(`${root}${dir}`, { recursive: true, encoding: "utf8" })
    .filter((name) => types.test(name))
    .map((name) => `${dir}/${name}`);
const read = (path: string): string => readFileSync(root + path, "utf8");

describe("the styles", () => {
  it("use only tokens that exist", () => {
    const defined = new Set([...read("packages/ui/src/styles/tokens.css").matchAll(/^\s*(--cv-[\w-]+):/gm)].map((m) => m[1]));
    const missing = [...files("apps/desktop/src", /\.(css|tsx?)$/), ...files("packages/ui/src", /\.(css|tsx?)$/)].flatMap((path) =>
      [...read(path).matchAll(/var\((--cv-[\w-]+)/g)].filter((m) => !defined.has(m[1])).map((m) => `${path}: ${m[1]}`),
    );
    expect(missing).toEqual([]);
  });
  it("keep the marks and the outlines on the map readable", () => {
    for (const theme of ["dark", "light", "high-contrast"] as const) {
      const map = MAP_PALETTE[theme];
      const ui = PALETTE[theme];
      expect(contrastRatio(ui.ok, map.sea), `${theme} active route`).toBeGreaterThanOrEqual(3);
      expect(contrastRatio(ui.accent, map.sea), `${theme} preview route`).toBeGreaterThanOrEqual(3);
      expect(contrastRatio(ui.text, map.sea), `${theme} names`).toBeGreaterThanOrEqual(4.5);
      // The names on the ground have an outline of their own, which also holds on a bright country.
      expect(contrastRatio(nameColour(map), map.labelHalo), `${theme} names on the ground`).toBeGreaterThanOrEqual(7);
      for (const ground of [map.sea, map.land]) expect(contrastRatio(nameColour(map), ground), `${theme} names on the ground`).toBeGreaterThanOrEqual(4.5);
    }
  });
});

describe("the texts", () => {
  const sources = files("apps/desktop/src", /\.tsx?$/).filter((path) => !path.includes("/demo/"));
  // A line of a text table: key: ["Greek", "English"].
  const lines = sources.flatMap((path) => [...read(path).matchAll(/^\s+(?:"[^"]+"|\w[\w-]*): \[(["`])(.*?)\1, (["`])(.*?)\3\],?(?:\s|$)/gm)].map((m) => ({ path, el: m[2]!, en: m[4]! })));
  it("exist in both languages", () => {
    expect(lines.length).toBeGreaterThan(500);
    expect(lines.filter((l) => !l.el.trim() || !l.en.trim())).toEqual([]);
  });
  it("do not mix Greek into English", () => {
    expect(lines.filter((l) => /\p{Script=Greek}/u.test(l.en) && l.en !== "Ελληνικά")).toEqual([]);
  });
  it("use the same placeholders in both", () => {
    const names = (text: string): string => [...new Set([...text.matchAll(/\{(\w+)/g)].map((m) => m[1]))].sort().join();
    expect(lines.filter((l) => names(l.el) !== names(l.en))).toEqual([]);
  });
  it("are calm: no long dashes and no exclamation marks", () => {
    expect(lines.filter((l) => /[—!]/.test(l.el + l.en))).toEqual([]);
  });
});

describe("the source", () => {
  it("asks nothing from the Internet", () => {
    const found = [...files("apps/desktop/src", /\.(tsx?|css)$/), ...files("packages/ui/src", /\.(tsx?|css)$/), ...files("packages/atlas/src", /\.ts$/)]
      .filter((path) => !path.includes("/demo/"))
      .flatMap((path) => [...read(path).matchAll(/(?:fetch|import|url|src=|href=)\(?["'`]https?:[^"'`]*/g)].map((m) => `${path}: ${m[0]}`));
    expect(found).toEqual([]);
  });
  it("never puts a password or a key in storage", () => {
    const found = files("apps/desktop/src", /\.tsx?$/).flatMap((path) => [...read(path).matchAll(/keep\([^)]*(?:password|secret|privateKey|publicKey)[^)]*\)/gi)].map((m) => `${path}: ${m[0]}`));
    expect(found).toEqual([]);
  });
});
