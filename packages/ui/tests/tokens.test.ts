import fs from "node:fs";
import { describe, expect, it } from "vitest";
import { contrastRatio } from "../src/contrast";
import { MAP_PALETTE, PALETTE, tokensCss, type Palette, type ThemeName } from "../src/tokens";

const themes = Object.keys(PALETTE) as ThemeName[];
const grounds = ["canvas", "rail", "list", "surface", "raised", "hover", "selected"] as const satisfies (keyof Palette)[];

describe.each(themes)("%s theme", (name) => {
  const p = PALETTE[name];
  it("keeps text at 4.5:1 or more on every background", () => {
    for (const ground of grounds) for (const ink of ["text", "text2", "accent", "ok", "wait", "bad"] as const) expect(contrastRatio(p[ink], p[ground]), `${ink} on ${ground}`).toBeGreaterThanOrEqual(4.5);
    for (const ground of ["okSoft", "waitSoft", "badSoft"] as const) for (const ink of ["text", "text2"] as const) expect(contrastRatio(p[ink], p[ground]), `${ink} on ${ground}`).toBeGreaterThanOrEqual(4.5);
    for (const tone of ["ok", "wait", "bad"] as const) expect(contrastRatio(p[tone], p[`${tone}Soft`]), tone).toBeGreaterThanOrEqual(4.5);
    for (const ground of ["accent", "accentHover", "accentPressed"] as const) expect(contrastRatio(p.onAccent, p[ground]), ground).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(p.canvas, p.text), "tooltip").toBeGreaterThanOrEqual(4.5);
  });
  it("keeps controls, focus and chart lines at 3:1 or more", () => {
    for (const ground of grounds) for (const ink of ["control", "focus", "rx", "tx"] as const) expect(contrastRatio(p[ink], p[ground]), `${ink} on ${ground}`).toBeGreaterThanOrEqual(3);
  });
  it("keeps the map readable", () => {
    const m = MAP_PALETTE[name];
    expect(contrastRatio(m.label, m.labelHalo)).toBeGreaterThanOrEqual(7);
    expect(contrastRatio(m.coast, m.sea)).toBeGreaterThanOrEqual(3);
  });
});

it("has the stylesheet that the tokens produce", () => {
  expect(fs.readFileSync(new URL("../src/styles/tokens.css", import.meta.url), "utf8")).toBe(tokensCss());
});
