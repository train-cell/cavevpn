import { PALETTE, type ThemeName } from "./tokens";
import type { Lang } from "./i18n/translate";

/** Names that the gateway admin page used before the token file existed. */
export const PALETTES = Object.fromEntries(
  Object.entries(PALETTE).map(([name, p]) => [
    name,
    {
      canvas: p.canvas, rail: p.rail, list: p.list, surface: p.surface, surfaceElevated: p.raised, border: p.line, text: p.text, textSecondary: p.text2,
      primary: p.accent, primaryText: p.onAccent, selected: p.accent, verified: p.ok, warning: p.wait, danger: p.bad, focusRing: p.focus,
    },
  ]),
) as Record<ThemeName, Record<"canvas" | "rail" | "list" | "surface" | "surfaceElevated" | "border" | "text" | "textSecondary" | "primary" | "primaryText" | "selected" | "verified" | "warning" | "danger" | "focusRing", string>>;

const WORDS: Record<Lang, Record<string, string>> = {
  el: { "app.name": "Cave VPN", "cta.cancel": "Ακύρωση", "nav.devices": "Συσκευές" },
  en: { "app.name": "Cave VPN", "cta.cancel": "Cancel", "nav.devices": "Devices" },
};

export const t = (lang: Lang, key: string): string => WORDS[lang][key] ?? WORDS.en[key] ?? "";
