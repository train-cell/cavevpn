import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { afterEach, describe, expect, it, vi } from "vitest";
import { stepOf, stepped } from "../../src/shell/textSize";
import { TEXT_SIZES, languageOf, themeOf, type Look } from "../../src/state/ui";

const script = readFileSync(new URL("../../public/look.js", import.meta.url), "utf8");

/** What the small script in the head writes on the document, and what it asks the shell for. */
function firstLook(remembered: string | null | Error, system: { light?: boolean; contrast?: boolean; still?: boolean; languages?: string[] } = {}, size: string | null = null, asked?: unknown[]): { theme?: string; motion?: string; lang?: string } {
  const root: { dataset: Record<string, string>; lang?: string } = { dataset: { theme: "dark" } };
  const media: Record<string, boolean | undefined> = { "(prefers-color-scheme: light)": system.light, "(prefers-contrast: more)": system.contrast, "(prefers-reduced-motion: reduce)": system.still };
  const localStorage = {
    getItem(key: string) {
      if (remembered instanceof Error) throw remembered;
      return key === "cavevpn.look" ? remembered : key === "cavevpn.size" ? size : null;
    },
  };
  const shell = asked ? { __TAURI_INTERNALS__: { invoke: (...call: unknown[]) => (asked.push(call), Promise.resolve()) } } : {};
  runInNewContext(script, { ...shell, document: { documentElement: root }, localStorage, navigator: { languages: system.languages ?? ["en-US"] }, matchMedia: (query: string) => ({ matches: media[query] === true }) });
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
  it("has the size that was kept, only in the window of the app and only one that the app knows", () => {
    for (const size of [...TEXT_SIZES, 90, 300, "150", null, "{broken"]) {
      const asked: unknown[] = [];
      const text = typeof size === "string" ? size.startsWith("{") ? size : JSON.stringify(size) : String(size);
      // A size that cannot be read takes nothing from the rest of the look.
      expect(firstLook('{"theme":"light"}', {}, text, asked).theme).toBe("light");
      const known = typeof size === "number" && size !== 100 && (TEXT_SIZES as readonly number[]).includes(size);
      expect(asked, String(size)).toEqual(known ? [["plugin:webview|set_webview_zoom", { value: size / 100 }]] : []);
    }
    expect(firstLook(null, {}, "150")).toEqual({ theme: "dark", motion: "on", lang: "en" });
  });
  it("reads the languages of the system as the app does", () => {
    for (const languages of [["en-US"], ["fr", "el-GR"], ["EL"], ["de"], []]) {
      vi.stubGlobal("navigator", { languages });
      expect(firstLook(null, { languages }).lang, languages.join()).toBe(languageOf({ language: "system", theme: "system", reducedMotion: "system" }));
    }
  });
});

describe("the size of the text", () => {
  it("goes through all of its steps and stops at both ends", () => {
    for (const [i, size] of TEXT_SIZES.entries()) {
      expect(stepped(size, "larger")).toBe(TEXT_SIZES[Math.min(i + 1, TEXT_SIZES.length - 1)]);
      expect(stepped(size, "smaller")).toBe(TEXT_SIZES[Math.max(i - 1, 0)]);
      expect(stepped(size, "normal")).toBe(100);
    }
  });
  it("knows the keys that every browser uses, on every keyboard, and leaves the others alone", () => {
    const pressed = (key: string, more: Partial<KeyboardEvent> = {}) => stepOf({ key, code: "", ctrlKey: true, metaKey: false, altKey: false, ...more });
    expect(["+", "=", "-", "_", "0"].map((key) => pressed(key))).toEqual(["larger", "larger", "smaller", "smaller", "normal"]);
    expect(pressed("+", { ctrlKey: false, metaKey: true })).toBe("larger");
    // A French keyboard gives a zero only with Shift.
    expect(pressed("à", { code: "Digit0" })).toBe("normal");
    expect(["1", "k", ",", "o"].map((key) => pressed(key))).toEqual([null, null, null, null]);
    expect(pressed("+", { ctrlKey: false })).toBeNull();
    expect(pressed("0", { altKey: true })).toBeNull();
  });
});
