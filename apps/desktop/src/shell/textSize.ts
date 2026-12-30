import { useEffect, useLayoutEffect } from "react";
import { useApp, useUi } from "../app";
import { STEPS, canEnlarge, enlarge, onStep, type Step } from "../bridge/textSize";
import { TEXT_SIZES, type TextSize } from "../state/ui";

export function stepped(size: TextSize, step: Step): TextSize {
  if (step === "normal") return 100;
  return TEXT_SIZES[TEXT_SIZES.indexOf(size) + (step === "larger" ? 1 : -1)] ?? size;
}

/** The signs that every browser uses. The larger one is "+" or "=", because on most keyboards the plus needs Shift. */
export function stepOf({ key, code, ctrlKey, metaKey, altKey }: Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "metaKey" | "altKey">): Step | null {
  if (altKey || !(ctrlKey || metaKey)) return null;
  if (key === "+" || key === "=") return "larger";
  if (key === "-" || key === "_") return "smaller";
  return key === "0" || code === "Digit0" ? "normal" : null;
}

/** Keeps the window at the chosen size, and lets the keyboard and the menu change it on every page. */
export function useTextSize(): void {
  const app = useApp();
  const size = useUi((s) => s.textSize);
  useLayoutEffect(() => void enlarge(size), [size]);
  useEffect(() => {
    if (!canEnlarge()) return undefined;
    const take = (step: Step): void => app.ui.set((s) => ({ textSize: stepped(s.textSize, step) }));
    const onKey = (event: KeyboardEvent): void => {
      const step = stepOf(event);
      if (!step) return;
      event.preventDefault();
      take(step);
    };
    window.addEventListener("keydown", onKey);
    const offs = STEPS.map((step) => onStep(step, () => take(step)));
    return () => {
      window.removeEventListener("keydown", onKey);
      for (const off of offs) off();
    };
  }, [app]);
}
