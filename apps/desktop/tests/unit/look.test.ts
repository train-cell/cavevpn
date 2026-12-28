import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { afterEach, describe, expect, it, vi } from "vitest";
import { languageOf, themeOf, type Look } from "../../src/state/ui";

const script = readFileSync(new URL("../../public/look.js", import.meta.url), "utf8");

/** What the small script in the head writes on the document. */
function firstLook(remembered: string | null | Error, system: { light?: boolean; contrast?: boolean; still?: boolean; languages?: string[] } = {}): { theme?: string; motion?: string; lang?: string } {
  const root: { dataset: Record<string, string>; lang?: string } = { dataset: { theme: "dark" } };
  const media: Record<string, boolean | undefined> = { "(prefers-color-scheme: light)": system.light, "(prefers-contrast: more)": system.contrast, "(prefers-reduced-motion: reduce)": system.still };
  const localStorage = {
    getItem(key: string) {
      if (remembered instanceof Error) throw remembered;
      return key === "cavevpn.look" ? remembered : null;
    },
  };
  runInNewContext(script, { document: { documentElement: root }, localStorage, navigator: { languages: system.languages ?? ["en-US"] }, matchMedia: (query: string) => ({ matches: media[query] === true }) });
  return { theme: root.dataset["theme"], motion: root.dataset["motion"], lang: root.lang };
}

afterEach(() => vi.unstubAllGlobals());

describe("the look of the first picture", () => {
  it("is the one that the app chooses a moment later, in every combination", () => {
    for (const theme of ["system", "dark", "light", "high-contrast"] as const)
      for (const reducedMotion of ["system", "on", "off"] as const)
        for (const language of ["system", "el", "en"] as const)
          for (const bits of [0, 1, 2, 3, 4, 5, 6, 7]) {
            const look: Look = { theme, reducedMotion, language };
            const system = { light: (bits & 1) > 0, contrast: (bits & 2) > 0, still: (bits & 4) > 0 };
            const still = reducedMotion === "on" || (reducedMotion === "system" && system.still);
            expect(firstLook(JSON.stringify(look), { ...system, languages: ["fr", "el-GR"] }), JSON.stringify([look, system])).toEqual({ theme: themeOf(look, system), motion: still ? "off" : "on", lang: language === "system" ? "el" : language });
          }
  });
  it("follows the system when nothing is remembered, when it cannot be read, and when storage is closed", () => {
    for (const memory of [null, "{broken", "null", new Error("closed")]) {
      expect(firstLook(memory, { light: true })).toEqual({ theme: "light", motion: "on", lang: "en" });
      expect(firstLook(memory)).toEqual({ theme: "dark", motion: "on", lang: "en" });
    }
  });
  it("reads the languages of the system as the app does", () => {
    for (const languages of [["en-US"], ["fr", "el-GR"], ["EL"], ["de"], []]) {
      vi.stubGlobal("navigator", { languages });
      expect(firstLook(null, { languages }).lang, languages.join()).toBe(languageOf({ language: "system", theme: "system", reducedMotion: "system" }));
    }
  });
});
