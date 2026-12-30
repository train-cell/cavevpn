import { invoke, isTauri } from "@tauri-apps/api/core";
import { on } from "./tauri";

export const STEPS = ["larger", "smaller", "normal"] as const;
export type Step = (typeof STEPS)[number];

/** Only the window of the app needs this. A browser has its own way to enlarge a page. */
export const canEnlarge = isTauri;

/** Draws everything in the window larger. `public/look.js` does the same before the first picture. */
export async function enlarge(percent: number): Promise<void> {
  if (isTauri()) await invoke("plugin:webview|set_webview_zoom", { value: percent / 100 }).catch(() => undefined);
}

/** A choice in the menu bar of macOS. The names are those in `menu.rs`. */
export const onStep = (step: Step, run: () => void): (() => void) => on(`size://${step}`, run);
