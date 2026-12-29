import type { Lang } from "@cavevpn/ui";
import { createStore, type Store } from "./store";

export type Theme = "system" | "light" | "dark" | "high-contrast";
export interface Look {
  lang: Lang;
  theme: Theme;
}

const KEY = "cave-panel-look";
const THEMES: readonly string[] = ["system", "light", "dark", "high-contrast"];

function stored(): Partial<Look> {
  try {
    const v = JSON.parse(localStorage.getItem(KEY) ?? "{}") as Partial<Look>;
    return { ...(v.lang === "el" || v.lang === "en" ? { lang: v.lang } : {}), ...(v.theme && THEMES.includes(v.theme) ? { theme: v.theme } : {}) };
  } catch {
    return {};
  }
}

/** Language and colours. The only things this panel keeps in the browser. */
export function startLook(): Store<Look> {
  const store = createStore<Look>({ lang: navigator.language.toLowerCase().startsWith("el") ? "el" : "en", theme: "system", ...stored() });
  const dark = matchMedia("(prefers-color-scheme: dark)");
  const contrast = matchMedia("(prefers-contrast: more)");
  const still = matchMedia("(prefers-reduced-motion: reduce)");
  const paint = (): void => {
    const { lang, theme } = store.get();
    const root = document.documentElement;
    root.lang = lang;
    root.dataset["theme"] = theme !== "system" ? theme : contrast.matches ? "high-contrast" : dark.matches ? "dark" : "light";
    root.dataset["motion"] = still.matches ? "off" : "on";
  };
  for (const query of [dark, contrast, still]) query.addEventListener("change", paint);
  store.subscribe(() => {
    paint();
    try {
      localStorage.setItem(KEY, JSON.stringify(store.get()));
    } catch {
      // Private windows may refuse. The choice then lasts until the page closes.
    }
  });
  paint();
  return store;
}
