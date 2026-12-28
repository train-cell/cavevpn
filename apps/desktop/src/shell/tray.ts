import { useEffect } from "react";
import { currentPanel, perform, useApp, useLang, usePanel } from "../app";
import { say, texts } from "../lib/text";
import { actionLabel } from "../state/actionText";
import { useStatus } from "./StatusStrip";

const T = texts({
  open: ["Άνοιγμα", "Open"],
  quit: ["Έξοδος", "Quit"],
});

/** The tray says what the window says and does what the main button does. */
export function useTray(): void {
  const app = useApp();
  const lang = useLang();
  const panel = usePanel();
  const { title } = useStatus();
  const exit = panel.active?.label ?? null;
  const action = actionLabel(panel.main.action, lang);
  useEffect(() => {
    const t = say(T, lang);
    void app.agent.bridge.setTrayText({ state: title, exit, action, open: t("open"), quit: t("quit") }).catch(() => undefined);
  }, [app, title, exit, action, lang]);
  useEffect(
    () =>
      app.agent.bridge.onTrayAction(() => {
        const now = currentPanel(app);
        if (now.main.enabled) void perform(app, now.main.action, now);
      }),
    [app],
  );
}
