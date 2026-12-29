import { useEffect, type RefObject } from "react";

/**
 * A pressed button often goes away with what it did: "Pause" when the pause
 * begins, "Clear selection" with the selection. The focus would fall to the
 * page, and the keyboard and a screen reader would start again at the top. So
 * a part of the page names the control that takes over. It never takes the
 * focus from anything else.
 */
export function useKeptFocus(part: RefObject<HTMLElement | null>, next: string): void {
  useEffect(() => {
    const root = part.current;
    if (!root) return undefined;
    const off = new AbortController();
    let last: Element | null = null;
    const usable = (el: Element): boolean => el.isConnected && !(el instanceof HTMLButtonElement && el.disabled);
    root.addEventListener("focusin", (event) => (last = event.target as Element), { signal: off.signal });
    root.addEventListener(
      "focusout",
      () => {
        const left = last;
        // Some browsers send this while they remove the element, others send nothing then.
        queueMicrotask(() => {
          if (left && last === left && usable(left) && document.activeElement !== left) last = null;
        });
      },
      { signal: off.signal },
    );
    const watch = new MutationObserver(() => {
      if (!last || usable(last)) return;
      last = null;
      if (document.activeElement === null || document.activeElement === document.body) root.querySelector<HTMLElement>(next)?.focus();
    });
    watch.observe(root, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled"] });
    return () => {
      off.abort();
      watch.disconnect();
    };
  }, [part, next]);
}
