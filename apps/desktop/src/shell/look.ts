import { useEffect, useLayoutEffect, useSyncExternalStore } from "react";
import type { ThemeName } from "@cavevpn/ui";
import { useAgent, useApp, useLang, useUi } from "../app";
import { themeOf, type Look } from "../state/ui";

const query = (text: string): { list: MediaQueryList; subscribe: (run: () => void) => () => void } => {
  const list = window.matchMedia(text);
  return {
    list,
    subscribe(run) {
      list.addEventListener("change", run);
      return () => list.removeEventListener("change", run);
    },
  };
};
const light = query("(prefers-color-scheme: light)");
const contrast = query("(prefers-contrast: more)");
const calm = query("(prefers-reduced-motion: reduce)");
const useMedia = (media: typeof light): boolean => useSyncExternalStore(media.subscribe, () => media.list.matches);

export function useWidth(): number {
  return useSyncExternalStore(
    (run) => {
      window.addEventListener("resize", run);
      return () => window.removeEventListener("resize", run);
    },
    () => window.innerWidth,
  );
}

const useLook = (): Look => {
  const saved = useAgent((s) => {
    const p = s.service.data?.preferences;
    return p ? { language: p.language, theme: p.theme, reducedMotion: p.reducedMotion } : null;
  });
  const own = useUi((s) => s.look);
  return saved ?? own;
};

export function useTheme(): ThemeName {
  const look = useLook();
  return themeOf(look, { light: useMedia(light), contrast: useMedia(contrast) });
}

/** True when things should not move. */
export function useStill(): boolean {
  const { reducedMotion } = useLook();
  const system = useMedia(calm);
  return reducedMotion === "on" || (reducedMotion === "system" && system);
}

/** Writes language, theme and motion on the document, and remembers them for the next start. */
export function useDocumentLook(): void {
  const app = useApp();
  const look = useLook();
  const theme = useTheme();
  const still = useStill();
  const lang = useLang();
  // Before the picture, so that no frame has the old look.
  useLayoutEffect(() => {
    const root = document.documentElement;
    root.dataset["theme"] = theme;
    root.dataset["motion"] = still ? "off" : "on";
    root.lang = lang;
  }, [theme, still, lang]);
  useEffect(() => app.ui.set((s) => (s.look.language === look.language && s.look.theme === look.theme && s.look.reducedMotion === look.reducedMotion ? {} : { look })), [app, look]);
}
